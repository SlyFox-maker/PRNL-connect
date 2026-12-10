"""Entry point for the isolated PRNL Virtual NAT Research Laboratory."""

from __future__ import annotations

import argparse
import hashlib
import io
import json
import os
import platform
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from typing import Any

from lab.linux_backend import (
    LabError,
    NamespaceLab,
    preflight,
    resource_budget_allowed,
    resource_summary,
    verify_task_temp,
)
from lab.models import APPROXIMATED, SUPPORTED, TOPOLOGIES, UNSUPPORTED, capability_matrix, experiment_id


ROOT = Path(__file__).resolve().parents[1]
HARNESS = ROOT / "scripts" / "research_harness.py"
LAUNCHER = Path(__file__).with_name("core_launcher.py")
MAX_RESULT_BYTES = 8 * 1024 * 1024


def _print(value: dict[str, Any]) -> None:
    print(json.dumps(value, sort_keys=True, ensure_ascii=True, separators=(",", ":")))


def _outer_namespace_environment() -> dict[str, str]:
    env = os.environ.copy()
    env["PRNL_LAB_PARENT_NETNS_INO"] = str(os.stat("/proc/self/ns/net").st_ino)
    env["PRNL_LAB_INNER"] = "1"
    env["GOMAXPROCS"] = "1"
    env["GOMEMLIMIT"] = "384MiB"
    return env


def _reexec_isolated(command: list[str]) -> None:
    executable = shutil.which("unshare")
    if not executable:
        _print({"status": UNSUPPORTED, "reason": "unshare is unavailable", "host_network_namespace_modified": False})
        raise SystemExit(0)
    bootstrap = (
        "import runpy,sys; root=sys.argv[1]; sys.path.insert(0,root); "
        "sys.argv=['lab.cli',*sys.argv[2:]]; runpy.run_module('lab.cli',run_name='__main__')"
    )
    args = [executable, "--user", "--map-root-user", "--net", "--",
            sys.executable, "-B", "-c", bootstrap, str(ROOT), *command]
    os.execvpe(args[0], args, _outer_namespace_environment())


def _resources_allowed() -> tuple[bool, str | None, dict[str, Any]]:
    resources = resource_summary()
    allowed, reason = resource_budget_allowed(resources)
    return allowed, reason, resources


def _needs_local_stun_observer(topology: str) -> bool:
    """Use the isolated observer only when a topology includes a NAT mapping."""
    return topology not in {"public-public", "no-route"}


def _supports_coordinator_relay_fixture(topology: str) -> bool:
    """Keep the target-NAT case and direct-path-with-coordinator control available."""
    return topology in {"nat-nat", "udp-unavailable", "public-public"}


def _coordinator_direct_control(topology: str, requested: bool = False) -> bool:
    """Require target Direct only for the public control or explicit NAT-NAT control."""
    return topology == "public-public" or (requested and topology == "nat-nat")


def _safe_results_path(path: str) -> Path:
    result = Path(path).expanduser().resolve(strict=False)
    if result.exists() or result.is_symlink():
        raise LabError("results path already exists; refusing to overwrite it", "results_path_exists")
    if result.suffix.lower() != ".jsonl":
        raise LabError("results output must use the .jsonl suffix", "invalid_results_path")
    result.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    return result


def _create_lab_wss_certificate(run_root: Path) -> tuple[Path, Path, Path]:
    """Create an ephemeral CA and WSS leaf certificate for the isolated relay fixture."""
    openssl = shutil.which("openssl")
    if not openssl:
        raise LabError("the WSS lab fixture requires local openssl", "unsupported_wss_certificate_tool")
    directory = run_root / "wss-certificate"
    directory.mkdir(mode=0o700)
    ca_key = directory / "ca.key"
    ca_cert = directory / "ca.crt"
    leaf_key = directory / "relay.key"
    leaf_csr = directory / "relay.csr"
    leaf_cert = directory / "relay.crt"
    extensions = directory / "relay.ext"
    extensions.write_text(
        "basicConstraints=critical,CA:FALSE\n"
        "keyUsage=critical,digitalSignature,keyEncipherment\n"
        "extendedKeyUsage=serverAuth\n"
        "subjectAltName=DNS:relay.lab.invalid\n",
        encoding="ascii")
    commands = (
        [openssl, "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
         "-keyout", str(ca_key), "-out", str(ca_cert), "-nodes", "-days", "2",
         "-subj", "/CN=PRNL Isolated Lab CA", "-addext", "basicConstraints=critical,CA:TRUE",
         "-addext", "keyUsage=critical,keyCertSign,cRLSign"],
        [openssl, "req", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
         "-keyout", str(leaf_key), "-out", str(leaf_csr), "-nodes", "-subj", "/CN=relay.lab.invalid"],
        [openssl, "x509", "-req", "-in", str(leaf_csr), "-CA", str(ca_cert), "-CAkey", str(ca_key),
         "-CAcreateserial", "-out", str(leaf_cert), "-days", "2", "-extfile", str(extensions)],
    )
    for command in commands:
        try:
            result = subprocess.run(command, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                    stderr=subprocess.DEVNULL, timeout=10, check=False)
        except (OSError, subprocess.SubprocessError) as exc:
            raise LabError("local WSS certificate generation did not complete",
                           "wss_certificate_generation_failed") from exc
        if result.returncode != 0:
            raise LabError("local WSS certificate generation did not complete",
                           "wss_certificate_generation_failed")
    for private_path in (ca_key, leaf_key):
        os.chmod(private_path, 0o600)
    for protected_path in (ca_cert, leaf_csr, leaf_cert, extensions):
        os.chmod(protected_path, 0o600)
    return leaf_cert, leaf_key, ca_cert


def _wss_relay_packet_evidence(topology_result: dict[str, Any]) -> dict[str, Any]:
    captures = topology_result.get("packet_evidence", {}).get("captures", [])
    by_side: dict[str, dict[str, int]] = {"A": {}, "B": {}}
    for item in captures if isinstance(captures, list) else []:
        if item.get("interface") != "wan0" or item.get("side") not in by_side:
            continue
        side = str(item["side"])
        for name in ("tcp_service_outbound_packets", "tcp_service_inbound_packets",
                     "tcp_service_syn_outbound_packets", "tcp_service_syn_ack_inbound_packets"):
            by_side[side][name] = by_side[side].get(name, 0) + int(item.get(name, 0))
    passed = all(by_side[side].get("tcp_service_syn_outbound_packets", 0) > 0
                 and by_side[side].get("tcp_service_syn_ack_inbound_packets", 0) > 0
                 for side in ("A", "B"))
    return {"status": "PASS" if passed else "INCONCLUSIVE",
            "wss_service_port": 443,
            "authenticated_outbound_wss_tcp_handshake_each_peer": passed,
            "packet_counts_by_peer_side": by_side,
            "raw_addresses_and_packets_retained": False}


def _write_profile_seed_map(lab: NamespaceLab, run_root: Path, *, enable_stun: bool = True,
                            coordinator_relay: bool = False, invite_protocol: str = "v3") -> Path:
    path = run_root / "core-namespaces.json"
    if coordinator_relay:
        prefix = "v4" if invite_protocol == "v4" else "v3"
        if invite_protocol == "v4":
            profiles = []
            for direction in ("a-to-b", "b-to-a"):
                profiles.extend(((f"{prefix}-relay-{direction}-a", "peer-a"),
                                 (f"{prefix}-relay-{direction}-b", "peer-b")))
            profiles.append((f"{prefix}-relay-coordinator", "coordinator"))
        else:
            profiles = [(f"{prefix}-relay-a", "peer-a"), (f"{prefix}-relay-b", "peer-b"),
                        (f"{prefix}-relay-coordinator", "coordinator")]
        lab.namespace_map(path, profiles, enable_stun=enable_stun, stun_endpoints={"peer-a", "peer-b"})
    else:
        profiles = []
        if invite_protocol == "v4":
            for direction in ("a-to-b", "b-to-a"):
                profiles.extend(((f"v4-{direction}-a", "peer-a"), (f"v4-{direction}-b", "peer-b")))
        else:
            for scenario in ("pinned", "unpinned"):
                profiles.extend(((f"v3-{scenario}-a", "peer-a"), (f"v3-{scenario}-b", "peer-b")))
        lab.namespace_map(path, profiles, enable_stun=enable_stun)
    return path


