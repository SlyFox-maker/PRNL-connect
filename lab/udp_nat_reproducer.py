"""Minimal ordinary-UDP reproducer for the isolated Linux NAT/conntrack anomaly."""

from __future__ import annotations

import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from typing import Any

from lab.linux_backend import LabError, NamespaceLab, resource_budget_allowed, resource_summary


PORTS = {"a": 41101, "b": 41102}
SEQUENCES = (
    {"name": "simultaneous", "offset_ms": {"a": 0, "b": 0}, "send": {"a": True, "b": True}},
    {"name": "a-first-200ms", "offset_ms": {"a": 0, "b": 200}, "send": {"a": True, "b": True}},
    {"name": "b-first-200ms", "offset_ms": {"a": 200, "b": 0}, "send": {"a": True, "b": True}},
    {"name": "no-previous-inbound", "offset_ms": {"a": 200, "b": 0}, "send": {"a": False, "b": True}},
)

_PROC_READER = (
    "import json,pathlib; paths=(pathlib.Path('/proc/net/nf_conntrack'),"
    "pathlib.Path('/proc/net/ip_conntrack')); p=next((x for x in paths if x.is_file()),None); "
    "print(json.dumps({'available':p is not None,'snapshot':"
    "p.read_text(encoding='ascii',errors='replace')[:262145] if p is not None else ''}))"
)
_WORKER = Path(__file__).with_name("udp_nat_worker.py")


def summarize_udp_conntrack(snapshot: str, aliases: dict[str, str], ports: dict[str, int],
                            router_side: str) -> dict[str, Any]:
    """Return only symbolic tuples for the two test ports; never expose raw addresses."""
    if len(snapshot.encode("utf-8", errors="replace")) > 256 * 1024:
        return {"status": "INCONCLUSIVE", "reason_code": "conntrack_snapshot_oversized", "entries": []}
    inverse = {address: alias for alias, address in aliases.items()}
    wanted_ports = {str(value) for value in ports.values()}
    entries = []
    for line in snapshot.splitlines():
        fields = line.split()
        if len(fields) < 8 or fields[2] != "udp":
            continue
        values = {key: re.findall(rf"\b{key}=([^\s]+)", line)
                  for key in ("src", "dst", "sport", "dport")}
        if any(len(values[key]) < 2 for key in values):
            continue
        tuples = [
            (values["src"][0], values["sport"][0], values["dst"][0], values["dport"][0]),
            (values["src"][1], values["sport"][1], values["dst"][1], values["dport"][1]),
        ]
        if not any(src_port in wanted_ports and dst_port in wanted_ports
                   and src_ip in inverse and dst_ip in inverse
                   for src_ip, src_port, dst_ip, dst_port in tuples):
            continue
        aliases_by_tuple = []
        for src_ip, src_port, dst_ip, dst_port in tuples:
            if src_ip not in inverse or dst_ip not in inverse:
                aliases_by_tuple = []
                break
            aliases_by_tuple.append(
                f"{inverse[src_ip]}:{src_port}->{inverse[dst_ip]}:{dst_port}")
        if len(aliases_by_tuple) != 2:
            continue
        flags = ("UNREPLIED" if re.search(r"\bUNREPLIED\b", line) else
                 "ASSURED" if re.search(r"\bASSURED\b", line) else
                 "REPLIED" if re.search(r"\bSEEN_REPLY\b", line) else "OTHER")
        original, reply = tuples
        expected_lan = f"{router_side.upper()}_LAN"
        expected_public = f"{router_side.upper()}_WAN"
        source_mapping_present = (
            inverse.get(original[0]) == expected_lan
            and inverse.get(reply[2]) == expected_public
            and original[1] == str(ports[router_side])
            and reply[3] == str(ports[router_side])
        )
        entries.append({"original_tuple": aliases_by_tuple[0], "reply_tuple": aliases_by_tuple[1],
                        "state": flags, "source_mapping_present": source_mapping_present})
    return {"status": "PASS", "entry_count": len(entries), "entries": entries,
            "raw_tuples_retained": False}


