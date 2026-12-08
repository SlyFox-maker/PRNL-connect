"""Entry point for the isolated PRNL Virtual NAT Research Laboratory."""

from __future__ import annotations

import argparse
import hashlib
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
from pathlib import Path
from typing import Any

from lab.linux_backend import (
    LabError,
    NamespaceLab,
    preflight,
    resource_summary,
    verify_task_temp,
)
from lab.models import APPROXIMATED, SUPPORTED, TOPOLOGIES, UNSUPPORTED, capability_matrix, experiment_id


ROOT = Path(__file__).resolve().parents[1]
HARNESS = ROOT / "scripts" / "research_harness.py"
LAUNCHER = Path(__file__).with_name("core_launcher.py")
MAX_RESULT_BYTES = 8 * 1024 * 1024
MIN_AVAILABLE_MEMORY = 1024**3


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
    if resources["task_temp_free_bytes"] < 5 * 1024**3:
        return False, "less than 5 GiB free on /var/tmp", resources
    available = resources.get("memory_available_bytes")
    if available is not None and available < MIN_AVAILABLE_MEMORY:
        return False, "less than 1 GiB available RAM", resources
    return True, None, resources


def _safe_results_path(path: str) -> Path:
    result = Path(path).expanduser().resolve(strict=False)
    if result.exists() or result.is_symlink():
        raise LabError("results path already exists; refusing to overwrite it", "results_path_exists")
    if result.suffix.lower() != ".jsonl":
        raise LabError("results output must use the .jsonl suffix", "invalid_results_path")
    result.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    return result


def _write_profile_seed_map(lab: NamespaceLab, run_root: Path) -> Path:
    path = run_root / "core-namespaces.json"
    profiles: list[tuple[str, str]] = []
    for scenario in ("pinned", "unpinned"):
        profiles.extend(((f"v3-{scenario}-a", "peer-a"), (f"v3-{scenario}-b", "peer-b")))
    lab.namespace_map(path, profiles)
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
    final = next((item for item in reversed(records) if item.get("stage") == "local-v3"), None)
    auth = [item for item in records if str(item.get("stage", "")).endswith(".authentication")]
    chats = [item for item in records if str(item.get("stage", "")).endswith(".chat")]
    failures = [item for item in records if str(item.get("stage", "")).endswith(".failure")]
    cleanup = [item for item in records if str(item.get("stage", "")).startswith("cleanup.")]
    paths = []
    for item in auth:
        for key in ("path_a", "path_b"):
            path = item.get(key)
            if isinstance(path, dict):
                paths.append({"connection_type": path.get("connection_type", "unknown"),
                              "transport": path.get("transport", "unknown"),
                              "security_protocol": path.get("security_protocol", "unknown")})
    error_codes = []
    failure_categories = []
    failure_facts = []
    for failure in failures:
        value = failure.get("error")
        if isinstance(value, dict):
            error_codes.append(str(value.get("code", "unknown")))
            last_error = value.get("last_error")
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
    if final and final.get("status") == "PASS" and len(auth) == 2 and cleanup_pass:
        status = "PASS"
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
    return {
        "status": status,
        "interactive_v3_scenarios": len(auth),
        "authenticated_peer_and_session_proof": status == "PASS" and all(item.get("proof_complete") is True for item in auth),
        "session_proof": "PASS" if status == "PASS" and all(item.get("proof_complete") is True for item in auth)
        else "FAIL" if auth or failures else "NOT_RUN",
        "path_classification": connection,
        "transport": transport,
        "time_to_connection_ms": [item.get("connectivity_duration_ms") for item in auth],
        "attempt_count": "UNAVAILABLE_FROM_CURRENT_CORE_DIAGNOSTICS",
        "control_ping": status == "PASS" and all(
            item.get("control_synced_both_directions") is True
            and item.get("ping_both_directions") is True for item in auth
        ),
        "chat_bidirectional_acknowledged": status == "PASS" and len(chats) == 2 and all(
            item.get("bidirectional") is True and item.get("acknowledged") is True for item in chats
        ),
        "cleanup": "PASS" if cleanup_pass and final and final.get("config_root_removed_after_run") is True else "FAIL",
        "failure_codes": error_codes,
        "failure_facts": failure_facts,
        "coordinator_enabled_scenario": "NOT_RUN_NO_COORDINATOR_SERVICE",
        "relay_enabled_scenario": "NOT_RUN_NO_LOCAL_RELAY_SERVICE",
    }