def _read_harness_result(path: Path) -> list[dict[str, Any]]:
    if not path.is_file() or path.stat().st_size > MAX_RESULT_BYTES:
        raise LabError("harness result is absent or exceeds the 8 MiB bound", "harness_result_invalid")
    records = []
    for line in path.read_text(encoding="utf-8").splitlines():
        if len(line.encode("utf-8")) > 64 * 1024:
            raise LabError("one structured harness record exceeds the 64 KiB bound", "harness_result_invalid")
        value = json.loads(line)
        if not isinstance(value, dict):
            raise LabError("harness result contains a non-object record", "harness_result_invalid")
        records.append(value)
    return records


def _summarize(records: list[dict[str, Any]]) -> dict[str, Any]:
    final = next((item for item in reversed(records)
                  if item.get("stage") in {"local-v3", "local-v4"}), None)
    auth = [item for item in records if str(item.get("stage", "")).endswith(".authentication")]
    chats = [item for item in records if str(item.get("stage", "")).endswith(".chat")]
    failures = [item for item in records
                if str(item.get("stage", "")).endswith(".failure")
                or (str(item.get("stage", "")).endswith(".connectivity")
                    and item.get("status") not in {"PASS", "NOT_RUN"})]
    cleanup = [item for item in records if str(item.get("stage", "")).startswith("cleanup.")]
    paths = []
    for item in auth:
        for key in ("path_a", "path_b"):
            path = item.get(key)
            if isinstance(path, dict):
                paths.append({"connection_type": path.get("connection_type", "unknown"),
                              "transport": path.get("transport", "unknown"),
                              "security_protocol": path.get("security_protocol", "unknown"),
                              "connection_direction": path.get("connection_direction", "unknown")})
    error_codes = []
    failure_categories = []
    failure_facts = []
    for failure in failures:
        code = failure.get("reason_code")
        if isinstance(code, str) and re.fullmatch(r"[a-z0-9_-]{1,64}", code):
            error_codes.append(code)
        value = failure.get("error") or failure.get("failure_facts")
        if isinstance(value, dict):
            value_code = value.get("code")
            if isinstance(value_code, str) and re.fullmatch(r"[a-z0-9_-]{1,64}", value_code):
                error_codes.append(value_code)
            last_error = value.get("last_error")
            if not isinstance(last_error, dict) and isinstance(value.get("category"), str):
                failure_categories.append(value["category"])
            if isinstance(last_error, dict):
                failure_categories.append(str(last_error.get("category", "unknown")))
            if value.get("session_state") or value.get("candidate_count") is not None:
                failure_facts.append({
                    "session_state": value.get("session_state", "unknown"),
                    "failure_stage": value.get("failure_stage", "unknown"),
                    "candidate_count": value.get("candidate_count", 0),
                    "attempts": value.get("attempts", 0),
                    "last_error_category": last_error.get("category", "unknown") if isinstance(last_error, dict) else "unknown",
                })
    cleanup_pass = all(item.get("status") == "PASS" for item in cleanup)
    final_status = str(final.get("status", "")) if final else ""
    if final and final_status == "PASS" and len(auth) >= 1 and cleanup_pass:
        status = "PASS"
    elif final_status == "TIMEOUT":
        status = "TIMEOUT"
    elif final_status == "NO_ROUTE":
        status = "NO_ROUTE"
    elif final_status == "INCONCLUSIVE":
        status = "INCONCLUSIVE"
    elif any("timeout" in code.casefold() or "deadline" in code.casefold() for code in error_codes):
        status = "TIMEOUT"
    elif ("no-route" in failure_categories
          or any(code.casefold() in {"no_route", "route_unreachable", "candidate_unreachable", "all_candidates_failed"}
                 for code in error_codes)):
        status = "NO_ROUTE"
    elif failures:
        status = "FAIL"
    else:
        status = "FAIL"
    connection = paths[0]["connection_type"] if paths else "unknown"
    transport = paths[0]["transport"] if paths else "unknown"
    dcutr_results = [str(item.get("dcutr_outcome", "NOT_REPORTED")) for item in auth]
    dcutr_failures = sorted({
        str(value)
        for item in auth
        for value in item.get("dcutr_failure_categories", [])
        if value in {"direct_dial_failed", "dcutr_failed", "candidate_unavailable", "setup_failed"}
    })
    relay_preserved = bool(auth) and all(item.get("relay_preserved_after_connect") is True for item in auth)
    tcp_dcutr_confirmed = any(item.get("tcp_dcutr_upgrade_confirmed") is True for item in auth)
    direct_tcp_both_peers = bool(auth) and all(
        item.get("direct_tcp_path_a") is True and item.get("direct_tcp_path_b") is True for item in auth)
    relay_target_path_preserved = bool(auth) and all(
        item.get("relay_target_path_preserved") is True for item in auth)
    relay_fallback_after_dcutr_failure = any(
        item.get("relay_fallback_after_dcutr_failure") is True for item in auth)
    v4_fixture = bool(final and final.get("stage") == "local-v4")
    v4_coordinator_links = any(
        str(item.get("stage", "")).endswith(".v4.coordinator-links") and item.get("status") == "PASS"
        for item in records
    )
    v4_coordinator_entry = any(
        str(item.get("stage", "")).endswith(".v4.invite")
        and isinstance(item.get("coordinator_count"), int)
        and item.get("coordinator_count", 0) > 0
        for item in records
    )
    v4_grant_record = next((item for item in reversed(records)
                            if str(item.get("stage", "")).endswith(".v4.coordinator-grant")), None)
    failed_grant_observations = [
        value.get("coordinator_grant_events")
        for failure in failures
        for value in [failure.get("failure_facts")]
        if isinstance(value, dict) and isinstance(value.get("coordinator_grant_events"), dict)
    ]
    grant_event_observation = next(
        (item for item in reversed(failed_grant_observations)
         if item.get("observation") == "CAPTURED"),
        None,
    )
    grant_event_unavailable = any(item.get("observation") == "UNAVAILABLE"
                                  for item in failed_grant_observations)
    if v4_grant_record:
        v4_grant_flow = str(v4_grant_record.get("status", "UNOBSERVED"))
    elif grant_event_observation:
        v4_grant_flow = str(grant_event_observation.get("result", "UNOBSERVED"))
    elif grant_event_unavailable:
        v4_grant_flow = "UNAVAILABLE"
    elif v4_fixture and final_status == "PASS":
        v4_grant_flow = "NOT_RUN"
    elif v4_fixture:
        v4_grant_flow = "UNOBSERVED"
    else:
        v4_grant_flow = "NOT_APPLICABLE"
    peer_assisted_candidates = 0
    readiness = next((item for item in records if str(item.get("stage", "")).endswith(".readiness")), {})
    for item in records:
        if not str(item.get("stage", "")).endswith(".invite_import"):
            continue
        summary = item.get("candidate_summary", {})
        sources = summary.get("candidate_sources", {}) if isinstance(summary, dict) else {}
        try:
            peer_assisted_candidates += max(0, min(8, int(sources.get("peer-assisted", 0))))
        except (TypeError, ValueError):
            continue
    result = {
        "status": status,
        "authenticated_peer_and_session_proof": status == "PASS" and all(item.get("proof_complete") is True for item in auth),
        "session_proof": "PASS" if status == "PASS" and all(item.get("proof_complete") is True for item in auth)
        else "FAIL" if auth or failures else "NOT_RUN",
        "path_classification": connection,
        "transport": transport,
        "connection_directions": [item.get("connection_direction", "unknown") for item in paths],
        "actual_connection_dialers": [item.get("actual_connection_dialer", "unknown") for item in auth],
        "requested_initiator_side": readiness.get("requested_initiator_side", "unknown"),
        "peer_id_order": readiness.get("peer_id_order", "unknown"),
        "core_start_order": readiness.get("core_start_order", "unknown"),
        "time_to_connection_ms": [item.get("connectivity_duration_ms") for item in auth],
        "attempt_count": "UNAVAILABLE_FROM_CURRENT_CORE_DIAGNOSTICS",
        "control_ping": status == "PASS" and all(
            item.get("control_synced_both_directions") is True
            and item.get("ping_both_directions") is True for item in auth
        ),
        "chat_bidirectional_acknowledged": status == "PASS" and len(chats) == len(auth) and all(
            item.get("bidirectional") is True and item.get("acknowledged") is True for item in chats
        ),
        "cleanup": "PASS" if cleanup_pass and final and (
            final.get("config_root_removed_after_run") is True
            or final.get("config_root_owned_by_caller") is True) else "FAIL",
        "failure_codes": error_codes,
        "failure_categories": failure_categories,
        "failure_facts": failure_facts,
        "coordinator_enabled_scenario": (
            "PASS" if v4_coordinator_links and v4_coordinator_entry else
            "NOT_RUN_OR_INCOMPLETE" if v4_fixture else
            "PASS" if final_status == "PASS" and any(
                item.get("stage", "").endswith(".coordinator") and item.get("status") == "PASS"
                for item in records
            ) else "NOT_RUN_OR_INCOMPLETE"
        ),
        "coordinator_grant_flow": v4_grant_flow,
        "relay_enabled_scenario": "PASS" if final_status == "PASS" and relay_preserved else "NOT_RUN_OR_INCOMPLETE",
        "relay_preserved_after_connect": relay_preserved if auth else None,
        "dcutr_outcomes": dcutr_results,
        "dcutr_failure_categories": dcutr_failures,
        "direct_upgrade_confirmed": any(value == "SUCCEEDED" for value in dcutr_results),
        "tcp_dcutr_upgrade_confirmed": tcp_dcutr_confirmed,
        "direct_tcp_paths_both_peers": direct_tcp_both_peers,
        "relay_target_path_preserved": relay_target_path_preserved,
        "relay_fallback_after_dcutr_failure": relay_fallback_after_dcutr_failure,
        "peer_assisted_candidates_in_invite": peer_assisted_candidates,
    }
    result["interactive_v4_scenarios" if final and final.get("stage") == "local-v4"
           else "interactive_v3_scenarios"] = len(auth)
    return result