def summarize_nft_trace(text: str, router_side: str) -> dict[str, Any]:
    """Reduce nft monitor trace output to hook, direction, ports, and verdict evidence."""
    if len(text.encode("utf-8", errors="replace")) > 128 * 1024:
        return {"status": "INCONCLUSIVE", "reason_code": "trace_output_oversized", "flows": []}
    flow_map: dict[str, dict[str, Any]] = {}
    event_pattern = re.compile(
        r"trace id (\S+) (?:ip|inet) (\S+) (\S+) (packet|rule|verdict|policy)(?::|\s)")
    id_pattern = re.compile(r"trace id (\S+)")
    for line in text.splitlines()[:512]:
        match = id_pattern.search(line)
        if not match:
            continue
        trace_id = match.group(1)
        flow = flow_map.setdefault(trace_id, {"ingress": "unknown", "source_port": None,
                                               "destination_port": None, "stages": [],
                                               "verdicts": []})
        if "packet:" in line:
            if 'iif "lan0"' in line:
                flow["ingress"] = "lan0"
            elif 'iif "wan0"' in line:
                flow["ingress"] = "wan0"
            udp = re.search(r"udp sport ([0-9]+) (?:udp )?dport ([0-9]+)", line)
            if udp and int(udp.group(1)) in PORTS.values() and int(udp.group(2)) in PORTS.values():
                flow["source_port"] = int(udp.group(1))
                flow["destination_port"] = int(udp.group(2))
        event = event_pattern.search(line)
        if event:
            table, chain, kind = event.group(2), event.group(3), event.group(4)
            label = f"{table}.{chain}:{kind}"
            if label not in flow["stages"] and len(flow["stages"]) < 32:
                flow["stages"].append(label)
        verdict = re.search(r"verdict (accept|drop|continue|return)", line)
        if verdict and len(flow["verdicts"]) < 8:
            flow["verdicts"].append(verdict.group(1))
    flows = []
    for flow in flow_map.values():
        if flow["source_port"] not in PORTS.values() or flow["destination_port"] not in PORTS.values():
            continue
        flows.append(flow)
    flows = flows[:32]
    return {"status": "PASS" if text else "UNAVAILABLE",
            "reason_code": None if text else "no_trace_events",
            "router_side": router_side.upper(), "trace_count": len(flow_map),
            "test_flow_count": len(flows),
            "forward_chain_seen": any(any("prnl_lab_filter.forward" in stage for stage in flow["stages"])
                                       for flow in flows),
            "snat_chain_seen": any(any("prnl_lab_ice_stable.postrouting" in stage
                                        for stage in flow["stages"]) for flow in flows),
            "drop_verdicts": sum(flow["verdicts"].count("drop") for flow in flows),
            "flows": flows, "raw_trace_retained": False}


def _read_conntrack(network: NamespaceLab) -> dict[str, Any]:
    aliases = {
        "A_LAN": network.endpoint_ips["peer-a"],
        "A_WAN": network.endpoint_public_ips["peer-a"],
        "B_LAN": network.endpoint_ips["peer-b"],
        "B_WAN": network.endpoint_public_ips["peer-b"],
    }
    result = {}
    for side, router in (("a", network.nat_routers["peer-a"][-1]),
                         ("b", network.nat_routers["peer-b"][-1])):
        try:
            raw = network._ns(router, [sys.executable, "-B", "-c", _PROC_READER], timeout=5)
        except LabError:
            result[side] = {"status": "UNAVAILABLE", "reason_code": "proc_conntrack_read_failed",
                            "entries": []}
            continue
        try:
            decoded = json.loads(raw)
        except json.JSONDecodeError:
            result[side] = {"status": "INCONCLUSIVE", "reason_code": "proc_conntrack_result_invalid",
                            "entries": []}
            continue
        if decoded.get("available") is not True:
            result[side] = {"status": "UNAVAILABLE", "reason_code": "proc_conntrack_not_exposed",
                            "entries": []}
        else:
            result[side] = summarize_udp_conntrack(str(decoded.get("snapshot", "")), aliases, PORTS, side)
    return result


def _route_summary(network: NamespaceLab) -> dict[str, Any]:
    results = {}
    for side, endpoint, remote in (("a", "peer-a", "peer-b"), ("b", "peer-b", "peer-a")):
        router = network.nat_routers[endpoint][-1]
        try:
            endpoint_route = json.loads(network._ns(endpoint, ["ip", "-j", "route", "get",
                                                               network.endpoint_public_ips[remote]]))
            router_route = json.loads(network._ns(
                router, ["ip", "-j", "route", "get", network.endpoint_public_ips[remote],
                         "from", network.endpoint_ips[endpoint], "iif", "lan0"]))
            results[side] = {
                "endpoint_egress_device": endpoint_route[0].get("dev", "unknown"),
                "endpoint_gateway_present": bool(endpoint_route[0].get("gateway")),
                "router_egress_device": router_route[0].get("dev", "unknown"),
                "router_gateway_present": bool(router_route[0].get("gateway")),
                "router_route_type": router_route[0].get("type", "unicast"),
            }
        except (LabError, OSError, ValueError, IndexError, json.JSONDecodeError):
            results[side] = {"status": "UNAVAILABLE", "reason_code": "route_lookup_failed"}
    return {"by_side": results, "raw_addresses_retained": False}


def _compact_packet_capture(capture: dict[str, Any]) -> dict[str, Any]:
    fields = ("udp_peer_candidate_tuple_outbound_packets", "udp_peer_candidate_tuple_outbound_exact",
              "udp_peer_candidate_tuple_inbound_packets", "udp_peer_candidate_tuple_inbound_exact",
              "udp_peer_candidate_inbound_packets", "udp_peer_candidate_outbound_packets")
    captures = []
    for item in capture.get("captures", []):
        captures.append({"side": item.get("side"), "interface": item.get("interface"),
                         "status": item.get("status"), "packet_count": item.get("packets", 0),
                         **{field: item.get(field, 0) for field in fields}})
    return {"status": capture.get("status", "UNAVAILABLE"), "capture_count": len(captures),
            "interfaces": captures, "raw_packets_retained": False}


