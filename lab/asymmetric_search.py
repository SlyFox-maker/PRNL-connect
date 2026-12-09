"""Bounded paired cold-genesis search using only isolated pornaul-lab runs."""

from __future__ import annotations

import argparse
import json
import os
import re
import signal
import subprocess
import sys
import time
from pathlib import Path
from typing import Any

from lab.linux_backend import resource_budget_allowed


ROOT = Path(__file__).resolve().parents[1]
LAB_BINARY = ROOT / "lab" / "artifacts" / "pornaul-lab"
DEFAULT_SEEDS = (20261211, 20261212)
MAX_RUNS = 16
MIN_FREE_DISK = 5 * 1024**3
MAX_RESULT_BYTES = 64 * 1024
ALLOWED_STATUSES = {"PASS", "TIMEOUT", "FAIL", "INCONCLUSIVE", "UNSUPPORTED", "NO_ROUTE"}
DEFAULT_TOPOLOGIES = (
    "nat-nat-single-double", "nat-nat-double-single",
    "nat-nat-single-double-portmap-a", "nat-nat-single-double-portmap-b",
)
ALLOWED_TOPOLOGIES = set(DEFAULT_TOPOLOGIES)


def plan_runs(seeds: tuple[int, ...], topologies: tuple[str, ...] = DEFAULT_TOPOLOGIES) -> list[dict[str, Any]]:
    if not seeds or len(set(seeds)) != len(seeds):
        raise ValueError("provide unique seeds")
    if any(seed < 0 or seed > 2**63 - 1 for seed in seeds):
        raise ValueError("seed is outside the supported range")
    if (not topologies or len(set(topologies)) != len(topologies)
            or any(topology not in ALLOWED_TOPOLOGIES for topology in topologies)):
        raise ValueError("topologies must be unique supported heterogeneous NAT↔NAT fixtures")
    if len(seeds) * len(topologies) * 2 > MAX_RUNS:
        raise ValueError("seed/topology plan exceeds the 16-run experiment budget")
    runs = []
    pair_id = 0
    for topology in topologies:
        for seed_index, seed in enumerate(seeds):
            pair_id += 1
            directions = (("a-to-b", "b-to-a") if pair_id % 2 else ("b-to-a", "a-to-b"))
            start_order = "a-first" if pair_id % 2 else "b-first"
            for order_index, direction in enumerate(directions):
                runs.append({
                    "pair": pair_id,
                    "pair_order": order_index + 1,
                    "seed": seed,
                    "topology": topology,
                    "direction": direction,
                    "invite_pinning": "pinned",
                    "core_start_order": start_order,
                    "mapping_filtering": "linux-nft-conntrack-approximated",
                    "static_port_forward_side": ("A" if topology.endswith("portmap-a")
                                                  else "B" if topology.endswith("portmap-b") else "NONE"),
                    "coordinator": False,
                    "relay": False,
                    "port_mapping": "disabled",
                    "link_delay_ms": 0,
                    "link_loss_percent": 0,
                    "cold_state": True,
                })
    return runs


def _packet_evidence(output: dict[str, Any]) -> dict[str, Any]:
    topology = output.get("topology_result", {})
    evidence = topology.get("packet_evidence", {}) if isinstance(topology, dict) else {}
    if not isinstance(evidence, dict):
        return {"status": "INCONCLUSIVE", "capture_count": 0, "captures": []}
    captures = evidence.get("captures", [])
    safe_captures = []
    if isinstance(captures, list):
        for item in captures[:8]:
            if not isinstance(item, dict):
                continue
            safe_captures.append({key: item.get(key) for key in (
                "side", "layer", "interface", "status", "packets", "ipv4_packets", "ipv6_packets",
                "udp_packets", "tcp_packets", "udp_stun_packets", "udp_application_packets",
                "udp_outbound_packets", "udp_inbound_packets", "tcp_outbound_packets",
                "tcp_inbound_packets", "distinct_wan_udp_source_ports", "distinct_wan_udp_targets",
            )})
    return {"status": evidence.get("status", "INCONCLUSIVE"),
            "capture_count": min(8, int(evidence.get("capture_count", 0) or 0)),
            "captures": safe_captures, "raw_packets_retained": False}