def _tcp_nat_evidence(topology_result: dict[str, Any], core_result: dict[str, Any]) -> dict[str, Any]:
    """Require authenticated Core, DCUtR tracer, target-specific SYN evidence, and UDP guard proof."""
    guard = topology_result.get("peer_udp_guard", {})
    runtime = topology_result.get("peer_udp_guard_runtime", {})
    initial = guard.get("post_canary_counters", {}) if isinstance(guard, dict) else {}
    current = runtime.get("counters", {}) if isinstance(runtime, dict) else {}
    udp_attempt_drops = {
        side: int(current.get(side, {}).get("outbound_drops", 0))
        - int(initial.get(side, {}).get("outbound_drops", 0))
        for side in ("peer-a", "peer-b")
    }
    captures = topology_result.get("packet_evidence", {}).get("captures", [])
    peer_syn_by_side = {"A": 0, "B": 0}
    peer_syn_ack_by_side = {"A": 0, "B": 0}
    for item in captures if isinstance(captures, list) else []:
        if item.get("interface") != "wan0" or item.get("side") not in peer_syn_by_side:
            continue
        side = item["side"]
        peer_syn_by_side[side] += int(item.get("tcp_peer_syn_outbound_packets", 0))
        peer_syn_ack_by_side[side] += int(item.get("tcp_peer_syn_ack_outbound_packets", 0))
    syn_each_edge = all(peer_syn_by_side[side] > 0 for side in ("A", "B"))
    direct_tcp = core_result.get("direct_tcp_paths_both_peers") is True
    tracer = core_result.get("tcp_dcutr_upgrade_confirmed") is True
    relay_target_path = core_result.get("relay_target_path_preserved") is True
    relay_fallback = core_result.get("relay_fallback_after_dcutr_failure") is True
    authenticated = core_result.get("authenticated_peer_and_session_proof") is True
    status = "PASS" if authenticated and direct_tcp and tracer and syn_each_edge else "NOT_CONFIRMED"
    return {
        "status": status,
        "initial_path": "RELAY_REQUIRED_BEFORE_DCUTR" if guard.get("status") == "PASS" else "UNKNOWN",
        "target_udp_guard_verified": guard.get("status") == "PASS",
        "target_udp_drop_delta_by_side": udp_attempt_drops,
        "relay_target_path_preserved": relay_target_path,
        "relay_fallback_after_failed_dcutr": relay_fallback,
        "authenticated_direct_tcp_both_peers": direct_tcp and authenticated,
        "dcutr_tracer_success": tracer,
        "pure_peer_syn_packets_by_nat_egress": peer_syn_by_side,
        "peer_syn_ack_packets_by_nat_egress": peer_syn_ack_by_side,
        "simultaneous_open_packet_evidence": syn_each_edge,
        "ordinary_direct_tcp_dial_is_not_counted_as_hole_punch": True,
        "mapping_filtering_model": "Linux conntrack NAPT approximation",
    }