def _install_trace(network: NamespaceLab) -> dict[str, subprocess.Popen[str]]:
    monitors: dict[str, subprocess.Popen[str]] = {}
    script = (
        "table inet prnl_lab_udp_repro_trace {\n"
        " chain prerouting {\n"
        "  type filter hook prerouting priority -301; policy accept;\n"
        "  udp sport { 41101, 41102 } meta nftrace set 1\n"
        " }\n"
        "}\n"
    )
    try:
        for side, endpoint in (("a", "peer-a"), ("b", "peer-b")):
            router = network.nat_routers[endpoint][-1]
            network._ns(router, ["nft", "-f", "-"], input_text=script)
            holder = network.holders[router]
            process = subprocess.Popen(
                ["nsenter", f"--net=/proc/{holder.pid}/ns/net", "--", "nft", "monitor", "trace"],
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                text=True, start_new_session=True)
            monitors[side] = process
            time.sleep(0.05)
            if process.poll() is not None:
                raise LabError("nft trace monitor exited before packet release", "nft_trace_unavailable")
        return monitors
    except BaseException:
        _stop_trace(monitors)
        raise


def _stop_trace(monitors: dict[str, subprocess.Popen[str]]) -> dict[str, Any]:
    summaries = {}
    for side, process in monitors.items():
        try:
            if process.poll() is None:
                process.send_signal(signal.SIGINT)
            stdout, _ = process.communicate(timeout=2)
        except (OSError, subprocess.TimeoutExpired):
            try:
                process.kill()
                stdout, _ = process.communicate(timeout=1)
            except (OSError, subprocess.SubprocessError):
                stdout = ""
        summaries[side] = summarize_nft_trace(stdout or "", side)
    return summaries


def _write_release(path: Path, target_ns: int) -> None:
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    try:
        os.write(fd, json.dumps({"start_ns": target_ns}, separators=(",", ":")).encode("ascii"))
    finally:
        os.close(fd)


def _delete_outer_lab_links(network: NamespaceLab) -> bool:
    """Remove only interfaces proven to belong to this rootless lab fabric."""
    try:
        network.assert_isolated_fabric()
        links = json.loads(network._run(["ip", "-j", "link", "show"]))
    except LabError:
        return False
    except (OSError, ValueError, json.JSONDecodeError):
        return False
    names = {str(item.get("ifname", "")) for item in links}
    expected = network.host_ifaces | {"lo"}
    if not names.issubset(expected):
        return False
    clean = True
    for interface in sorted(names - {"lo", "lab-ix"}):
        try:
            network._run(["ip", "link", "delete", interface])
        except LabError:
            clean = False
    if "lab-ix" in names:
        try:
            network._run(["ip", "link", "delete", "lab-ix"])
        except LabError:
            clean = False
    return clean


def _wait_ready(processes: dict[str, subprocess.Popen[str]], ready_paths: dict[str, Path],
                timeout: float = 5) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if any(process.poll() is not None for process in processes.values()):
            raise LabError("ordinary UDP worker failed before socket readiness", "udp_worker_setup_failed")
        if all(path.is_file() and not path.is_symlink() and path.stat().st_uid == os.geteuid()
               and path.stat().st_mode & 0o077 == 0 and path.stat().st_size <= 256
               for path in ready_paths.values()):
            return
        time.sleep(0.01)
    raise LabError("ordinary UDP sockets did not reach readiness", "udp_worker_readiness_timeout")


def _run_workers(network: NamespaceLab, directory: Path, pattern: dict[str, Any], *,
                 mapped_ports: dict[str, int] | None = None,
                 delivery_check: bool = False) -> dict[str, Any]:
    release = directory / "release.json"
    ready_paths = {side: directory / f"ready-{side}.json" for side in ("a", "b")}
    phase_ready_paths = {side: directory / f"phase-ready-{side}.json" for side in ("a", "b")}
    phase_release = directory / "phase-release.json"
    processes: dict[str, subprocess.Popen[str]] = {}
    output = {}
    try:
        for side, endpoint, remote in (("a", "peer-a", "peer-b"), ("b", "peer-b", "peer-a")):
            holder = network.holders[endpoint]
            target_port = (mapped_ports or {}).get(remote[-1], PORTS[remote[-1]])
            command = ["nsenter", f"--net=/proc/{holder.pid}/ns/net", "--", sys.executable, "-B",
                       str(_WORKER), "--side", side, "--local-ip", network.endpoint_ips[endpoint],
                       "--local-port", str(PORTS[side]), "--remote-ip", network.endpoint_public_ips[remote],
                       "--remote-port", str(target_port), "--offset-ms",
                       str(pattern["offset_ms"][side]), "--send", "yes" if pattern["send"][side] else "no",
                       "--ready", str(ready_paths[side]), "--release", str(release)]
            if delivery_check:
                command.extend(("--delivery-check", "--phase-ready", str(phase_ready_paths[side]),
                                "--phase-release", str(phase_release)))
            processes[side] = subprocess.Popen(command, stdin=subprocess.DEVNULL,
                                               stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        _wait_ready(processes, ready_paths)
        _write_release(release, time.monotonic_ns() + 250_000_000)
        if delivery_check:
            _wait_ready(processes, phase_ready_paths, timeout=2)
            fd = os.open(phase_release, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            try:
                os.write(fd, b'{}')
            finally:
                os.close(fd)
        for side, process in processes.items():
            stdout, _stderr = process.communicate(timeout=3)
            if process.returncode != 0 or len(stdout.encode("utf-8")) > 2048:
                raise LabError("ordinary UDP worker did not complete", "udp_worker_failed")
            try:
                item = json.loads(stdout.strip())
            except json.JSONDecodeError as exc:
                raise LabError("ordinary UDP worker returned invalid bounded output", "udp_worker_result_invalid") from exc
            if item.get("side") != side or item.get("status") != "PASS":
                raise LabError("ordinary UDP worker returned an unsuccessful result", "udp_worker_failed")
            output[side] = item
        return output
    finally:
        for process in processes.values():
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=1)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=1)


