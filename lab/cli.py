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
    MIN_FREE_BYTES,
    NamespaceLab,
    preflight,
    resource_budget_allowed,
    resource_summary,
    verify_task_temp,
)
from lab.models import (APPROXIMATED, LAB_ICE_FIXED_QUIC_PORTS, SUPPORTED, TOPOLOGIES,
                        UNSUPPORTED, capability_matrix, experiment_id)
from lab.udp_nat_reproducer import (run as run_udp_nat_reproducer,
                                    run_stable_eim_reference as run_stable_eim_udp_reference,
                                    run_transparent_udp_mapping_calibration)


ROOT = Path(__file__).resolve().parents[1]
HARNESS = ROOT / "scripts" / "research_harness.py"
LAUNCHER = Path(__file__).with_name("core_launcher.py")
MAX_RESULT_BYTES = 8 * 1024 * 1024
HARNESS_SETUP_AND_TEARDOWN_SECONDS = 60
HARNESS_INTERRUPT_GRACE_SECONDS = 45


def _harness_supervisor_timeout(connect_timeout: int, direction: str = "",
                                invite_accept_delay_seconds: int = 0,
                                warm_recovery: bool = False,
                                warm_recovery_cycles: int = 1,
                                warm_fast_path: bool = False,
                                warm_fast_path_delay_ms: int = 0,
                                session_hold_seconds: int = 0) -> int:
    """Bound the outer process for every requested direction plus lab setup/cleanup."""
    runs = 1 if direction else 2
    windows = connect_timeout * (1 + warm_recovery_cycles if warm_recovery else
                                 2 if warm_fast_path else 1)
    return (runs * (windows + invite_accept_delay_seconds + session_hold_seconds)
            + (warm_fast_path_delay_ms + 999) // 1000 + HARNESS_SETUP_AND_TEARDOWN_SECONDS)


def _warm_recovery_event_status(records: list[dict[str, Any]], expected_cycles: int) -> bool:
    """Accept standard-Core IPC evidence when its binary has no lab-only dial trace."""
    cycles = [item for item in records if item.get("stage") == "warm-recovery.cycle"]
    summaries = [item for item in records if item.get("stage") == "warm-recovery.result"]
    if len(cycles) != expected_cycles or len(summaries) != 1:
        return False
    summary = summaries[0]
    return (summary.get("status") == "PASS"
            and summary.get("cycle_count") == expected_cycles
            and all(item.get("status") == "PASS" for item in cycles)
            and [item.get("cycle") for item in cycles] == list(range(1, expected_cycles + 1)))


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


def _resources_allowed(*, minimum_free_bytes: int = MIN_FREE_BYTES,
                       expected_artifact_bytes: int = 0) -> tuple[bool, str | None, dict[str, Any]]:
    resources = resource_summary()
    allowed, reason = resource_budget_allowed(
        resources, minimum_free_bytes=minimum_free_bytes,
        expected_artifact_bytes=expected_artifact_bytes)
    return allowed, reason, resources


def _run_resource_policy() -> dict[str, int | str | None]:
    return {"name": "standard", "minimum_free_bytes": MIN_FREE_BYTES,
            "warning_below_bytes": None, "expected_artifact_reserve_bytes": 0}


def _disk_warning(policy: dict[str, int | str | None], resources: dict[str, Any]) -> bool:
    threshold = policy.get("warning_below_bytes")
    free_bytes = resources.get("task_temp_free_bytes")
    return (isinstance(threshold, int) and isinstance(free_bytes, int)
            and free_bytes < threshold)


def _needs_local_stun_observer(topology: str) -> bool:
    """Use the isolated observer only when a topology includes a NAT mapping."""
    return topology not in {"public-public", "no-route"}


def _valid_independent_stun_observer_fixture(*, topology: str, invite_protocol: str,
                                            mapping_profile: str, capture_packets: bool,
                                            coordinator_relay: bool, wss_relay: bool) -> bool:
    """Allow the native-v3 historical baseline on the same isolated IX observer fixture."""
    return (topology == "nat-nat" and invite_protocol in {"v3", "v5", "v6", "v7"}
            and mapping_profile == "transparent-udp-reference" and capture_packets
            and not coordinator_relay and not wss_relay)


def _pcp_gateway_endpoints(network: NamespaceLab, side: str = "both") -> list[str]:
    """Return only selected participants whose task-owned topology includes a NAT gateway."""
    selected = {"a": ("peer-a",), "b": ("peer-b",), "both": ("peer-a", "peer-b")}.get(side)
    if selected is None:
        raise LabError("PCP gateway side is outside the lab allowlist", "pcp_fixture_side_invalid")
    return [endpoint for endpoint in selected if endpoint in network.nat_routers]


def _parse_predictive_observer_drop_ports(raw: str) -> tuple[int, ...]:
    """Parse a one/two-port reply-loss control for the task-owned STUN observer."""
    try:
        values = tuple(int(item, 10) for item in raw.split(","))
    except ValueError as exc:
        raise argparse.ArgumentTypeError("observer drop ports must be comma-separated integers") from exc
    if (not 1 <= len(values) <= 2 or len(set(values)) != len(values)
            or any(value < 3478 or value > 3485 for value in values)):
        raise argparse.ArgumentTypeError("observer drop control is limited to one or two unique ports in 3478..3485")
    return values


def _supports_coordinator_relay_fixture(topology: str) -> bool:
    """Keep the target-NAT case and direct-path-with-coordinator control available."""
    return topology in {"nat-nat", "udp-unavailable", "public-public"}


def _install_prebound_ice_listener_mappings(network: NamespaceLab) -> dict[str, Any]:
    """Install the bounded fixed-port egress-only NAT control before ICE starts."""
    for side in ("a", "b"):
        network.install_ice_stable_socket_mapping(f"peer-{side}", LAB_ICE_FIXED_QUIC_PORTS[side])
    return {"status": "VERIFIED", "listener_ports": dict(LAB_ICE_FIXED_QUIC_PORTS),
            "egress_only": True, "inbound_exception": False}


def _start_stable_eim_reference_workers(network: NamespaceLab, directory: Path,
                                        seed: int) -> dict[str, Path]:
    """Start the test-only EIM/APDF mapper for one peer IP per NAT side."""
    return _start_transparent_udp_reference_workers(network, directory, seed)


def _start_transparent_udp_reference_workers(
        network: NamespaceLab, directory: Path, seed: int, *,
        mapping_by_side: dict[str, str] | None = None,
        filtering_by_side: dict[str, str] | None = None,
        lifetime_seconds: float = 120.0,
        block_peer_quic: bool = False,
        observer_ips: list[str] | None = None) -> dict[str, Path]:
    """Start isolated per-side mapping/filtering workers on the transparent TUN path."""
    mapping_by_side = mapping_by_side or {"a": "endpoint-independent", "b": "endpoint-independent"}
    filtering_by_side = filtering_by_side or {"a": "address-port-dependent", "b": "address-port-dependent"}
    paths: dict[str, Path] = {}
    for index, side in enumerate(("a", "b")):
        endpoint = f"peer-{side}"
        remote = "peer-b" if side == "a" else "peer-a"
        remote_ips = {network.endpoint_public_ips[remote]}
        for endpoint_name in ("coordinator", "stun-observer"):
            if endpoint_name in network.endpoint_public_ips:
                remote_ips.add(network.endpoint_public_ips[endpoint_name])
        remote_ips.update(observer_ips or ())
        paths[side] = network.start_transparent_udp_reference(
            endpoint, remote_ips, directory,
            seed=seed + index + 1, mapping=mapping_by_side[side],
            filtering=filtering_by_side[side], block_peer_quic=block_peer_quic,
            peer_ips={network.endpoint_public_ips[remote]}, lifetime_seconds=lifetime_seconds)
    return paths


def _peer_quic_filter_summary(network: NamespaceLab, status_paths: dict[str, Path]) -> dict[str, Any]:
    """Report only the bounded fixed-bit filter policy and packet counters."""
    sides: dict[str, dict[str, int]] = {}
    for side in ("a", "b"):
        status = network.transparent_udp_reference_status(f"peer-{side}", status_paths[side])
        if status.get("peer_quic_blocked") is not True:
            return {"status": "INCONCLUSIVE", "reason_code": "quic_filter_not_verified"}
        sides[side] = {
            name: int(status.get(name, 0) or 0)
            for name in ("peer_quic_outbound_drops", "peer_quic_inbound_drops")
        }
    return {"status": "PASS", "classifier": "udp_first_byte_fixed_bit_0x40",
            "blocked_peer_packets_by_side": sides,
            "stun_and_dtls_not_matched_by_classifier": True,
            "raw_addresses_or_payloads_retained": False}


def _consume_candidate_correlation_sidecar(directory: Path) -> dict[str, list[dict[str, Any]]] | None:
    path = directory / "candidate-evidence.json"
    if not path.exists() and not path.is_symlink():
        return None
    try:
        if (path.is_symlink() or not path.is_file() or path.stat().st_uid != os.geteuid()
                or path.stat().st_mode & 0o777 != 0o600 or path.stat().st_size > 4096):
            return None
        value = json.loads(path.read_text(encoding="ascii"))
        if not isinstance(value, dict) or value.get("schema") != "prnl-lab-candidate-ports-v1":
            return None
        raw = value.get("candidates")
        if not isinstance(raw, dict) or set(raw) - {"a", "b"}:
            return None
        output: dict[str, list[dict[str, Any]]] = {}
        for side in ("a", "b"):
            items = raw.get(side, [])
            if not isinstance(items, list) or len(items) > 32:
                return None
            clean = []
            for item in items:
                if (not isinstance(item, dict) or set(item) != {"kind", "source", "port"}
                        or item.get("kind") not in {"core", "ice", "predicted"}
                        or not isinstance(item.get("source"), str)
                        or not re.fullmatch(r"[a-z0-9_-]{1,32}", item["source"])
                        or not isinstance(item.get("port"), int)
                        or not 1 <= item["port"] <= 65535):
                    return None
                clean.append({"kind": item["kind"], "source": item["source"], "port": item["port"]})
            output[side] = clean
        return output
    except (OSError, ValueError, UnicodeDecodeError, json.JSONDecodeError):
        return None
    finally:
        try:
            path.unlink(missing_ok=True)
        except OSError:
            pass


def _candidate_ports_from_records(
        records: list[dict[str, Any]],
        candidate_evidence: dict[str, list[dict[str, Any]]] | None = None) -> tuple[dict[str, int], dict[str, str]]:
    ports: dict[str, int] = {}
    sources: dict[str, str] = {}
    for record in records:
        stage = str(record.get("stage", ""))
        for side in ("a", "b"):
            if stage.endswith(f".local_stun.{side}"):
                port = record.get("mapped_udp_port")
                if isinstance(port, int) and 1 <= port <= 65535:
                    ports[side] = port
                    sources[side] = "stun-observer"
    source_priority = {"port-mapping": 0, "identify": 1, "stun": 2, "peer-assisted": 3,
                       "distributed-stun": 4, "authenticated-history": 5}
    for side, items in (candidate_evidence or {}).items():
        predicted = [item for item in items if item["kind"] == "predicted"]
        if side in {"a", "b"} and predicted:
            selected = min(predicted, key=lambda item: item["source"])
            ports[side] = selected["port"]
            sources[side] = selected["source"]
            continue
        if side in ports:
            continue
        choices = []
        for item in items:
            source = item["source"]
            if item["kind"] == "core" and source in source_priority:
                choices.append((source_priority[source], item["port"], source))
            elif item["kind"] == "ice" and source in {"ice-srflx", "ice-prflx"}:
                choices.append((5 if source == "ice-srflx" else 6, item["port"], source))
        if choices:
            _, ports[side], sources[side] = min(choices)
    return ports, sources


def _transparent_udp_reference_evidence(
        network: NamespaceLab, status_paths: dict[str, Path],
        candidate_ports: dict[str, int], packet_evidence: dict[str, Any], *,
        mapping_by_side: dict[str, str] | None = None,
        filtering_by_side: dict[str, str] | None = None,
        candidate_source_by_side: dict[str, str] | None = None,
        candidate_evidence: dict[str, list[dict[str, Any]]] | None = None,
        observer_ip_by_side: dict[str, str] | None = None,
        lifetime_seconds: float = 120.0) -> dict[str, Any]:
    """Compare observer and peer mapping behavior with live transparent mapper sockets."""
    mapping_by_side = mapping_by_side or {"a": "endpoint-independent", "b": "endpoint-independent"}
    filtering_by_side = filtering_by_side or {"a": "address-port-dependent", "b": "address-port-dependent"}
    candidate_source_by_side = candidate_source_by_side or {}
    observer_ip_by_side = dict(observer_ip_by_side or {})
    # Identify candidates in the three-Core fixture can be checked against the
    # coordinator mapping even though no STUN observer endpoint is configured.
    if "coordinator" in network.endpoint_public_ips:
        for side in ("a", "b"):
            if candidate_source_by_side.get(side) == "identify":
                observer_ip_by_side.setdefault(side, network.endpoint_public_ips["coordinator"])
    if not observer_ip_by_side:
        return {
            "status": "NOT_APPLICABLE",
            "reason": "no STUN observer was configured; Core outcome is reported separately",
            "mapping_model_by_side": mapping_by_side,
            "filtering_model_by_side": filtering_by_side,
            "candidate_source_by_side": {side: candidate_source_by_side.get(side, "unknown")
                                          for side in ("a", "b")},
            "stateful_filtering_preserved": True,
            "raw_addresses_or_candidate_ports_retained": False,
        }
    by_side: dict[str, dict[str, Any]] = {}
    prediction_matches_by_pair: dict[str, dict[str, bool]] = {"a": {}, "b": {}}
    capture_counts = {"a": {"peer_out_exact": 0, "peer_in_exact": 0},
                      "b": {"peer_out_exact": 0, "peer_in_exact": 0}}
    for capture in packet_evidence.get("captures", []):
        side = str(capture.get("side", "")).casefold()
        if side not in capture_counts or capture.get("interface") != "wan0":
            continue
        capture_counts[side]["peer_out_exact"] += int(
            capture.get("udp_peer_candidate_tuple_outbound_exact", 0) or 0)
        capture_counts[side]["peer_in_exact"] += int(
            capture.get("udp_peer_candidate_tuple_inbound_exact", 0) or 0)
    for side in ("a", "b"):
        endpoint = f"peer-{side}"
        remote_side = "b" if side == "a" else "a"
        remote_ip_hash = hashlib.sha256(
            network.endpoint_public_ips[f"peer-{remote_side}"].encode("ascii")).hexdigest()[:16]
        status = network.transparent_udp_reference_status(
            endpoint, status_paths[side], mapping=mapping_by_side[side],
            filtering=filtering_by_side[side])
        entries = status.get("mappings", []) if isinstance(status.get("mappings"), list) else []
        candidate_port = candidate_ports.get(side)
        remote_candidate_port = candidate_ports.get(remote_side)
        candidate_source = candidate_source_by_side.get(side, "unknown")
        observer_ip = observer_ip_by_side.get(side, network.endpoint_public_ips[f"peer-{remote_side}"])
        observer_ip_hash = hashlib.sha256(observer_ip.encode("ascii")).hexdigest()[:16]
        observer_ports = {3478}
        if candidate_source == "identify" and "coordinator" in network.endpoint_public_ips:
            observer_ip_hash = hashlib.sha256(network.endpoint_public_ips["coordinator"].encode("ascii")).hexdigest()[:16]
            observer_ports = set()
        observer_matches = (isinstance(candidate_port, int) and any(
            isinstance(row, dict) and row.get("mapped_port") == candidate_port
            and observer_ip_hash in row.get("contacted_remote_ip_hashes", [])
            and (not observer_ports or bool(observer_ports.intersection(row.get("contacted_remote_ports", []))))
            for row in entries))
        peer_flow_row = next((row for row in entries if isinstance(row, dict)
                              and isinstance(remote_candidate_port, int)
                              and remote_ip_hash in row.get("contacted_remote_ip_hashes", [])
                              and remote_candidate_port in row.get("contacted_remote_ports", [])), None)
        local_candidates = (candidate_evidence or {}).get(side, [])
        remote_candidates = (candidate_evidence or {}).get(remote_side, [])
        local_predictions = [item for item in local_candidates
                             if isinstance(item, dict) and item.get("kind") == "predicted"
                             and isinstance(item.get("source"), str)
                             and re.fullmatch(r"predicted-[a-z0-9_-]{1,32}", item["source"])
                             and isinstance(item.get("port"), int) and 1 <= item["port"] <= 65535]
        remote_targets = [item for item in remote_candidates if isinstance(item, dict)
                          and ((item.get("kind") == "predicted")
                               or (item.get("kind") == "ice"
                                   and item.get("source") in {"ice-srflx", "ice-prflx"}))
                          and isinstance(item.get("source"), str)
                          and re.fullmatch(r"[a-z0-9_-]{1,32}", item["source"])
                          and isinstance(item.get("port"), int) and 1 <= item["port"] <= 65535]
        for prediction in local_predictions[:4]:
            for remote_target in remote_targets[:8]:
                flow = next((row for row in entries if isinstance(row, dict)
                             and remote_ip_hash in row.get("contacted_remote_ip_hashes", [])
                             and remote_target["port"] in row.get("contacted_remote_ports", [])), None)
                pair = f"{prediction['source']}->{remote_target['source']}"
                prediction_matches_by_pair[side][pair] = (
                    isinstance(flow, dict) and flow.get("mapped_port") == prediction["port"])
        peer_flow_observed = isinstance(peer_flow_row, dict)
        peer_mapping_matches = (isinstance(peer_flow_row, dict)
                                and peer_flow_row.get("mapped_port") == candidate_port)
        if candidate_source == "identify":
            # Identify's coordinator-observed endpoint cannot be transferred
            # to a different destination IP unless mapping is EIM.
            expected_peer_mapping_match = mapping_by_side[side] == "endpoint-independent"
        else:
            same_destination_ip = observer_ip == network.endpoint_public_ips[f"peer-{remote_side}"]
            same_destination_port = isinstance(remote_candidate_port, int) and remote_candidate_port in observer_ports
            expected_peer_mapping_match = (
                mapping_by_side[side] == "endpoint-independent"
                or (mapping_by_side[side] == "address-dependent" and same_destination_ip)
                or (mapping_by_side[side] == "address-port-dependent" and same_destination_ip
                    and same_destination_port))
        profile_consistent = (observer_matches and peer_flow_observed and
                              peer_mapping_matches == expected_peer_mapping_match)
        prediction_source = candidate_source.startswith("predicted-")
        prediction_matches_peer_mapping = bool(peer_flow_observed and peer_mapping_matches)
        if prediction_source:
            if local_predictions:
                prediction_matches_peer_mapping = any(
                    prediction_matches_by_pair[side].values())
            profile_consistent = prediction_matches_peer_mapping
        by_side[side] = {
            "worker_live": status.get("status") == "RUNNING",
            "observer_candidate_matches_live_mapping": observer_matches,
            "prediction_matches_peer_mapping": prediction_matches_peer_mapping if prediction_source else None,
            "candidate_source": candidate_source,
            "prediction_matches_by_candidate_pair": prediction_matches_by_pair[side],
            "peer_destination_flow_observed": peer_flow_observed,
            "peer_destination_reuses_observer_mapping": peer_mapping_matches,
            "expected_peer_destination_reuse": expected_peer_mapping_match,
            "mapping_profile_consistent": profile_consistent,
            "active_mapping_count": int(status.get("active_mappings", 0) or 0),
            "expired_mapping_count": int(status.get("mapping_expired", 0) or 0),
            "outbound_packets": int(status.get("outbound_packets", 0) or 0),
            "inbound_allowed": int(status.get("inbound_allowed", 0) or 0),
            "inbound_injected": int(status.get("inbound_injected", 0) or 0),
            "inbound_filtered": int(status.get("inbound_filtered", 0) or 0),
            **capture_counts[side],
        }
    passed = all(row["worker_live"] and row["mapping_profile_consistent"]
                 for row in by_side.values())
    return {
        "status": "PASS" if passed else "INCONCLUSIVE",
        "mapping_model_by_side": mapping_by_side,
        "filtering_model_by_side": filtering_by_side,
        "candidate_source_by_side": {side: candidate_source_by_side.get(side, "unknown")
                                     for side in ("a", "b")},
        "port_preservation": "NOT_ASSUMED",
        "forced_single_port_snat": False,
        "static_inbound_mapping": False,
        "stateful_filtering_preserved": True,
        "mapping_lifetime_seconds": lifetime_seconds,
        "observer_candidate_matches_live_mapping_by_side": {
            side: bool(row["observer_candidate_matches_live_mapping"]) for side, row in by_side.items()},
        "prediction_matches_peer_mapping_by_side": {
            side: row["prediction_matches_peer_mapping"] for side, row in by_side.items()},
        "prediction_matches_by_candidate_pair_by_side": prediction_matches_by_pair,
        "peer_mapping_behavior_matches_profile_by_side": {
            side: bool(row["mapping_profile_consistent"]) for side, row in by_side.items()},
        "peer_tuple_capture_counts_by_side": capture_counts,
        "reference_runtime_by_side": by_side,
        "raw_addresses_or_candidate_ports_retained": False,
    }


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


def _fixed_mapping_egress_summary(before: dict[str, Any], after: dict[str, Any]) -> dict[str, Any]:
    """Compare sanitized WAN link counters and retain only final neighbor states."""
    before_sides = before.get("by_side", {}) if isinstance(before, dict) else {}
    after_sides = after.get("by_side", {}) if isinstance(after, dict) else {}
    if before.get("status") != "PASS" or after.get("status") != "PASS":
        return {"status": "INCONCLUSIVE", "raw_addresses_retained": False}
    result: dict[str, Any] = {}
    for side in ("a", "b"):
        initial = before_sides.get(side, {})
        final = after_sides.get(side, {})
        if not initial or not final:
            return {"status": "INCONCLUSIVE", "raw_addresses_retained": False}
        initial_packets = int(initial.get("wan_tx_packets", -1))
        final_packets = int(final.get("wan_tx_packets", -1))
        initial_dropped = int(initial.get("wan_tx_dropped", -1))
        final_dropped = int(final.get("wan_tx_dropped", -1))
        if min(initial_packets, final_packets, initial_dropped, final_dropped) < 0:
            return {"status": "INCONCLUSIVE", "raw_addresses_retained": False}
        result[side] = {
            "peer_neighbor_state_after_run": str(final.get("peer_neighbor_state", "UNKNOWN"))[:32],
            "wan_tx_packets_delta": max(0, final_packets - initial_packets),
            "wan_tx_dropped_delta": max(0, final_dropped - initial_dropped),
        }
    return {"status": "PASS", "by_side": result, "raw_addresses_retained": False}


def _write_profile_seed_map(lab: NamespaceLab, run_root: Path, *, enable_stun: bool = True,
                            coordinator_relay: bool = False, invite_protocol: str = "v3",
                            predictive_lab: bool = False,
                            stable_mapping_control: bool = False,
                            observer_ip: str | None = None,
                            observer_ports: list[int] | None = None,
                            observer_ips: list[str] | None = None) -> Path:
    path = run_root / "core-namespaces.json"
    if predictive_lab and invite_protocol != "v6":
        raise LabError("predictive namespace mapping is limited to the test-only v6 lifecycle",
                       "namespace_map_invalid")
    profile_prefix = f"{invite_protocol}-lab" if predictive_lab else invite_protocol
    if coordinator_relay:
        prefix = profile_prefix if invite_protocol in {"v4", "v5", "v6", "v7"} else "v3"
        if invite_protocol in {"v4", "v5", "v6", "v7"}:
            profiles = []
            for direction in ("a-to-b", "b-to-a"):
                profiles.extend(((f"{prefix}-relay-{direction}-a", "peer-a"),
                                 (f"{prefix}-relay-{direction}-b", "peer-b")))
            profiles.append((f"{prefix}-relay-coordinator", "coordinator"))
        else:
            profiles = [(f"{prefix}-relay-a", "peer-a"), (f"{prefix}-relay-b", "peer-b"),
                        (f"{prefix}-relay-coordinator", "coordinator")]
        stun_endpoints = {"peer-a", "peer-b"}
        if invite_protocol == "v7":
            # V7 signs only currently fresh coordinator candidates. Give the
            # temporary public peer the same task-local observer path so its
            # ordinary Auto policy can produce real freshness evidence.
            stun_endpoints.add("coordinator")
        lab.namespace_map(path, profiles, enable_stun=enable_stun, stun_endpoints=stun_endpoints,
                          stable_mapping_control=stable_mapping_control, observer_ip=observer_ip,
                          observer_ports=observer_ports, observer_ips=observer_ips)
    else:
        profiles = []
        if invite_protocol in {"v4", "v5", "v6", "v7"}:
            for direction in ("a-to-b", "b-to-a"):
                profiles.extend(((f"{profile_prefix}-{direction}-a", "peer-a"),
                                 (f"{profile_prefix}-{direction}-b", "peer-b")))
        else:
            for scenario in ("pinned", "unpinned"):
                profiles.extend(((f"v3-{scenario}-a", "peer-a"), (f"v3-{scenario}-b", "peer-b")))
        # Only NAT-side peers need a mapped external candidate. In a
        # one-sided fixture, the public peer does not need STUN and its
        # synthetic opposite-peer address may not host an observer.
        nat_participants = set(getattr(lab, "nat_routers", {}))
        lab.namespace_map(path, profiles, enable_stun=enable_stun,
                          stun_endpoints=nat_participants,
                          stable_mapping_control=stable_mapping_control, observer_ip=observer_ip,
                          observer_ports=observer_ports, observer_ips=observer_ips)
    return path


def _predictive_observer_ports(invite_protocol: str, predictive_method: str,
                               observer_placement: str) -> list[int] | None:
    """Expose the legacy v6 test fixture's bounded multi-port observer."""
    if observer_placement != "independent-ip":
        return None
    if invite_protocol == "v6" and predictive_method == "none":
        return list(range(3478, 3486))
    return None


def _predictive_observer_ips(invite_protocol: str, observer_placement: str) -> list[str] | None:
    """Use distinct isolated IX destinations for standard-v7 mapping observations."""
    if invite_protocol != "v7" or observer_placement != "independent-ip":
        return None
    return [f"8.8.8.{value}" for value in range(10, 18)]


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
                  if item.get("stage") in {"local-v3", "local-v4", "local-v5", "local-v6", "local-v7"}), None)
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
                    "ice_status": str(value.get("ice_status", "not_reported"))[:64],
                    "ice_candidate_count": max(0, min(16, int(value.get("ice_candidate_count", 0) or 0))),
                    "ice_nominated": bool(value.get("ice_nominated", False)),
                    "ice_quic_path_matched": bool(value.get("ice_quic_path_matched", False)),
                    "core_session_diagnostics": value.get("core_session_diagnostics", "NOT_AVAILABLE"),
                    "last_error_category": last_error.get("category", "unknown") if isinstance(last_error, dict) else "unknown",
                })
    cleanup_pass = all(item.get("status") == "PASS" for item in cleanup)
    final_status = str(final.get("status", "")) if final else ""
    proof_complete = all(
        item.get("proof_complete") is True
        or (".warm-fast-path.authentication" in str(item.get("stage", ""))
            and item.get("invite_session_proof") == "PASS")
        for item in auth)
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
    core_session_diagnostics = []
    attempt_counts = []
    emitted_prediction_models = []
    for item in auth:
        diagnostics = item.get("core_session_diagnostics", {})
        if isinstance(diagnostics, dict):
            for role in ("initiator", "responder"):
                value = diagnostics.get(role)
                if isinstance(value, dict):
                    core_session_diagnostics.append({"role": role, **value})
                    count = value.get("attempt_count")
                    if isinstance(count, int) and not isinstance(count, bool) and 0 <= count <= 32:
                        attempt_counts.append({"role": role, "attempt_count": count})
        emitted = item.get("prediction_models_emitted", {})
        if isinstance(emitted, dict):
            for message in ("invite", "accept"):
                models = emitted.get(message, [])
                if isinstance(models, list):
                    emitted_prediction_models.append({
                        "message": message,
                        "models": [model for model in models[:4] if model in {
                            "n_plus_1", "evm", "psm", "variable_increment",
                            "adaptive_statistical", "combined",
                        }],
                    })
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
    interactive_version = str(final.get("stage", "").removeprefix("local-v")) if final else ""
    v4_fixture = bool(final and interactive_version in {"4", "5"})
    v6_fixture = bool(final and interactive_version == "6")
    v7_fixture = bool(final and interactive_version == "7")
    v7_coordinator_configured = v7_fixture and (
        any(str(item.get("stage", "")).startswith("coordinator.v7.") for item in records)
        or any(item.get("coordinator") == "opted-in-entry-present" for item in auth)
    )
    v7_coordinator_entry_observed = any(
        item.get("coordinator") == "opted-in-entry-present" for item in auth)
    coordinator_links = any(
        str(item.get("stage", "")).endswith(f".v{interactive_version}.coordinator-links") and item.get("status") == "PASS"
        for item in records
    )
    coordinator_entry = any(
        str(item.get("stage", "")).endswith(f".v{interactive_version}.invite")
        and isinstance(item.get("coordinator_count"), int)
        and item.get("coordinator_count", 0) > 0
        for item in records
    )
    grant_record = next((item for item in reversed(records)
                         if str(item.get("stage", "")).endswith(f".v{interactive_version}.coordinator-grant")), None)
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
    if grant_record:
        v4_grant_flow = str(grant_record.get("result", grant_record.get("status", "UNOBSERVED")))
    elif grant_event_observation:
        v4_grant_flow = str(grant_event_observation.get("result", "UNOBSERVED"))
    elif grant_event_unavailable:
        v4_grant_flow = "UNAVAILABLE"
    elif v7_fixture and v7_coordinator_configured:
        v7_observations = [str(item.get("coordinator_grant_flow", "")) for item in auth
                           if item.get("coordinator_grant_flow")]
        v7_observations.extend(
            str(value.get("result", "")) for failure in failures
            for value in [failure.get("failure_facts")]
            if isinstance(value, dict) and isinstance(value.get("coordinator_grant_events"), dict)
        )
        v4_grant_flow = v7_observations[-1] if v7_observations else "UNKNOWN"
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
        "authenticated_peer_and_session_proof": status == "PASS" and proof_complete,
        "session_proof": "PASS" if status == "PASS" and proof_complete
        else "FAIL" if auth or failures else "NOT_RUN",
        "path_classification": connection,
        "transport": transport,
        "connection_directions": [item.get("connection_direction", "unknown") for item in paths],
        "actual_connection_dialers": [item.get("actual_connection_dialer", "unknown") for item in auth],
        "requested_initiator_side": readiness.get("requested_initiator_side", "unknown"),
        "peer_id_order": readiness.get("peer_id_order", "unknown"),
        "core_start_order": readiness.get("core_start_order", "unknown"),
        "time_to_connection_ms": [item.get("connectivity_duration_ms") for item in auth],
        "attempt_count": attempt_counts if attempt_counts else "NOT_AVAILABLE",
        "core_session_diagnostics": core_session_diagnostics if core_session_diagnostics else "NOT_AVAILABLE",
        "predictor_candidate_emission": emitted_prediction_models if emitted_prediction_models else "NOT_AVAILABLE",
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
        "coordinator_enabled_scenario": ("NOT_APPLICABLE" if v6_fixture else
            "NOT_APPLICABLE" if v7_fixture and not v7_coordinator_configured else
            "PASS" if v7_fixture and coordinator_links and v7_coordinator_entry_observed else
            "NOT_RUN_OR_INCOMPLETE" if v7_fixture else
            "PASS" if coordinator_links and coordinator_entry else
            "NOT_RUN_OR_INCOMPLETE" if v4_fixture else
            "PASS" if final_status == "PASS" and any(
                item.get("stage", "").endswith(".coordinator") and item.get("status") == "PASS"
                for item in records
            ) else "NOT_RUN_OR_INCOMPLETE"
        ),
        "coordinator_grant_flow": ("NOT_APPLICABLE" if v6_fixture else
                                    "NOT_APPLICABLE" if v7_fixture and not v7_coordinator_configured else
                                    v4_grant_flow),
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
    result[f"interactive_v{interactive_version}_scenarios" if final and interactive_version in {"4", "5", "6", "7"}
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
                 coordinator_remove_before_recovery: bool = False,
                 coordinator_entry_transport: str = "tcp",
                 source_state: str = "",
                 direction: str = "", invite_pinning: str = "pinned",
                 core_start_order: str = "a-first",
                 fixed_quic_listener_side: str = "", warm_recovery: bool = False,
                 warm_recovery_cycles: int = 1, session_hold_seconds: int = 0,
                 warm_generation_change: bool = False, warm_fast_path: bool = False,
                 warm_fast_path_delay_ms: int = 0,
                 invite_protocol: str = "v3", tcp_only: bool = False,
                 wss_relay: bool = False,
                 require_stable_mapping: bool = False,
                 require_preinstalled_stable_mapping: bool = False,
                 fixed_quic_listener_ports: bool = False,
                 v5_check_start_barrier: bool = False,
                 predictive_method: str = "none", predictive_side: str = "both", predictive_seed: int = 0,
                 invite_accept_delay_ms: int = 0,
                 invite_accept_delay_seconds: int = 0,
                 pcp_gateway_mode: str = "disabled",
                 pcp_gateway_side: str = "both",
                 pcp_gateway_layer: str = "edge",
                 nat_inspector_record: bool = False,
                 require_private_autonat: bool = False,
                 relay_invite_without_reservation_wait: bool = False,
                 keep_artifacts: bool = False) -> tuple[list[dict[str, Any]], int]:
    if invite_protocol not in {"v3", "v4", "v5", "v6", "v7"}:
        raise LabError("Invite protocol is outside the lab allowlist", "invalid_invite_protocol")
    if require_private_autonat and (
            invite_protocol != "v7" or not coordinator_relay or not wss_relay
            or direction != "b-to-a" or not nat_inspector_record):
        raise LabError("measured-private AutoNAT requires one recorded v7 B-to-A WSS Relay run",
                       "private_autonat_fixture_invalid")
    if relay_invite_without_reservation_wait and (
            invite_protocol != "v7" or not coordinator_relay or not wss_relay or not direction
            or not nat_inspector_record or coordinator_direct_control):
        raise LabError("reservation-timing control requires one recorded directional v7 WSS Relay run",
                       "relay_invite_timing_fixture_invalid")
    if warm_fast_path and (invite_protocol != "v7" or direction not in {"a-to-b", "b-to-a"}
                           or coordinator_relay or coordinator_direct_control
                           or coordinator_remove_before_recovery or wss_relay or tcp_only
                           or warm_recovery or warm_generation_change
                           or invite_accept_delay_ms or invite_accept_delay_seconds
                           or pcp_gateway_mode != "disabled"):
        raise LabError("v7 warm Fast Path requires one two-Core default-transport run after Direct Genesis",
                       "unsupported_v7_lab_scenario")
    if (not 1 <= warm_recovery_cycles <= 3
            or (warm_recovery_cycles > 1 and (not warm_recovery or invite_protocol != "v7"))):
        raise LabError("warm Recovery cycle count must be 1..3 and requires current-v7 warm Recovery",
                       "warm_recovery_cycle_bound_invalid")
    if not 0 <= session_hold_seconds <= 1500 or (session_hold_seconds and (
            invite_protocol != "v7" or direction not in {"a-to-b", "b-to-a"}
            or coordinator_relay or coordinator_direct_control or coordinator_remove_before_recovery
            or wss_relay or tcp_only or warm_recovery or warm_generation_change or warm_fast_path
            or invite_accept_delay_ms or invite_accept_delay_seconds
            or pcp_gateway_mode != "disabled" or not nat_inspector_record)):
        raise LabError("long-session hold requires one recorded independent default-v7 direction",
                       "unsupported_long_session_scenario")
    if not 0 <= warm_fast_path_delay_ms <= 5000 or (warm_fast_path_delay_ms and not warm_fast_path):
        raise LabError("warm Fast Path diagnostic delay must be 1..5000 ms and requires warm Fast Path",
                       "warm_fast_path_delay_invalid")
    predictive_v6 = invite_protocol == "v6" and predictive_method != "none"
    if predictive_v6:
        if (predictive_method not in {"n_plus_1", "evm", "psm"}
                or predictive_side not in {"a", "b", "both"}
                or not 0 <= predictive_seed <= 2**63 - 1
                or direction not in {"a-to-b", "b-to-a"}
                or not v5_check_start_barrier or coordinator_relay or coordinator_direct_control
                or coordinator_remove_before_recovery or wss_relay or tcp_only
                or fixed_quic_listener_side or warm_recovery or warm_generation_change
                or fixed_quic_listener_ports or invite_accept_delay_ms
                or pcp_gateway_mode != "disabled"):
            raise LabError("laboratory v6 is limited to a paired-check, two-Core cold experiment",
                           "predictive_fixture_invalid")
    elif predictive_method != "none" or predictive_side != "both":
        raise LabError("predictive arguments are available only to isolated laboratory v6",
                       "predictive_argument_invalid")
    if coordinator_entry_transport not in {"tcp", "quic"}:
        raise LabError("coordinator entry transport is outside the lab allowlist",
                       "coordinator_entry_transport_invalid")
    if invite_protocol in {"v4", "v5", "v6"} and (warm_recovery or warm_generation_change or fixed_quic_listener_side):
        raise LabError("the v4/v5/v6 lab runners support cold runs only; this fixture is not implemented",
                       "unsupported_v4_lab_scenario")
    if invite_protocol == "v7" and (fixed_quic_listener_side or fixed_quic_listener_ports):
        raise LabError("v7 fixed-listener controls are not part of the registered current-default scenarios",
                       "unsupported_v7_lab_scenario")
    if warm_generation_change and not warm_recovery:
        raise LabError("network-generation Recovery requires warm Recovery",
                       "warm_generation_fixture_invalid")
    if invite_protocol == "v7" and warm_recovery and (
            coordinator_relay or coordinator_direct_control or coordinator_remove_before_recovery
            or wss_relay or tcp_only):
        raise LabError("v7 warm Recovery requires the two-Core default transport fixture",
                       "unsupported_v7_lab_scenario")
    if coordinator_remove_before_recovery and (
            invite_protocol not in {"v4", "v5", "v7"} or not coordinator_relay
            or not coordinator_direct_control or wss_relay):
        raise LabError("coordinator-free warm Recovery requires the isolated direct-control fixture",
                       "unsupported_v4_lab_scenario")
    if fixed_quic_listener_ports and (invite_protocol not in {"v4", "v5"} or coordinator_relay
                                      or wss_relay or tcp_only):
        raise LabError("fixed QUIC listener control is limited to two-Core cold v4/v5 runs",
                       "unsupported_v4_lab_scenario")
    harness_protocol = "v4" if invite_protocol in {"v5", "v6", "v7"} else invite_protocol
    command = [
        sys.executable, "-B", str(HARNESS), f"local-{harness_protocol}",
        "--binary", str(binary), "--results", str(results),
        "--commit", commit, "--source-state", source_state or f"checkpoint:{commit}",
        "--connect-timeout", str(connect_timeout), "--core-mode", "lab",
        "--core-launcher", str(LAUNCHER), "--run-id", run_id,
    ]
    if harness_protocol == "v4":
        command.extend(["--invite-protocol", invite_protocol])
    if predictive_v6:
        if predictive_method not in {"n_plus_1", "evm", "psm"} or predictive_side not in {"a", "b", "both"} or not 0 <= predictive_seed <= 2**63 - 1:
            raise LabError("laboratory v6 predictor parameters are outside bounds", "predictive_argument_invalid")
        command.extend(["--predictive-method", predictive_method,
                        "--predictive-side", predictive_side,
                        "--predictive-seed", str(predictive_seed)])
    if invite_accept_delay_ms:
        command.extend(["--invite-accept-delay-ms", str(invite_accept_delay_ms)])
    if invite_accept_delay_seconds:
        if invite_protocol != "v7" or not 1 <= invite_accept_delay_seconds <= 5280:
            raise LabError("long Invite delay is limited to Invite v7 and must leave time in its 90-minute lifetime",
                           "invalid_invite_accept_delay")
        command.extend(["--invite-accept-delay-seconds", str(invite_accept_delay_seconds)])
    if pcp_gateway_mode != "disabled":
        command.extend(["--pcp-gateway-mode", pcp_gateway_mode])
        command.extend(["--pcp-gateway-side", pcp_gateway_side])
        command.extend(["--pcp-gateway-layer", pcp_gateway_layer])
    if nat_inspector_record:
        command.append("--nat-inspector-record")
    if require_private_autonat:
        command.append("--require-private-autonat")
    if relay_invite_without_reservation_wait:
        command.append("--relay-invite-without-reservation-wait")
    if work_dir is not None:
        command.extend(["--work-dir", str(work_dir)])
    if coordinator_relay:
        command.append("--three-core-relay")
        if invite_protocol in {"v4", "v5", "v7"}:
            command.extend(["--coordinator-entry-transport", coordinator_entry_transport])
    if coordinator_direct_control:
        command.append("--coordinator-direct-control")
    if coordinator_remove_before_recovery:
        command.append("--coordinator-remove-before-recovery")
    if direction:
        command.extend(["--direction", direction])
        if invite_protocol == "v3":
            command.extend(["--invite-pinning", invite_pinning])
        command.extend(["--core-start-order", core_start_order])
    if fixed_quic_listener_side:
        command.extend(["--lab-fixed-quic-listener-side", fixed_quic_listener_side])
    if fixed_quic_listener_ports:
        command.append("--lab-fixed-quic-listener-ports")
    if warm_recovery:
        command.append("--warm-recovery")
    if warm_recovery_cycles != 1:
        command.extend(["--warm-recovery-cycles", str(warm_recovery_cycles)])
    if session_hold_seconds:
        command.extend(["--session-hold-seconds", str(session_hold_seconds)])
    if warm_generation_change:
        command.append("--warm-generation-change")
    if warm_fast_path:
        command.append("--warm-fast-path")
        if warm_fast_path_delay_ms:
            command.extend(["--warm-fast-path-delay-ms", str(warm_fast_path_delay_ms)])
    if tcp_only:
        command.append("--tcp-only")
    if keep_artifacts:
        command.append("--keep")
    if wss_relay:
        if invite_protocol not in {"v4", "v5", "v7"} or not coordinator_relay:
            raise LabError("WSS relay requires the isolated v4/v5/v7 coordinator fixture",
                           "invalid_wss_relay_fixture")
        command.append("--wss-relay")
    env = os.environ.copy()
    env["PRNL_LAB_NAMESPACE_MAP"] = str(namespace_map)
    env["GOMAXPROCS"] = "1"
    env["GOMEMLIMIT"] = "384MiB"
    if require_stable_mapping:
        env["PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION"] = "1"
    if require_preinstalled_stable_mapping:
        env["PRNL_LAB_REQUIRE_STABLE_LISTENER_MAPPING"] = "1"
    if v5_check_start_barrier:
        if invite_protocol not in {"v5", "v6"} or work_dir is None:
            raise LabError("the test-only v5/v6 ICE start barrier requires an isolated work directory",
                           "invalid_v5_barrier_fixture")
        env["PRNL_LAB_V5_CHECK_BARRIER_DIR"] = str(work_dir / "v5-check-barrier")
        if require_stable_mapping:
            env["PRNL_LAB_V5_DEFER_STABLE_MAPPING"] = "1"
    if wss_relay:
        # The fixture exercises the production Peer-ID-bound certificate path;
        # no lab CA or external trust-root override is required.
        env.pop("SSL_CERT_FILE", None)
        env.pop("SSL_CERT_DIR", None)
    if work_dir is not None and invite_protocol in {"v4", "v5", "v6"}:
        env["PRNL_LAB_CANDIDATE_EVIDENCE_PATH"] = str(work_dir / "candidate-evidence.json")
    process = subprocess.Popen(command, cwd=ROOT, env=env, stdin=subprocess.DEVNULL,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                               start_new_session=True)
    try:
        _, stderr = process.communicate(timeout=_harness_supervisor_timeout(
            connect_timeout, direction, invite_accept_delay_seconds, warm_recovery,
            warm_recovery_cycles, warm_fast_path, warm_fast_path_delay_ms,
            session_hold_seconds))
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
                _, stderr = process.communicate(timeout=HARNESS_INTERRUPT_GRACE_SECONDS)
            except subprocess.TimeoutExpired:
                process.kill()
                _, stderr = process.communicate(timeout=5)
        try:
            return _read_harness_result(results), 124
        except LabError as exc:
            raise LabError("research harness timed out before producing structured results",
                           _harness_failure_code(stderr) or exc.code) from exc
    if keep_artifacts and work_dir is not None and (process.returncode != 0 or not results.is_file()):
        diagnostic_dir = work_dir.resolve(strict=True)
        if (diagnostic_dir.is_dir() and diagnostic_dir.stat().st_uid == os.geteuid()
                and not diagnostic_dir.is_symlink()):
            diagnostic_path = diagnostic_dir / "harness-stderr.txt"
            fd = os.open(diagnostic_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            try:
                os.write(fd, stderr[-8192:])
            finally:
                os.close(fd)
    try:
        return _read_harness_result(results), process.returncode
    except LabError as exc:
        raise LabError("research harness exited before producing structured results",
                       _harness_failure_code(stderr) or exc.code) from exc


def _stable_mapping_run_evidence(records: list[dict[str, Any]], conntrack: dict[str, Any],
                                 packet_capture: dict[str, Any], *,
                                 mapping_preinstalled: bool = False,
                                 profile: str = "dynamic-core-udp-source-port-preserving") -> dict[str, Any]:
    """Summarize Core, conntrack, and capture evidence without raw endpoints."""
    observations: dict[str, dict[str, Any]] = {}
    candidate_sets: list[dict[str, Any]] = []
    for record in records:
        stage = str(record.get("stage", ""))
        for side in ("a", "b"):
            if stage.endswith(f".local_stun.{side}"):
                observations[side] = record
        if stage.endswith(".invite") or stage.endswith(".accept"):
            candidate_sets.append(record)
    local_candidate_match = {
        side: (observations.get(side, {}).get("status") == "PASS"
               and observations.get(side, {}).get("mapped_port_matches_shared_quic_listener") is True)
        for side in ("a", "b")
    }
    observed_egress_rule = {
        side: observations.get(side, {}).get("observed_egress_mapping_installed") is True
        for side in ("a", "b")
    }
    observed_candidate_ports = {
        side: int(observations[side]["mapped_udp_port"])
        for side in ("a", "b")
        if isinstance(observations.get(side, {}).get("mapped_udp_port"), int)
    }
    conntrack_by_side: dict[str, dict[str, Any]] = {}
    for side in ("a", "b"):
        item = next((router for router in conntrack.get("routers", [])
                     if str(router.get("side", "")).casefold() == side), {})
        entries = int(item.get("udp_entries", 0) or 0)
        preserved = int(item.get("udp_entries_with_source_port_preserved", 0) or 0)
        remapped = int(item.get("udp_entries_with_source_port_remapped", 0) or 0)
        peer_flows = int(item.get("peer_candidate_mapping_tuples", 0) or 0)
        peer_matches = int(item.get("peer_candidate_mapping_port_matches", 0) or 0)
        peer_mismatches = int(item.get("peer_candidate_mapping_port_mismatches", 0) or 0)
        conntrack_by_side[side] = {
            "status": item.get("status", "UNAVAILABLE"),
            "udp_flow_count": entries,
            "peer_flow_count": peer_flows,
            "udp_source_port_preserved_flow_count": preserved,
            "udp_source_port_remapped_flow_count": remapped,
            "peer_candidate_mapping_matches": peer_matches,
            "peer_candidate_mapping_mismatches": peer_mismatches,
            "peer_candidate_mapping_verified": (peer_flows > 0 and peer_matches == peer_flows
                                                 and peer_mismatches == 0
                                                 and side in observed_candidate_ports),
            "peer_ip_udp_tuples": int(item.get("peer_ip_udp_tuples", 0) or 0),
            "peer_ip_stun_port_tuples": int(item.get("peer_ip_stun_port_tuples", 0) or 0),
            "peer_ip_other_port_tuples": int(item.get("peer_ip_other_port_tuples", 0) or 0),
            "peer_ip_candidate_port_tuples": int(item.get("peer_ip_candidate_port_tuples", 0) or 0),
            "peer_ip_other_candidate_port_tuples": int(
                item.get("peer_ip_other_candidate_port_tuples", 0) or 0),
        }
    capture_by_side: dict[str, dict[str, Any]] = {"a": {}, "b": {}}
    for capture in packet_capture.get("captures", []):
        side, interface = str(capture.get("side", "")).casefold(), str(capture.get("interface", ""))
        if side in capture_by_side and interface in {"lan0", "wan0"}:
            capture_by_side[side][interface] = {
                "status": capture.get("status", "unknown"),
                "udp_packets": int(capture.get("udp_packets", 0) or 0),
                "peer_inbound_packets": int(capture.get("udp_peer_inbound_packets", 0) or 0),
                "peer_outbound_packets": int(capture.get("udp_peer_outbound_packets", 0) or 0),
                "peer_candidate_inbound_packets": int(
                    capture.get("udp_peer_candidate_inbound_packets", 0) or 0),
                "peer_candidate_outbound_packets": int(
                    capture.get("udp_peer_candidate_outbound_packets", 0) or 0),
                "peer_candidate_stun_outbound_packets": int(
                    capture.get("udp_peer_candidate_stun_outbound_packets", 0) or 0),
                "peer_candidate_stun_inbound_packets": int(
                    capture.get("udp_peer_candidate_stun_inbound_packets", 0) or 0),
                "peer_candidate_application_outbound_packets": int(
                    capture.get("udp_peer_candidate_application_outbound_packets", 0) or 0),
                "peer_candidate_application_inbound_packets": int(
                    capture.get("udp_peer_candidate_application_inbound_packets", 0) or 0),
                "peer_candidate_source_port_matches": int(
                    capture.get("udp_peer_candidate_source_port_matches", 0) or 0),
                "peer_candidate_source_port_mismatches": int(
                    capture.get("udp_peer_candidate_source_port_mismatches", 0) or 0),
                "peer_candidate_stun_source_port_matches": int(
                    capture.get("udp_peer_candidate_stun_source_port_matches", 0) or 0),
                "peer_candidate_stun_source_port_mismatches": int(
                    capture.get("udp_peer_candidate_stun_source_port_mismatches", 0) or 0),
                "peer_candidate_application_source_port_matches": int(
                    capture.get("udp_peer_candidate_application_source_port_matches", 0) or 0),
                "peer_candidate_application_source_port_mismatches": int(
                    capture.get("udp_peer_candidate_application_source_port_mismatches", 0) or 0),
                "peer_candidate_inbound_target_port_matches": int(
                    capture.get("udp_peer_candidate_inbound_target_port_matches", 0) or 0),
                "peer_candidate_inbound_target_port_mismatches": int(
                    capture.get("udp_peer_candidate_inbound_target_port_mismatches", 0) or 0),
                "peer_candidate_tuple_outbound_packets": int(
                    capture.get("udp_peer_candidate_tuple_outbound_packets", 0) or 0),
                "peer_candidate_tuple_outbound_source_address_matches": int(
                    capture.get("udp_peer_candidate_tuple_outbound_source_address_matches", 0) or 0),
                "peer_candidate_tuple_outbound_source_port_matches": int(
                    capture.get("udp_peer_candidate_tuple_outbound_source_port_matches", 0) or 0),
                "peer_candidate_tuple_outbound_exact": int(
                    capture.get("udp_peer_candidate_tuple_outbound_exact", 0) or 0),
                "peer_candidate_tuple_inbound_packets": int(
                    capture.get("udp_peer_candidate_tuple_inbound_packets", 0) or 0),
                "peer_candidate_tuple_inbound_destination_address_matches": int(
                    capture.get("udp_peer_candidate_tuple_inbound_destination_address_matches", 0) or 0),
                "peer_candidate_tuple_inbound_destination_port_matches": int(
                    capture.get("udp_peer_candidate_tuple_inbound_destination_port_matches", 0) or 0),
                "peer_candidate_tuple_inbound_exact": int(
                    capture.get("udp_peer_candidate_tuple_inbound_exact", 0) or 0),
            }
    captures_complete = all(set(capture_by_side[side]) == {"lan0", "wan0"}
                            and all(item.get("status") == "PASS"
                                    for item in capture_by_side[side].values())
                            for side in ("a", "b"))
    candidate_peer_packets = {
        side: (capture_by_side[side].get("lan0", {}).get("peer_candidate_outbound_packets", 0) > 0)
        for side in ("a", "b")
    }
    candidate_wan_mapping = {
        side: (capture_by_side[side].get("wan0", {}).get("peer_candidate_tuple_outbound_packets", 0) > 0
               and capture_by_side[side].get("wan0", {}).get("peer_candidate_tuple_outbound_exact", 0)
               == capture_by_side[side].get("wan0", {}).get("peer_candidate_tuple_outbound_packets", 0)
               and capture_by_side[side].get("wan0", {}).get("peer_candidate_tuple_inbound_packets", 0) > 0
               and capture_by_side[side].get("wan0", {}).get("peer_candidate_tuple_inbound_exact", 0)
               == capture_by_side[side].get("wan0", {}).get("peer_candidate_tuple_inbound_packets", 0))
        for side in ("a", "b")
    }
    candidate_sets_valid = len(candidate_sets) == 2 and all(
        item.get("status") == "PASS"
        and item.get("candidate_sources", {}).get("external-stun", 0) == 1
        and item.get("candidate_transports", {}).get("quic-v1", 0) == 1
        for item in candidate_sets)
    after_gather_rule = any(
        str(record.get("stage", "")).endswith(".mapping-after-gather")
        and record.get("status") == "PASS"
        and record.get("both_v5_ice_gathers_complete") is True
        and record.get("egress_only_rules_verified_on_both_nats") is True
        and record.get("rules_installed_before_connectivity_checks") is True
        for record in records)
    mapping_rule_verified = (mapping_preinstalled or all(observed_egress_rule.values())
                             or after_gather_rule)
    valid = (all(local_candidate_match.values()) and mapping_rule_verified and all(
        item["status"] == "PASS" and item["peer_candidate_mapping_verified"]
        for item in conntrack_by_side.values())
        and captures_complete and candidate_sets_valid and all(candidate_peer_packets.values())
        and all(candidate_wan_mapping.values()))
    return {
        "status": "PASS" if valid else "INCONCLUSIVE",
        "profile": profile,
        "candidate_mapping_correlation": "shared-socket-STUN-candidate-port-to-peer-flow-conntrack",
        "local_stun_candidate_matches_shared_quic_listener": local_candidate_match,
        "observed_listener_egress_rule_installed": observed_egress_rule,
        "egress_mapping_installed_after_both_v5_ice_gathers": after_gather_rule,
        "fixed_mapping_preinstalled_before_listener_start": mapping_preinstalled,
        "invite_candidate_source_and_transport_verified": candidate_sets_valid,
        "conntrack_by_side": conntrack_by_side,
        "packet_capture_by_side_and_interface": capture_by_side,
        "peer_candidate_packet_observed_by_side": candidate_peer_packets,
        "peer_candidate_source_port_verified_on_wan_by_side": candidate_wan_mapping,
        "stateful_filtering_and_no_inbound_exception": "verified_by_nft_rule_snapshot",
        "inbound_static_mapping_or_dnat": False,
        "raw_addresses_ports_and_packets_retained": False,
        "mapping_filtering_model": "APPROXIMATED",
    }


def _first_peer_binding_request_order(captures: list[dict[str, Any]]) -> dict[str, Any]:
    """Compare only the earliest candidate-address Binding Request per NAT side."""
    by_side: dict[str, int] = {}
    for capture in captures:
        timestamp = capture.pop("_first_peer_binding_request_epoch_us", None)
        if capture.get("interface") != "wan0" or capture.get("side") not in {"A", "B"}:
            continue
        if isinstance(timestamp, int):
            side = str(capture["side"])
            by_side[side] = min(by_side.get(side, timestamp), timestamp)
    if not by_side:
        return {"status": "INCONCLUSIVE", "observed_sides": []}
    ordered = sorted(by_side.items(), key=lambda item: item[1])
    if len(ordered) != 2:
        return {"status": "INCONCLUSIVE", "first_side": ordered[0][0], "observed_sides": [ordered[0][0]]}
    return {
        "status": "PASS",
        "first_side": ordered[0][0],
        "second_side": ordered[1][0],
        "first_to_second_delta_us": max(0, ordered[1][1] - ordered[0][1]),
        "observed_sides": [item[0] for item in ordered],
    }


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
                    "nat-nat-double-double",
                    "nat-nat-single-double-portmap-a", "nat-nat-single-double-portmap-b", "udp-unavailable",
                    "double-nat", "cascaded-nat"}:
        return "peer-a", "8.8.8.1"
    if topology == "nat-public":
        return "peer-a", "8.8.8.9"
    return "peer-a", "8.8.8.9"