def _harness_run(binary: Path, results: Path, commit: str, run_id: str,
                 namespace_map: Path, connect_timeout: int) -> tuple[list[dict[str, Any]], int]:
    command = [
        sys.executable, "-B", str(HARNESS), "local-v3",
        "--binary", str(binary), "--results", str(results),
        "--commit", commit, "--source-state", f"checkpoint:{commit}",
        "--connect-timeout", str(connect_timeout), "--core-mode", "lab",
        "--core-launcher", str(LAUNCHER), "--run-id", run_id,
    ]
    env = os.environ.copy()
    env["PRNL_LAB_NAMESPACE_MAP"] = str(namespace_map)
    env["GOMAXPROCS"] = "1"
    env["GOMEMLIMIT"] = "384MiB"
    process = subprocess.Popen(command, cwd=ROOT, env=env, stdin=subprocess.DEVNULL,
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                               start_new_session=True)
    try:
        process.wait(timeout=180)
    except KeyboardInterrupt:
        if process.poll() is None:
            process.send_signal(signal.SIGINT)
            try:
                process.wait(timeout=30)
            except subprocess.TimeoutExpired:
                process.terminate()
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)
        raise
    except subprocess.TimeoutExpired:
        if process.poll() is None:
            process.send_signal(signal.SIGINT)
            try:
                process.wait(timeout=20)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=5)
        return _read_harness_result(results), 124
    return _read_harness_result(results), process.returncode