def run(seed: int = 20261223) -> dict[str, Any]:
    resources = resource_summary()
    allowed, reason = resource_budget_allowed(resources)
    if not allowed:
        return {"status": "NOT_RUN", "reason_code": "resource_guard", "reason": reason,
                "resources": resources, "external_network_access": False,
                "host_network_namespace_modified": False}
    root = Path(tempfile.mkdtemp(prefix="prnl-udp-nat-repro-", dir="/var/tmp"))
    os.chmod(root, 0o700)
    results = []
    failure = None
    try:
        for pattern in SEQUENCES:
            allowed, reason = resource_budget_allowed(resource_summary())
            if not allowed:
                failure = {"status": "NOT_RUN", "reason_code": "resource_guard", "reason": reason}
                break
            case_dir = root / pattern["name"]
            case_dir.mkdir(mode=0o700)
            network: NamespaceLab | None = None
            monitors: dict[str, subprocess.Popen[str]] = {}
            capture: dict[str, Any] = {"status": "NOT_RUN"}
            try:
                network = NamespaceLab(seed=seed)
                network.add_nat_side("peer-a", side_index=1, layers=1)
                network.add_nat_side("peer-b", side_index=2, layers=1)
                network.assert_isolated_fabric()
                filters_before = {
                    side: network._ns(network.nat_routers[f"peer-{side}"][-1],
                                      ["nft", "list", "chain", "inet", "prnl_lab_filter", "forward"])
                    for side in ("a", "b")
                }
                network.install_ice_stable_mapping()
                for side, endpoint in (("a", "peer-a"), ("b", "peer-b")):
                    network.install_ice_stable_socket_mapping(endpoint, PORTS[side])
                filters_after = {
                    side: network._ns(network.nat_routers[f"peer-{side}"][-1],
                                      ["nft", "list", "chain", "inet", "prnl_lab_filter", "forward"])
                    for side in ("a", "b")
                }
                if filters_before != filters_after:
                    raise LabError("port-preserving profile altered the stateful filtering rules",
                                   "filter_policy_changed")
                network.install_ice_peer_flow_observers("peer-a", PORTS["a"], PORTS["b"])
                network.install_ice_peer_flow_observers("peer-b", PORTS["b"], PORTS["a"])
                mapping_before = network.snapshot_ice_stable_mapping()
                if mapping_before.get("inbound_exception_absent") is not True:
                    raise LabError("egress-only mapping profile failed safety verification",
                                   "stable_mapping_unverified")
                route = _route_summary(network)
                if any(item.get("router_egress_device") != "wan0"
                       for item in route["by_side"].values() if item.get("status") != "UNAVAILABLE"):
                    raise LabError("task-local route did not select the NAT WAN interface", "route_setup_failed")
                capture = network.start_packet_captures(root)
                monitors = _install_trace(network)
                before_ct = _read_conntrack(network)
                before_counters = network.snapshot_ice_peer_flow_observers()
                before_egress = network.snapshot_ice_nat62_egress_state()
                worker_results = _run_workers(network, case_dir, pattern)
                time.sleep(0.15)
                after_ct = _read_conntrack(network)
                after_counters = network.snapshot_ice_peer_flow_observers()
                after_egress = network.snapshot_ice_nat62_egress_state()
                trace = _stop_trace(monitors)
                monitors = {}
                capture = network.stop_packet_captures(
                    observed_candidate_ports=PORTS, peer_candidate_ports=PORTS)
                for pcap in root.glob("*.pcap"):
                    pcap.unlink(missing_ok=True)
                counter_delta = {}
                for field in ("forward_packets_by_side", "presnat_packets_by_side"):
                    before = before_counters.get(field, {})
                    after = after_counters.get(field, {})
                    counter_delta[field] = {side: max(0, int(after.get(side, 0)) - int(before.get(side, 0)))
                                            for side in ("a", "b")}
                send_times = {side: item.get("sent_at_ns") for side, item in worker_results.items()
                              if item.get("sent_at_ns") is not None}
                simultaneous_delta_ms = None
                if len(send_times) == 2:
                    simultaneous_delta_ms = round(abs(send_times["a"] - send_times["b"]) / 1_000_000, 3)
                results.append({
                    "pattern": pattern["name"], "seed": seed, "status": "COMPLETED",
                    "fresh_namespace_state": True, "pre_send_conntrack": before_ct,
                    "post_send_conntrack": after_ct, "route": route,
                    "nft_trace": trace, "packet_capture": _compact_packet_capture(capture),
                    "exact_counter_deltas": counter_delta,
                    "mapping_rule_hits": network.snapshot_ice_stable_mapping(),
                    "wan_state_before": before_egress, "wan_state_after": after_egress,
                    "worker_sends": {side: {"send_requested": item["send_requested"],
                                             "bytes_sent": item["bytes_sent"],
                                             "send_errno": item["send_errno"]}
                                     for side, item in worker_results.items()},
                    "simultaneous_send_skew_ms": simultaneous_delta_ms,
                    "mapping_filtering_fidelity": "APPROXIMATED_LINUX_NFTABLES_CONNTRACK",
                    "filter_rules_unchanged": True, "static_inbound_mapping": False,
                    "relay_or_stun_used": False, "namespace_cleanup": "PENDING",
                    "outer_link_cleanup": "PENDING",
                })
            except (LabError, OSError, subprocess.SubprocessError, ValueError, json.JSONDecodeError) as exc:
                failure = {"status": "INCONCLUSIVE", "reason_code": getattr(exc, "code", "lab_setup_failed")}
                break
            finally:
                if monitors:
                    _stop_trace(monitors)
                if network is not None:
                    try:
                        if network.packet_captures:
                            network.stop_packet_captures()
                        namespace_cleaned = network.cleanup()
                    except BaseException:
                        namespace_cleaned = False
                    try:
                        links_cleaned = _delete_outer_lab_links(network)
                    except BaseException:
                        links_cleaned = False
                    if results and results[-1].get("pattern") == pattern["name"]:
                        results[-1]["namespace_cleanup"] = "PASS" if namespace_cleaned else "FAIL"
                        results[-1]["outer_link_cleanup"] = "PASS" if links_cleaned else "FAIL"
                shutil.rmtree(case_dir, ignore_errors=True)
        shutil.rmtree(root, ignore_errors=True)
        return {"status": "COMPLETED" if len(results) == len(SEQUENCES) and failure is None else "INCONCLUSIVE",
                "scope": "PLAIN_UDP_NAT_CONNTRACK_ONLY", "checkpoint": "8cb4380d402bfa4733ace324b4e7174179c9ff38",
                "sequence_results": results, "failure": failure,
                "kernel_tracepoints": _available_tracepoints(),
                "resource_snapshot": resource_summary(), "external_network_access": False,
                "host_network_namespace_modified": False, "raw_addresses_or_payload_retained": False,
                "task_artifacts_removed": not root.exists()}
    finally:
        shutil.rmtree(root, ignore_errors=True)