def _isolated_run(args: argparse.Namespace) -> int:
    invite_pinning = args.invite_pinning or "pinned"
    transparent_profiles = {"stable-eim-apdf-reference", "transparent-udp-reference"}
    disk_policy = _run_resource_policy()
    if args.invite_protocol in {"v4", "v5", "v6", "v7"} and TOPOLOGIES[args.topology].static_port_forward_side:
        _print({"status": UNSUPPORTED,
                "reason": "Interactive Invite v4 static-forward fixture is not implemented",
                "port_forward": "NOT_RUN", "external_network_access": False,
                "host_network_namespace_modified": False})
        return 0
    mapping_by_side = {"a": args.nat_a_mapping, "b": args.nat_b_mapping}
    filtering_by_side = {"a": args.nat_a_filtering, "b": args.nat_b_filtering}
    resources_ok, resource_reason, resources = _resources_allowed(
        minimum_free_bytes=int(disk_policy["minimum_free_bytes"]),
        expected_artifact_bytes=int(disk_policy["expected_artifact_reserve_bytes"]))
    disk_warning = _disk_warning(disk_policy, resources)
    if not resources_ok:
        _print({"status": UNSUPPORTED, "reason": resource_reason, "resources": resources,
                "resource_policy": disk_policy,
                "experiment_started": False,
                "external_network_access": False, "host_network_namespace_modified": False})
        return 0
    try:
        results = _safe_results_path(args.results)
        binary = Path(args.binary).expanduser().resolve(strict=True)
        try:
            from scripts.research_harness import verify_core_experiment_binary
            verify_core_experiment_binary(
                binary, args.commit,
                lab_only_required=(args.predictive_method != "none"
                                   or args.v5_check_start_barrier),
            )
        except Exception as exc:
            if isinstance(exc, LabError):
                raise
            raise LabError("Core experiment binary failed build-isolation checks",
                           "core_binary_invalid") from exc
        if not re.fullmatch(r"[0-9a-fA-F]{7,64}", args.commit):
            raise LabError("commit must be a 7..64 digit hexadecimal revision", "commit_invalid")
        core_topologies = {"public-public", "nat-public", "public-nat", "nat-nat", "udp-unavailable",
                           "nat-nat-single-double", "nat-nat-double-single",
                           "nat-nat-double-double",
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
        fixed_listener_ports = (args.fixed_listener_ports
                                or args.fixed_listener_ports_after_observation)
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
        if args.invite_protocol in {"v4", "v5", "v6", "v7"}:
            experiment_conditions["invite_protocol"] = f"{args.invite_protocol}-unpinned"
        if args.invite_protocol == "v6":
            experiment_conditions["predictive_method"] = args.predictive_method
            experiment_conditions["predictive_side"] = args.predictive_side
            if args.predictive_observer_drop_ports:
                experiment_conditions["observer_reply_drop_count"] = len(args.predictive_observer_drop_ports)
        if args.mapping_profile != "kernel-napt-approx":
            if args.mapping_profile == "stable-eim-apdf-reference":
                mapping_label = ("stable-eim-apdf-fixed-local-listeners" if args.fixed_listener_ports
                                 else "stable-eim-apdf-dynamic-local-listeners")
            elif args.mapping_profile == "transparent-udp-reference":
                mapping_label = "transparent-udp-reference"
                experiment_conditions["mapping_model_by_side"] = mapping_by_side
                experiment_conditions["filtering_model_by_side"] = filtering_by_side
            elif args.fixed_listener_ports:
                mapping_label = "nat62-fixed-listener-preinstalled-snat"
            elif args.fixed_listener_ports_after_observation:
                mapping_label = "nat62-fixed-listener-post-observation-snat"
            else:
                mapping_label = "dynamic-core-source-port-preserving"
            experiment_conditions["mapping_profile"] = mapping_label
        if args.direction:
            experiment_conditions.update({"direction": args.direction,
                                          "invite_pinning": "unpinned-only" if args.invite_protocol in {"v4", "v5", "v6", "v7"}
                                          else invite_pinning,
                                          "core_start_order": args.core_start_order})
        if args.warm_recovery:
            experiment_conditions["warm_recovery"] = True
            experiment_conditions["warm_recovery_cycles"] = args.warm_recovery_cycles
        if args.warm_generation_change:
            experiment_conditions["warm_generation_change"] = True
        if args.session_hold_seconds:
            experiment_conditions["session_hold_seconds"] = args.session_hold_seconds
        if args.v5_check_start_barrier:
            experiment_conditions["v5_check_start_barrier"] = True
        if args.invite_accept_delay_ms:
            experiment_conditions["invite_accept_delay_ms"] = args.invite_accept_delay_ms
        if args.invite_accept_delay_seconds:
            experiment_conditions["invite_accept_delay_seconds"] = args.invite_accept_delay_seconds
        if args.pcp_gateway_mode != "disabled":
            experiment_conditions["pcp_gateway_mode"] = args.pcp_gateway_mode
            experiment_conditions["pcp_gateway_side"] = args.pcp_gateway_side
            experiment_conditions["pcp_gateway_layer"] = args.pcp_gateway_layer
        if args.stun_observer_placement != "peer-ip":
            experiment_conditions["stun_observer_placement"] = args.stun_observer_placement
        if args.mapping_lifetime_ms != 120000:
            experiment_conditions["mapping_lifetime_ms"] = args.mapping_lifetime_ms
        static_forward_side = TOPOLOGIES[args.topology].static_port_forward_side
        if static_forward_side:
            experiment_conditions["static_port_forward_side"] = static_forward_side
        run_id = experiment_id(args.topology, args.seed, experiment_conditions)
        run_root = Path(tempfile.mkdtemp(prefix="prnl-lab-", dir="/var/tmp"))
        os.chmod(run_root, 0o700)
        network: NamespaceLab | None = None
        topology_result: dict[str, Any] = {}
        cleanup_pass = False
        records: list[dict[str, Any]] = []
        candidate_evidence: dict[str, list[dict[str, Any]]] | None = None
        candidate_source_by_side: dict[str, str] = {}
        harness_work_dir: Path | None = None
        summary: dict[str, Any] = {"status": "INCONCLUSIVE"}
        fixed_egress_baseline: dict[str, Any] = {"status": "NOT_RUN"}
        conntrack_evidence: dict[str, Any] = {"status": "NOT_RUN", "routers": []}
        packet_evidence: dict[str, Any] = {"status": "NOT_RUN", "captures": []}
        stable_eim_status_paths: dict[str, Path] = {}
        observed_candidate_ports: dict[str, int] = {}
        try:
            network = NamespaceLab(seed=args.seed, delay_ms=args.delay_ms, loss_percent=args.loss_percent)
            topology_result = network.build_topology(
                args.topology,
                start_stun_observers=args.stun_observer_placement == "peer-ip")
            if args.pcp_gateway_mode != "disabled":
                pcp_gateway_endpoints = _pcp_gateway_endpoints(network, args.pcp_gateway_side)
                for endpoint in pcp_gateway_endpoints:
                    network.start_pcp_gateway(endpoint, run_root,
                                               unsupported=args.pcp_gateway_mode == "unsupported",
                                               layer=args.pcp_gateway_layer)
                topology_result["pcp_gateway_fixture"] = {
                    "status": "VERIFIED", "mode": args.pcp_gateway_mode,
                    "gateway_count": len(pcp_gateway_endpoints),
                    "gateway_sides": [endpoint[-1:].upper() for endpoint in pcp_gateway_endpoints],
                    "gateway_layer": args.pcp_gateway_layer,
                    "maximum_lease_seconds": 120,
                    "isolated_namespaces_only": True,
                }
            observer_ip: str | None = None
            observer_ips: list[str] | None = None
            if args.stun_observer_placement == "independent-ip":
                network.add_public_device("stun-observer", "8.8.8.10/24")
                observer_ip = network.endpoint_public_ips["stun-observer"]
                observer_ips = _predictive_observer_ips(args.invite_protocol,
                                                        args.stun_observer_placement)
                if observer_ips is not None:
                    for address in observer_ips[1:]:
                        network._ns("stun-observer", ["ip", "addr", "add", f"{address}/24", "dev", "eth0"])
                    network._start_local_stun_observer_aliases("stun-observer", observer_ips)
                else:
                    observer_end = 3499 if args.invite_protocol == "v6" else 3478
                    network._start_local_stun_observer(
                        "stun-observer", observer_ip, 3478, observer_end,
                        drop_ports=args.predictive_observer_drop_ports)
                network.assert_isolated_fabric()
                topology_result["stun_observer"] = {
                    "status": "VERIFIED",
                    "placement": "independent task-owned IX endpoint",
                    "not_a_prnl_peer": True,
                    "ip_differs_from_both_targets": True,
                }
            elif args.stun_observer_placement == "none":
                topology_result["stun_observer"] = {"status": "DISABLED", "not_started": True}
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
            if args.mapping_profile in transparent_profiles:
                stable_eim_status_paths = _start_transparent_udp_reference_workers(
                    network, run_root, args.seed, mapping_by_side=mapping_by_side,
                    filtering_by_side=filtering_by_side,
                    lifetime_seconds=args.mapping_lifetime_ms / 1000.0,
                    block_peer_quic=args.block_peer_quic, observer_ips=observer_ips)
                topology_result["mapping_profile"] = args.mapping_profile
                topology_result["mapping_model"] = "PACKET_VERIFIED_PER_SIDE"
                topology_result["filtering_model"] = "PACKET_VERIFIED_PER_SIDE"
                topology_result["mapping_model_by_side"] = mapping_by_side
                topology_result["filtering_model_by_side"] = filtering_by_side
                topology_result["mapping_filtering_fidelity"] = "PACKET_VERIFIED_TRANSPARENT_USERSPACE"
                if args.block_peer_quic:
                    topology_result["peer_quic_policy"] = "FIXED_BIT_UDP_DROPPED; STUN_AND_DTLS_UNMODIFIED"
                    topology_result["peer_tcp_policy"] = "UNSUPPORTED_BY_UDP_ONLY_TRANSPARENT_MODEL"
                if args.mapping_profile == "stable-eim-apdf-reference":
                    topology_result["stable_eim_reference_workers"] = "READY"
                else:
                    topology_result["transparent_udp_reference_workers"] = "READY"
                topology_result["static_inbound_mapping"] = False
                topology_result["forced_single_port_snat"] = False
            elif args.mapping_profile == "stable-port-preserving":
                topology_result["stable_mapping_configuration"] = (
                    network.install_ice_nat62_fixed_mapping() if args.fixed_listener_ports
                    else network.install_ice_stable_mapping())
                topology_result["mapping_profile"] = (
                    "nat62-fixed-listener-port-egress-snat-preinstalled" if args.fixed_listener_ports
                    else "nat62-fixed-listener-port-egress-snat-after-observation"
                    if args.fixed_listener_ports_after_observation
                    else "dynamic-core-udp-source-port-preserving")
                topology_result["mapping_filtering_fidelity"] = APPROXIMATED
            fixed_quic_listener_side = static_forward_side.casefold()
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
            if fixed_listener_ports and args.mapping_profile == "stable-port-preserving":
                fixed_egress_baseline = network.snapshot_ice_nat62_egress_state()
            namespace_map = _write_profile_seed_map(network, run_root,
                                                    enable_stun=(_needs_local_stun_observer(args.topology)
                                                                 and not args.tcp_only
                                                                 and args.stun_observer_placement != "none"),
                                                    coordinator_relay=args.coordinator_relay,
                                                    invite_protocol=args.invite_protocol,
                                                    predictive_lab=(args.invite_protocol == "v6"
                                                                    and args.predictive_method != "none"),
                                                    stable_mapping_control=(args.mapping_profile
                                                                            == "stable-port-preserving"
                                                                            and not args.fixed_listener_ports),
                                                    observer_ip=observer_ip,
                                                    observer_ports=_predictive_observer_ports(
                                                        args.invite_protocol, args.predictive_method,
                                                        args.stun_observer_placement),
                                                    observer_ips=observer_ips)
            harness_work_dir = run_root / "harness"
            harness_work_dir.mkdir(mode=0o700)
            records, harness_exit = _harness_run(binary, results, args.commit.lower(), run_id,
                                                  namespace_map, args.connect_timeout,
                                                  harness_work_dir,
                                                  invite_protocol=args.invite_protocol,
                                                  coordinator_relay=args.coordinator_relay,
                                                  coordinator_entry_transport=(
                                                      "quic" if args.mapping_profile in transparent_profiles else "tcp"),
                                                  source_state=source_state,
                                                  coordinator_direct_control=(args.coordinator_relay
                                                                               and _coordinator_direct_control(
                                                                                   args.topology,
                                                                                   args.coordinator_direct_control)),
                                                  coordinator_remove_before_recovery=args.coordinator_remove_before_recovery,
                                                  direction=args.direction or "",
                                                  invite_pinning=invite_pinning,
                                                  core_start_order=args.core_start_order,
                                                  fixed_quic_listener_side=fixed_quic_listener_side,
                                                  fixed_quic_listener_ports=fixed_listener_ports,
                                                  warm_recovery=args.warm_recovery,
                                                  warm_recovery_cycles=args.warm_recovery_cycles,
                                                  warm_generation_change=args.warm_generation_change,
                                                  session_hold_seconds=args.session_hold_seconds,
                                                  warm_fast_path=args.warm_fast_path,
                                                  warm_fast_path_delay_ms=args.warm_fast_path_delay_ms,
                                                  tcp_only=args.tcp_only,
                                                  wss_relay=args.wss_relay,
                                                  invite_accept_delay_ms=args.invite_accept_delay_ms,
                                                  invite_accept_delay_seconds=args.invite_accept_delay_seconds,
                                                  pcp_gateway_mode=args.pcp_gateway_mode,
                                                  pcp_gateway_side=(
                                                      args.pcp_gateway_side if args.pcp_gateway_side != "both"
                                                      else "both" if set(network.nat_routers) == {"peer-a", "peer-b"}
                                                      else next((endpoint[-1] for endpoint in network.nat_routers),
                                                                "both")),
                                                  pcp_gateway_layer=args.pcp_gateway_layer,
                                                  nat_inspector_record=args.nat_inspector_record,
                                                  require_private_autonat=args.require_private_autonat,
                                                  relay_invite_without_reservation_wait=(
                                                      args.relay_invite_without_reservation_wait),
                                                  require_stable_mapping=(args.mapping_profile == "stable-port-preserving"
                                                                          and not args.fixed_listener_ports),
                                                  require_preinstalled_stable_mapping=(
                                                      args.fixed_listener_ports
                                                      and args.mapping_profile == "stable-port-preserving"),
                                                  v5_check_start_barrier=args.v5_check_start_barrier,
                                                  predictive_method=args.predictive_method,
                                                  predictive_side=args.predictive_side,
                                                  predictive_seed=args.seed,
                                                  keep_artifacts=args.keep_artifacts)
            candidate_evidence = _consume_candidate_correlation_sidecar(harness_work_dir)
            summary = _summarize(records)
            dial_trace = _summarize_dial_traces(harness_work_dir)
            if args.warm_recovery:
                trace_status = dial_trace.get("warm_state_recovery_evidence", {}).get("status")
                structured_pass = _warm_recovery_event_status(records, args.warm_recovery_cycles)
                summary["warm_recovery_trace_validation"] = (
                    "PASS" if trace_status == "PASS" else "NOT_AVAILABLE_STANDARD_BINARY")
                summary["warm_recovery_structured_events_validation"] = (
                    "PASS" if structured_pass else "INCONCLUSIVE")
                if not structured_pass:
                    summary["status"] = "INCONCLUSIVE"
            if harness_exit == 124 and summary["status"] not in {"PASS", "FAIL"}:
                summary["status"] = "TIMEOUT"
            return_code = harness_exit
        finally:
            if harness_work_dir is not None:
                sidecar = harness_work_dir / "candidate-evidence.json"
                try:
                    sidecar.unlink(missing_ok=True)
                except OSError:
                    pass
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
                if args.mapping_profile in {"stable-port-preserving", *transparent_profiles} or \
                        args.pcp_gateway_mode != "disabled":
                    observed_candidate_ports, candidate_source_by_side = _candidate_ports_from_records(
                        records, candidate_evidence)
                conntrack_evidence = network.capture_conntrack_summaries(
                    observed_candidate_ports=(observed_candidate_ports
                                              if args.mapping_profile in {"stable-port-preserving",
                                                                          *transparent_profiles}
                                              or args.pcp_gateway_mode != "disabled" else None),
                    peer_candidate_ports=(observed_candidate_ports
                                          if args.mapping_profile in {"stable-port-preserving",
                                                                      *transparent_profiles}
                                          or args.pcp_gateway_mode != "disabled" else None),
                    peer_flow_evidence=args.mapping_profile == "stable-port-preserving")
                topology_result["conntrack_evidence"] = conntrack_evidence
                if args.fixed_listener_ports and args.mapping_profile == "stable-port-preserving":
                    topology_result["peer_candidate_forward_counters"] = (
                        network.snapshot_ice_nat62_peer_forward_counters())
                    topology_result["peer_candidate_postrouting_counters"] = (
                        network.snapshot_ice_nat62_peer_postrouting_counters())
                elif (args.fixed_listener_ports_after_observation and args.invite_protocol == "v5"):
                    topology_result["v5_peer_flow_counters"] = network.snapshot_v5_peer_flow_counters()
            packet_evidence = (network.stop_packet_captures(
                observed_candidate_ports=observed_candidate_ports,
                peer_candidate_ports=observed_candidate_ports)
                               if network else {"status": "NOT_RUN", "captures": []})
            if (network and fixed_listener_ports
                    and args.mapping_profile == "stable-port-preserving"):
                egress_final = network.snapshot_ice_nat62_egress_state()
                topology_result["fixed_mapping_egress"] = _fixed_mapping_egress_summary(
                    fixed_egress_baseline, egress_final)
            if topology_result:
                topology_result["packet_evidence"] = packet_evidence
                if network and args.pcp_gateway_mode != "disabled":
                    topology_result["pcp_gateway_post_core_stop"] = network.pcp_gateway_status()
                if network and args.mapping_profile == "stable-port-preserving":
                    fixed_ports = LAB_ICE_FIXED_QUIC_PORTS if args.fixed_listener_ports else None
                    stable_mapping = network.snapshot_ice_stable_mapping(
                        fixed_listener_ports=fixed_ports)
                    stable_mapping["run_evidence"] = _stable_mapping_run_evidence(
                        records, conntrack_evidence, packet_evidence,
                        mapping_preinstalled=args.fixed_listener_ports,
                        profile=("nat62-fixed-listener-preinstalled-snat"
                                 if args.fixed_listener_ports else
                                 "nat62-fixed-listener-post-observation-snat"
                                 if args.fixed_listener_ports_after_observation else
                                 "dynamic-core-source-port-preserving"))
                    topology_result["stable_mapping_evidence"] = stable_mapping
                    if (stable_mapping.get("status") != "PASS"
                            or stable_mapping["run_evidence"].get("status") != "PASS"):
                        topology_result["stable_mapping_evidence"]["status"] = "INCONCLUSIVE"
                        if summary.get("status") == "PASS":
                            summary["status"] = "INCONCLUSIVE"
                            summary["stable_mapping_evidence"] = "INCONCLUSIVE"
                if network and args.mapping_profile in transparent_profiles:
                    reference_evidence = _transparent_udp_reference_evidence(
                        network, stable_eim_status_paths, observed_candidate_ports, packet_evidence,
                        mapping_by_side=mapping_by_side, filtering_by_side=filtering_by_side,
                        candidate_source_by_side=candidate_source_by_side,
                        candidate_evidence=candidate_evidence,
                        observer_ip_by_side=(
                            {side: observer_ip for side in ("a", "b")} if observer_ip else
                            {"a": network.endpoint_public_ips["peer-b"],
                             "b": network.endpoint_public_ips["peer-a"]}
                            if args.stun_observer_placement == "peer-ip"
                            and _needs_local_stun_observer(args.topology) else {}),
                        lifetime_seconds=args.mapping_lifetime_ms / 1000.0)
                    evidence_key = ("stable_eim_reference_evidence" if args.mapping_profile == "stable-eim-apdf-reference"
                                    else "transparent_udp_reference_evidence")
                    topology_result[evidence_key] = reference_evidence
                    if args.block_peer_quic:
                        topology_result["peer_quic_filter_evidence"] = _peer_quic_filter_summary(
                            network, stable_eim_status_paths)
                    if reference_evidence.get("status") not in {"PASS", "NOT_APPLICABLE"} and summary.get("status") == "PASS":
                        summary["status"] = "INCONCLUSIVE"
                        summary[evidence_key] = "INCONCLUSIVE"
                if args.wss_relay:
                    topology_result["wss_relay_packet_evidence"] = _wss_relay_packet_evidence(topology_result)
            cleanup_pass = network.cleanup() if network else True
            if network and args.pcp_gateway_mode != "disabled":
                topology_result["pcp_gateway_after_cleanup"] = network.pcp_gateway_status()
                gateways = topology_result.get("pcp_gateway_after_cleanup", {}).get("gateways_by_side", {})
                for side, gateway in gateways.items():
                    gateway["core_released_all_leases"] = (
                        gateway.get("active_leases") == 0 and
                        (args.pcp_gateway_mode == "unsupported" or
                         gateway.get("delete_requests", 0) >= gateway.get("mapping_created", 0)))
            if not args.keep_artifacts:
                shutil.rmtree(run_root)
        resources_after = resource_summary()
        disk_warning_after = _disk_warning(disk_policy, resources_after)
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
            "direction": args.direction or ("BOTH_A_TO_B_AND_B_TO_A" if args.invite_protocol in {"v4", "v5", "v6", "v7"}
                                             else "LEGACY_PAIRED_SUITE"),
            "invite_protocol": f"Interactive {args.invite_protocol} (unpinned)" if args.invite_protocol in {"v4", "v5", "v6", "v7"}
            else "Interactive v3",
            "invite_pinning": "UNPINNED_ONLY" if args.invite_protocol in {"v4", "v5", "v6", "v7"} else
            invite_pinning if args.direction else "LEGACY_PINNED_AND_UNPINNED",
            "core_start_order": args.core_start_order,
            "core_connectivity_status": core_status,
            "transport_mode": "TCP_ONLY" if args.tcp_only else "TCP_AND_QUIC",
            "result": summary,
            "dial_trace": dial_trace,
            "namespace_cleanup": "PASS" if cleanup_pass else "FAIL",
            "structured_harness_results": str(results),
            "task_owned_run_directory": str(run_root) if args.keep_artifacts else "REMOVED",
            "external_stun": ("DISABLED" if args.tcp_only or args.stun_observer_placement == "none" else
                              "AUTO_RESTRICTED_INDEPENDENT_LOCAL_OBSERVER"
                              if args.invite_protocol == "v7" and args.stun_observer_placement == "independent-ip" else
                              "AUTO_RESTRICTED_LOCAL_OBSERVER"
                              if args.invite_protocol == "v7" and _needs_local_stun_observer(args.topology) else
                              "MANUAL_INDEPENDENT_LOCAL_OBSERVER" if args.stun_observer_placement == "independent-ip" else
                              "MANUAL_LOCAL_OBSERVER" if _needs_local_stun_observer(args.topology) else "DISABLED"),
            "stun_observer_placement": args.stun_observer_placement,
            "mapping_lifetime_ms": args.mapping_lifetime_ms,
            "mapping_filtering_fidelity": (
                "PACKET_VERIFIED_TRANSPARENT_USERSPACE_EIM_APDF"
                if args.mapping_profile == "stable-eim-apdf-reference" else
                "PACKET_VERIFIED_TRANSPARENT_USERSPACE_PER_SIDE_MODELS"
                if args.mapping_profile == "transparent-udp-reference" else
                "KERNEL_NFT_CONNTRACK_APPROXIMATED"
                if topology_result.get("router_count", 0) else "NOT_APPLICABLE"),
            "gateway_probes": "DISABLED",
            "coordinator": "ENABLED" if args.coordinator_relay else "NONE",
            "relay": "ENABLED_ON_LOCAL_COORDINATOR" if args.coordinator_relay else "DISABLED",
            "wss_relay_underlay": "ENABLED" if args.wss_relay else "DISABLED",
            "external_network_access": False,
            "host_network_namespace_modified": False,
            "resource_limits": resources,
            "resource_limits_after": resources_after,
            "resource_policy": {**disk_policy, "warning_before": disk_warning,
                                "warning_after": disk_warning_after},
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
        failed_rows = result.failures + result.errors
        failed = [test.id().rsplit(".", 1)[-1] for test, _ in failed_rows]
        safe_failures = []
        for test, error_text in failed_rows:
            detail = error_text.splitlines()[-1] if error_text.splitlines() else "assertion_failed"
            detail = re.sub(r"\b(?:\d{1,3}\.){3}\d{1,3}\b", "<ip>", detail)
            detail = re.sub(r"\b\d{4,5}\b", "<port>", detail)[:180]
            safe_failures.append({"test": test.id().rsplit(".", 1)[-1],
                                  "reason": detail or "assertion_failed"})
        _print({
            "status": "PASS" if result.wasSuccessful() else "FAIL",
            "calibration": "real UDP datagrams via lab-only emulator",
            "mapping_models": ["endpoint-independent", "address-dependent", "address-port-dependent"],
            "filtering_models": ["endpoint-independent", "address-dependent", "address-port-dependent"],
            "port_allocation": ["preserve", "sequential", "seeded-sequential", "seeded-random",
                                "variable-increment"],
            "mapping_lifetime": ("FAIL" if "test_mapping_lifetime_expires_and_new_packet_gets_a_new_mapping" in failed
                                 else "PASS"),
            "hairpinning": ("FAIL" if "test_hairpin_enabled_and_disabled_are_packet_verified" in failed
                            else "PASS"),
            "self_hairpin_observation": ("FAIL" if "test_self_hairpin_observation_reports_only_packet_path" in failed
                                         else "PASS"),
            "packet_vectors": result.testsRun,
            "failed_vectors": failed,
            "failure_diagnostics": safe_failures,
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


def _read_dynamic_ice_gather(path: Path, parameters_path: Path,
                             expected_public_ip: str) -> int:
    for item in (path, parameters_path):
        if (not item.is_file() or item.is_symlink() or item.stat().st_uid != os.geteuid()
                or item.stat().st_size > 16 * 1024):
            raise LabError("dynamic ICE gather result is not a bounded task-owned file",
                           "dynamic_ice_gather_invalid")
    gather = json.loads(path.read_text(encoding="ascii"))
    parameters = json.loads(parameters_path.read_text(encoding="ascii"))
    candidates = parameters.get("Candidates")
    if (gather.get("SharedSocket") is not True
            or gather.get("SrflxCandidateCount") != 1
            or gather.get("SrflxPortMatchesSharedSocket") is not True
            or not isinstance(candidates, list) or len(candidates) != 1
            or not isinstance(candidates[0], str) or len(candidates[0]) > 512):
        raise LabError("dynamic ICE gather did not produce one socket-matched srflx candidate",
                       "dynamic_ice_gather_invalid")
    fields = candidates[0].split()
    if (len(fields) < 8 or fields[2].casefold() != "udp"
            or fields[4] != expected_public_ip or fields[7] != "srflx"):
        raise LabError("dynamic ICE candidate does not match the isolated NAT endpoint",
                       "dynamic_ice_candidate_invalid")
    try:
        port = int(fields[5])
    except ValueError as exc:
        raise LabError("dynamic ICE candidate port is invalid",
                       "dynamic_ice_candidate_invalid") from exc
    if not 1 <= port <= 65535:
        raise LabError("dynamic ICE candidate port is outside the allowed range",
                       "dynamic_ice_candidate_invalid")
    return port


def _prepare_dynamic_ice_listener_mappings(network: NamespaceLab, run_root: Path,
                                           processes: dict[str, subprocess.Popen[bytes]],
                                           timeout: float, *, dynamic_listeners: bool) -> dict[str, Any]:
    deadline = time.monotonic() + min(max(timeout - 5, 5), 12)
    paths = {
        side: (run_root / f"gather-{side}.json", run_root / f"params-{side}.json")
        for side in ("a", "b")
    }
    while time.monotonic() < deadline:
        if any(process.poll() is not None for process in processes.values()):
            raise LabError("dynamic ICE peer exited before the mapping barrier",
                           "dynamic_ice_gather_failed")
        if all(gather.is_file() and params.is_file() for gather, params in paths.values()):
            break
        time.sleep(0.02)
    else:
        raise LabError("dynamic ICE gather did not reach the mapping barrier",
                       "dynamic_ice_gather_timeout")

    candidate_ports = {
        side: _read_dynamic_ice_gather(*paths[side], network.endpoint_public_ips[f"peer-{side}"])
        for side in ("a", "b")
    }
    pre_first_check_conntrack = network.capture_conntrack_summaries(
        observed_candidate_ports=candidate_ports, peer_candidate_ports=candidate_ports)
    for side, endpoint in (("a", "peer-a"), ("b", "peer-b")):
        network.install_ice_stable_socket_mapping(endpoint, candidate_ports[side])
    mapping_ready = run_root / "mapping-ready.json"
    fd = os.open(mapping_ready, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    try:
        os.write(fd, b'{"Ready":true}')
    finally:
        os.close(fd)
    return {
        "status": "PASS",
        "dynamic_shared_sockets": dynamic_listeners,
        "stun_srflx_port_matches_local_socket_by_side": {"a": True, "b": True},
        "egress_only_rules_installed_after_gather_by_side": {"a": True, "b": True},
        "connectivity_checks_released_after_both_rules": True,
        "pre_first_check_conntrack": pre_first_check_conntrack,
        "raw_candidate_data_retained": False,
    }


def _sanitized_ice_worker_diagnostics(run_root: Path, processes: dict[str, Any]) -> dict[str, Any]:
    """Expose only exit state and bounded test result codes, never candidate or log data."""
    diagnostics: dict[str, Any] = {}
    for side in ("a", "b"):
        process = processes.get(side)
        exit_code = process.poll() if process is not None else None
        item: dict[str, Any] = {
            "process_state": "not_started" if process is None else "running" if exit_code is None else "exited",
        }
        if isinstance(exit_code, int):
            item["exit_code"] = exit_code
        path = run_root / f"result-{side}.json"
        if (path.is_file() and not path.is_symlink() and path.stat().st_uid == os.geteuid()
                and path.stat().st_size <= 16 * 1024):
            try:
                value = json.loads(path.read_text(encoding="ascii"))
            except (OSError, UnicodeError, json.JSONDecodeError):
                value = None
            if isinstance(value, dict):
                status = value.get("status")
                if status in {"PASS", "FAIL", "INCONCLUSIVE", "TIMEOUT"}:
                    item["reported_status"] = status
                failure = value.get("failure")
                if (isinstance(failure, str) and 1 <= len(failure) <= 64 and failure.isascii()
                        and failure.replace("_", "").isalnum()):
                    item["failure_code"] = failure
        diagnostics[side] = item
    return diagnostics


def _isolated_ice_engine_run(args: argparse.Namespace) -> int:
    scope = "WEBRTC_DATA_CHANNEL_POC" if args.engine == "webrtc-datachannel" else "ICE_CHECKS_ONLY"
    resources_ok, resource_reason, resources = _resources_allowed()
    if not resources_ok:
        _print({"status": UNSUPPORTED, "reason": resource_reason, "resources": resources,
                "scope": scope, "external_network_access": False,
                "host_network_namespace_modified": False})
        return 0
    test_binary = Path(args.test_binary).expanduser().resolve(strict=False)
    if (not test_binary.is_file() or test_binary.is_symlink()
            or test_binary.stat().st_uid != os.geteuid()
            or not os.access(test_binary, os.X_OK)):
        _print({"status": UNSUPPORTED, "reason_code": "task_owned_test_binary_unavailable",
                "scope": scope, "external_network_access": False,
                "host_network_namespace_modified": False})
        return 0

    run_root = Path(tempfile.mkdtemp(prefix="prnl-ice-lab-", dir="/var/tmp"))
    os.chmod(run_root, 0o700)
    retain_pcap_dir: Path | None = None
    if args.retain_pcaps_to:
        requested = Path(args.retain_pcaps_to).expanduser()
        resolved = requested.resolve(strict=False)
        temp_root = Path("/var/tmp").resolve()
        if (not requested.is_absolute() or requested.is_symlink() or resolved == temp_root
                or not resolved.is_relative_to(temp_root) or not resolved.parent.is_dir()
                or resolved.parent.stat().st_uid != os.geteuid()
                or resolved.parent.stat().st_mode & 0o077):
            shutil.rmtree(run_root, ignore_errors=True)
            raise LabError("retained PCAPs require a new directory under a private task-owned /var/tmp parent",
                           "pcap_retention_path_invalid")
        try:
            resolved.mkdir(mode=0o700, parents=False, exist_ok=False)
            os.chmod(resolved, 0o700)
            retain_pcap_dir = resolved
        except OSError as exc:
            shutil.rmtree(run_root, ignore_errors=True)
            raise LabError("task-owned PCAP retention directory could not be created",
                           "pcap_retention_path_invalid") from exc
    network: NamespaceLab | None = None
    logs = []
    results: dict[str, dict[str, Any]] = {}
    topology: dict[str, Any] = {}
    processes: dict[str, subprocess.Popen[bytes]] = {}
    capture_result: dict[str, Any] = {"status": "NOT_RUN"}
    conntrack: dict[str, Any] = {"status": "NOT_RUN"}
    mapping_evidence: dict[str, Any] = {"status": "NOT_APPLICABLE"}
    stable_eim_status_paths: dict[str, Path] = {}
    mapping_by_side = {"a": args.nat_a_mapping, "b": args.nat_b_mapping}
    filtering_by_side = {"a": args.nat_a_filtering, "b": args.nat_b_filtering}
    transparent_profiles = {"stable-eim-apdf-reference", "transparent-udp-reference"}
    process_status = "PASS"
    cleanup_pass = True
    try:
        network = NamespaceLab(seed=args.seed, delay_ms=args.delay_ms, loss_percent=args.loss_percent)
        topology = network.build_topology(args.topology)
        if args.mapping_profile in transparent_profiles:
            if args.topology != "nat-nat":
                raise LabError("stable EIM/APDF ICE control requires the validated NAT-NAT topology",
                               "stable_eim_reference_unsupported")
            stable_eim_status_paths = _start_transparent_udp_reference_workers(
                network, run_root, args.seed, mapping_by_side=mapping_by_side,
                filtering_by_side=filtering_by_side, block_peer_quic=args.block_peer_quic)
            if args.block_peer_quic:
                topology["peer_quic_policy"] = "FIXED_BIT_UDP_DROPPED; STUN_AND_DTLS_UNMODIFIED"
                topology["peer_tcp_policy"] = "UNSUPPORTED_BY_UDP_ONLY_TRANSPARENT_MODEL"
            topology["mapping_profile"] = args.mapping_profile
            topology["mapping_model"] = "PACKET_VERIFIED_PER_SIDE"
            topology["filtering_model"] = "PACKET_VERIFIED_PER_SIDE"
            topology["mapping_model_by_side"] = mapping_by_side
            topology["filtering_model_by_side"] = filtering_by_side
            topology["mapping_filtering_fidelity"] = "PACKET_VERIFIED_TRANSPARENT_USERSPACE"
            topology["static_inbound_mapping"] = False
            topology["forced_single_port_snat"] = False
        elif args.mapping_profile == "destination-port-mismatch":
            mapping_evidence = network.install_ice_mapping_mismatch()
            topology["mapping_profile"] = "peer-destination-port-dependent"
            topology["mapping_filtering_fidelity"] = APPROXIMATED
        elif args.mapping_profile == "stable-port-preserving":
            mapping_evidence = network.install_ice_stable_mapping()
            topology["mapping_profile"] = "outbound-udp-source-port-preserving"
            topology["mapping_filtering_fidelity"] = APPROXIMATED
            if args.fixed_listener_ports:
                topology["preinstalled_fixed_listener_mapping"] = (
                    _install_prebound_ice_listener_mappings(network))
        else:
            topology["mapping_profile"] = "kernel-stateful-napt"
            topology["mapping_filtering_fidelity"] = APPROXIMATED if network.nat_routers else "NOT_APPLICABLE"
        if args.engine == "webrtc-datachannel":
            topology["experiment"] = "signed-v5-pion-webrtc-datachannel-poc"
            topology["socket_under_test"] = "independent-pion-webrtc-udp-socket"
            topology["signaling"] = "signed-v5-invite-accept-plus-private-test-file-exchange"
            topology["production_connect_lifecycle"] = False
            topology["relay_or_turn_in_data_path"] = False
            topology["invite_orientation"] = "a-to-b" if args.controlling_side == "a" else "b-to-a"
        else:
            topology["experiment"] = "nat62-shared-socket-ice-engine"
            topology["socket_under_test"] = "libp2p-quic-shared-nonquic-view"
            topology["signaling"] = "private-test-only-file-exchange"
            topology["production_invite_signaling"] = False
        topology["ice_check_start_order"] = "controlled-role-first" if args.responder_first else "concurrent-release"
        if network.nat_routers:
            topology["packet_capture"] = network.start_packet_captures(run_root)

        controlling = args.controlling_side
        for side, remote_side in (("a", "b"), ("b", "a")):
            namespace = f"peer-{side}"
            local_ip = network.endpoint_ips[namespace]
            public_ip = network.endpoint_public_ips[namespace]
            remote_ip = network.endpoint_public_ips[f"peer-{remote_side}"]
            env = os.environ.copy()
            env.update({
                "PRNL_LAB_INNER": "1",
                "PRNL_LAB_ICE_DIR": str(run_root),
                "PRNL_LAB_ICE_SIDE": side,
                "PRNL_LAB_ICE_LOCAL_IP": local_ip,
                "PRNL_LAB_ICE_PUBLIC_IP": public_ip,
                "PRNL_LAB_ICE_REMOTE_IP": remote_ip,
                "PRNL_LAB_ICE_OBSERVER_IP": remote_ip,
                "PRNL_LAB_ICE_PORT": ("0" if args.dynamic_listeners else
                                      "41101" if side == "a" else "41102"),
                "PRNL_LAB_ICE_ROLE": "controlling" if side == controlling else "controlled",
                "PRNL_LAB_ICE_ENGINE": args.engine,
                "PRNL_LAB_ICE_OFFER_SIDE": args.controlling_side,
                "GOMAXPROCS": "1",
                "GOMEMLIMIT": "384MiB",
            })
            mapping_after_gather = ((args.dynamic_listeners or args.mapping_after_gather)
                                    and args.mapping_profile not in transparent_profiles)
            if mapping_after_gather:
                env["PRNL_LAB_ICE_RELEASE_BARRIER"] = "1"
            if args.pre_ice_stun:
                env["PRNL_LAB_ICE_PRECHECK_STUN"] = "1"
            if args.responder_first:
                env["PRNL_LAB_ICE_RESPONDER_FIRST"] = "1"
            if args.check_start_order:
                env["PRNL_LAB_ICE_CHECK_BARRIER"] = "1"
            log = (run_root / f"peer-{side}.log").open("wb")
            logs.append(log)
            command = ["nsenter", f"--net=/proc/{network.holders[namespace].pid}/ns/net", "--",
                       "env", *[f"{key}={value}" for key, value in env.items()
                                if key.startswith("PRNL_LAB_") or key in {"GOMAXPROCS", "GOMEMLIMIT"}],
                       str(test_binary), "-test.run=^TestLabICEPeer$", "-test.count=1"]
            process = subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=log, stderr=log,
                                       start_new_session=True)
            network.workers[f"ice-peer-{side}"] = process
            processes[side] = process

        if args.dynamic_listeners or args.mapping_after_gather:
            if args.mapping_profile in transparent_profiles:
                topology["listener_binding"] = "dynamic_udp_zero" if args.dynamic_listeners else "fixed_test_port"
                topology["mapping_activation"] = "automatic_on_first_outbound_datagram"
            else:
                topology["post_gather_mapping_evidence"] = _prepare_dynamic_ice_listener_mappings(
                    network, run_root, processes, args.timeout,
                    dynamic_listeners=args.dynamic_listeners)
                if args.mapping_after_gather:
                    topology["pre_first_ice_check_conntrack"] = topology["post_gather_mapping_evidence"].get(
                        "pre_first_check_conntrack")
            if args.retain_pcaps_to:
                for side, endpoint in (("a", "peer-a"), ("b", "peer-b")):
                    remote = "peer-b" if side == "a" else "peer-a"
                    network.install_ice_peer_flow_observers(
                        endpoint, LAB_ICE_FIXED_QUIC_PORTS[side], LAB_ICE_FIXED_QUIC_PORTS[remote[-1]])
                topology["peer_flow_observer_setup"] = "exact_counter_only_forward_and_presnat"
                topology["peer_flow_observer_baseline"] = network.snapshot_ice_peer_flow_observers()
                topology["wan_egress_before_checks"] = network.snapshot_ice_nat62_egress_state()

        if args.check_start_order:
            ready_paths = {side: run_root / f"checks-ready-{side}.json" for side in ("a", "b")}
            readiness_deadline = time.monotonic() + min(max(args.timeout - 5, 3), 8)
            while time.monotonic() < readiness_deadline:
                if any(process.poll() is not None for process in processes.values()):
                    raise LabError("ICE worker exited before the pre-check rendezvous", "ice_worker_before_check_barrier")
                ready = True
                for path in ready_paths.values():
                    try:
                        if (not path.is_file() or path.is_symlink() or path.stat().st_size > 1024
                                or json.loads(path.read_text(encoding="ascii")).get("Ready") is not True):
                            ready = False
                            break
                    except (OSError, UnicodeError, json.JSONDecodeError):
                        ready = False
                        break
                if ready:
                    break
                time.sleep(0.01)
            else:
                raise LabError("ICE workers did not reach the pre-check rendezvous", "ice_check_barrier_timeout")
            release = {"ready": True, "first_side": args.check_start_order.removesuffix("-first"),
                       "offset_delay_ms": 200 if args.check_start_order != "simultaneous" else 0}
            if args.check_start_order == "simultaneous":
                release["first_side"] = ""
            release_path = run_root / "checks-release.json"
            fd = os.open(release_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            try:
                os.write(fd, json.dumps(release, separators=(",", ":")).encode("ascii"))
            finally:
                os.close(fd)
            topology["pre_check_rendezvous"] = "both_workers_ready_before_release"
            topology["directed_check_start_order"] = args.check_start_order
            topology["directed_check_start_offset_ms"] = release["offset_delay_ms"]

        deadline = time.monotonic() + args.timeout
        timed_out = False
        for process in processes.values():
            remaining = max(0.1, deadline - time.monotonic())
            try:
                process.wait(timeout=remaining)
            except subprocess.TimeoutExpired:
                timed_out = True
                break
        if timed_out:
            for process in processes.values():
                if process.poll() is None:
                    process.send_signal(signal.SIGTERM)
            for process in processes.values():
                if process.poll() is None:
                    try:
                        process.wait(timeout=2)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait(timeout=2)
            process_status = "TIMEOUT"
        for log in logs:
            log.flush()

        for side in ("a", "b"):
            result_path = run_root / f"result-{side}.json"
            if result_path.is_file() and not result_path.is_symlink() and result_path.stat().st_size <= 16 * 1024:
                try:
                    value = json.loads(result_path.read_text(encoding="ascii"))
                    if isinstance(value, dict):
                        results[side] = value
                except (OSError, UnicodeError, json.JSONDecodeError):
                    pass
        if args.retain_pcaps_to:
            topology["peer_flow_observer_after_checks"] = network.snapshot_ice_peer_flow_observers()
            topology["wan_egress_after_checks"] = network.snapshot_ice_nat62_egress_state()
        if args.pre_ice_stun:
            precheck: dict[str, Any] = {"status": "PASS", "by_side": {},
                                        "raw_mapping_data_retained": False}
            for side in ("a", "b"):
                path = run_root / f"precheck-stun-{side}.json"
                try:
                    if (not path.is_file() or path.is_symlink() or path.stat().st_uid != os.geteuid()
                            or path.stat().st_size > 1024):
                        raise ValueError
                    value = json.loads(path.read_text(encoding="ascii"))
                    success = value.get("ProbeSucceeded") is True
                    matches = value.get("MappedPortMatchesSharedQUICSocket") is True
                    precheck["by_side"][side] = {
                        "probe_succeeded": success,
                        "mapped_port_matches_shared_socket": matches,
                    }
                    if not success or not matches:
                        precheck["status"] = "INCONCLUSIVE"
                except (OSError, UnicodeError, ValueError, json.JSONDecodeError):
                    precheck["status"] = "INCONCLUSIVE"
                    precheck["by_side"][side] = {"probe_succeeded": False,
                                                 "mapped_port_matches_shared_socket": False}
            topology["pre_ice_stun_exchange"] = precheck
        if process_status != "TIMEOUT":
            if len(results) != 2:
                process_status = "INCONCLUSIVE"
            elif all(item.get("status") == "PASS" for item in results.values()):
                process_status = "PASS"
            elif any(item.get("status") == "INCONCLUSIVE" for item in results.values()):
                process_status = "INCONCLUSIVE"
            else:
                process_status = "FAIL"

        candidate_ports = {
            side: int(item.get("local_candidates", {}).get("srflx_port", 0))
            for side, item in results.items()
            if isinstance(item.get("local_candidates"), dict)
            and int(item["local_candidates"].get("srflx_port", 0)) in range(1, 65536)
        }
        conntrack = (network.capture_conntrack_summaries(observed_candidate_ports=candidate_ports,
                                                         peer_candidate_ports=candidate_ports)
                     if network.nat_routers else {"status": "NOT_APPLICABLE"})
        capture_result = network.stop_packet_captures(observed_candidate_ports=candidate_ports,
                                                      peer_candidate_ports=candidate_ports,
                                                      include_first_ice_order=bool(args.check_start_order),
                                                      retain_pcap_dir=retain_pcap_dir)
        if retain_pcap_dir is not None:
            capture_result["task_local_pcaps_retained"] = sum(
                1 for path in retain_pcap_dir.glob("*.pcap") if path.is_file() and not path.is_symlink())
        if args.check_start_order:
            capture_result["first_peer_binding_request_order"] = _first_peer_binding_request_order(
                capture_result.get("captures", []))
        if args.mapping_profile == "destination-port-mismatch":
            mapping_evidence = network.snapshot_ice_mapping_mismatch()
            mismatch_by_side = {
                side: any(item.get("side", "").casefold() == side
                          and item.get("peer_candidate_mapping_tuples", 0) > 0
                          and item.get("peer_candidate_mapping_port_mismatches", 0)
                          == item.get("peer_candidate_mapping_tuples", 0)
                          for item in conntrack.get("routers", []))
                for side in ("a", "b")
            }
            mapping_evidence["peer_check_source_port_mismatch_verified_by_conntrack"] = mismatch_by_side
            if not all(mismatch_by_side.values()):
                mapping_evidence["status"] = "INCONCLUSIVE"
        if process_status == "PASS" and args.mapping_profile == "destination-port-mismatch" and mapping_evidence.get("status") != "PASS":
            process_status = "INCONCLUSIVE"
        if args.mapping_profile == "stable-port-preserving":
            mapping_evidence = network.snapshot_ice_stable_mapping()
            matches_by_side = {
                side: any(item.get("side", "").casefold() == side
                          and item.get("peer_candidate_mapping_tuples", 0) > 0
                          and item.get("peer_candidate_mapping_port_matches", 0)
                          == item.get("peer_candidate_mapping_tuples", 0)
                          for item in conntrack.get("routers", []))
                for side in ("a", "b")
            }
            mapping_evidence["candidate_port_preservation_verified_by_conntrack"] = matches_by_side
            if not all(matches_by_side.values()):
                mapping_evidence["status"] = "INCONCLUSIVE"
            if process_status == "PASS" and mapping_evidence.get("status") != "PASS":
                process_status = "INCONCLUSIVE"
        if args.mapping_profile in transparent_profiles:
            mapping_evidence = _transparent_udp_reference_evidence(
                network, stable_eim_status_paths, candidate_ports, capture_result,
                mapping_by_side=mapping_by_side, filtering_by_side=filtering_by_side)
            if args.block_peer_quic:
                topology["peer_quic_filter_evidence"] = _peer_quic_filter_summary(
                    network, stable_eim_status_paths)
            if process_status == "PASS" and mapping_evidence.get("status") not in {"PASS", "NOT_APPLICABLE"}:
                process_status = "INCONCLUSIVE"
    except (LabError, OSError, subprocess.SubprocessError, ValueError) as exc:
        code = exc.code if isinstance(exc, LabError) else type(exc).__name__.casefold()
        process_status = UNSUPPORTED if code.startswith("unsupported") else "INCONCLUSIVE"
        topology = {"setup_status": process_status, "reason_code": code}
        if code == "dynamic_ice_gather_failed":
            topology["worker_diagnostics"] = _sanitized_ice_worker_diagnostics(run_root, processes)
            if network and retain_pcap_dir is not None and network.packet_captures:
                capture_result = network.stop_packet_captures(retain_pcap_dir=retain_pcap_dir)
                capture_result["task_local_pcaps_retained"] = sum(
                    1 for path in retain_pcap_dir.glob("*.pcap") if path.is_file() and not path.is_symlink())
    finally:
        for log in logs:
            try:
                log.close()
            except OSError:
                pass
        cleanup_pass = network.cleanup() if network else True
        shutil.rmtree(run_root, ignore_errors=True)
        if retain_pcap_dir is not None and retain_pcap_dir.is_dir() and not any(retain_pcap_dir.iterdir()):
            retain_pcap_dir.rmdir()
    if not cleanup_pass:
        process_status = "FAIL"
    sanitized_peers = {}
    for side, item in results.items():
        candidates = item.get("local_candidates", {})
        dispatcher = item.get("dispatcher", {})
        if args.engine == "webrtc-datachannel":
            sanitized_peers[side] = {
                "status": item.get("status", "INCONCLUSIVE"),
                "failure": item.get("failure", "unknown"),
                "experiment": item.get("experiment", "unknown"),
                "signed_invite_accept_verified": bool(item.get("signed_invite_accept_verified")),
                "peer_identity_verified": bool(item.get("peer_identity_verified")),
                "session_proof_verified": bool(item.get("session_proof_verified")),
                "data_channel_connected": bool(item.get("data_channel_connected")),
                "direct_candidate_pair": bool(item.get("direct_candidate_pair")),
                "nomination_confirmed": bool(item.get("nomination_confirmed")),
                "local_pair_address_matches_fixture": bool(item.get("local_pair_address_matches_fixture")),
                "remote_pair_address_matches_fixture": bool(item.get("remote_pair_address_matches_fixture")),
                "candidate_pair_types": item.get("candidate_pair_types", []),
                "candidate_counts": {key: int(candidates.get(key, 0))
                                     for key in ("total", "host", "srflx", "prflx", "relay")},
                "elapsed_ms": int(item.get("elapsed_ms", 0)),
            }
            continue
        sanitized_peers[side] = {
            "status": item.get("status", "INCONCLUSIVE"),
            "failure": item.get("failure", "unknown"),
            "shared_quic_socket": bool(item.get("shared_quic_socket")),
            "candidate_counts": {key: int(candidates.get(key, 0)) for key in ("total", "host", "srflx", "prflx", "relay")},
            "nominated_types": [item.get("nominated_local_type", ""), item.get("nominated_remote_type", "")],
            "selected_candidate_addresses_validated": bool(item.get("local_candidate_address_matches_expected"))
                                                     and bool(item.get("remote_candidate_address_matches_allowlist")),
            "role": item.get("role", "unknown"),
            "gather_elapsed_ms": int(item.get("gather_elapsed_ms", 0)),
            "check_start_after_gather_ms": int(item.get("check_start_after_gather_ms", 0)),
            "check_elapsed_ms": int(item.get("check_elapsed_ms", 0)),
            "dispatcher_counters": dispatcher if isinstance(dispatcher, dict) else {},
        }
    result = {
        "status": process_status,
        "scope": scope,
        "topology": topology,
        "peer_results": sanitized_peers,
        "packet_evidence": capture_result,
        "conntrack_evidence": conntrack,
        "mapping_evidence": mapping_evidence,
        "cleanup": "PASS" if cleanup_pass else "FAIL",
        "external_network_access": False,
        "host_network_namespace_modified": False,
        "resources": resources,
    }
    _print(result)
    return 0 if process_status in {"PASS", "INCONCLUSIVE", UNSUPPORTED} else 1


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
    run.add_argument("--invite-protocol", choices=("v3", "v4", "v5", "v6", "v7"), default="v3",
                     help="use an existing Invite protocol; v7 uses the standard current production `invite` flow")
    run.add_argument("--mapping-profile", choices=("kernel-napt-approx", "stable-port-preserving",
                                                   "stable-eim-apdf-reference", "transparent-udp-reference"),
                     default="kernel-napt-approx",
                     help="test-only NAT model; transparent-udp-reference selects independent per-side mapping/filtering models")
    run.add_argument("--block-peer-quic", action="store_true",
                     help="test-only transparent-NAT policy: drop peer UDP packets with the QUIC fixed bit")
    for side in ("a", "b"):
        run.add_argument(f"--nat-{side}-mapping", choices=("endpoint-independent", "address-dependent",
                                                            "address-port-dependent"),
                         default="endpoint-independent")
        run.add_argument(f"--nat-{side}-filtering", choices=("endpoint-independent", "address-dependent",
                                                              "address-port-dependent"),
                         default="address-port-dependent")
    run.add_argument("--fixed-listener-ports", action="store_true",
                     help="bind local QUIC UDP ports 41101/41102; EIM/APDF independently allocates external ports")
    run.add_argument("--fixed-listener-ports-after-observation", action="store_true",
                     help="NAT.6.2 exact timing: fixed QUIC listener ports; install port-preserving egress SNAT after STUN observation")
    run.add_argument("--v5-check-start-barrier", action="store_true",
                     help="lab-only diagnostic: release both v5/v6 ICE workers after both signed candidate exchanges")
    run.add_argument("--predictive-method", choices=("none", "n_plus_1", "evm", "psm"), default="none",
                     help="test-only Invite v6 prediction model; requires the isolated independent-observer fixture")
    run.add_argument("--predictive-observer-drop-ports", type=_parse_predictive_observer_drop_ports,
                     default=(), help="isolated v6 control: drop replies on 1..2 observer ports after receiving Binding requests")
    run.add_argument("--predictive-side", choices=("a", "b", "both"), default="both",
                     help="NAT side(s) whose APDM peer mapping may receive a signed unverified prediction")
    run.add_argument("--delay-ms", type=int, default=0)
    run.add_argument("--stun-observer-placement", choices=("peer-ip", "independent-ip", "none"),
                     default="peer-ip",
                     help="place the isolated STUN observer at the opposite target, a separate IX IP, or disable it")
    run.add_argument("--mapping-lifetime-ms", type=int, default=120000,
                     help="transparent test-only NAT mapping idle lifetime, 50..3600000 ms")
    run.add_argument("--invite-accept-delay-ms", type=int, default=0,
                     help="test-only wait after Invite v5 creation and before Accept, 0..10000 ms")
    run.add_argument("--invite-accept-delay-seconds", type=int, default=0,
                     help="test-only delay after default Invite v7 creation, maximum 5280 seconds")
    run.add_argument("--nat-inspector-record", action="store_true",
                     help="record and analyze bounded per-Core NAT Inspector bundles")
    run.add_argument("--pcp-gateway-mode", choices=("disabled", "supported", "unsupported"),
                     default="disabled",
                     help="test-only isolated PCP gateway fixture; supported mode enables Core port mapping")
    run.add_argument("--pcp-gateway-side", choices=("a", "b", "both"), default="both",
                     help="participant side(s) receiving the task-owned PCP gateway")
    run.add_argument("--pcp-gateway-layer", choices=("edge", "inner"), default="edge",
                     help="PCP mapping layer; inner is restricted to a two-layer task NAT and reports its private upstream mapping")
    run.add_argument("--loss-percent", type=float, default=0.0)
    run.add_argument("--coordinator-relay", action="store_true",
                     help="run a three-Core NAT-NAT Relay case or public-public direct coordinator control")
    run.add_argument("--require-private-autonat", action="store_true",
                     help="require B's fresh production AutoNAT-v1 private state before signing a v7 Relay Invite")
    run.add_argument("--relay-invite-without-reservation-wait", action="store_true",
                     help="lab diagnostic: exercise ordinary v7 Invite immediately after helper role, without the runner waiting for AutoRelay reservation")
    run.add_argument("--coordinator-direct-control", action="store_true",
                     help="for NAT-NAT with --coordinator-relay, require Direct target paths and no participant Relay reservations")
    run.add_argument("--coordinator-remove-before-recovery", action="store_true",
                     help="after target Direct, stop coordinator and test warm reconnect on retained NAT state")
    run.add_argument("--wss-relay", action="store_true",
                     help="use an automatic Peer-ID-bound WSS coordinator and block peer-to-peer TCP/UDP")
    run.add_argument("--direction", choices=("a-to-b", "b-to-a"),
                     help="run only the requested Interactive Invite initiator direction in a fresh topology")
    run.add_argument("--invite-pinning", choices=("pinned", "unpinned"), default=None,
                     help="v3-only identity policy for a direction-specific run (default: pinned)")
    run.add_argument("--core-start-order", choices=("a-first", "b-first"), default="a-first",
                     help="start order for direction-specific Core experiments")
    run.add_argument("--warm-recovery", action="store_true",
                     help="retain two live Cores after v3, block task-namespace UDP, and observe Recovery")
    run.add_argument("--warm-recovery-cycles", type=int, default=1,
                     help="repeat controlled disconnect/Recovery up to three times in one v7 session")
    run.add_argument("--session-hold-seconds", type=int, default=0,
                     help="hold an authenticated default-v7 session for at most 1500 seconds")
    run.add_argument("--warm-generation-change", action="store_true",
                     help="also change the network generation before the UDP block and Recovery")
    run.add_argument("--warm-fast-path", action="store_true",
                     help="after v7 Direct Genesis, run a second Invite session over the authenticated channel")
    run.add_argument("--warm-fast-path-delay-ms", type=int, default=0,
                     help="bounded diagnostic interval after Direct Genesis before the warm Fast Path session")
    run.add_argument("--capture-packets", action="store_true",
                     help="capture bounded packet metadata on task-owned NAT router interfaces")
    run.add_argument("--tcp-only", action="store_true",
                     help="two-Core Invite v3 run with TCP-only listeners and no UDP socket")
    run.add_argument("--keep-artifacts", action="store_true",
                     help="retain this task-owned run directory for diagnosis; remove it manually after review")
    ice_run = sub.add_parser("ice-engine-run", help="run the isolated shared-socket ICE engine or signed Pion WebRTC PoC")
    ice_run.add_argument("--test-binary", required=True,
                         help="task-owned executable produced by go test -c ./internal/node")
    ice_run.add_argument("--engine", choices=("shared-socket-ice", "webrtc-datachannel"), default="shared-socket-ice",
                         help="bounded test-only experiment; WebRTC mode does not create a libp2p/Core connection")
    ice_run.add_argument("--topology", choices=("public-public", "nat-public", "public-nat", "nat-nat"), required=True)
    ice_run.add_argument("--mapping-profile", choices=("kernel-napt-approx", "stable-port-preserving",
                                                         "destination-port-mismatch",
                                                         "stable-eim-apdf-reference", "transparent-udp-reference"),
                         default="kernel-napt-approx")
    ice_run.add_argument("--block-peer-quic", action="store_true",
                         help="test-only transparent-NAT policy: drop peer UDP packets with the QUIC fixed bit")
    for side in ("a", "b"):
        ice_run.add_argument(f"--nat-{side}-mapping", choices=("endpoint-independent", "address-dependent",
                                                                "address-port-dependent"),
                             default="endpoint-independent")
        ice_run.add_argument(f"--nat-{side}-filtering", choices=("endpoint-independent", "address-dependent",
                                                                  "address-port-dependent"),
                             default="address-port-dependent")
    ice_run.add_argument("--controlling-side", choices=("a", "b"), default="a")
    ice_run.add_argument("--seed", type=int, default=1)
    ice_run.add_argument("--delay-ms", type=int, default=0)
    ice_run.add_argument("--loss-percent", type=float, default=0.0)
    ice_run.add_argument("--timeout", type=int, default=35,
                         help="whole-run timeout in seconds, 10..40")
    ice_run.add_argument("--dynamic-listeners", action="store_true",
                         help="bind UDP/0 listeners; stable EIM/APDF maps automatically on its first outbound datagram")
    ice_run.add_argument("--mapping-after-gather", action="store_true",
                         help="keep fixed test listener ports but defer exact egress SNAT until both shared-socket STUN gathers")
    ice_run.add_argument("--pre-ice-stun", action="store_true",
                         help="test-only: add the Core-like PRNL STUN observation before ICE gathering")
    ice_run.add_argument("--responder-first", action="store_true",
                         help="test-only: start controlled ICE checks before releasing the controlling peer")
    ice_run.add_argument("--check-start-order", choices=("simultaneous", "a-first", "b-first"),
                         help="test-only: rendezvous both ICE workers, then release simultaneously or with one fixed 200 ms side offset")
    ice_run.add_argument("--retain-pcaps-to", help="test-only: retain router PCAPs only in a new private task-owned /var/tmp directory")
    udp_repro = sub.add_parser("udp-nat-repro",
                               help="run bounded plain-UDP timing controls in fresh isolated NAT namespaces")
    udp_repro.add_argument("--seed", type=int, default=20261223,
                           help="reuse one topology seed while rebuilding fresh NAT state for each sequence")
    eim_udp = sub.add_parser("stable-eim-udp-check",
                             help="validate the isolated transparent EIM/APDF reference with ordinary UDP")
    eim_udp.add_argument("--seed", type=int, default=20261223)
    transparent_udp = sub.add_parser(
        "transparent-udp-check",
        help="calibrate all transparent TUN mapping dimensions with ordinary isolated STUN UDP")
    transparent_udp.add_argument("--seed", type=int, default=20261223)
    ice_run.add_argument("--fixed-listener-ports", action="store_true",
                         help="bind ICE test sockets to local UDP ports 41101/41102 (EIM still selects external ports)")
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
    if args.command == "udp-nat-repro":
        if args.seed < 0 or args.seed > 2**63 - 1:
            parser.error("seed must be between 0 and 2^63-1")
        if not os.environ.get("PRNL_LAB_INNER"):
            _reexec_isolated([args.command, *sys.argv[2:]])
        result = run_udp_nat_reproducer(seed=args.seed)
        _print(result)
        return 0 if result.get("status") == "COMPLETED" else 1
    if args.command == "stable-eim-udp-check":
        if args.seed < 0 or args.seed > 2**63 - 1:
            parser.error("seed must be between 0 and 2^63-1")
        if not os.environ.get("PRNL_LAB_INNER"):
            _reexec_isolated([args.command, *sys.argv[2:]])
        result = run_stable_eim_udp_reference(seed=args.seed)
        _print(result)
        return 0 if result.get("status") in {"PASS", "UNSUPPORTED", "NOT_RUN"} else 1
    if args.command == "transparent-udp-check":
        if args.seed < 0 or args.seed > 2**63 - 1:
            parser.error("seed must be between 0 and 2^63-1")
        if not os.environ.get("PRNL_LAB_INNER"):
            _reexec_isolated([args.command, *sys.argv[2:]])
        result = run_transparent_udp_mapping_calibration(seed=args.seed)
        _print(result)
        return 0 if result.get("status") in {"PASS", "UNSUPPORTED", "NOT_RUN"} else 1
    if args.delay_ms < 0 or args.delay_ms > 2000 or args.loss_percent < 0 or args.loss_percent > 50:
        parser.error("delay must be 0..2000 ms and loss must be 0..50 percent")
    if args.seed < 0 or args.seed > 2**63 - 1:
        parser.error("seed must be between 0 and 2^63-1")
    if args.command == "ice-engine-run":
        mapping_by_side = {"a": args.nat_a_mapping, "b": args.nat_b_mapping}
        filtering_by_side = {"a": args.nat_a_filtering, "b": args.nat_b_filtering}
        custom_models = (mapping_by_side != {"a": "endpoint-independent", "b": "endpoint-independent"}
                         or filtering_by_side != {"a": "address-port-dependent", "b": "address-port-dependent"})
        if custom_models and args.mapping_profile != "transparent-udp-reference":
            parser.error("per-side NAT models require --mapping-profile transparent-udp-reference")
        if args.block_peer_quic and (args.topology != "nat-nat"
                                     or args.mapping_profile != "transparent-udp-reference"):
            parser.error("peer QUIC filtering requires the isolated transparent NAT-NAT model")
        if args.timeout < 10 or args.timeout > 40:
            parser.error("ICE engine run timeout must be 10..40 seconds")
        if args.fixed_listener_ports and (args.topology != "nat-nat"
                                          or args.mapping_profile not in {"stable-port-preserving",
                                                                          "stable-eim-apdf-reference",
                                                                          "transparent-udp-reference"}
                                          or args.dynamic_listeners or args.mapping_after_gather):
            parser.error("fixed ICE listener ports require a supported stable NAT-NAT model")
        if args.pre_ice_stun and (not (args.mapping_after_gather or args.fixed_listener_ports)
                                  or args.dynamic_listeners
                                  or args.mapping_profile != "stable-port-preserving"):
            parser.error("pre-ICE STUN isolation requires stable mapping with fixed listener ports")
        if args.responder_first and (not args.mapping_after_gather or args.dynamic_listeners
                                     or args.mapping_profile != "stable-port-preserving"):
            parser.error("responder-first ordering requires fixed listeners and stable mapping-after-gather")
        if args.check_start_order and (not (args.mapping_after_gather or args.fixed_listener_ports)
                                       or args.dynamic_listeners or args.mapping_profile != "stable-port-preserving"
                                       or args.responder_first or args.pre_ice_stun):
            parser.error("controlled check-start ordering requires fixed stable mapping and no responder-first mode")
        if args.retain_pcaps_to and (args.check_start_order != "a-first"
                                     or not (args.mapping_after_gather or args.fixed_listener_ports)
                                     or args.dynamic_listeners or args.mapping_profile != "stable-port-preserving"):
            parser.error("PCAP retention is restricted to the bounded A-first stable-mapping diagnostic")
        if args.mapping_profile in {"destination-port-mismatch", "stable-port-preserving",
                                    "stable-eim-apdf-reference", "transparent-udp-reference"} and args.topology != "nat-nat":
            parser.error("stable and destination-dependent mapping profiles require nat-nat")
        if args.mapping_after_gather and args.mapping_profile != "stable-port-preserving":
            parser.error("post-gather mapping is specific to the port-preserving control fixture")
        if args.dynamic_listeners and args.mapping_profile not in {"stable-port-preserving",
                                                                   "stable-eim-apdf-reference",
                                                                   "transparent-udp-reference"}:
            parser.error("dynamic ICE listeners require a validated NAT-NAT mapping fixture")
        if args.mapping_profile == "stable-eim-apdf-reference" and (
                args.mapping_after_gather or args.pre_ice_stun or args.responder_first or args.retain_pcaps_to):
            parser.error("stable EIM/APDF uses its shared socket mapping automatically and cannot use legacy mapping hooks")
        if not os.environ.get("PRNL_LAB_INNER"):
            _reexec_isolated([args.command, *sys.argv[2:]])
        return _isolated_ice_engine_run(args)
    if args.command == "run" and (args.connect_timeout < 5 or args.connect_timeout > 120):
        parser.error("connect-timeout must be 5..120 seconds")
    if args.command == "run":
        if not 50 <= args.mapping_lifetime_ms <= 3600000:
            parser.error("mapping-lifetime-ms must be 50..3600000")
        if args.mapping_lifetime_ms != 120000 and args.mapping_profile != "transparent-udp-reference":
            parser.error("mapping-lifetime-ms is supported only by transparent-udp-reference")
        if not 0 <= args.invite_accept_delay_ms <= 10000:
            parser.error("invite-accept-delay-ms must be 0..10000")
        if args.invite_accept_delay_ms and args.invite_protocol != "v5":
            parser.error("invite-accept-delay-ms is available only for Invite v5")
        if (not 0 <= args.invite_accept_delay_seconds <= 5280
                or (args.invite_accept_delay_seconds and (
                    args.invite_protocol != "v7" or args.invite_accept_delay_ms
                    or args.coordinator_relay or args.wss_relay))):
            parser.error("invite-accept-delay-seconds must be 0..5280 and is available only for isolated no-coordinator Invite v7")
        if args.stun_observer_placement == "independent-ip" and not _valid_independent_stun_observer_fixture(
                topology=args.topology, invite_protocol=args.invite_protocol,
                mapping_profile=args.mapping_profile, capture_packets=args.capture_packets,
                coordinator_relay=args.coordinator_relay, wss_relay=args.wss_relay):
            parser.error("independent STUN observer requires captured two-Core NAT-NAT Invite v3/v5/v6/v7 with the transparent reference")
        if args.stun_observer_placement == "none" and (
                args.topology not in {"nat-nat", "nat-public", "public-nat",
                                      "nat-nat-single-double", "nat-nat-double-single",
                                      "nat-nat-double-double"}
                or args.invite_protocol not in {"v5", "v7"}
                or args.mapping_profile not in {"transparent-udp-reference", "kernel-napt-approx"}
                or not args.capture_packets
                or (args.invite_protocol == "v5" and (args.coordinator_relay or args.wss_relay))):
            parser.error("observer-free run requires captured NAT-NAT, NAT-Public, or Public-NAT Invite v5/v7 with a supported mapping profile")
        if args.invite_accept_delay_ms and (
                args.topology != "nat-nat" or args.mapping_profile != "transparent-udp-reference"
                or args.coordinator_relay or args.wss_relay or not args.capture_packets):
            parser.error("delayed Invite v5 requires captured two-Core NAT-NAT transparent-reference mode")
        mapping_by_side = {"a": args.nat_a_mapping, "b": args.nat_b_mapping}
        filtering_by_side = {"a": args.nat_a_filtering, "b": args.nat_b_filtering}
        custom_models = (mapping_by_side != {"a": "endpoint-independent", "b": "endpoint-independent"}
                         or filtering_by_side != {"a": "address-port-dependent", "b": "address-port-dependent"})
        if custom_models and args.mapping_profile != "transparent-udp-reference":
            parser.error("per-side NAT models require --mapping-profile transparent-udp-reference")
        if args.block_peer_quic and (args.topology != "nat-nat"
                                     or args.mapping_profile != "transparent-udp-reference"
                                     or args.invite_protocol not in {"v5", "v6", "v7"}
                                     or args.coordinator_relay or args.wss_relay or not args.capture_packets):
            parser.error("peer QUIC filtering requires captured two-Core direct-only transparent NAT-NAT mode")
        if args.pcp_gateway_mode != "disabled" and (
                args.topology not in {"nat-nat", "nat-public", "public-nat",
                                      "nat-nat-single-double", "nat-nat-double-single",
                                      "nat-nat-double-double"}
                or args.invite_protocol not in {"v5", "v7"}
                or args.mapping_profile != "kernel-napt-approx" or args.stun_observer_placement != "none"
                or not args.capture_packets or args.coordinator_relay or args.wss_relay or args.tcp_only
                or args.fixed_listener_ports or args.fixed_listener_ports_after_observation):
            parser.error("PCP gateway fixture requires cold two-Core kernel-NAPT Invite v5/v7, a supported single/nested NAT topology, no STUN/Relay, dynamic listeners, and packet capture")
        if args.pcp_gateway_mode != "disabled":
            topology = TOPOLOGIES[args.topology]
            layers_by_side = {"a": topology.nat_layers_a, "b": topology.nat_layers_b}
            selected_sides = (tuple(side for side, layers in layers_by_side.items() if layers > 0)
                              if args.pcp_gateway_side == "both" else (args.pcp_gateway_side,))
            if any(layers_by_side[side] == 0 for side in selected_sides):
                parser.error("PCP gateway side must identify a participant behind a task-owned NAT")
            required_layers = 2 if args.pcp_gateway_layer == "inner" else 1
            if any(layers_by_side[side] != required_layers for side in selected_sides):
                parser.error("selected PCP gateway layer must match each selected participant's validated NAT depth")
        elif args.pcp_gateway_side != "both" or args.pcp_gateway_layer != "edge":
            parser.error("PCP gateway side/layer controls require --pcp-gateway-mode")
    if args.command == "run" and args.mapping_profile == "stable-port-preserving" and (
            args.topology != "nat-nat" or args.invite_protocol not in {"v4", "v5"}
            or not args.capture_packets or args.coordinator_relay or args.wss_relay
            or args.tcp_only or TOPOLOGIES[args.topology].static_port_forward_side):
        parser.error("stable-port-preserving requires cold two-Core nat-nat Invite v4/v5, packet capture, no Relay, and no static forward")
    if args.command == "run" and args.mapping_profile == "stable-eim-apdf-reference" and (
            args.topology != "nat-nat" or args.invite_protocol != "v5"
            or not args.capture_packets or args.coordinator_relay or args.wss_relay
            or args.tcp_only or args.fixed_listener_ports_after_observation
            or TOPOLOGIES[args.topology].static_port_forward_side):
        parser.error("stable-eim-apdf-reference requires cold NAT-NAT Invite v5, packet capture, no coordinator/Relay, and no static forward")
    if args.command == "run" and args.mapping_profile == "transparent-udp-reference" and (
            args.topology != "nat-nat" or args.invite_protocol not in {"v4", "v5", "v6", "v7"}
            or not args.capture_packets or args.wss_relay or args.tcp_only
            or args.fixed_listener_ports_after_observation
            or TOPOLOGIES[args.topology].static_port_forward_side):
        parser.error("transparent-udp-reference requires cold NAT-NAT Invite v4/v5/v6/v7, packet capture, no WSS/TCP-only, and no static forward")
    if args.command == "run" and args.fixed_listener_ports and (
            args.mapping_profile not in {"stable-port-preserving", "stable-eim-apdf-reference",
                                         "transparent-udp-reference"}
            or args.topology != "nat-nat"
            or args.invite_protocol not in {"v4", "v5"} or not args.capture_packets
            or args.coordinator_relay or args.wss_relay or args.tcp_only
            or TOPOLOGIES[args.topology].static_port_forward_side):
        parser.error("fixed listener control requires a supported cold NAT-NAT v4/v5 mapping profile, packet capture, no Relay, and no port-forward")
    if args.command == "run" and args.fixed_listener_ports_after_observation and (
            args.fixed_listener_ports or args.mapping_profile != "stable-port-preserving"
            or args.topology != "nat-nat" or args.invite_protocol not in {"v4", "v5"}
            or not args.capture_packets or args.coordinator_relay or args.wss_relay or args.tcp_only
            or TOPOLOGIES[args.topology].static_port_forward_side):
        parser.error("post-observation fixed listeners require cold stable-mapping NAT-NAT v4/v5, packet capture, no Relay, and no port-forward")
    if args.command == "run" and args.v5_check_start_barrier and args.invite_protocol == "v5" and (
            not args.fixed_listener_ports_after_observation
            or args.mapping_profile != "stable-port-preserving" or args.topology != "nat-nat"
            or not args.capture_packets or args.coordinator_relay or args.wss_relay or args.tcp_only
            or TOPOLOGIES[args.topology].static_port_forward_side):
        parser.error("v5 check barrier is limited to the fixed-listener post-observation stable NAT-NAT fixture")
    if args.command == "run" and args.v5_check_start_barrier and args.invite_protocol not in {"v5", "v6"}:
        parser.error("the paired ICE check barrier is available only for the test-only v5/v6 paths")
    if args.command == "run" and args.coordinator_direct_control and (
            not args.coordinator_relay or args.topology != "nat-nat"):
        parser.error("--coordinator-direct-control requires --coordinator-relay on nat-nat")
    if args.command == "run" and args.require_private_autonat and (
            args.topology != "nat-nat" or not args.coordinator_relay or args.invite_protocol != "v7"
            or not args.wss_relay or args.direction != "b-to-a" or not args.capture_packets
            or not args.nat_inspector_record):
        parser.error("--require-private-autonat requires recorded v7 B-to-A NAT-NAT with WSS Relay and packet capture")
    if args.command == "run" and args.relay_invite_without_reservation_wait and (
            args.topology != "nat-nat" or not args.coordinator_relay or args.invite_protocol != "v7"
            or not args.wss_relay or not args.direction or not args.nat_inspector_record
            or not args.capture_packets or args.coordinator_direct_control):
        parser.error("--relay-invite-without-reservation-wait requires one recorded directional v7 NAT-NAT WSS Relay run")
    if args.command == "run" and args.coordinator_remove_before_recovery and (
            args.topology != "nat-nat" or not args.coordinator_relay or not args.coordinator_direct_control
            or args.invite_protocol not in {"v4", "v5", "v7"} or args.wss_relay):
        parser.error("--coordinator-remove-before-recovery requires v4/v5/v7 NAT-NAT direct-control coordinator mode")
    if args.command == "run" and args.coordinator_direct_control and args.wss_relay:
        parser.error("--coordinator-direct-control cannot be combined with the WSS Relay target-path scenario")
    if args.command == "run" and args.warm_recovery and (
            args.coordinator_relay or not args.direction or args.topology == "no-route"):
        parser.error("--warm-recovery requires a two-Core supported topology and explicit --direction")
    if args.command == "run" and (not 1 <= args.warm_recovery_cycles <= 3
                                   or (args.warm_recovery_cycles > 1
                                       and (not args.warm_recovery or args.invite_protocol != "v7"))):
        parser.error("--warm-recovery-cycles must be 1..3 and requires current-v7 --warm-recovery")
    if args.command == "run" and (not 0 <= args.session_hold_seconds <= 1500
                                   or (args.session_hold_seconds and (
                                       args.invite_protocol != "v7" or args.topology != "public-public"
                                       or args.direction != "a-to-b" or args.coordinator_relay
                                       or args.wss_relay or args.tcp_only or args.warm_recovery
                                       or args.warm_generation_change or args.warm_fast_path
                                       or args.invite_accept_delay_seconds or args.invite_accept_delay_ms
                                       or args.pcp_gateway_mode != "disabled"
                                       or not args.nat_inspector_record))):
        parser.error("--session-hold-seconds requires one recorded public/public default-v7 A-to-B run")
    if args.command == "run" and args.warm_generation_change and not args.warm_recovery:
        parser.error("--warm-generation-change requires --warm-recovery")
    if args.command == "run" and args.warm_fast_path and (
            args.invite_protocol != "v7" or not args.direction or args.coordinator_relay or args.wss_relay
            or args.tcp_only or args.pcp_gateway_mode != "disabled" or args.warm_recovery
            or args.warm_generation_change or args.invite_accept_delay_ms
            or args.invite_accept_delay_seconds or args.topology == "no-route"):
        parser.error("--warm-fast-path requires one isolated two-Core default-transport Invite v7 run")
    if args.command == "run" and (not 0 <= args.warm_fast_path_delay_ms <= 5000
                                   or (args.warm_fast_path_delay_ms and not args.warm_fast_path)):
        parser.error("--warm-fast-path-delay-ms must be 0..5000 and requires --warm-fast-path")
    if args.command == "run" and args.invite_protocol in {"v4", "v5", "v6"} and (
            args.warm_recovery or args.warm_generation_change):
        parser.error("the Invite v4/v5/v6 runner supports two-Core cold scenarios only")
    if args.command == "run" and args.invite_protocol == "v7" and args.warm_recovery and (
            args.coordinator_relay or args.wss_relay or args.tcp_only or args.pcp_gateway_mode != "disabled"):
        parser.error("Invite v7 warm Recovery requires the two-Core default transport fixture")
    if args.command == "run" and args.invite_protocol in {"v4", "v5", "v6", "v7"} and args.invite_pinning is not None:
        parser.error("--invite-pinning applies to v3; Invite v4/v5/v6/v7 is unpinned")
    if args.command == "run" and args.invite_protocol == "v6" and args.predictive_method != "none":
        selected = ("a", "b") if args.predictive_side == "both" else (args.predictive_side,)
        if (args.topology != "nat-nat" or args.mapping_profile != "transparent-udp-reference"
                or args.stun_observer_placement != "independent-ip" or not args.capture_packets
                or args.coordinator_relay or args.wss_relay or args.pcp_gateway_mode != "disabled"
                or args.tcp_only or args.fixed_listener_ports or args.fixed_listener_ports_after_observation
                or args.predictive_method not in {"n_plus_1", "evm", "psm"}
                or not args.v5_check_start_barrier or args.invite_pinning is not None
                or args.direction not in {"a-to-b", "b-to-a"}):
            parser.error("Invite v6 requires one isolated cold NAT-NAT direction, independent local observer, transparent NAT, packet capture, paired-check barrier, no Relay/port mapping/static path, and one bounded predictor")
        if any((args.nat_a_mapping if side == "a" else args.nat_b_mapping) != "address-port-dependent"
               for side in selected):
            parser.error("each predictive side must use the packet-validated address-port-dependent mapping model")
        if not 0 <= args.seed <= 2**63 - 1:
            parser.error("Invite v6 seed must be a non-negative signed 64-bit value")
    elif args.command == "run" and (args.predictive_method != "none" or args.predictive_side != "both"):
        parser.error("predictive method and side apply only to the isolated laboratory Invite v6 experiment")
    if args.command == "run" and args.predictive_observer_drop_ports and (
            args.invite_protocol != "v6" or args.predictive_method != "none"
            or args.topology != "nat-nat" or args.mapping_profile != "transparent-udp-reference"
            or args.stun_observer_placement != "independent-ip" or not args.capture_packets
            or args.coordinator_relay or args.wss_relay or args.pcp_gateway_mode != "disabled"
            or args.nat_a_mapping != "address-port-dependent"):
        parser.error("observer reply drops are restricted to standard-v6 EVM evidence on captured APDM NAT-NAT runs")
    if args.command == "run" and args.tcp_only and (args.invite_protocol != "v3" or args.coordinator_relay):
        parser.error("--tcp-only requires Invite v3 and cannot be combined with coordinator Relay")
    if args.command == "run" and args.topology == "udp-unavailable" and not args.coordinator_relay:
        parser.error("udp-unavailable requires the isolated coordinator/Relay fixture to preserve Relay UDP")
    if args.command == "run" and args.topology == "udp-unavailable" and not args.capture_packets:
        parser.error("udp-unavailable requires --capture-packets to verify target TCP traversal evidence")
    if args.command == "run" and args.wss_relay and (
            args.topology != "nat-nat" or not args.coordinator_relay or args.invite_protocol not in {"v4", "v5", "v7"}
            or args.tcp_only or not args.capture_packets):
        parser.error("--wss-relay requires nat-nat, --coordinator-relay, Invite v4/v5/v7, and --capture-packets")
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