def _conntrack_evidence(output: dict[str, Any]) -> dict[str, Any]:
    topology = output.get("topology_result", {})
    evidence = topology.get("conntrack_evidence", {}) if isinstance(topology, dict) else {}
    routers = evidence.get("routers", []) if isinstance(evidence, dict) else []
    safe_routers = []
    if isinstance(routers, list):
        for item in routers[:4]:
            if not isinstance(item, dict):
                continue
            safe_routers.append({key: item.get(key) for key in (
                "side", "layer", "status", "udp_entries", "tcp_entries", "udp_unreplied_entries",
                "udp_assured_entries", "distinct_udp_local_sockets", "distinct_udp_remote_tuples",
                "distinct_udp_external_mapping_ports", "local_sockets_with_multiple_external_ports",
                "reason",
            )})
    return {"status": evidence.get("status", "UNAVAILABLE") if isinstance(evidence, dict) else "UNAVAILABLE",
            "router_count": min(4, int(evidence.get("router_count", 0) or 0)) if isinstance(evidence, dict) else 0,
            "routers": safe_routers, "raw_conntrack_retained": False}


def _read_attempt(path: Path, completed: subprocess.CompletedProcess[str]) -> dict[str, Any]:
    if len(completed.stdout.encode("utf-8", errors="replace")) > MAX_RESULT_BYTES:
        return {"status": "INCONCLUSIVE", "failure_category": "structured_output_oversized"}
    try:
        output = json.loads(completed.stdout)
    except (json.JSONDecodeError, TypeError):
        return {"status": "INCONCLUSIVE", "failure_category": "structured_output_unavailable"}
    if not isinstance(output, dict):
        return {"status": "INCONCLUSIVE", "failure_category": "structured_output_invalid"}
    if output.get("external_network_access") is not False or output.get("host_network_namespace_modified") is not False:
        return {"status": "FAIL", "failure_category": "isolation_contract_violation", "stop_search": True}
    if "topology_result" not in output and output.get("status") in {"FAIL", "UNSUPPORTED"}:
        reason_code = output.get("reason_code", "")
        if not isinstance(reason_code, str) or not re.fullmatch(r"[a-z0-9_-]{1,64}", reason_code):
            reason_code = "unknown_setup_failure"
        reason = str(output.get("reason", "")).casefold()
        category = ("preflight_resource_gate" if "ram" in reason or "memory" in reason or "disk" in reason
                    or reason_code in {"disk_space_low", "resource_limit"}
                    else "backend_unsupported" if output.get("status") == "UNSUPPORTED"
                    else "setup_" + reason_code)
        return {"status": output.get("status"), "failure_category": category,
                "failure_code": reason_code,
                "namespace_cleanup": "NOT_STARTED", "harness_cleanup": "NOT_STARTED",
                "external_network_access": False, "host_network_namespace_modified": False,
                "stop_search": True}
    if output.get("coordinator") != "NONE" or output.get("relay") != "DISABLED":
        return {"status": "FAIL", "failure_category": "unexpected_coordinator_or_relay", "stop_search": True}
    status = output.get("status", "INCONCLUSIVE")
    if status not in ALLOWED_STATUSES:
        status = "INCONCLUSIVE"
    result = output.get("result", {})
    if not isinstance(result, dict):
        result = {}
    packet_evidence = _packet_evidence(output)
    row = {
        "status": status,
        "exit_code": completed.returncode,
        "experiment_id": output.get("experiment_id", "unknown"),
        "seed": output.get("seed"),
        "topology": output.get("topology", "unknown"),
        "direction": output.get("direction", "unknown"),
        "invite_pinning": output.get("invite_pinning", "unknown"),
        "core_start_order": output.get("core_start_order", "unknown"),
        "peer_id_order": result.get("peer_id_order", "unknown"),
        "requested_initiator_side": result.get("requested_initiator_side", "unknown"),
        "authenticated_peer_and_session_proof": result.get("authenticated_peer_and_session_proof", False),
        "session_proof": result.get("session_proof", "NOT_RUN"),
        "path_classification": result.get("path_classification", "unknown"),
        "transport": result.get("transport", "unknown"),
        "connection_directions": result.get("connection_directions", []),
        "actual_connection_dialers": result.get("actual_connection_dialers", []),
        "time_to_connection_ms": result.get("time_to_connection_ms", []),
        "failure_codes": result.get("failure_codes", []),
        "failure_categories": result.get("failure_categories", []),
        "failure_facts": result.get("failure_facts", []),
        "packet_evidence": packet_evidence,
        "conntrack_evidence": _conntrack_evidence(output),
        "namespace_cleanup": output.get("namespace_cleanup", "INCONCLUSIVE"),
        "harness_cleanup": result.get("cleanup", "INCONCLUSIVE"),
        "mapping_filtering_fidelity": output.get("mapping_filtering_fidelity", "unknown"),
        "external_network_access": output.get("external_network_access"),
        "host_network_namespace_modified": output.get("host_network_namespace_modified"),
        "raw_result_path": str(path),
    }
    if row["namespace_cleanup"] != "PASS" or row["harness_cleanup"] != "PASS":
        row["stop_search"] = True
    if status == "UNSUPPORTED":
        row["stop_search"] = True
    topology_result = output.get("topology_result", {})
    nat_layers = topology_result.get("nat_layers", []) if isinstance(topology_result, dict) else []
    expected_captures = 2 * sum(value for value in nat_layers if isinstance(value, int))
    if packet_evidence["status"] != "PASS" or packet_evidence["capture_count"] != expected_captures:
        row["status"] = "INCONCLUSIVE"
        row["failure_category"] = "packet_evidence_incomplete"
    return row