def _isolated_run(args: argparse.Namespace) -> int:
    resources_ok, resource_reason, resources = _resources_allowed()
    if not resources_ok:
        _print({"status": UNSUPPORTED, "reason": resource_reason, "resources": resources,
                "external_network_access": False, "host_network_namespace_modified": False})
        return 0
    try:
        results = _safe_results_path(args.results)
        binary = Path(args.binary).expanduser().resolve(strict=True)
        if not binary.is_file() or not os.access(binary, os.X_OK):
            raise LabError("selected PRNL binary is not executable", "binary_invalid")
        if not re.fullmatch(r"[0-9a-fA-F]{7,64}", args.commit):
            raise LabError("commit must be a 7..64 digit hexadecimal revision", "commit_invalid")
        if args.topology != "public-public":
            topology = TOPOLOGIES[args.topology]
            _print({
                "experiment_id": experiment_id(args.topology, args.seed, {"delay_ms": args.delay_ms, "loss_percent": args.loss_percent}),
                "topology": args.topology,
                "status": UNSUPPORTED,
                "reason": topology.reason or "No verified PRNL path measurement is available for this topology.",
                "topology_setup": SUPPORTED if args.topology in {"nat-public", "nat-nat", "double-nat"} else UNSUPPORTED,
                "mapping_model": APPROXIMATED if topology.nat_layers_a + topology.nat_layers_b else UNSUPPORTED,
                "filtering_model": APPROXIMATED if topology.nat_layers_a + topology.nat_layers_b else UNSUPPORTED,
                "attempt_count": "NOT_RUN",
                "external_network_access": False,
                "host_network_namespace_modified": False,
                "results_written": False,
            })
            return 0
        run_id = experiment_id(args.topology, args.seed, {"delay_ms": args.delay_ms, "loss_percent": args.loss_percent})
        run_root = Path(tempfile.mkdtemp(prefix="prnl-lab-", dir="/var/tmp"))
        os.chmod(run_root, 0o700)
        network: NamespaceLab | None = None
        cleanup_pass = False
        try:
            network = NamespaceLab(seed=args.seed, delay_ms=args.delay_ms, loss_percent=args.loss_percent)
            topology_result = network.build_topology(args.topology)
            namespace_map = _write_profile_seed_map(network, run_root)
            records, harness_exit = _harness_run(binary, results, args.commit.lower(), run_id,
                                                  namespace_map, args.connect_timeout)
            summary = _summarize(records)
            if harness_exit == 124 and summary["status"] not in {"PASS", "FAIL"}:
                summary["status"] = "TIMEOUT"
            return_code = harness_exit
        finally:
            cleanup_pass = network.cleanup() if network else True
            shutil.rmtree(run_root)
        if not cleanup_pass:
            summary["status"] = "FAIL"
            summary["cleanup"] = "FAIL"
            return_code = 1
        _print({
            "experiment_id": run_id,
            "seed": args.seed,
            "topology": args.topology,
            "commit": args.commit.lower(),
            "binary_sha256_prefix": hashlib.sha256(binary.read_bytes()).hexdigest()[:16],
            "topology_result": topology_result,
            "result": summary,
            "namespace_cleanup": "PASS" if cleanup_pass else "FAIL",
            "structured_harness_results": str(results),
            "external_stun": "DISABLED",
            "gateway_probes": "DISABLED",
            "coordinator": "NONE",
            "relay": "DISABLED",
            "external_network_access": False,
            "host_network_namespace_modified": False,
            "resource_limits": resources,
        })
        return 0 if summary["status"] == "PASS" and return_code == 0 else 1
    except (LabError, OSError, ValueError, KeyError, json.JSONDecodeError) as exc:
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
        target = "8.8.8.9" if args.topology != "nat-nat" else "8.8.8.22"
        probe = subprocess.run(["nsenter", f"--net=/proc/{network.holders['peer-a'].pid}/ns/net",
                                "--", "ping", "-c", "1", "-W", "2", target],
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, timeout=5, check=False)
        result = {"status": "PASS" if probe.returncode == 0 else "FAIL",
                  "topology_result": topology,
                  "outbound_return_path_probe": "PASS" if probe.returncode == 0 else "FAIL",
                  "probe_protocol": "ICMP",
                  "udp_mapping_filtering": "NOT_RUN",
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
    return 0 if result["status"] in {"PASS", UNSUPPORTED} else 1


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("preflight", help="check local tools, resources, and rootless isolated-network permissions")
    sub.add_parser("scenarios", help="show topology and NAT model support status")
    topology = sub.add_parser("topology-check", help="build and verify a local-only virtual topology")
    topology.add_argument("--topology", choices=tuple(TOPOLOGIES), required=True)
    topology.add_argument("--delay-ms", type=int, default=0)
    topology.add_argument("--loss-percent", type=float, default=0.0)
    topology.add_argument("--seed", type=int, default=1)
    run = sub.add_parser("run", help="run a bounded real-Core Interactive Invite v3 experiment")
    run.add_argument("--topology", choices=tuple(TOPOLOGIES), required=True)
    run.add_argument("--binary", required=True)
    run.add_argument("--commit", required=True)
    run.add_argument("--seed", type=int, default=1)
    run.add_argument("--results", required=True)
    run.add_argument("--connect-timeout", type=int, default=20)
    run.add_argument("--delay-ms", type=int, default=0)
    run.add_argument("--loss-percent", type=float, default=0.0)
    args = parser.parse_args()
    if args.command == "preflight":
        _print(preflight())
        return 0
    if args.command == "scenarios":
        _print(capability_matrix())
        return 0
    if args.delay_ms < 0 or args.delay_ms > 2000 or args.loss_percent < 0 or args.loss_percent > 50:
        parser.error("delay must be 0..2000 ms and loss must be 0..50 percent")
    if args.seed < 0 or args.seed > 2**63 - 1:
        parser.error("seed must be between 0 and 2^63-1")
    if args.command == "run" and (args.connect_timeout < 5 or args.connect_timeout > 90):
        parser.error("connect-timeout must be 5..90 seconds")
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