def _available_tracepoints() -> dict[str, Any]:
    """Read-only report of potentially useful existing kernel tracepoints."""
    paths = (Path("/sys/kernel/tracing/available_events"),
             Path("/sys/kernel/debug/tracing/available_events"))
    for path in paths:
        try:
            lines = path.read_text(encoding="ascii", errors="replace").splitlines()
            selected = [line for line in lines if any(token in line.casefold()
                                                        for token in ("conntrack", "nf_nat", "kfree_skb"))]
            return {"status": "AVAILABLE_READ_ONLY", "matching_event_names": selected[:64],
                    "events_enabled_or_changed": False}
        except OSError:
            continue
    return {"status": "UNAVAILABLE", "reason_code": "tracefs_events_not_readable",
            "events_enabled_or_changed": False}


def run_stable_eim_reference(seed: int = 20261223) -> dict[str, Any]:
    """Validate transparent EIM/APDF behavior with ordinary UDP, before Core tests."""
    resources = resource_summary()
    allowed, reason = resource_budget_allowed(resources)
    if not allowed:
        return {"status": "NOT_RUN", "reason_code": "resource_guard", "reason": reason,
                "resources": resources, "external_network_access": False,
                "host_network_namespace_modified": False}
    root = Path(tempfile.mkdtemp(prefix="prnl-eim-reference-", dir="/var/tmp"))
    os.chmod(root, 0o700)
    cases: list[dict[str, Any]] = []
    failure: dict[str, Any] | None = None
    patterns = (
        {"name": "simultaneous", "offset_ms": {"a": 0, "b": 0}, "send": {"a": True, "b": True}},
        {"name": "a-first-200ms", "offset_ms": {"a": 0, "b": 200}, "send": {"a": True, "b": True}},
        {"name": "b-first-200ms", "offset_ms": {"a": 200, "b": 0}, "send": {"a": True, "b": True}},
        {"name": "no-previous-peer-inbound", "offset_ms": {"a": 200, "b": 0},
         "send": {"a": False, "b": True}},
    )
    try:
        for index, pattern in enumerate(patterns):
            allowed, reason = resource_budget_allowed(resource_summary())
            if not allowed:
                failure = {"status": "NOT_RUN", "reason_code": "resource_guard", "reason": reason}
                break
            network: NamespaceLab | None = None
            capture_started = False
            try:
                case_dir = root / f"case-{index}"
                case_dir.mkdir(mode=0o700)
                network = NamespaceLab(seed=seed)
                network.build_topology("nat-nat")
                network.add_public_device("coordinator", "8.8.8.10/24")
                network._start_local_stun_observer("coordinator", "8.8.8.10", 3478)
                status_paths: dict[str, Path] = {}
                for side, endpoint, remote in (("a", "peer-a", "peer-b"), ("b", "peer-b", "peer-a")):
                    status_paths[side] = network.start_stable_eim_reference(
                        endpoint, {network.endpoint_public_ips[remote], "8.8.8.10"}, case_dir,
                        seed=seed + index * 4 + (1 if side == "a" else 2))
                network.start_packet_captures(root)
                capture_started = True

                # The same internal IP:port probes two distinct destination IPs.
                mapping_observations: dict[str, list[dict[str, Any]]] = {"a": [], "b": []}
                for side, endpoint, remote in (("a", "peer-a", "peer-b"), ("b", "peer-b", "peer-a")):
                    for target in (remote, "coordinator"):
                        observed = network.probe_endpoint_mapping(
                            endpoint, target, seed=seed + index * 10 + len(mapping_observations[side]) + 1,
                            source_port=PORTS[side], reference_status_path=status_paths[side])
                        mapping_observations[side].append({
                            "status": observed.get("status", "INCONCLUSIVE"),
                            "mapped_endpoint_matches_expected": (
                                observed.get("mapped_endpoint_matches_expected_lab_endpoint") is True),
                            "port_matches_reference_socket": (
                                observed.get("mapped_port_matches_reference") is True),
                        })

                mapped_ports: dict[str, int] = {}
                for side, endpoint in (("a", "peer-a"), ("b", "peer-b")):
                    status = network.stable_eim_reference_status(endpoint, status_paths[side])
                    if status.get("status") != "RUNNING":
                        reason_code = status.get("reason_code", "stable_eim_worker_unavailable")
                        if not isinstance(reason_code, str) or not reason_code.replace("_", "").isalnum():
                            reason_code = "stable_eim_worker_unavailable"
                        raise LabError("EIM reference worker status was not live", reason_code[:64])
                    entries = [item for item in status.get("mappings", [])
                               if item.get("local_port") == PORTS[side]]
                    if len(entries) != 1:
                        raise LabError("EIM reference mapping was not independently observable",
                                       "stable_eim_mapping_count_unverified")
                    mapped_ports[side] = int(entries[0]["mapped_port"])
                if mapped_ports["a"] == mapped_ports["b"]:
                    raise LabError("separate allocators selected reciprocal peer tuple ports",
                                   "stable_eim_reciprocal_tuple_collision")

                workers = _run_workers(network, case_dir, pattern, mapped_ports=mapped_ports,
                                       delivery_check=True)
                time.sleep(0.3)
                final = {side: network.stable_eim_reference_status(f"peer-{side}", status_paths[side])
                         for side in ("a", "b")}
                capture = network.stop_packet_captures(
                    observed_candidate_ports=mapped_ports, peer_candidate_ports=mapped_ports)
                capture_started = False
                for pcap in root.glob("*.pcap"):
                    pcap.unlink(missing_ok=True)

                eim_valid = all(
                    len(mapping_observations[side]) == 2
                    and all(row["status"] == "PASS" and row["mapped_endpoint_matches_expected"]
                            and row["port_matches_reference_socket"] for row in mapping_observations[side])
                    for side in ("a", "b"))
                phase2_delivery = all(row.get("inbound_phase2") is True for row in workers.values())
                filtered = sum(int(final[side].get("inbound_filtered", 0) or 0) for side in ("a", "b")) > 0
                no_dnat = all(
                    "dnat to" not in network._ns(network.nat_routers[f"peer-{side}"][-1],
                                                 ["nft", "list", "table", "ip", "prnl_lab_nat"])
                    for side in ("a", "b"))
                filters = all(
                    "policy drop" in network._ns(network.nat_routers[f"peer-{side}"][-1],
                                                  ["nft", "list", "chain", "inet",
                                                   "prnl_lab_filter", "forward"])
                    and "ct state established,related accept" in network._ns(
                        network.nat_routers[f"peer-{side}"][-1],
                        ["nft", "list", "chain", "inet", "prnl_lab_filter", "forward"])
                    for side in ("a", "b"))
                negative_control = pattern["name"] == "no-previous-peer-inbound"
                negative_control_drop = (negative_control
                                         and not workers["a"].get("inbound_phase2")
                                         and int(final["a"].get("inbound_filtered", 0) or 0) > 0)
                # A simultaneous pair may authorize both exact tuples before
                # either inbound packet is processed, so no APDF drop is
                # expected in that cell. Delayed first packets and the explicit
                # negative control provide the filtering evidence.
                filter_evidence = (negative_control_drop if negative_control else
                                   filtered if pattern["name"] != "simultaneous" else True)
                success = (eim_valid and filter_evidence and no_dnat and filters
                           and (negative_control or phase2_delivery))
                compact = [{"side": item.get("side"), "interface": item.get("interface"),
                            "status": item.get("status"),
                            "peer_tuple_out": item.get("udp_peer_candidate_tuple_outbound_exact", 0),
                            "peer_tuple_in": item.get("udp_peer_candidate_tuple_inbound_exact", 0)}
                           for item in capture.get("captures", [])]
                cases.append({
                    "sequence": pattern["name"], "seed": seed + index,
                    "status": "PASS" if success else "FAIL", "fresh_nat_state": True,
                    "mapping_model": "EIM_VERIFIED_SAME_INTERNAL_TUPLE_TO_TWO_DESTINATION_IPS",
                    "filtering_model": "APDF_VERIFIED_BY_EXACT_DESTINATION_STATE",
                    "port_preservation": False, "forced_single_port_snat": False,
                    "mapped_ports_equal_across_peers": False,
                    "mapping_observations": mapping_observations,
                    "phase1_delivery": {side: workers[side].get("inbound_phase1", False)
                                        for side in ("a", "b")},
                    "phase2_bidirectional_delivery": phase2_delivery,
                    "unsolicited_peer_packet_filtered": filtered,
                    "static_inbound_mapping": not no_dnat,
                    "stateful_filter_policy_preserved": filters,
                    "packet_capture": {"status": capture.get("status", "INCONCLUSIVE"),
                                       "capture_count": capture.get("capture_count", 0),
                                       "interfaces": compact, "raw_packets_retained": False},
                    "worker_counters": {side: {key: final[side].get(key, 0) for key in
                                                ("mapping_created", "outbound_packets", "inbound_allowed",
                                                 "inbound_filtered", "malformed_packets", "resource_drops")}
                                         for side in ("a", "b")},
                    "external_network_access": False,
                })
            except (LabError, OSError, subprocess.SubprocessError, ValueError, json.JSONDecodeError) as exc:
                failure = {"status": "INCONCLUSIVE",
                           "reason_code": getattr(exc, "code", type(exc).__name__.casefold())}
                break
            finally:
                if network is not None:
                    if capture_started:
                        try:
                            network.stop_packet_captures()
                        except (LabError, OSError):
                            pass
                    try:
                        cleaned = network.cleanup()
                    except BaseException:
                        cleaned = False
                    links_cleaned = _delete_outer_lab_links(network)
                    if cases and cases[-1].get("sequence") == pattern["name"]:
                        cases[-1]["namespace_cleanup"] = "PASS" if cleaned else "FAIL"
                        cases[-1]["outer_link_cleanup"] = "PASS" if links_cleaned else "FAIL"
                if 'case_dir' in locals():
                    shutil.rmtree(case_dir, ignore_errors=True)
        overall = ("PASS" if len(cases) == len(patterns) and failure is None
                   and all(item.get("status") == "PASS" and item.get("namespace_cleanup") == "PASS"
                           and item.get("outer_link_cleanup") == "PASS" for item in cases)
                   else failure.get("status", "FAIL") if failure else "FAIL")
        return {"status": overall, "scope": "TRANSPARENT_TEST_ONLY_IPV4_UDP_EIM_APDF",
                "sequence_results": cases, "failure": failure,
                "raw_addresses_or_payload_retained": False,
                "external_network_access": False, "host_network_namespace_modified": False,
                "resource_snapshot": resource_summary()}
    finally:
        shutil.rmtree(root, ignore_errors=True)