def _run_one(run: dict[str, Any], *, binary: Path, commit: str, timeout: int,
             result_path: Path) -> dict[str, Any]:
    command = [
        sys.executable, "-B", "-m", "lab.cli", "run",
        "--topology", str(run["topology"]), "--binary", str(binary), "--commit", commit,
        "--seed", str(run["seed"]), "--direction", str(run["direction"]),
        "--invite-pinning", "pinned", "--core-start-order", str(run["core_start_order"]),
        "--connect-timeout", str(timeout), "--capture-packets", "--results", str(result_path),
    ]
    started = time.monotonic()
    process = subprocess.Popen(command, cwd=ROOT, stdin=subprocess.DEVNULL,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                               start_new_session=True)
    try:
        stdout, stderr = process.communicate(timeout=240)
    except subprocess.TimeoutExpired:
        process.send_signal(signal.SIGINT)
        try:
            stdout, stderr = process.communicate(timeout=35)
        except subprocess.TimeoutExpired:
            return {"status": "INCONCLUSIVE", "failure_category": "lab_controller_shutdown_timeout",
                    "stop_search": True, "elapsed_seconds": round(time.monotonic() - started, 3)}
    completed = subprocess.CompletedProcess(command, process.returncode,
                                             stdout.decode("utf-8", errors="replace"),
                                             stderr.decode("utf-8", errors="replace"))
    result = _read_attempt(result_path, completed)
    result.update({key: run[key] for key in (
        "pair", "pair_order", "seed", "topology", "direction", "invite_pinning",
        "core_start_order", "mapping_filtering", "static_port_forward_side",
        "coordinator", "relay", "port_mapping",
        "link_delay_ms", "link_loss_percent", "cold_state",
    )})
    result["elapsed_seconds"] = round(time.monotonic() - started, 3)
    return result


def _direct_authenticated(row: dict[str, Any], dialer: str | None = None) -> bool:
    actual = row.get("actual_connection_dialers", [])
    return (row.get("status") == "PASS"
            and row.get("authenticated_peer_and_session_proof") is True
            and row.get("session_proof") == "PASS"
            and str(row.get("path_classification", "")).casefold() == "direct"
            and row.get("transport") == "QUIC"
            and isinstance(actual, list) and len(actual) == 1
            and actual[0] in {"A", "B"}
            and (dialer is None or actual[0] == dialer))