def _harness_run(binary: Path, results: Path, commit: str, run_id: str,
                 namespace_map: Path, connect_timeout: int, work_dir: Path | None = None, *, coordinator_relay: bool = False,
                 coordinator_direct_control: bool = False,
                 source_state: str = "",
                 direction: str = "", invite_pinning: str = "pinned",
                 core_start_order: str = "a-first",
                 fixed_quic_listener_side: str = "", warm_recovery: bool = False,
                 warm_generation_change: bool = False,
                 invite_protocol: str = "v3", tcp_only: bool = False,
                 wss_relay: bool = False,
                 wss_certificate: Path | None = None,
                 wss_private_key: Path | None = None,
                 wss_ca_certificate: Path | None = None,
                 keep_artifacts: bool = False) -> tuple[list[dict[str, Any]], int]:
    if invite_protocol not in {"v3", "v4"}:
        raise LabError("Invite protocol is outside the lab allowlist", "invalid_invite_protocol")
    if invite_protocol == "v4" and (warm_recovery or warm_generation_change or fixed_quic_listener_side):
        raise LabError("the v4 lab runner supports cold runs only; this fixture is not implemented",
                       "unsupported_v4_lab_scenario")
    command = [
        sys.executable, "-B", str(HARNESS), f"local-{invite_protocol}",
        "--binary", str(binary), "--results", str(results),
        "--commit", commit, "--source-state", source_state or f"checkpoint:{commit}",
        "--connect-timeout", str(connect_timeout), "--core-mode", "lab",
        "--core-launcher", str(LAUNCHER), "--run-id", run_id,
    ]
    if work_dir is not None:
        command.extend(["--work-dir", str(work_dir)])
    if coordinator_relay:
        command.append("--three-core-relay")
    if coordinator_direct_control:
        command.append("--coordinator-direct-control")
    if direction:
        command.extend(["--direction", direction])
        if invite_protocol == "v3":
            command.extend(["--invite-pinning", invite_pinning])
        command.extend(["--core-start-order", core_start_order])
    if fixed_quic_listener_side:
        command.extend(["--lab-fixed-quic-listener-side", fixed_quic_listener_side])
    if warm_recovery:
        command.append("--warm-recovery")
    if warm_generation_change:
        command.append("--warm-generation-change")
    if tcp_only:
        command.append("--tcp-only")
    if keep_artifacts:
        command.append("--keep")
    if wss_relay:
        if (invite_protocol != "v4" or not coordinator_relay or not wss_certificate
                or not wss_private_key or not wss_ca_certificate):
            raise LabError("WSS relay requires the isolated v4 coordinator fixture and task-owned certificates",
                           "invalid_wss_relay_fixture")
        command.append("--wss-relay")
    env = os.environ.copy()
    env["PRNL_LAB_NAMESPACE_MAP"] = str(namespace_map)
    env["GOMAXPROCS"] = "1"
    env["GOMEMLIMIT"] = "384MiB"
    if wss_relay:
        env["PRNL_LAB_WSS_CERT_FILE"] = str(wss_certificate)
        env["PRNL_LAB_WSS_KEY_FILE"] = str(wss_private_key)
        env["SSL_CERT_FILE"] = str(wss_ca_certificate)
    process = subprocess.Popen(command, cwd=ROOT, env=env, stdin=subprocess.DEVNULL,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                               start_new_session=True)
    try:
        _, stderr = process.communicate(timeout=180)
    except KeyboardInterrupt:
        if process.poll() is None:
            process.send_signal(signal.SIGINT)
            try:
                process.communicate(timeout=30)
            except subprocess.TimeoutExpired:
                process.terminate()
                try:
                    process.communicate(timeout=10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.communicate(timeout=5)
        raise
    except subprocess.TimeoutExpired:
        if process.poll() is None:
            process.send_signal(signal.SIGINT)
            try:
                _, stderr = process.communicate(timeout=20)
            except subprocess.TimeoutExpired:
                process.kill()
                _, stderr = process.communicate(timeout=5)
        try:
            return _read_harness_result(results), 124
        except LabError as exc:
            raise LabError("research harness timed out before producing structured results",
                           _harness_failure_code(stderr) or exc.code) from exc
    try:
        return _read_harness_result(results), process.returncode
    except LabError as exc:
        raise LabError("research harness exited before producing structured results",
                       _harness_failure_code(stderr) or exc.code) from exc


def _summarize_dial_traces(work_dir: Path) -> dict[str, Any]:
    """Return bounded sanitized facts from lab-only per-Core JSONL traces."""
    config = work_dir / "config"
    paths = sorted(config.glob("*.dial-trace.jsonl")) if config.is_dir() else []
    if not paths:
        return {"status": "UNAVAILABLE", "reason": "trace_files_missing", "core_count": 0}
    traces: list[dict[str, Any]] = []
    for path in paths[:4]:
        if path.is_symlink() or path.stat().st_size > 1 << 20:
            return {"status": "INCONCLUSIVE", "reason": "trace_file_bound_exceeded", "core_count": len(paths)}
        records: list[dict[str, Any]] = []
        event_counts: dict[str, int] = {}
        for line in path.read_text(encoding="utf-8").splitlines():
            if len(line.encode("utf-8")) > 16 * 1024:
                return {"status": "INCONCLUSIVE", "reason": "trace_event_bound_exceeded", "core_count": len(paths)}
            value = json.loads(line)
            if (not isinstance(value, dict) or value.get("schema") != "prnl-connectivity-trace-v1"
                    or not isinstance(value.get("event"), str)):
                return {"status": "INCONCLUSIVE", "reason": "trace_schema_invalid", "core_count": len(paths)}
            event = value["event"]
            event_counts[event] = event_counts.get(event, 0) + 1
            records.append(value)
        first = records[0] if records else {}
        failures: list[dict[str, Any]] = []
        requests: list[dict[str, Any]] = []
        completions: list[dict[str, Any]] = []
        evaluations: list[dict[str, Any]] = []
        connected: list[dict[str, Any]] = []
        disconnect_requests: list[dict[str, Any]] = []
        disconnected: list[dict[str, Any]] = []
        generations: list[dict[str, Any]] = []
        worker_completions: list[dict[str, Any]] = []
        for value in records:
            event = value.get("event")
            if event == "address_dial_failure_completed":
                failures.append({key: value.get(key) for key in (
                    "sequence", "elapsed_ms", "endpoint_ref", "transport", "address_family",
                    "error_category", "cause_category")})
            elif event == "host_connect_requested":
                requests.append({key: value.get(key) for key in (
                    "sequence", "elapsed_ms", "request_ref", "source", "peer_ref", "candidate_count",
                    "candidate_order_kind", "candidates")})
            elif event == "host_connect_completed":
                completions.append({key: value.get(key) for key in (
                    "sequence", "elapsed_ms", "request_ref", "source", "peer_ref", "outcome",
                    "error_category", "duration_ms")})
            elif event == "recovery_candidate_evaluation":
                evaluations.append({key: value.get(key) for key in (
                    "sequence", "elapsed_ms", "candidate_count", "candidates", "selected_peer_ref",
                    "selected_order", "network_generation", "event_semantics")})
            elif event == "authenticated_connection":
                connected.append({key: value.get(key) for key in (
                    "sequence", "elapsed_ms", "notification", "peer_ref", "remote_endpoint_ref",
                    "transport", "address_family", "connection_direction", "connection_type",
                    "authenticated", "network_generation", "socket_generations",
                    "active_host_connect_requests_for_peer")})
            elif event == "peer_disconnect_requested":
                disconnect_requests.append({key: value.get(key) for key in (
                    "sequence", "elapsed_ms", "peer_ref", "event_semantics")})
            elif event == "peer_disconnected":
                disconnected.append({key: value.get(key) for key in (
                    "sequence", "elapsed_ms", "peer_ref", "network_generation",
                    "socket_generations", "event_semantics")})
            elif event == "network_generation_observed":
                generations.append({key: value.get(key) for key in (
                    "sequence", "elapsed_ms", "network_generation", "socket_generations", "reason")})
            elif event == "dial_worker_completed":
                worker_completions.append({key: value.get(key) for key in (
                    "sequence", "elapsed_ms", "outcome", "aggregate_address_dials", "duration_ms",
                    "target_peer_ref")})
        traces.append({
            "profile_ref": first.get("profile_ref", "unknown"), "role": first.get("role", "unknown"),
            "events": event_counts,
            "address_dial_failures_completion_order": failures[:32],
            "host_connect_requests": requests[:32],
            "host_connect_completions": completions[:32],
            "recovery_candidate_evaluations": evaluations[:32],
            "authenticated_connections": connected[:32],
            "peer_disconnect_requests": disconnect_requests[:16],
            "peer_disconnected_events": disconnected[:16],
            "network_generations": generations[:32],
            "aggregate_dial_workers": worker_completions[:32],
        })
    warm_core_results: list[dict[str, Any]] = []
    controlled_disconnect_seen = False
    for path in paths[:4]:
        raw_records = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
        requests = [item for item in raw_records if item.get("event") == "host_connect_requested"]
        closed_events = [item for item in raw_records if item.get("event") == "peer_disconnected"]
        explicit = [item for item in raw_records if item.get("event") == "peer_disconnect_requested"]
        for requested in explicit:
            if any(closed.get("peer_ref") == requested.get("peer_ref")
                   and int(closed.get("sequence", 0)) > int(requested.get("sequence", 0))
                   for closed in closed_events):
                controlled_disconnect_seen = True
                break
        later_connects = [item for item in requests if any(
            item.get("peer_ref") == closed.get("peer_ref")
            and int(item.get("sequence", 0)) > int(closed.get("sequence", 0))
            for closed in closed_events)]
        later_recovery_requests = [item for item in later_connects if item.get("source") == "recovery"]
        later_authenticated = [item for item in raw_records
                               if item.get("event") == "authenticated_connection"
                               and item.get("authenticated") is True
                               and item.get("connection_type") == "direct"
                               and any(item.get("peer_ref") == closed.get("peer_ref")
                                       and int(item.get("sequence", 0)) > int(closed.get("sequence", 0))
                                       for closed in closed_events)]
        controlled_recovery_confirmed = False
        for requested in explicit:
            matching_closes = [closed for closed in closed_events
                               if closed.get("peer_ref") == requested.get("peer_ref")
                               and int(closed.get("sequence", 0)) > int(requested.get("sequence", 0))]
            for closed in matching_closes:
                recovery_requests = [item for item in requests
                                     if item.get("peer_ref") == closed.get("peer_ref")
                                     and item.get("source") == "recovery"
                                     and int(item.get("sequence", 0)) > int(closed.get("sequence", 0))]
                if any(any(item.get("peer_ref") == request.get("peer_ref")
                           and item.get("authenticated") is True and item.get("connection_type") == "direct"
                           and int(item.get("sequence", 0)) > int(request.get("sequence", 0))
                           for item in raw_records if item.get("event") == "authenticated_connection")
                       for request in recovery_requests):
                    controlled_recovery_confirmed = True
                    break
            if controlled_recovery_confirmed:
                break
        first = raw_records[0] if raw_records else {}
        warm_core_results.append({
            "profile_ref": first.get("profile_ref", "unknown"),
            "controlled_disconnect_recovery_confirmed": controlled_recovery_confirmed,
            "peer_disconnect_observed": bool(closed_events),
            "recovery_connect_requests_after_disconnect": len(later_recovery_requests),
            "authenticated_direct_reconnections_after_disconnect": [
                {key: item.get(key) for key in (
                    "sequence", "elapsed_ms", "peer_ref", "remote_endpoint_ref", "transport",
                    "address_family", "connection_direction", "connection_type", "network_generation",
                    "socket_generations")}
                for item in later_authenticated[:8]
            ],
        })
    warm_verified = (len(warm_core_results) == 2 and controlled_disconnect_seen
                     and any(item["controlled_disconnect_recovery_confirmed"]
                             for item in warm_core_results))
    return {
        "status": "PASS", "schema": "prnl-connectivity-trace-v1", "core_count": len(traces),
        "cores": traces,
        "warm_state_recovery_evidence": {
            "status": "PASS" if warm_verified else "NOT_CONFIRMED",
            "controlled_disconnect_requested_and_observed": controlled_disconnect_seen,
            "cores": warm_core_results,
            "semantics": "requires the Core that explicitly requested Disconnect to observe peer closure, issue a Recovery Host.Connect afterward, and then authenticate a Direct connection; the harness separately checks both live Core paths",
        },
        "native_hook_limit": "No per-address dial-start or exact execution-order hook; failures are ordered by callback completion.",
        "peer_correlation_limit": "FailedDialing does not identify target Peer ID; failure records are endpoint-scoped only.",
        "raw_peer_ids_and_multiaddrs_emitted": False,
    }


def _harness_failure_code(stderr: bytes) -> str | None:
    for raw_line in stderr.decode("utf-8", errors="replace").splitlines()[-8:]:
        prefix = "research harness: "
        if not raw_line.startswith(prefix):
            continue
        try:
            value = json.loads(raw_line[len(prefix):])
        except json.JSONDecodeError:
            continue
        code = value.get("code") if isinstance(value, dict) else None
        if isinstance(code, str) and re.fullmatch(r"[a-z0-9_-]{1,64}", code):
            return code
    return None


def _topology_probe_target(topology: str) -> tuple[str, str]:
    if topology == "public-nat":
        return "peer-b", "8.8.8.8"
    if topology in {"nat-nat", "nat-nat-single-double", "nat-nat-double-single",
                    "nat-nat-single-double-portmap-a", "nat-nat-single-double-portmap-b", "udp-unavailable",
                    "double-nat", "cascaded-nat"}:
        return "peer-a", "8.8.8.1"
    if topology == "nat-public":
        return "peer-a", "8.8.8.9"
    return "peer-a", "8.8.8.9"


def _isolated_run(args: argparse.Namespace) -> int:
    invite_pinning = args.invite_pinning or "pinned"
    if args.invite_protocol == "v4" and TOPOLOGIES[args.topology].static_port_forward_side:
        _print({"status": UNSUPPORTED,
                "reason": "Interactive Invite v4 static-forward fixture is not implemented",
                "port_forward": "NOT_RUN", "external_network_access": False,
                "host_network_namespace_modified": False})
        return 0
    resources_ok, resource_reason, resources = _resources_allowed()
    if not resources_ok:
        _print({"status": UNSUPPORTED, "reason": resource_reason, "resources": resources,
                "external_network_access": False, "host_network_namespace_modified": False})
        return 0
    try:
        results = _safe_results_path(args.results)
        binary = Path(args.binary).expanduser().resolve(strict=True)
        try:
            from scripts.research_harness import verify_lab_binary
            verify_lab_binary(binary)
        except Exception as exc:
            raise LabError("Core NAT experiments require the isolated pornaul-lab build",
                           "lab_binary_required") from exc
        if not re.fullmatch(r"[0-9a-fA-F]{7,64}", args.commit):
            raise LabError("commit must be a 7..64 digit hexadecimal revision", "commit_invalid")
        core_topologies = {"public-public", "nat-public", "public-nat", "nat-nat", "udp-unavailable",
                           "nat-nat-single-double", "nat-nat-double-single",
                           "nat-nat-single-double-portmap-a", "nat-nat-single-double-portmap-b",
                           "double-nat", "cascaded-nat", "no-route"}
        if args.topology not in core_topologies:
            topology = TOPOLOGIES[args.topology]
            _print({
                "experiment_id": experiment_id(args.topology, args.seed, {"delay_ms": args.delay_ms, "loss_percent": args.loss_percent}),
                "topology": args.topology,
                "status": UNSUPPORTED,
                "reason": topology.reason or "PRNL Core measurement is not available for this topology.",
                "topology_setup": topology.topology_setup,
                "core_experiment": "NOT_RUN",
                "blocking_reason": topology.reason,
                "mapping_model": APPROXIMATED if topology.nat_layers_a + topology.nat_layers_b else UNSUPPORTED,
                "filtering_model": APPROXIMATED if topology.nat_layers_a + topology.nat_layers_b else UNSUPPORTED,
                "attempt_count": "NOT_RUN",
                "external_network_access": False,
                "host_network_namespace_modified": False,
                "results_written": False,
            })
            return 0
        experiment_conditions = {"delay_ms": args.delay_ms, "loss_percent": args.loss_percent}
        source_state = ("working-tree-with-local-changes" if args.source_state == "working-tree"
                        else f"checkpoint:{args.commit.lower()}")
        experiment_conditions["source_state"] = args.source_state
        if args.coordinator_relay:
            experiment_conditions["coordinator_relay"] = True
        if args.wss_relay:
            experiment_conditions["wss_relay"] = True
            experiment_conditions["peer_direct_tcp_udp_blocked"] = True
        if args.tcp_only:
            experiment_conditions["transport_mode"] = "tcp-only"
        if args.invite_protocol == "v4":
            experiment_conditions["invite_protocol"] = "v4-unpinned"
        if args.direction:
            experiment_conditions.update({"direction": args.direction,
                                          "invite_pinning": "unpinned-only" if args.invite_protocol == "v4"
                                          else invite_pinning,
                                          "core_start_order": args.core_start_order})
        if args.warm_recovery:
            experiment_conditions["warm_recovery"] = True
        if args.warm_generation_change:
            experiment_conditions["warm_generation_change"] = True
        static_forward_side = TOPOLOGIES[args.topology].static_port_forward_side
        if static_forward_side:
            experiment_conditions["static_port_forward_side"] = static_forward_side
        run_id = experiment_id(args.topology, args.seed, experiment_conditions)
        run_root = Path(tempfile.mkdtemp(prefix="prnl-lab-", dir="/var/tmp"))
        os.chmod(run_root, 0o700)
        network: NamespaceLab | None = None
        topology_result: dict[str, Any] = {}
        cleanup_pass = False
        try:
            wss_certificate, wss_private_key, wss_ca_certificate = (
                _create_lab_wss_certificate(run_root) if args.wss_relay else (None, None, None))
            network = NamespaceLab(seed=args.seed, delay_ms=args.delay_ms, loss_percent=args.loss_percent)
            topology_result = network.build_topology(args.topology)
            fixed_quic_listener_side = static_forward_side.casefold()
            if args.coordinator_relay:
                if not _supports_coordinator_relay_fixture(args.topology):
                    raise LabError("the three-Core coordinator/Relay fixture requires an isolated supported topology",
                                   "unsupported_coordinator_topology")
                if args.tcp_only:
                    raise LabError("TCP-only participant listeners cannot use the QUIC Relay fixture",
                                   "tcp_only_relay_conflict")
                network.add_public_device("coordinator", "8.8.8.10/24")
                topology_result["device_count"] = 3
                topology_result["coordinator"] = "public-isolated-ix"
            if args.wss_relay:
                topology_result["peer_direct_guard"] = network.probe_peer_direct_guard(
                    network.install_peer_direct_guard())
            if args.topology == "no-route":
                network._ns("peer-a", ["ip", "link", "set", "eth0", "down"])
                route = subprocess.run(
                    ["nsenter", f"--net=/proc/{network.holders['peer-a'].pid}/ns/net", "--",
                     "ip", "route", "get", "8.8.8.9"],
                    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL, timeout=3, check=False)
                if route.returncode == 0:
                    raise LabError("negative-control endpoint still has a route", "negative_control_route_present")
                topology_result["negative_control"] = True
                topology_result["route_lookup"] = "NO_ROUTE"
                topology_result["expected_core_result"] = "NO_ROUTE"
            if args.capture_packets:
                topology_result["packet_capture"] = network.start_packet_captures(
                    run_root, service_address="8.8.8.10" if args.wss_relay else "")
            namespace_map = _write_profile_seed_map(network, run_root,
                                                    enable_stun=(_needs_local_stun_observer(args.topology)
                                                                 and not args.tcp_only),
                                                    coordinator_relay=args.coordinator_relay,
                                                    invite_protocol=args.invite_protocol)
            harness_work_dir = run_root / "harness"
            harness_work_dir.mkdir(mode=0o700)
            records, harness_exit = _harness_run(binary, results, args.commit.lower(), run_id,
                                                  namespace_map, args.connect_timeout,
                                                  harness_work_dir,
                                                  invite_protocol=args.invite_protocol,
                                                  coordinator_relay=args.coordinator_relay,
                                                  source_state=source_state,
                                                  coordinator_direct_control=(args.coordinator_relay
                                                                               and _coordinator_direct_control(
                                                                                   args.topology,
                                                                                   args.coordinator_direct_control)),
                                                  direction=args.direction or "",
                                                  invite_pinning=invite_pinning,
                                                  core_start_order=args.core_start_order,
                                                  fixed_quic_listener_side=fixed_quic_listener_side,
                                                  warm_recovery=args.warm_recovery,
                                                  warm_generation_change=args.warm_generation_change,
                                                  tcp_only=args.tcp_only,
                                                  wss_relay=args.wss_relay,
                                                  wss_certificate=wss_certificate,
                                                  wss_private_key=wss_private_key,
                                                  wss_ca_certificate=wss_ca_certificate,
                                                  keep_artifacts=args.keep_artifacts)
            summary = _summarize(records)
            dial_trace = _summarize_dial_traces(harness_work_dir)
            if args.warm_recovery and dial_trace.get("warm_state_recovery_evidence", {}).get("status") != "PASS":
                summary["status"] = "INCONCLUSIVE"
                summary["warm_recovery_trace_validation"] = "INCONCLUSIVE"
            elif args.warm_recovery:
                summary["warm_recovery_trace_validation"] = "PASS"
            if harness_exit == 124 and summary["status"] not in {"PASS", "FAIL"}:
                summary["status"] = "TIMEOUT"
            return_code = harness_exit
        finally:
            if network and args.topology == "udp-unavailable":
                try:
                    topology_result["peer_udp_guard_runtime"] = network.snapshot_peer_udp_guard()
                except (LabError, OSError):
                    topology_result["peer_udp_guard_runtime"] = {"status": "INCONCLUSIVE"}
            if network and args.wss_relay:
                try:
                    topology_result["peer_direct_guard_runtime"] = network.snapshot_peer_direct_guard()
                except (LabError, OSError):
                    topology_result["peer_direct_guard_runtime"] = {"status": "INCONCLUSIVE"}
            if network and args.capture_packets and topology_result:
                topology_result["conntrack_evidence"] = network.capture_conntrack_summaries()
            packet_evidence = network.stop_packet_captures() if network else {"status": "NOT_RUN"}
            if topology_result:
                topology_result["packet_evidence"] = packet_evidence
                if args.wss_relay:
                    topology_result["wss_relay_packet_evidence"] = _wss_relay_packet_evidence(topology_result)
            cleanup_pass = network.cleanup() if network else True
            if not args.keep_artifacts:
                shutil.rmtree(run_root)
        if not cleanup_pass:
            summary["status"] = "FAIL"
            summary["cleanup"] = "FAIL"
            return_code = 1
        if args.wss_relay and (
                topology_result.get("peer_direct_guard_runtime", {}).get("status") != "PASS"
                or topology_result.get("wss_relay_packet_evidence", {}).get("status") != "PASS"):
            if summary.get("status") == "PASS":
                summary["status"] = "INCONCLUSIVE"
                summary["wss_network_evidence"] = "INCONCLUSIVE"
        if args.topology == "no-route":
            overall_status = "NO_ROUTE" if topology_result.get("route_lookup") == "NO_ROUTE" else "FAIL"
            core_status = summary["status"]
        else:
            overall_status = summary["status"]
            core_status = summary["status"]
        if args.topology == "public-public" and overall_status != "PASS":
            return_code = 1
        elif args.topology not in {"public-public", "no-route"} and overall_status not in {
                "PASS", "TIMEOUT", "INCONCLUSIVE", "NO_ROUTE"}:
            return_code = 1
        if args.topology == "udp-unavailable":
            topology_result["tcp_nat_validation"] = _tcp_nat_evidence(topology_result, summary)
        _print({
            "status": overall_status,
            "experiment_id": run_id,
            "seed": args.seed,
            "topology": args.topology,
            "commit": args.commit.lower(),
            "source_state": source_state,
            "binary_sha256_prefix": hashlib.sha256(binary.read_bytes()).hexdigest()[:16],
            "topology_result": topology_result,
            "direction": args.direction or ("BOTH_A_TO_B_AND_B_TO_A" if args.invite_protocol == "v4"
                                             else "LEGACY_PAIRED_SUITE"),
            "invite_protocol": "Interactive v4 (unpinned)" if args.invite_protocol == "v4"
            else "Interactive v3",
            "invite_pinning": "UNPINNED_ONLY" if args.invite_protocol == "v4" else
            invite_pinning if args.direction else "LEGACY_PINNED_AND_UNPINNED",
            "core_start_order": args.core_start_order,
            "core_connectivity_status": core_status,
            "transport_mode": "TCP_ONLY" if args.tcp_only else "TCP_AND_QUIC",
            "result": summary,
            "dial_trace": dial_trace,
            "namespace_cleanup": "PASS" if cleanup_pass else "FAIL",
            "structured_harness_results": str(results),
            "task_owned_run_directory": str(run_root) if args.keep_artifacts else "REMOVED",
            "external_stun": ("DISABLED" if args.tcp_only else
                              "MANUAL_LOCAL_OBSERVER" if _needs_local_stun_observer(args.topology) else "DISABLED"),
            "mapping_filtering_fidelity": ("KERNEL_NFT_CONNTRACK_APPROXIMATED"
                                            if topology_result.get("router_count", 0)
                                            else "NOT_APPLICABLE"),
            "gateway_probes": "DISABLED",
            "coordinator": "ENABLED" if args.coordinator_relay else "NONE",
            "relay": "ENABLED_ON_LOCAL_COORDINATOR" if args.coordinator_relay else "DISABLED",
            "wss_relay_underlay": "ENABLED" if args.wss_relay else "DISABLED",
            "external_network_access": False,
            "host_network_namespace_modified": False,
            "resource_limits": resources,
        })
        return 0 if return_code == 0 and overall_status in {
            "PASS", "TIMEOUT", "INCONCLUSIVE", "NO_ROUTE"} else 1
    except (LabError, OSError, ValueError, KeyError, json.JSONDecodeError, subprocess.TimeoutExpired) as exc:
        code = exc.code if isinstance(exc, LabError) else type(exc).__name__.casefold()
        _print({"status": UNSUPPORTED if code.startswith("unsupported") or code in {"disk_space_low", "isolation_not_active"} else "FAIL",
                "reason_code": code, "external_network_access": False, "host_network_namespace_modified": False})
        return 0 if code.startswith("unsupported") else 1


def _isolated_topology_check(args: argparse.Namespace) -> int:
    resources_ok, resource_reason, resources = _resources_allowed()
    if not resources_ok:
        _print({"status": UNSUPPORTED, "reason": resource_reason, "resources": resources,
                "external_network_access": False, "host_network_namespace_modified": False})
        return 0
    network: NamespaceLab | None = None
    result: dict[str, Any]
    cleanup_pass = True
    try:
        network = NamespaceLab(seed=args.seed, delay_ms=args.delay_ms, loss_percent=args.loss_percent)
        topology = network.build_topology(args.topology)
        if args.topology == "no-route":
            network._ns("peer-a", ["ip", "link", "set", "eth0", "down"])
            route = subprocess.run(["nsenter", f"--net=/proc/{network.holders['peer-a'].pid}/ns/net",
                                    "--", "ip", "route", "get", "8.8.8.9"],
                                   stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                   stderr=subprocess.DEVNULL, timeout=3, check=False)
            no_route = route.returncode != 0
            result = {"status": "NO_ROUTE" if no_route else "FAIL",
                      "negative_control": True,
                      "expected_result": "NO_ROUTE",
                      "route_lookup": "NO_ROUTE" if no_route else "ROUTE_PRESENT",
                      "udp_mapping_filtering": "NOT_RUN",
                      "external_network_access": False,
                      "host_network_namespace_modified": False}
            result["cleanup"] = "PASS" if network.cleanup() else "FAIL"
            if result["cleanup"] != "PASS":
                result["status"] = "FAIL"
            _print(result)
            return 0 if result["status"] == "NO_ROUTE" else 1
        if args.topology == "ipv6-unavailable":
            endpoint_results = []
            for endpoint in ("peer-a", "peer-b"):
                addresses = json.loads(network._ns(endpoint, ["ip", "-j", "-6", "addr", "show"]))
                routes = json.loads(network._ns(endpoint, ["ip", "-j", "-6", "route", "show", "default"]))
                global_addresses = [address for link in addresses for address in link.get("addr_info", [])
                                    if address.get("scope") == "global"]
                disabled = network._ns(endpoint, ["sysctl", "-n", "net.ipv6.conf.all.disable_ipv6"]).strip()
                endpoint_results.append({"global_ipv6_addresses": len(global_addresses),
                                         "default_ipv6_routes": len(routes),
                                         "ipv6_disabled": disabled == "1"})
            verified = all(item["global_ipv6_addresses"] == 0
                           and item["default_ipv6_routes"] == 0
                           and item["ipv6_disabled"] for item in endpoint_results)
            result = {"status": "VERIFIED" if verified else "FAIL",
                      "topology": args.topology,
                      "endpoints": endpoint_results,
                      "ipv6_candidates": False,
                      "core_experiment": "NOT_RUN",
                      "external_network_access": False,
                      "host_network_namespace_modified": False}
            cleanup_pass = network.cleanup()
            result["cleanup"] = "PASS" if cleanup_pass else "FAIL"
            if not cleanup_pass:
                result["status"] = "FAIL"
            _print(result)
            return 0 if result["status"] == "VERIFIED" else 1
        mapping_observations: dict[str, Any] = {"status": "NOT_APPLICABLE",
                                                "directions": 0, "external_network_access": False}
        nat_layers = TOPOLOGIES[args.topology].nat_layers_a, TOPOLOGIES[args.topology].nat_layers_b
        if args.loss_percent > 0 and sum(nat_layers):
            mapping_observations["status"] = "NOT_RUN_PACKET_LOSS_CONDITION"
        elif sum(nat_layers):
            try:
                directions = []
                if nat_layers[0]:
                    directions.append(network.probe_endpoint_mapping("peer-a", "peer-b", seed=args.seed))
                if nat_layers[1]:
                    reverse_seed = (args.seed + 1) % (2**63)
                    directions.append(network.probe_endpoint_mapping("peer-b", "peer-a", seed=reverse_seed))
                mapping_pass = all(item.get("status") == "PASS" for item in directions)
                mapping_observations = {"status": "PASS" if mapping_pass else "FAIL",
                                        "directions": len(directions),
                                        "direction_results": [{"status": item.get("status", "unknown"),
                                                              "response": item.get("response", "unknown"),
                                                              "provider_source_matches_target": item.get("provider_source_matches_target", False),
                                                              "mapped_endpoint_matches_expected_lab_endpoint": item.get("mapped_address_matches_expected_lab_endpoint", False),
                                                              "reason_code": item.get("reason_code", "none")}
                                                             for item in directions],
                                        "source_match": all(item.get("provider_source_matches_target") for item in directions),
                                        "mapped_endpoint_match": all(item.get("mapped_address_matches_expected_lab_endpoint") for item in directions),
                                        "duration_ms": [item.get("duration_ms") for item in directions],
                                        "external_network_access": False}
            except LabError as exc:
                mapping_observations = {"status": "FAIL", "reason_code": exc.code,
                                        "directions": 0, "external_network_access": False}
        probe_endpoint, target = _topology_probe_target(args.topology)
        probe = subprocess.run(["nsenter", f"--net=/proc/{network.holders[probe_endpoint].pid}/ns/net",
                                "--", "ping", "-c", "1", "-W", "2", target],
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, timeout=5, check=False)
        result = {"status": "PASS" if probe.returncode == 0 and mapping_observations["status"] in {
                      "PASS", "NOT_RUN_PACKET_LOSS_CONDITION", "NOT_APPLICABLE"} else "FAIL",
                  "topology_result": topology,
                  "outbound_return_path_probe": "PASS" if probe.returncode == 0 else "FAIL",
                  "outbound_return_path_target": "isolated-ix-gateway" if target == "8.8.8.1" else "synthetic-peer-address",
                  "probe_protocol": "ICMP",
                  "udp_mapping_filtering": (APPROXIMATED if sum(nat_layers) else "NOT_APPLICABLE"),
                  "local_stun_mapping_observation": mapping_observations,
                  "external_network_access": False,
                  "host_network_namespace_modified": False}
    except (LabError, OSError, subprocess.TimeoutExpired) as exc:
        code = exc.code if isinstance(exc, LabError) else type(exc).__name__.casefold()
        result = {"status": UNSUPPORTED if code.startswith("unsupported") else "FAIL",
                  "reason_code": code, "external_network_access": False,
                  "host_network_namespace_modified": False}
    finally:
        cleanup_pass = network.cleanup() if network else True
    result["cleanup"] = "PASS" if cleanup_pass else "FAIL"
    if not cleanup_pass:
        result["status"] = "FAIL"
    _print(result)
    return 0 if result["status"] in {"PASS", UNSUPPORTED, "NO_ROUTE"} else 1


def _isolated_calibrate() -> int:
    resources_ok, resource_reason, resources = _resources_allowed()
    if not resources_ok:
        _print({"status": UNSUPPORTED, "reason": resource_reason, "resources": resources,
                "external_network_access": False, "host_network_namespace_modified": False})
        return 0
    try:
        subprocess.run(["ip", "link", "set", "lo", "up"], stdin=subprocess.DEVNULL,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                       timeout=3, check=True)
        from lab.nat_emulator import _assert_isolated
        _assert_isolated()
        suite = unittest.defaultTestLoader.loadTestsFromName("lab.test_nat_emulator")
        output = io.StringIO()
        result = unittest.TextTestRunner(stream=output, verbosity=0).run(suite)
        failed = [test.id().rsplit(".", 1)[-1] for test, _ in result.failures + result.errors]
        _print({
            "status": "PASS" if result.wasSuccessful() else "FAIL",
            "calibration": "real UDP datagrams via lab-only emulator",
            "mapping_models": ["endpoint-independent", "address-dependent", "address-port-dependent"],
            "filtering_models": ["endpoint-independent", "address-dependent", "address-port-dependent"],
            "port_allocation": ["preserve", "sequential", "seeded-random"],
            "mapping_lifetime": "VERIFIED" if result.wasSuccessful() else "FAIL",
            "hairpinning": "VERIFIED" if result.wasSuccessful() else "FAIL",
            "packet_vectors": result.testsRun,
            "failed_vectors": failed,
            "maximum_mappings": 256,
            "transparent_system_nat": False,
            "production_runtime": False,
            "external_network_access": False,
            "host_network_namespace_modified": False,
            "resources": resources,
        })
        return 0 if result.wasSuccessful() else 1
    except (LabError, OSError, subprocess.SubprocessError, RuntimeError) as exc:
        code = exc.code if isinstance(exc, LabError) else type(exc).__name__.casefold()
        _print({"status": UNSUPPORTED if code in {"disk_space_low", "isolation_not_active"} else "FAIL",
                "reason_code": code, "external_network_access": False,
                "host_network_namespace_modified": False})
        return 0 if code in {"disk_space_low", "isolation_not_active"} else 1


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("preflight", help="check local tools, resources, and rootless isolated-network permissions")
    sub.add_parser("scenarios", help="show topology and NAT model support status")
    sub.add_parser("calibrate", help="verify isolated UDP NAT mapping, filtering, lifetime, allocation, and hairpin vectors")
    topology = sub.add_parser("topology-check", help="build and verify a local-only virtual topology")
    topology.add_argument("--topology", choices=tuple(TOPOLOGIES), required=True)
    topology.add_argument("--delay-ms", type=int, default=0)
    topology.add_argument("--loss-percent", type=float, default=0.0)
    topology.add_argument("--seed", type=int, default=1)
    run = sub.add_parser("run", help="run a bounded real-Core Interactive Invite experiment")
    run.add_argument("--topology", choices=tuple(TOPOLOGIES), required=True)
    run.add_argument("--binary", required=True)
    run.add_argument("--commit", required=True)
    run.add_argument("--source-state", choices=("checkpoint", "working-tree"), default="checkpoint",
                     help="label whether --commit identifies the exact source or only the dirty worktree base")
    run.add_argument("--seed", type=int, default=1)
    run.add_argument("--results", required=True)
    run.add_argument("--connect-timeout", type=int, default=20)
    run.add_argument("--invite-protocol", choices=("v3", "v4"), default="v3",
                     help="use the existing v3 flow or the unpinned Invite v4 connect URL flow")
    run.add_argument("--delay-ms", type=int, default=0)
    run.add_argument("--loss-percent", type=float, default=0.0)
    run.add_argument("--coordinator-relay", action="store_true",
                     help="run a three-Core NAT-NAT Relay case or public-public direct coordinator control")
    run.add_argument("--coordinator-direct-control", action="store_true",
                     help="for NAT-NAT with --coordinator-relay, require Direct target paths and no participant Relay reservations")
    run.add_argument("--wss-relay", action="store_true",
                     help="use an ephemeral CA-backed WSS-only coordinator and block peer-to-peer TCP/UDP")
    run.add_argument("--direction", choices=("a-to-b", "b-to-a"),
                     help="run only the requested Interactive Invite initiator direction in a fresh topology")
    run.add_argument("--invite-pinning", choices=("pinned", "unpinned"), default=None,
                     help="v3-only identity policy for a direction-specific run (default: pinned)")
    run.add_argument("--core-start-order", choices=("a-first", "b-first"), default="a-first",
                     help="start order for direction-specific Core experiments")
    run.add_argument("--warm-recovery", action="store_true",
                     help="retain two live Cores after v3, block task-namespace UDP, and observe Recovery")
    run.add_argument("--warm-generation-change", action="store_true",
                     help="also change the network generation before the UDP block and Recovery")
    run.add_argument("--capture-packets", action="store_true",
                     help="capture bounded packet metadata on task-owned NAT router interfaces")
    run.add_argument("--tcp-only", action="store_true",
                     help="two-Core Invite v3 run with TCP-only listeners and no UDP socket")
    run.add_argument("--keep-artifacts", action="store_true",
                     help="retain this task-owned run directory for diagnosis; remove it manually after review")
    args = parser.parse_args()
    if args.command == "preflight":
        _print(preflight())
        return 0
    if args.command == "scenarios":
        _print(capability_matrix())
        return 0
    if args.command == "calibrate":
        if not os.environ.get("PRNL_LAB_INNER"):
            _reexec_isolated(["calibrate"])
        return _isolated_calibrate()
    if args.delay_ms < 0 or args.delay_ms > 2000 or args.loss_percent < 0 or args.loss_percent > 50:
        parser.error("delay must be 0..2000 ms and loss must be 0..50 percent")
    if args.seed < 0 or args.seed > 2**63 - 1:
        parser.error("seed must be between 0 and 2^63-1")
    if args.command == "run" and (args.connect_timeout < 5 or args.connect_timeout > 90):
        parser.error("connect-timeout must be 5..90 seconds")
    if args.command == "run" and args.coordinator_direct_control and (
            not args.coordinator_relay or args.topology != "nat-nat"):
        parser.error("--coordinator-direct-control requires --coordinator-relay on nat-nat")
    if args.command == "run" and args.coordinator_direct_control and args.wss_relay:
        parser.error("--coordinator-direct-control cannot be combined with the WSS Relay target-path scenario")
    if args.command == "run" and args.warm_recovery and (
            args.coordinator_relay or not args.direction or args.topology == "no-route"):
        parser.error("--warm-recovery requires a two-Core supported topology and explicit --direction")
    if args.command == "run" and args.warm_generation_change and not args.warm_recovery:
        parser.error("--warm-generation-change requires --warm-recovery")
    if args.command == "run" and args.invite_protocol == "v4" and (
            args.warm_recovery or args.warm_generation_change):
        parser.error("the initial Invite v4 runner supports two-Core cold scenarios only")
    if args.command == "run" and args.invite_protocol == "v4" and args.invite_pinning is not None:
        parser.error("--invite-pinning applies to v3; Invite v4 is always unpinned")
    if args.command == "run" and args.tcp_only and (args.invite_protocol != "v3" or args.coordinator_relay):
        parser.error("--tcp-only requires Invite v3 and cannot be combined with coordinator Relay")
    if args.command == "run" and args.topology == "udp-unavailable" and not args.coordinator_relay:
        parser.error("udp-unavailable requires the isolated coordinator/Relay fixture to preserve Relay UDP")
    if args.command == "run" and args.topology == "udp-unavailable" and not args.capture_packets:
        parser.error("udp-unavailable requires --capture-packets to verify target TCP traversal evidence")
    if args.command == "run" and args.wss_relay and (
            args.topology != "nat-nat" or not args.coordinator_relay or args.invite_protocol != "v4"
            or args.tcp_only or not args.capture_packets):
        parser.error("--wss-relay requires nat-nat, --coordinator-relay, Invite v4, and --capture-packets")
    if args.command in {"run", "topology-check"}:
        if not os.environ.get("PRNL_LAB_INNER"):
            subcommand = [args.command, *sys.argv[2:]]
            _reexec_isolated(subcommand)
        if args.command == "run":
            return _isolated_run(args)
        return _isolated_topology_check(args)
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