def run_transparent_udp_mapping_calibration(seed: int = 20261223) -> dict[str, Any]:
    """Validate mapping reuse on the real transparent TUN path with ordinary STUN UDP."""
    resources = resource_summary()
    allowed, reason = resource_budget_allowed(resources)
    if not allowed:
        return {"status": "NOT_RUN", "reason_code": "resource_guard", "reason": reason,
                "resources": resources, "external_network_access": False,
                "host_network_namespace_modified": False}
    root = Path(tempfile.mkdtemp(prefix="prnl-transparent-udp-calibration-", dir="/var/tmp"))
    os.chmod(root, 0o700)
    models = ("endpoint-independent", "address-dependent", "address-port-dependent")
    cases: list[dict[str, Any]] = []
    failure: dict[str, Any] | None = None
    try:
        for index, model in enumerate(models):
            allowed, reason = resource_budget_allowed(resource_summary())
            if not allowed:
                failure = {"status": "NOT_RUN", "reason_code": "resource_guard", "reason": reason}
                break
            network: NamespaceLab | None = None
            capture_started = False
            status = "FAIL"
            case_dir = root / f"model-{index}"
            case_dir.mkdir(mode=0o700)
            try:
                network = NamespaceLab(seed=seed + index)
                network.build_topology("nat-nat")
                network.add_public_device("coordinator", "8.8.8.10/24")
                network._start_local_stun_observer("coordinator", "8.8.8.10", 3478)
                network._start_local_stun_observer("coordinator", "8.8.8.10", 3479)
                endpoint = "peer-a"
                status_path = network.start_transparent_udp_reference(
                    endpoint, {network.endpoint_public_ips["peer-b"], "8.8.8.10"}, case_dir,
                    seed=seed + index + 1, mapping=model,
                    filtering="address-port-dependent")
                network.start_packet_captures(root)
                capture_started = True

                # Reuse the same internal UDP tuple while probing different IPs
                # and then a different port on the same IP.
                probes = (("peer-b", 3478), ("coordinator", 3478), ("coordinator", 3479))
                observations: list[dict[str, Any]] = []
                mapped_ports: list[int] = []
                for probe_index, (target, target_port) in enumerate(probes):
                    observed = network.probe_endpoint_mapping(
                        endpoint, target, seed=seed + index * 10 + probe_index + 1,
                        source_port=PORTS["a"], target_port=target_port,
                        reference_status_path=status_path, mapping=model,
                        filtering="address-port-dependent")
                    mapped_port = observed.get("mapped_port")
                    if isinstance(mapped_port, int):
                        mapped_ports.append(mapped_port)
                    observations.append({
                        "observer_exchange": observed.get("status", "INCONCLUSIVE"),
                        "source_tuple_matches_tun_mapping": (
                            observed.get("mapped_port_matches_reference") is True),
                    })

                worker = network.transparent_udp_reference_status(
                    endpoint, status_path, mapping=model,
                    filtering="address-port-dependent")
                entries = [item for item in worker.get("mappings", [])
                           if isinstance(item, dict) and item.get("local_port") == PORTS["a"]]
                mapped_count = len({item.get("mapped_port") for item in entries
                                    if isinstance(item.get("mapped_port"), int)})
                expected_count = {"endpoint-independent": 1,
                                  "address-dependent": 2,
                                  "address-port-dependent": 3}[model]
                relation_ok = (
                    len(mapped_ports) == 3
                    and (mapped_ports[0] == mapped_ports[1] == mapped_ports[2]
                         if model == "endpoint-independent" else
                         mapped_ports[0] != mapped_ports[1] and mapped_ports[1] == mapped_ports[2]
                         if model == "address-dependent" else
                         len(set(mapped_ports)) == 3)
                )
                model_ok = (worker.get("status") == "RUNNING"
                            and len(observations) == 3
                            and all(row["observer_exchange"] == "PASS"
                                    and row["source_tuple_matches_tun_mapping"] for row in observations)
                            and mapped_count == expected_count and relation_ok)
                packet_capture = network.stop_packet_captures()
                capture_started = False
                captures = packet_capture.get("captures", [])
                observed_packet_count = sum(int(item.get("packets", 0) or 0) for item in captures)
                wan_packet_count = sum(int(item.get("udp_packets", 0) or 0) for item in captures
                                       if item.get("side") == "A" and item.get("interface") == "wan0")
                capture_evidence = (packet_capture.get("capture_count", 0) >= 2
                                    and wan_packet_count >= 3)
                status = "PASS" if model_ok and capture_evidence else "INCONCLUSIVE"
                cases.append({
                    "mapping_model": model,
                    "filtering_model": "address-port-dependent",
                    "status": status,
                    "fresh_nat_state": True,
                    "independent_udp_observations": observations,
                    "mapped_tuple_count_matches_model": mapped_count == expected_count,
                    "destination_relation_matches_model": relation_ok,
                    "packet_capture_status": packet_capture.get("status", "INCONCLUSIVE"),
                    "initiating_nat_wan_udp_capture_verified": capture_evidence,
                    "initiating_nat_wan_udp_packet_count": wan_packet_count,
                    "captured_packet_count": observed_packet_count,
                    "static_inbound_mapping": False,
                    "forced_single_port_snat": False,
                    "raw_addresses_or_mapped_ports_retained": False,
                    "external_network_access": False,
                })
            except (LabError, OSError, subprocess.SubprocessError, ValueError, json.JSONDecodeError) as exc:
                failure = {"status": "INCONCLUSIVE",
                           "reason_code": getattr(exc, "code", type(exc).__name__.casefold())}
                break
            finally:
                if network is not None:
                    if capture_started:
                        try:
                            network.stop_packet_captures()
                        except (LabError, OSError):
                            pass
                    try:
                        cleaned = network.cleanup()
                    except BaseException:
                        cleaned = False
                    links_cleaned = _delete_outer_lab_links(network)
                else:
                    cleaned = links_cleaned = True
                for pcap in root.glob("*.pcap"):
                    pcap.unlink(missing_ok=True)
                if cases and cases[-1].get("mapping_model") == model:
                    cases[-1]["namespace_cleanup"] = "PASS" if cleaned else "FAIL"
                    cases[-1]["outer_link_cleanup"] = "PASS" if links_cleaned else "FAIL"
                shutil.rmtree(case_dir, ignore_errors=True)

        complete = (len(cases) == len(models) and failure is None
                    and all(row.get("status") == "PASS"
                            and row.get("namespace_cleanup") == "PASS"
                            and row.get("outer_link_cleanup") == "PASS" for row in cases))
        return {"status": "PASS" if complete else failure.get("status", "FAIL") if failure else "FAIL",
                "scope": "TRANSPARENT_TUN_MAPPING_ONLY_ORDINARY_UDP",
                "model_results": cases, "failure": failure,
                "filtering_vectors": "See packet-verified transparent mapping/filtering unit vectors",
                "external_network_access": False, "host_network_namespace_modified": False,
                "resource_snapshot": resource_summary()}
    finally:
        shutil.rmtree(root, ignore_errors=True)