def classify_pair(a_to_b: dict[str, Any], b_to_a: dict[str, Any]) -> str:
    required_evidence = all(
        row.get("packet_evidence", {}).get("status") == "PASS"
        and row.get("namespace_cleanup") == "PASS"
        and row.get("harness_cleanup") == "PASS"
        for row in (a_to_b, b_to_a)
    )
    if not required_evidence:
        return "INCONCLUSIVE"
    if a_to_b.get("status") == "TIMEOUT" and _direct_authenticated(b_to_a):
        return "ASYMMETRY_CANDIDATE"
    if b_to_a.get("status") == "TIMEOUT" and _direct_authenticated(a_to_b):
        return "REVERSE_ASYMMETRY_CANDIDATE"
    if a_to_b.get("status") == b_to_a.get("status") == "TIMEOUT":
        return "SYMMETRIC_TIMEOUT"
    if _direct_authenticated(a_to_b) and _direct_authenticated(b_to_a):
        return "SYMMETRIC_DIRECT_SUCCESS"
    return "MIXED_OR_UNCONFIRMED"


def _parse_seeds(raw: str) -> tuple[int, ...]:
    try:
        values = tuple(int(item.strip()) for item in raw.split(",") if item.strip())
    except ValueError as exc:
        raise argparse.ArgumentTypeError("seeds must be comma-separated integers") from exc
    if not values or len(values) > MAX_RUNS // 2 or len(set(values)) != len(values):
        raise argparse.ArgumentTypeError("provide one to eight unique seeds")
    if any(value < 0 or value > 2**63 - 1 for value in values):
        raise argparse.ArgumentTypeError("seed is outside the supported range")
    return values


def _parse_topologies(raw: str) -> tuple[str, ...]:
    values = tuple(item.strip() for item in raw.split(",") if item.strip())
    try:
        plan_runs((0,), values)
    except ValueError as exc:
        raise argparse.ArgumentTypeError(str(exc)) from exc
    return values


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", default=str(LAB_BINARY))
    parser.add_argument("--commit", default="64a758afffe5eced8e4b4f65592973d765289535")
    parser.add_argument("--output-root", required=True,
                        help="new directory under a private task-owned /var/tmp directory")
    parser.add_argument("--seeds", type=_parse_seeds,
                        default=(20261211, 20261212), help="one or more unique fixed seeds within the run budget")
    parser.add_argument("--topologies", type=_parse_topologies, default=DEFAULT_TOPOLOGIES,
                        help="comma-separated heterogeneous NAT↔NAT fixtures; defaults to two depth and two one-sided port-forward conditions")
    parser.add_argument("--connect-timeout", type=int, default=8)
    parser.add_argument("--max-runs", type=int, default=MAX_RUNS)
    args = parser.parse_args()

    if args.connect_timeout < 5 or args.connect_timeout > 20 or args.max_runs < 2 or args.max_runs > MAX_RUNS:
        parser.error("connect-timeout must be 5..20 seconds; max-runs must be 2..16")
    try:
        runs = plan_runs(args.seeds, args.topologies)
    except ValueError as exc:
        parser.error(str(exc))
    if len(runs) > args.max_runs:
        parser.error("the seed plan exceeds the explicit run budget")
    binary = Path(args.binary).resolve()
    if binary != LAB_BINARY.resolve() or not binary.is_file() or not os.access(binary, os.X_OK):
        parser.error("experiments require the repository's ignored lab/artifacts/pornaul-lab binary")
    commit = args.commit.lower()
    if not re.fullmatch(r"[0-9a-f]{7,64}", commit):
        parser.error("commit must be a 7..64 digit hexadecimal revision")
    output_root = Path(args.output_root).resolve(strict=False)
    parent = output_root.parent
    if (output_root.exists() or output_root.is_symlink()
            or not str(output_root).startswith("/var/tmp/") or not parent.is_dir()
            or parent.stat().st_uid != os.geteuid() or parent.stat().st_mode & 0o077):
        parser.error("output-root must be new and directly inside a private task-owned /var/tmp directory")
    output_root.mkdir(mode=0o700)

    preflight = subprocess.run([sys.executable, "-B", "-m", "lab.cli", "preflight"], cwd=ROOT,
                               stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                               stderr=subprocess.DEVNULL, timeout=20, check=False, text=True)
    try:
        preflight_data = json.loads(preflight.stdout)
    except json.JSONDecodeError:
        print(json.dumps({"status": "UNSUPPORTED", "reason": "preflight_output_invalid"}))
        return 2
    preflight_resources = preflight_data.get("resources", {})
    resources_ok, resource_reason = resource_budget_allowed(preflight_resources)
    if (preflight.returncode != 0 or preflight_data.get("status") != "VERIFIED"
            or preflight_data.get("bounded_packet_capture_available") is not True
            or not resources_ok or preflight_resources.get("task_temp_free_bytes", 0) < MIN_FREE_DISK):
        print(json.dumps({"status": "UNSUPPORTED", "reason": "isolated_backend_or_capture_unavailable",
                          "resource_reason": resource_reason,
                          "preflight_status": preflight_data.get("status", "unknown")}))
        return 2

    attempts: list[dict[str, Any]] = []
    pairs: dict[int, dict[str, Any]] = {}
    for index, run in enumerate(runs, start=1):
        result_path = output_root / f"attempt-{index:02d}.jsonl"
        row = _run_one(run, binary=binary, commit=commit, timeout=args.connect_timeout,
                       result_path=result_path)
        attempts.append(row)
        pair = pairs.setdefault(run["pair"], {"seed": run["seed"], "topology": run["topology"],
                                               "core_start_order": run["core_start_order"]})
        pair[run["direction"].replace("-", "_")] = row
        if row.get("stop_search"):
            break

    pair_results = []
    for pair_id, pair in sorted(pairs.items()):
        left, right = pair.get("a_to_b"), pair.get("b_to_a")
        pair_results.append({
            "pair": pair_id,
            "seed": pair["seed"],
            "topology": pair["topology"],
            "core_start_order": pair["core_start_order"],
            "a_to_b_peer_id_order": left.get("peer_id_order", "unknown") if left else "NOT_RUN",
            "b_to_a_peer_id_order": right.get("peer_id_order", "unknown") if right else "NOT_RUN",
            "paired_peer_id_order_matches": bool(
                left and right and left.get("peer_id_order") in {"A_LT_B", "B_LT_A"}
                and left.get("peer_id_order") == right.get("peer_id_order")),
            "a_to_b_status": left.get("status", "NOT_RUN") if left else "NOT_RUN",
            "b_to_a_status": right.get("status", "NOT_RUN") if right else "NOT_RUN",
            "classification": classify_pair(left, right) if left and right else "INCONCLUSIVE",
            "a_to_b_actual_connection_dialers": left.get("actual_connection_dialers", []) if left else [],
            "b_to_a_actual_connection_dialers": right.get("actual_connection_dialers", []) if right else [],
            "a_to_b_packet_evidence": left.get("packet_evidence", {}) if left else {},
            "b_to_a_packet_evidence": right.get("packet_evidence", {}) if right else {},
            "a_to_b_conntrack_evidence": left.get("conntrack_evidence", {}) if left else {},
            "b_to_a_conntrack_evidence": right.get("conntrack_evidence", {}) if right else {},
        })

    summary = {
        "status": "ASYMMETRY_CANDIDATE" if any(item["classification"] == "ASYMMETRY_CANDIDATE"
                                                 for item in pair_results)
        else "NO_ASYMMETRY_REPRODUCED" if pair_results and all(
            item["classification"] in {"SYMMETRIC_TIMEOUT", "SYMMETRIC_DIRECT_SUCCESS"}
            for item in pair_results)
        else "INCONCLUSIVE",
        "search_space": {"topologies": list(args.topologies), "nat_backend": "Linux nftables/conntrack",
                         "mapping_filtering": "APPROXIMATED", "invite_pinning": "pinned",
                         "coordinator": "disabled", "relay": "disabled", "port_mapping": "disabled",
                         "delay_ms": 0, "loss_percent": 0, "address_family": "IPv4",
                         "transport_under_test": "QUIC/UDP", "cold_state": True},
        "run_budget": {"maximum": args.max_runs, "planned": len(runs), "executed": len(attempts)},
        "paired_experiments": pair_results,
        "attempts": attempts,
        "preflight_resources": preflight_data.get("resources", {}),
        "production_code_changed": False,
        "external_network_access": False,
        "raw_packet_captures_retained": False,
    }
    summary_path = output_root / "summary.json"
    with summary_path.open("x", encoding="utf-8") as stream:
        os.chmod(summary_path, 0o600)
        json.dump(summary, stream, ensure_ascii=True, sort_keys=True, indent=2)
        stream.write("\n")
    print(json.dumps({"status": summary["status"], "executed_runs": len(attempts),
                      "paired_experiments": len(pair_results), "summary_path": str(summary_path)},
                     ensure_ascii=True, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
