"""Rootless Linux network-namespace backend for bounded local experiments."""

from __future__ import annotations

import json
import ipaddress
import os
import platform
import re
import selectors
import shutil
import signal
import struct
import subprocess
import sys
import time
from pathlib import Path
from typing import Any

from lab.models import (APPROXIMATED, LAB_STATIC_QUIC_FORWARD_PORT, SUPPORTED,
                        TOPOLOGIES, UNSUPPORTED)


TASK_TEMP_ROOT = Path("/var/tmp")
MIN_FREE_BYTES = 5 * 1024**3
MAX_NAMESPACES = 10
MAX_DELAY_MS = 2000
MAX_LOSS_PERCENT = 50.0
MAX_CAPTURE_PACKETS = 2048
MAX_CAPTURE_BYTES = 2 * 1024 * 1024


class LabError(RuntimeError):
    def __init__(self, message: str, code: str = "lab_error") -> None:
        super().__init__(message)
        self.code = code


def _decode_captured_transport(packet: bytes, link_type: int) -> tuple[str, str, int, int, int, int, bool] | None:
    """Decode bounded packet fields; never retain payload or raw endpoint data in reports."""
    offset = 0
    ether_type = 0
    if link_type == 1:  # Ethernet
        if len(packet) < 14:
            return None
        ether_type = int.from_bytes(packet[12:14], "big")
        offset = 14
        while ether_type in {0x8100, 0x88A8}:
            if len(packet) < offset + 4:
                return None
            ether_type = int.from_bytes(packet[offset + 2:offset + 4], "big")
            offset += 4
    elif link_type == 101:  # DLT_RAW
        if not packet:
            return None
        ether_type = 0x0800 if packet[0] >> 4 == 4 else 0x86DD if packet[0] >> 4 == 6 else 0
    else:
        return None

    if ether_type == 0x0800:
        if len(packet) < offset + 20:
            return None
        header_length = (packet[offset] & 0x0F) * 4
        if header_length < 20 or len(packet) < offset + header_length:
            return None
        protocol = packet[offset + 9]
        source = str(ipaddress.IPv4Address(packet[offset + 12:offset + 16]))
        destination = str(ipaddress.IPv4Address(packet[offset + 16:offset + 20]))
        transport_offset = offset + header_length
    elif ether_type == 0x86DD:
        if len(packet) < offset + 40:
            return None
        protocol = packet[offset + 6]
        source = str(ipaddress.IPv6Address(packet[offset + 8:offset + 24]))
        destination = str(ipaddress.IPv6Address(packet[offset + 24:offset + 40]))
        transport_offset = offset + 40
    else:
        return None

    if protocol == 17 and len(packet) >= transport_offset + 8:
        source_port, destination_port = struct.unpack_from("!HH", packet, transport_offset)
        payload_offset = transport_offset + 8
        stun_length = int.from_bytes(packet[payload_offset + 2:payload_offset + 4], "big") if len(packet) >= payload_offset + 20 else -1
        is_stun = (stun_length >= 0 and stun_length % 4 == 0
                   and packet[payload_offset + 4:payload_offset + 8] == b"\x21\x12\xa4\x42"
                   and payload_offset + 20 + stun_length <= len(packet))
        return source, destination, protocol, source_port, destination_port, 0, is_stun
    if protocol == 6 and len(packet) >= transport_offset + 20:
        source_port, destination_port = struct.unpack_from("!HH", packet, transport_offset)
        tcp_flags = packet[transport_offset + 13]
        return source, destination, protocol, source_port, destination_port, tcp_flags, False
    return source, destination, protocol, 0, 0, 0, False


def _summarize_pcap(path: Path, outbound_addresses: set[str], interface: str,
                    inbound_addresses: set[str] | None = None,
                    peer_addresses: set[str] | None = None,
                    service_addresses: set[str] | None = None,
                    service_ports: set[int] | None = None) -> dict[str, Any]:
    if not path.is_file() or path.is_symlink() or path.stat().st_size > MAX_CAPTURE_BYTES:
        return {"status": "INCONCLUSIVE", "reason": "capture_missing_or_oversized"}
    raw = path.read_bytes()
    if len(raw) < 24:
        return {"status": "INCONCLUSIVE", "reason": "capture_header_missing"}
    endian_by_magic = {
        b"\xd4\xc3\xb2\xa1": "<",
        b"\xa1\xb2\xc3\xd4": ">",
        b"\x4d\x3c\xb2\xa1": "<",
        b"\xa1\xb2\x3c\x4d": ">",
    }
    endian = endian_by_magic.get(raw[:4])
    if endian is None:
        return {"status": "INCONCLUSIVE", "reason": "capture_format_unsupported"}
    link_type = struct.unpack_from(endian + "I", raw, 20)[0]
    counts = {"packets": 0, "ipv4_packets": 0, "ipv6_packets": 0,
              "udp_packets": 0, "tcp_packets": 0, "udp_stun_packets": 0, "udp_ice_check_packets": 0,
              "udp_application_packets": 0, "udp_outbound_packets": 0,
              "udp_inbound_packets": 0, "udp_peer_outbound_packets": 0,
              "udp_peer_inbound_packets": 0, "tcp_outbound_packets": 0,
              "tcp_inbound_packets": 0, "tcp_syn_outbound_packets": 0,
              "tcp_syn_inbound_packets": 0, "tcp_syn_ack_outbound_packets": 0,
              "tcp_syn_ack_inbound_packets": 0, "tcp_rst_packets": 0,
              "tcp_peer_syn_outbound_packets": 0, "tcp_peer_syn_inbound_packets": 0,
              "tcp_peer_syn_ack_outbound_packets": 0, "tcp_peer_syn_ack_inbound_packets": 0}
    counts.update({"tcp_service_outbound_packets": 0, "tcp_service_inbound_packets": 0,
                   "tcp_service_syn_outbound_packets": 0, "tcp_service_syn_ack_inbound_packets": 0})
    udp_source_ports: set[int] = set()
    udp_targets: set[tuple[str, int]] = set()
    offset = 24
    while offset + 16 <= len(raw):
        _, _, captured_length, _ = struct.unpack_from(endian + "IIII", raw, offset)
        offset += 16
        if captured_length > 65536 or offset + captured_length > len(raw):
            return {"status": "INCONCLUSIVE", "reason": "capture_record_invalid"}
        packet = raw[offset:offset + captured_length]
        offset += captured_length
        decoded = _decode_captured_transport(packet, link_type)
        if decoded is None:
            continue
        source, destination, protocol, source_port, destination_port, tcp_flags, is_stun = decoded
        counts["packets"] += 1
        counts["ipv6_packets" if ":" in source else "ipv4_packets"] += 1
        outgoing = source in outbound_addresses
        incoming = destination in (inbound_addresses if inbound_addresses is not None else outbound_addresses)
        if protocol == 17:
            counts["udp_packets"] += 1
            if source_port == 3478 or destination_port == 3478:
                counts["udp_stun_packets"] += 1
            if is_stun:
                if source_port != 3478 and destination_port != 3478:
                    counts["udp_ice_check_packets"] += 1
            else:
                counts["udp_application_packets"] += 1
            if outgoing:
                counts["udp_outbound_packets"] += 1
                if peer_addresses and destination in peer_addresses:
                    counts["udp_peer_outbound_packets"] += 1
                if interface == "wan0" and destination_port != 3478:
                    udp_source_ports.add(source_port)
                    udp_targets.add((destination, destination_port))
            elif incoming:
                counts["udp_inbound_packets"] += 1
                if peer_addresses and source in peer_addresses:
                    counts["udp_peer_inbound_packets"] += 1
        elif protocol == 6:
            counts["tcp_packets"] += 1
            syn = bool(tcp_flags & 0x02)
            ack = bool(tcp_flags & 0x10)
            syn_ack = syn and ack
            if tcp_flags & 0x04:
                counts["tcp_rst_packets"] += 1
            if outgoing:
                counts["tcp_outbound_packets"] += 1
                if (service_addresses and service_ports and destination in service_addresses
                        and destination_port in service_ports):
                    counts["tcp_service_outbound_packets"] += 1
                if syn and not ack:
                    counts["tcp_syn_outbound_packets"] += 1
                    if (service_addresses and service_ports and destination in service_addresses
                            and destination_port in service_ports):
                        counts["tcp_service_syn_outbound_packets"] += 1
                    if peer_addresses and destination in peer_addresses:
                        counts["tcp_peer_syn_outbound_packets"] += 1
                if syn_ack:
                    counts["tcp_syn_ack_outbound_packets"] += 1
                    if peer_addresses and destination in peer_addresses:
                        counts["tcp_peer_syn_ack_outbound_packets"] += 1
            elif incoming:
                counts["tcp_inbound_packets"] += 1
                if (service_addresses and service_ports and source in service_addresses
                        and source_port in service_ports):
                    counts["tcp_service_inbound_packets"] += 1
                if syn and not ack:
                    counts["tcp_syn_inbound_packets"] += 1
                    if peer_addresses and source in peer_addresses:
                        counts["tcp_peer_syn_inbound_packets"] += 1
                if syn_ack:
                    counts["tcp_syn_ack_inbound_packets"] += 1
                    if (service_addresses and service_ports and source in service_addresses
                            and source_port in service_ports):
                        counts["tcp_service_syn_ack_inbound_packets"] += 1
                    if peer_addresses and source in peer_addresses:
                        counts["tcp_peer_syn_ack_inbound_packets"] += 1
    counts["distinct_wan_udp_source_ports"] = len(udp_source_ports) if interface == "wan0" else 0
    counts["distinct_wan_udp_targets"] = len(udp_targets) if interface == "wan0" else 0
    counts["status"] = "INCONCLUSIVE" if counts["packets"] == 0 else "PASS"
    if counts["packets"] == 0:
        counts["reason"] = "capture_empty"
    return counts


def _summarize_conntrack(text: str, *, observed_candidate_port: int | None = None,
                         peer_public_ip: str | None = None) -> dict[str, Any]:
    if len(text.encode("utf-8", errors="replace")) > 256 * 1024:
        return {"status": "INCONCLUSIVE", "reason": "conntrack_snapshot_oversized"}
    udp_entries = tcp_entries = udp_unreplied = udp_assured = 0
    tcp_unreplied = tcp_assured = tcp_preserved_ports = 0
    udp_sockets: set[tuple[str, str, str]] = set()
    udp_remote_tuples: set[tuple[str, str, str, str]] = set()
    udp_external_ports: set[str] = set()
    mapping_ports_by_socket: dict[tuple[str, str, str], set[str]] = {}
    tcp_sockets: set[tuple[str, str, str]] = set()
    tcp_remote_tuples: set[tuple[str, str, str, str]] = set()
    tcp_external_ports: set[str] = set()
    tcp_mapping_ports_by_socket: dict[tuple[str, str, str], set[str]] = {}
    tcp_remotes_by_socket: dict[tuple[str, str, str], set[tuple[str, str]]] = {}
    candidate_peer_tuples = candidate_port_matches = candidate_port_mismatches = 0
    udp_source_ports_preserved = udp_source_ports_remapped = 0
    for line in text.splitlines():
        fields = line.split()
        if len(fields) < 8 or fields[2] not in {"udp", "tcp"}:
            continue
        source = re.findall(r"\bsrc=([^\s]+)", line)
        destination = re.findall(r"\bdst=([^\s]+)", line)
        source_port = re.findall(r"\bsport=([0-9]+)", line)
        destination_port = re.findall(r"\bdport=([0-9]+)", line)
        if min(len(source), len(destination), len(source_port), len(destination_port)) < 2:
            continue
        protocol = fields[2]
        if protocol == "tcp":
            tcp_entries += 1
            if "[UNREPLIED]" in line:
                tcp_unreplied += 1
            if "[ASSURED]" in line:
                tcp_assured += 1
            local_socket = (protocol, source[0], source_port[0])
            tcp_sockets.add(local_socket)
            tcp_remote_tuples.add((source[0], source_port[0], destination[0], destination_port[0]))
            tcp_remotes_by_socket.setdefault(local_socket, set()).add((destination[0], destination_port[0]))
            mapped_port = destination_port[1]
            tcp_external_ports.add(mapped_port)
            tcp_mapping_ports_by_socket.setdefault(local_socket, set()).add(mapped_port)
            if mapped_port == source_port[0]:
                tcp_preserved_ports += 1
            continue
        udp_entries += 1
        if "[UNREPLIED]" in line:
            udp_unreplied += 1
        if "[ASSURED]" in line:
            udp_assured += 1
        local_socket = (protocol, source[0], source_port[0])
        udp_sockets.add(local_socket)
        udp_remote_tuples.add((source[0], source_port[0], destination[0], destination_port[0]))
        mapped_port = destination_port[1]
        udp_external_ports.add(mapped_port)
        mapping_ports_by_socket.setdefault(local_socket, set()).add(mapped_port)
        if int(mapped_port) == int(source_port[0]):
            udp_source_ports_preserved += 1
        else:
            udp_source_ports_remapped += 1
        if (peer_public_ip is not None and destination[0] == peer_public_ip
                and int(destination_port[0]) != 3478):
            candidate_peer_tuples += 1
            if observed_candidate_port is not None:
                if int(mapped_port) == observed_candidate_port:
                    candidate_port_matches += 1
                else:
                    candidate_port_mismatches += 1
    return {
        "status": "PASS",
        "udp_entries": udp_entries,
        "tcp_entries": tcp_entries,
        "udp_unreplied_entries": udp_unreplied,
        "udp_assured_entries": udp_assured,
        "distinct_udp_local_sockets": len(udp_sockets),
        "distinct_udp_remote_tuples": len(udp_remote_tuples),
        "distinct_udp_external_mapping_ports": len(udp_external_ports),
        "udp_entries_with_source_port_preserved": udp_source_ports_preserved,
        "udp_entries_with_source_port_remapped": udp_source_ports_remapped,
        "local_sockets_with_multiple_external_ports": sum(
            1 for ports in mapping_ports_by_socket.values() if len(ports) > 1),
        "peer_candidate_mapping_tuples": candidate_peer_tuples,
        "peer_candidate_mapping_port_matches": candidate_port_matches,
        "peer_candidate_mapping_port_mismatches": candidate_port_mismatches,
        "tcp_unreplied_entries": tcp_unreplied,
        "tcp_assured_entries": tcp_assured,
        "distinct_tcp_local_sockets": len(tcp_sockets),
        "distinct_tcp_remote_tuples": len(tcp_remote_tuples),
        "distinct_tcp_external_mapping_ports": len(tcp_external_ports),
        "tcp_sockets_with_multiple_remote_tuples": sum(
            1 for remotes in tcp_remotes_by_socket.values() if len(remotes) > 1),
        "tcp_sockets_with_multiple_external_ports": sum(
            1 for ports in tcp_mapping_ports_by_socket.values() if len(ports) > 1),
        "tcp_entries_with_source_port_preserved": tcp_preserved_ports,
    }


def resource_summary(path: Path = TASK_TEMP_ROOT) -> dict[str, Any]:
    disk = shutil.disk_usage(path)
    available_bytes = None
    swap_free_bytes = None
    try:
        for line in Path("/proc/meminfo").read_text(encoding="ascii").splitlines():
            key, _, value = line.partition(":")
            if key in {"MemAvailable", "SwapFree"}:
                amount = int(value.split()[0]) * 1024
                if key == "MemAvailable":
                    available_bytes = amount
                else:
                    swap_free_bytes = amount
    except (OSError, ValueError, IndexError):
        pass
    pressure: dict[str, float | None] = {"some_avg10": None, "full_avg10": None}
    try:
        for line in Path("/proc/pressure/memory").read_text(encoding="ascii").splitlines():
            kind, *fields = line.split()
            if kind not in {"some", "full"}:
                continue
            avg10 = next((field.partition("=")[2] for field in fields
                          if field.startswith("avg10=")), None)
            if avg10 is not None:
                pressure[f"{kind}_avg10"] = float(avg10)
    except (OSError, ValueError):
        pass
    oom_kill_count = None
    try:
        for line in Path("/proc/vmstat").read_text(encoding="ascii").splitlines():
            key, _, value = line.partition(" ")
            if key == "oom_kill":
                oom_kill_count = int(value)
                break
    except (OSError, ValueError):
        pass
    try:
        load = [round(value, 2) for value in os.getloadavg()]
    except OSError:
        load = []
    return {
        "task_temp_free_bytes": disk.free,
        "memory_available_bytes": available_bytes,
        "swap_free_bytes": swap_free_bytes,
        "memory_pressure": pressure,
        "oom_kill_count": oom_kill_count,
        "logical_cpu_count": os.cpu_count() or 1,
        "load_average": load,
        "max_parallel_cores": 3,
        "max_namespaces": MAX_NAMESPACES,
    }


def resource_budget_allowed(resources: dict[str, Any]) -> tuple[bool, str | None]:
    """Reject only low-disk or materially unsafe memory-pressure conditions."""
    if resources.get("task_temp_free_bytes", 0) < MIN_FREE_BYTES:
        return False, "less than 5 GiB free on task temporary storage"

    available = resources.get("memory_available_bytes")
    if not isinstance(available, int):
        return False, "available memory could not be measured"
    if available < 256 * 1024**2:
        return False, "critically low available memory"

    pressure = resources.get("memory_pressure")
    full_avg10 = pressure.get("full_avg10") if isinstance(pressure, dict) else None
    if isinstance(full_avg10, (int, float)) and full_avg10 >= 5.0:
        return False, "sustained full memory pressure"

    if available < 512 * 1024**2:
        swap_free = resources.get("swap_free_bytes")
        if not isinstance(swap_free, int) or swap_free < 1024 * 1024**2:
            return False, "low available memory with less than 1 GiB swap free"
    return True, None


def _capture(args: list[str], *, input_text: str | None = None, timeout: float = 5.0,
             check: bool = True) -> subprocess.CompletedProcess[str]:
    try:
        result = subprocess.run(args, input=input_text, text=True, stdout=subprocess.PIPE,
                                stderr=subprocess.PIPE, timeout=timeout, check=False)
    except (OSError, subprocess.TimeoutExpired) as exc:
        raise LabError(f"isolated command could not complete: {Path(args[0]).name}", "tool_execution_failed") from exc
    if check and result.returncode != 0:
        raise LabError(f"isolated command failed: {Path(args[0]).name}", "isolated_network_setup_failed")
    return result


def preflight() -> dict[str, Any]:
    tools = {name: shutil.which(name) for name in ("unshare", "nsenter", "ip", "nft", "tc", "sysctl")}
    missing = sorted(name for name, path in tools.items() if not path)
    resources = resource_summary()
    result: dict[str, Any] = {
        "platform": platform.system(),
        "tools": {name: path is not None for name, path in tools.items()},
        "resources": resources,
        "external_network_access": False,
        "host_network_namespace_modified": False,
        "root_required_for_controller": False,
        "bounded_packet_capture_available": shutil.which("tcpdump") is not None,
    }
    if platform.system() != "Linux":
        result.update(status=UNSUPPORTED, reason="The namespace backend is Linux-only; portable scenario definitions remain available.")
        return result
    if missing:
        result.update(status=UNSUPPORTED, reason="Required local tools are missing: " + ", ".join(missing))
        return result
    if resources["task_temp_free_bytes"] < MIN_FREE_BYTES:
        result.update(status=UNSUPPORTED, reason="Task temporary filesystem has less than 5 GiB free.")
        return result
    probe = (
        "set -eu; ip link set lo up; ip link add lab-check-a type veth peer name lab-check-b; "
        "nft add table inet prnl_lab_check; tc qdisc add dev lo root netem delay 1ms; "
        "ip link show lab-check-a >/dev/null; nft list table inet prnl_lab_check >/dev/null; "
        "tc qdisc show dev lo >/dev/null"
    )
    command = [tools["unshare"], "--user", "--map-root-user", "--net", "--", "sh", "-c", probe]
    checked = _capture(command, timeout=12, check=False)
    if checked.returncode != 0:
        result.update(status=UNSUPPORTED,
                      reason="Rootless user/network namespace or isolated veth/nft/tc capability is unavailable.",
                      required_permission="Enable unprivileged user namespaces and allow network administration inside that user namespace; no host sysctl change is performed by the lab.")
        return result
    result.update(status=SUPPORTED, rootless_user_netns=True, veth=True, nft=True, tc_netem=True,
                  required_permission="none on this host")
    return result


class NamespaceLab:
    def __init__(self, *, seed: int = 1, delay_ms: int = 0, loss_percent: float = 0.0) -> None:
        if delay_ms < 0 or delay_ms > MAX_DELAY_MS:
            raise LabError(f"delay must be 0..{MAX_DELAY_MS} ms", "invalid_condition")
        if loss_percent < 0 or loss_percent > MAX_LOSS_PERCENT:
            raise LabError(f"loss must be 0..{MAX_LOSS_PERCENT:g} percent", "invalid_condition")
        if platform.system() != "Linux":
            raise LabError("network namespaces are supported only on Linux", "unsupported_platform")
        if not os.environ.get("PRNL_LAB_INNER"):
            raise LabError("controller must run in its task-owned rootless user/network namespace", "isolation_not_active")
        parent_inode = os.environ.get("PRNL_LAB_PARENT_NETNS_INO", "")
        if parent_inode and str(os.stat("/proc/self/ns/net").st_ino) == parent_inode:
            raise LabError("controller is still in the caller's network namespace", "isolation_not_active")
        self.delay_ms = delay_ms
        self.loss_percent = loss_percent
        self.seed = seed
        self.holders: dict[str, subprocess.Popen[bytes]] = {}
        self.workers: dict[str, subprocess.Popen[bytes]] = {}
        self.packet_captures: dict[str, dict[str, Any]] = {}
        self.observer_bindings: set[tuple[str, int]] = set()
        self.endpoint_ips: dict[str, str] = {}
        self.endpoint_public_ips: dict[str, str] = {}
        self.nat_routers: dict[str, list[str]] = {}
        self.host_ifaces: set[str] = {"lo"}
        self.root_netns_inode = os.stat("/proc/self/ns/net").st_ino
        self._run(["ip", "link", "set", "lo", "up"])
        self._run(["ip", "link", "add", "lab-ix", "type", "bridge"])
        self._run(["ip", "addr", "add", "8.8.8.1/24", "dev", "lab-ix"])
        self._run(["ip", "link", "set", "lab-ix", "up"])
        self.host_ifaces.add("lab-ix")
        self.assert_isolated_fabric()

    def _run(self, args: list[str], *, input_text: str | None = None, timeout: float = 5.0) -> str:
        return _capture(args, input_text=input_text, timeout=timeout).stdout

    def _ns(self, name: str, args: list[str], *, input_text: str | None = None, timeout: float = 5.0) -> str:
        holder = self.holders.get(name)
        if holder is None or holder.poll() is not None:
            raise LabError("requested isolated namespace is not alive", "namespace_not_alive")
        command = ["nsenter", f"--net=/proc/{holder.pid}/ns/net", "--", *args]
        return self._run(command, input_text=input_text, timeout=timeout)

    def add_namespace(self, name: str) -> int:
        if name in self.holders or len(self.holders) >= MAX_NAMESPACES:
            raise LabError("namespace count or name violates the lab limit", "namespace_limit")
        process = subprocess.Popen(["unshare", "--net", "--", "sleep", "3600"],
                                   stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                   stderr=subprocess.DEVNULL, start_new_session=True)
        self.holders[name] = process
        deadline = time.monotonic() + 3
        while time.monotonic() < deadline:
            if process.poll() is not None:
                raise LabError("namespace holder exited during setup", "namespace_start_failed")
            try:
                inode = os.stat(f"/proc/{process.pid}/ns/net").st_ino
                if inode != self.root_netns_inode:
                    break
            except OSError:
                pass
            time.sleep(0.02)
        else:
            raise LabError("namespace holder did not acquire a private network namespace", "namespace_start_failed")
        self._ns(name, ["ip", "link", "set", "lo", "up"])
        return process.pid

    def _veth(self, host_name: str, peer_name: str, namespace: str, device_name: str,
              address: str, *, bridge: bool = False) -> None:
        self._run(["ip", "link", "add", host_name, "type", "veth", "peer", "name", peer_name])
        self._run(["ip", "link", "set", peer_name, "netns", str(self.holders[namespace].pid)])
        self.host_ifaces.add(host_name)
        self._ns(namespace, ["ip", "link", "set", peer_name, "name", device_name])
        self._ns(namespace, ["ip", "addr", "add", address, "dev", device_name])
        self._ns(namespace, ["ip", "link", "set", device_name, "up"])
        if bridge:
            self._run(["ip", "link", "set", host_name, "master", "lab-ix"])
        self._run(["ip", "link", "set", host_name, "up"])

    def add_public_device(self, endpoint: str, address: str) -> int:
        pid = self.add_namespace(endpoint)
        suffix = {"peer-a": "a", "peer-b": "b", "coordinator": "c"}.get(endpoint)
        if suffix is None:
            raise LabError("public device name is outside the lab allowlist", "invalid_public_device")
        self._veth(f"ix-{suffix}", f"tmp-{suffix}", endpoint, "eth0", address, bridge=True)
        self.endpoint_ips[endpoint] = address.partition("/")[0]
        self.endpoint_public_ips[endpoint] = address.partition("/")[0]
        return pid

    def apply_link_conditions(self) -> None:
        if not (self.delay_ms or self.loss_percent):
            return
        for endpoint in ("peer-a", "peer-b"):
            condition = ["tc", "qdisc", "add", "dev", "eth0", "root", "netem"]
            if self.delay_ms:
                condition.extend(["delay", f"{self.delay_ms}ms"])
            if self.loss_percent:
                condition.extend(["loss", f"{self.loss_percent:g}%"])
                condition.extend(["seed", str(self.seed & 0xFFFFFFFF)])
            self._ns(endpoint, condition)
            qdisc = self._ns(endpoint, ["tc", "qdisc", "show", "dev", "eth0"]).casefold()
            if "netem" not in qdisc:
                raise LabError("tc netem condition was not present after configuration", "link_condition_not_applied")
            if self.loss_percent and f"seed {self.seed & 0xFFFFFFFF}" not in qdisc:
                raise LabError("tc netem did not retain the deterministic loss seed", "link_seed_not_applied")

    def add_nat_side(self, endpoint: str, *, side_index: int, layers: int = 1,
                     static_port_forward: bool = False) -> int:
        if layers not in (1, 2):
            raise LabError("only one or two Linux NAPT layers are supported", "unsupported_nat_depth")
        device = self.add_namespace(endpoint)
        routers = [f"r{side_index}{index}" for index in range(layers)]
        self.nat_routers[endpoint] = routers
        for router in routers:
            self.add_namespace(router)
        first_net = 10 + self.seed % 100 + side_index
        host = f"e{side_index}h"
        peer = f"e{side_index}p"
        self._run(["ip", "link", "add", host, "type", "veth", "peer", "name", peer])
        self._run(["ip", "link", "set", host, "netns", str(device)])
        self._run(["ip", "link", "set", peer, "netns", str(self.holders[routers[0]].pid)])
        self._ns(endpoint, ["ip", "link", "set", host, "name", "eth0"])
        self._ns(routers[0], ["ip", "link", "set", peer, "name", "lan0"])
        self._ns(endpoint, ["ip", "addr", "add", f"10.64.{first_net}.2/24", "dev", "eth0"])
        self.endpoint_ips[endpoint] = f"10.64.{first_net}.2"
        self._ns(endpoint, ["ip", "link", "set", "eth0", "up"])
        self._ns(routers[0], ["ip", "addr", "add", f"10.64.{first_net}.1/24", "dev", "lan0"])
        self._ns(routers[0], ["ip", "link", "set", "lan0", "up"])
        self._ns(endpoint, ["ip", "route", "add", "default", "via", f"10.64.{first_net}.1"])

        previous_router_wan_ip = ""
        for index, router in enumerate(routers):
            forward_target = (self.endpoint_ips[endpoint] if index == 0 else previous_router_wan_ip)
            if index == layers - 1:
                wan_addr = f"8.8.8.{20 + side_index}/24"
                self.endpoint_public_ips[endpoint] = wan_addr.partition("/")[0]
                self._veth(f"w{side_index}x", f"wan{side_index}", router, "wan0", wan_addr, bridge=True)
                self._ns(router, ["ip", "route", "add", "default", "via", "8.8.8.1"])
                previous_router_wan_ip = wan_addr.partition("/")[0]
            else:
                net = first_net + index + 1
                outer = routers[index + 1]
                # Inner router WAN to outer router LAN. These names are unique
                # within the task-owned outer namespace and both endpoints are moved.
                host = f"x{side_index}{index}h"
                peer = f"x{side_index}{index}p"
                self._run(["ip", "link", "add", host, "type", "veth", "peer", "name", peer])
                self._run(["ip", "link", "set", host, "netns", str(self.holders[router].pid)])
                self._run(["ip", "link", "set", peer, "netns", str(self.holders[outer].pid)])
                self._ns(router, ["ip", "link", "set", host, "name", "wan0"])
                self._ns(outer, ["ip", "link", "set", peer, "name", "lan0"])
                self._ns(router, ["ip", "addr", "add", f"10.64.{net}.2/24", "dev", "wan0"])
                self._ns(outer, ["ip", "addr", "add", f"10.64.{net}.1/24", "dev", "lan0"])
                self._ns(router, ["ip", "link", "set", "wan0", "up"])
                self._ns(outer, ["ip", "link", "set", "lan0", "up"])
                self._ns(router, ["ip", "route", "add", "default", "via", f"10.64.{net}.1"])
                previous_router_wan_ip = f"10.64.{net}.2"
            self._ns(router, ["sysctl", "-q", "-w", "net.ipv4.ip_forward=1"])
            prerouting = ""
            mapped_forward = ""
            if static_port_forward:
                target = ipaddress.ip_address(forward_target)
                prerouting = (
                    ' chain prerouting {\n'
                    '  type nat hook prerouting priority dstnat;\n'
                    f'  iifname "wan0" udp dport {LAB_STATIC_QUIC_FORWARD_PORT} '
                    f'dnat to {target}:{LAB_STATIC_QUIC_FORWARD_PORT}\n'
                    ' }\n'
                )
                mapped_forward = (
                    f'  iifname "wan0" oifname "lan0" ip daddr {target} '
                    f'udp dport {LAB_STATIC_QUIC_FORWARD_PORT} accept\n'
                )
            rules = '''
table ip prnl_lab_nat {
''' + prerouting + '''
 chain postrouting {
  type nat hook postrouting priority srcnat;
  oifname "wan0" masquerade
 }
}
table inet prnl_lab_filter {
 chain forward {
  type filter hook forward priority filter; policy drop;
  ct state established,related accept
  iifname "lan0" oifname "wan0" accept
''' + mapped_forward + ''' }
}
'''
            self._ns(router, ["nft", "-f", "-"], input_text=rules)
            if index == layers - 1:
                self._start_local_stun_observer(router, self.endpoint_public_ips[endpoint], 3478)
        return device

    def _start_local_stun_observer(self, namespace: str, bind_ip: str, port: int = 3478) -> str:
        worker_name = f"{namespace}:{port}"
        if worker_name in self.workers or (bind_ip, port) in self.observer_bindings:
            raise LabError("duplicate local observer worker", "worker_name_conflict")
        script = Path(__file__).with_name("local_stun_observer.py")
        process = subprocess.Popen(
            ["nsenter", f"--net=/proc/{self.holders[namespace].pid}/ns/net", "--",
             sys.executable, "-B", str(script), "--bind-ip", bind_ip, "--port", str(port)],
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
            start_new_session=True,
        )
        self.workers[worker_name] = process
        try:
            if process.stdout is None:
                raise LabError("local observer readiness pipe is unavailable", "observer_start_failed")
            selector = selectors.DefaultSelector()
            selector.register(process.stdout, selectors.EVENT_READ)
            ready = bool(selector.select(timeout=3.0))
            selector.close()
            line = process.stdout.readline(32) if ready else b""
            if line.strip() != b"READY" or process.poll() is not None:
                raise LabError("local observer did not bind its task-owned UDP endpoint", "observer_start_failed")
        except BaseException:
            if process.poll() is None:
                process.send_signal(signal.SIGTERM)
                try:
                    process.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=2)
            if process.stdout is not None:
                process.stdout.close()
            self.workers.pop(worker_name, None)
            raise
        self.observer_bindings.add((bind_ip, port))
        return worker_name

    def _stop_local_stun_observer(self, worker_name: str, bind_ip: str, port: int) -> bool:
        process = self.workers.pop(worker_name, None)
        if process is None:
            return False
        clean = True
        if process.poll() is None:
            process.send_signal(signal.SIGTERM)
            try:
                process.wait(timeout=2)
            except subprocess.TimeoutExpired:
                process.kill()
                try:
                    process.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    clean = False
        if process.stdout is not None:
            process.stdout.close()
        self.observer_bindings.discard((bind_ip, port))
        return clean

    def probe_endpoint_mapping(self, source_endpoint: str, target_endpoint: str, *, seed: int) -> dict[str, Any]:
        source_ip = self.endpoint_ips[source_endpoint]
        target_public_ip = self.endpoint_public_ips[target_endpoint]
        expected_mapped_ip = self.endpoint_public_ips[source_endpoint]
        temporary_observer = None
        if (target_public_ip, 3478) not in self.observer_bindings:
            temporary_observer = self._start_local_stun_observer(target_endpoint, target_public_ip, 3478)
        script = Path(__file__).with_name("local_stun_probe.py")
        command = ["nsenter", f"--net=/proc/{self.holders[source_endpoint].pid}/ns/net", "--",
                   sys.executable, "-B", str(script), "--source-ip", source_ip,
                   "--target-ip", target_public_ip, "--expected-mapped-ip", expected_mapped_ip,
                   "--seed", str(seed)]
        try:
            try:
                result = subprocess.run(command, stdin=subprocess.DEVNULL, text=True,
                                         stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                         timeout=7, check=False)
            except (OSError, subprocess.SubprocessError) as exc:
                raise LabError("isolated local STUN packet probe could not complete", "local_observer_packet_failed") from exc
            if len(result.stdout.encode("utf-8")) > 4096:
                raise LabError("local STUN probe result exceeded its bound", "local_observer_result_invalid")
            try:
                response = json.loads(result.stdout)
            except json.JSONDecodeError as exc:
                raise LabError("local STUN probe returned invalid structured output", "local_observer_result_invalid") from exc
            if result.returncode != 0 and response.get("status") not in {"FAIL", "PASS"}:
                raise LabError("local STUN packet mapping vector returned an invalid status", "local_observer_result_invalid")
            return response
        finally:
            if temporary_observer is not None:
                if not self._stop_local_stun_observer(temporary_observer, target_public_ip, 3478):
                    raise LabError("temporary local STUN observer did not stop cleanly", "observer_cleanup_failed")

    def build_topology(self, topology_name: str) -> dict[str, Any]:
        try:
            topology = TOPOLOGIES[topology_name]
        except KeyError as exc:
            raise LabError("unknown topology", "unknown_topology") from exc
        if topology.cgnat:
            raise LabError("CGNAT is catalogued but its shared subscriber allocator is not implemented",
                           "unsupported_topology")
        if topology_name in {"asymmetric", "hairpin-enabled", "hairpin-disabled"}:
            raise LabError("topology is catalogued but has no verified packet-policy backend",
                           "unsupported_topology")
        if topology_name == "public-public":
            self.add_public_device("peer-a", "8.8.8.8/24")
            self.add_public_device("peer-b", "8.8.8.9/24")
            nat_layers = [0, 0]
        else:
            if topology.nat_layers_a:
                self.add_nat_side("peer-a", side_index=1, layers=topology.nat_layers_a,
                                  static_port_forward=topology.static_port_forward_side == "A")
            else:
                self.add_public_device("peer-a", "8.8.8.8/24")
            if topology.nat_layers_b:
                self.add_nat_side("peer-b", side_index=2, layers=topology.nat_layers_b,
                                  static_port_forward=topology.static_port_forward_side == "B")
            else:
                self.add_public_device("peer-b", "8.8.8.9/24")
            nat_layers = [topology.nat_layers_a, topology.nat_layers_b]
        if topology_name == "ipv6-unavailable":
            for endpoint in ("peer-a", "peer-b"):
                for setting in ("all", "default", "lo", "eth0"):
                    self._ns(endpoint, ["sysctl", "-q", "-w",
                                        f"net.ipv6.conf.{setting}.disable_ipv6=1"])
        self.ensure_peer_observers()
        peer_udp_guard = None
        peer_direct_guard = None
        if topology_name == "udp-unavailable":
            peer_udp_guard = self.install_peer_udp_guard()
        self.apply_link_conditions()
        self.assert_isolated_fabric()
        port_forward_evidence = self.verify_static_port_forwards(topology_name)
        if port_forward_evidence["status"] not in {"PASS", "NOT_APPLICABLE"}:
            raise LabError("static task-local UDP port forward did not install on every NAT layer",
                           "static_port_forward_invalid")
        if topology_name == "udp-unavailable":
            peer_udp_guard = self.probe_peer_udp_guard(peer_udp_guard)
        return {
            "topology": topology_name,
            "device_count": 2,
            "router_count": sum(nat_layers),
            "nat_layers": nat_layers,
            "static_udp_port_forward_sides": ([topology.static_port_forward_side]
                                               if topology.static_port_forward_side else []),
            "static_udp_port_forward_port": (LAB_STATIC_QUIC_FORWARD_PORT
                                             if topology.static_port_forward_side else None),
            "static_udp_port_forward_evidence": port_forward_evidence,
            "peer_udp_guard": peer_udp_guard,
            "peer_direct_guard": peer_direct_guard,
            "mapping_model": APPROXIMATED if sum(nat_layers) else "NOT_APPLICABLE",
            "filtering_model": APPROXIMATED if sum(nat_layers) else "NOT_APPLICABLE",
            "link_condition": {"delay_ms": self.delay_ms, "loss_percent": self.loss_percent,
                               "seed": self.seed,
                               "status": SUPPORTED},
            "external_network_access": False,
            "host_network_namespace_modified": False,
        }

    def _peer_udp_guard_rules(self, router: str, peer_address: str) -> dict[str, int]:
        output = self._ns(router, ["nft", "list", "chain", "inet", "prnl_lab_peer_udp", "guard"])
        counters: dict[str, int] = {}
        for line in output.splitlines():
            if "counter packets" not in line or " drop" not in line:
                continue
            match = re.search(r"counter packets ([0-9]+) bytes [0-9]+", line)
            if not match:
                continue
            if 'iifname "lan0"' in line and f"ip daddr {peer_address}" in line:
                counters["outbound_drops"] = int(match.group(1))
            elif 'iifname "wan0"' in line and f"ip saddr {peer_address}" in line:
                counters["inbound_drops"] = int(match.group(1))
        return counters

    def install_peer_udp_guard(self) -> dict[str, Any]:
        """Block only direct UDP between the two NAT peers; retain local STUN and IX Relay traffic."""
        endpoints = ("peer-a", "peer-b")
        installed: dict[str, dict[str, int]] = {}
        for endpoint, remote in (("peer-a", "peer-b"), ("peer-b", "peer-a")):
            routers = self.nat_routers.get(endpoint, [])
            if not routers:
                raise LabError("selective peer UDP blocking requires NAT on both endpoints",
                               "peer_udp_guard_topology_invalid")
            router = routers[-1]
            remote_ip = self.endpoint_public_ips[remote]
            rules = (
                "table inet prnl_lab_peer_udp {\n"
                " chain guard {\n"
                "  type filter hook forward priority -1; policy accept;\n"
                f'  iifname "lan0" oifname "wan0" ip daddr {remote_ip} udp dport != 3478 counter drop\n'
                f'  iifname "wan0" oifname "lan0" ip saddr {remote_ip} udp sport != 3478 counter drop\n'
                " }\n"
                "}\n"
            )
            self._ns(router, ["nft", "-f", "-"], input_text=rules)
            counters = self._peer_udp_guard_rules(router, remote_ip)
            if set(counters) != {"outbound_drops", "inbound_drops"}:
                raise LabError("target-only UDP guard did not install both directional rules",
                               "peer_udp_guard_unverified")
            installed[endpoint] = counters
        return {"status": "PASS", "rule_pairs": 2, "stun_udp_3478_exempt": True,
                "coordinator_relay_exempt_by_peer_address": True, "raw_addresses_retained": False,
                "initial_counters": installed}

    def probe_peer_udp_guard(self, guard: dict[str, Any]) -> dict[str, Any]:
        before: dict[str, dict[str, int]] = {}
        after: dict[str, dict[str, int]] = {}
        for endpoint, remote in (("peer-a", "peer-b"), ("peer-b", "peer-a")):
            router = self.nat_routers[endpoint][-1]
            remote_ip = self.endpoint_public_ips[remote]
            before[endpoint] = self._peer_udp_guard_rules(router, remote_ip)
            script = (
                "import socket; s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); "
                f"s.sendto(b'prnl-lab-peer-udp-canary',({remote_ip!r},9)); s.close()"
            )
            self._ns(endpoint, ["python3", "-B", "-c", script], timeout=3)
            after[endpoint] = self._peer_udp_guard_rules(router, remote_ip)
        drops_verified = all(
            after[endpoint].get("outbound_drops", 0) > before[endpoint].get("outbound_drops", 0)
            for endpoint in ("peer-a", "peer-b"))
        if not drops_verified:
            raise LabError("task-owned UDP canary did not hit both selective peer drop rules",
                           "peer_udp_guard_probe_failed")
        return {"status": "PASS", "rule_pairs": guard["rule_pairs"],
                "outbound_peer_udp_canary_dropped_each_direction": True,
                "inbound_peer_udp_drop_rules_present": True,
                "stun_udp_3478_exempt": True,
                "coordinator_relay_exempt_by_peer_address": True,
                "post_canary_counters": after,
                "raw_addresses_retained": False}

    def snapshot_peer_udp_guard(self) -> dict[str, Any]:
        if not getattr(self, "nat_routers", None):
            return {"status": "NOT_APPLICABLE"}
        values: dict[str, dict[str, int]] = {}
        for endpoint, remote in (("peer-a", "peer-b"), ("peer-b", "peer-a")):
            router = self.nat_routers[endpoint][-1]
            values[endpoint] = self._peer_udp_guard_rules(router, self.endpoint_public_ips[remote])
        return {"status": "PASS" if all(set(row) == {"outbound_drops", "inbound_drops"}
                                         for row in values.values()) else "INCONCLUSIVE",
                "counters": values, "raw_addresses_retained": False}

    def _peer_direct_guard_rules(self, router: str, peer_address: str) -> dict[str, int]:
        output = self._ns(router, ["nft", "list", "chain", "inet", "prnl_lab_peer_direct", "guard"])
        counters: dict[str, int] = {}
        for line in output.splitlines():
            if "counter packets" not in line or " drop" not in line:
                continue
            match = re.search(r"counter packets ([0-9]+) bytes [0-9]+", line)
            if not match:
                continue
            transport = "tcp" if " tcp " in line else "udp" if " udp " in line else ""
            if not transport:
                continue
            if ('iifname "lan0"' in line and f"ip daddr {peer_address}" in line
                    and "oifname \"wan0\"" in line):
                counters[f"{transport}_outbound_drops"] = int(match.group(1))
            elif ('iifname "wan0"' in line and f"ip saddr {peer_address}" in line
                    and "oifname \"lan0\"" in line):
                counters[f"{transport}_inbound_drops"] = int(match.group(1))
        return counters

    def install_peer_direct_guard(self) -> dict[str, Any]:
        """Block only direct TCP/UDP between both NAT peers; leave the IX Relay reachable."""
        installed: dict[str, dict[str, int]] = {}
        required = {f"{transport}_{direction}_drops"
                    for transport in ("tcp", "udp") for direction in ("outbound", "inbound")}
        for endpoint, remote in (("peer-a", "peer-b"), ("peer-b", "peer-a")):
            routers = self.nat_routers.get(endpoint, [])
            if not routers:
                raise LabError("peer direct-path guard requires NAT on both endpoints",
                               "peer_direct_guard_topology_invalid")
            router = routers[-1]
            remote_ip = self.endpoint_public_ips[remote]
            rules = (
                "table inet prnl_lab_peer_direct {\n"
                " chain guard {\n"
                "  type filter hook forward priority -1; policy accept;\n"
                f'  iifname "lan0" oifname "wan0" ip daddr {remote_ip} meta l4proto tcp counter drop\n'
                f'  iifname "wan0" oifname "lan0" ip saddr {remote_ip} meta l4proto tcp counter drop\n'
                f'  iifname "lan0" oifname "wan0" ip daddr {remote_ip} meta l4proto udp counter drop\n'
                f'  iifname "wan0" oifname "lan0" ip saddr {remote_ip} meta l4proto udp counter drop\n'
                " }\n"
                "}\n"
            )
            self._ns(router, ["nft", "-f", "-"], input_text=rules)
            counters = self._peer_direct_guard_rules(router, remote_ip)
            if set(counters) != required:
                raise LabError("peer direct-path guard did not install all four directional rules",
                               "peer_direct_guard_unverified")
            installed[endpoint] = counters
        return {"status": "PASS", "rule_pairs": 2, "blocked_transports": ["TCP", "UDP"],
                "coordinator_relay_exempt_by_peer_address": True,
                "initial_counters": installed, "raw_addresses_retained": False}

    def probe_peer_direct_guard(self, guard: dict[str, Any]) -> dict[str, Any]:
        before: dict[str, dict[str, int]] = {}
        after: dict[str, dict[str, int]] = {}
        for endpoint, remote in (("peer-a", "peer-b"), ("peer-b", "peer-a")):
            router = self.nat_routers[endpoint][-1]
            remote_ip = self.endpoint_public_ips[remote]
            before[endpoint] = self._peer_direct_guard_rules(router, remote_ip)
            script = (
                "import socket; "
                f"u=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); u.sendto(b'prnl-lab-canary',({remote_ip!r},9)); u.close(); "
                "s=socket.socket(socket.AF_INET,socket.SOCK_STREAM); s.settimeout(0.2); "
                f"s.connect_ex(({remote_ip!r},9)); s.close()"
            )
            self._ns(endpoint, ["python3", "-B", "-c", script], timeout=3)
            after[endpoint] = self._peer_direct_guard_rules(router, remote_ip)
        transports_verified = all(
            after[endpoint].get(f"{transport}_outbound_drops", 0)
            > before[endpoint].get(f"{transport}_outbound_drops", 0)
            for endpoint in ("peer-a", "peer-b") for transport in ("tcp", "udp"))
        if not transports_verified:
            raise LabError("TCP/UDP direct-path canaries did not hit both NAT guards",
                           "peer_direct_guard_probe_failed")
        return {"status": "PASS", "rule_pairs": guard["rule_pairs"],
                "outbound_tcp_and_udp_canary_dropped_each_direction": True,
                "inbound_tcp_and_udp_drop_rules_present": True,
                "coordinator_relay_exempt_by_peer_address": True,
                "post_canary_counters": after, "raw_addresses_retained": False}

    def snapshot_peer_direct_guard(self) -> dict[str, Any]:
        values: dict[str, dict[str, int]] = {}
        for endpoint, remote in (("peer-a", "peer-b"), ("peer-b", "peer-a")):
            routers = self.nat_routers.get(endpoint, [])
            if not routers:
                return {"status": "NOT_APPLICABLE"}
            values[endpoint] = self._peer_direct_guard_rules(routers[-1], self.endpoint_public_ips[remote])
        required = {f"{transport}_{direction}_drops"
                    for transport in ("tcp", "udp") for direction in ("outbound", "inbound")}
        return {"status": "PASS" if all(set(row) == required for row in values.values()) else "INCONCLUSIVE",
                "counters": values, "raw_addresses_retained": False}

    def ensure_peer_observers(self) -> None:
        for endpoint in ("peer-a", "peer-b"):
            bind_ip = self.endpoint_public_ips[endpoint]
            if (bind_ip, 3478) in self.observer_bindings:
                continue
            self._start_local_stun_observer(endpoint, bind_ip, 3478)

    def install_ice_mapping_mismatch(self) -> dict[str, Any]:
        """Create a bounded test-only destination-port-dependent UDP mapping mismatch.

        STUN observations to the opposite endpoint's port 3478 retain the
        internal source port. Peer ICE checks to the same public IP but a
        different UDP port are translated into a disjoint public range. This
        is a controlled mapping-mismatch fixture, not a complete NAT-class
        implementation or claim of exact APDM/APDF behavior.
        """
        if set(self.nat_routers) != {"peer-a", "peer-b"}:
            raise LabError("ICE mapping mismatch requires two NAT endpoints", "ice_mapping_profile_unsupported")
        for endpoint, remote in (("peer-a", "peer-b"), ("peer-b", "peer-a")):
            router = self.nat_routers[endpoint][-1]
            local_public = self.endpoint_public_ips[endpoint]
            remote_public = self.endpoint_public_ips[remote]
            rules = (
                "table ip prnl_lab_ice_mismatch {\n"
                " chain postrouting {\n"
                "  type nat hook postrouting priority -101; policy accept;\n"
                f'  oifname "wan0" ip daddr {remote_public} udp dport != 3478 '
                f'counter snat to {local_public}:50000-50127 persistent\n'
                " }\n"
                "}\n"
            )
            self._ns(router, ["nft", "-f", "-"], input_text=rules)
            listed = self._ns(router, ["nft", "list", "chain", "ip", "prnl_lab_ice_mismatch", "postrouting"])
            if f"ip daddr {remote_public}" not in listed or "snat to" not in listed:
                raise LabError("destination-dependent ICE mapping rule was not installed",
                               "ice_mapping_profile_unverified")
        return {"status": "VERIFIED", "mapping_profile": "peer-destination-port-dependent",
                "observer_udp_port_exempt": True, "peer_check_source_port_range_disjoint": True,
                "mapping_filtering_fidelity": "APPROXIMATED",
                "full_nat_class_emulation": False, "raw_addresses_retained": False}

    def install_ice_stable_mapping(self) -> dict[str, Any]:
        """Install outbound-only UDP SNAT that can preserve dynamically chosen source ports.

        The rule deliberately omits a source-port constraint so a full Core may
        bind its ordinary UDP/0 listener. Linux conntrack still creates state
        per flow; no inbound mapping, DNAT, forwarding, or firewall exception is
        installed. Packet capture, conntrack, and the Core's shared-socket STUN
        observation must independently verify the resulting behavior.
        """
        if set(self.nat_routers) != {"peer-a", "peer-b"}:
            raise LabError("stable ICE mapping requires two NAT endpoints", "ice_mapping_profile_unsupported")
        for endpoint in ("peer-a", "peer-b"):
            router = self.nat_routers[endpoint][-1]
            local_public = self.endpoint_public_ips[endpoint]
            rules = (
                "table ip prnl_lab_ice_stable {\n"
                " chain postrouting {\n"
                "  type nat hook postrouting priority -101; policy accept;\n"
                f'  oifname "wan0" ip saddr {self.endpoint_ips[endpoint]} '
                f'ip protocol udp counter snat to {local_public} persistent\n'
                " }\n"
                "}\n"
            )
            try:
                self._ns(router, ["nft", "-f", "-"], input_text=rules)
            except LabError as exc:
                raise LabError("stable outbound mapping rule could not be installed",
                               "stable_mapping_rule_install_failed") from exc
            try:
                listed = self._ns(router, ["nft", "list", "table", "ip", "prnl_lab_ice_stable"])
                filtering = self._ns(router, ["nft", "list", "chain", "inet", "prnl_lab_filter", "forward"])
                base_nat = self._ns(router, ["nft", "list", "table", "ip", "prnl_lab_nat"])
            except LabError as exc:
                raise LabError("stable mapping or stateful filter rules could not be inspected",
                               "stable_mapping_rule_inspection_failed") from exc
            if ("ip protocol udp" not in listed or "snat to" not in listed
                    or "sport" in listed or "dport" in listed or "prerouting" in listed or "dnat" in listed
                    or "policy drop" not in filtering or "ct state established,related accept" not in filtering
                    or 'iifname "lan0" oifname "wan0" accept' not in filtering
                    or 'iifname "wan0"' in filtering or "dnat" in base_nat):
                raise LabError("stable outbound ICE mapping rule was not installed",
                               "ice_mapping_profile_unverified")
        return {"status": "CONFIGURED", "mapping_profile": "outbound-udp-port-preserving-candidate",
                "inbound_static_mapping": False, "dnat_or_forwarding": False,
                "unsolicited_inbound_allow": False, "filtering_policy": "stateful-conntrack-verified",
                "mapping_filtering_fidelity": "APPROXIMATED",
                "port_preservation_requires_packet_and_conntrack_confirmation": True,
                "full_nat_class_emulation": False, "raw_addresses_retained": False}

    def snapshot_ice_stable_mapping(self) -> dict[str, Any]:
        if set(self.nat_routers) != {"peer-a", "peer-b"}:
            return {"status": "NOT_APPLICABLE"}
        sides = {}
        for endpoint in ("peer-a", "peer-b"):
            router = self.nat_routers[endpoint][-1]
            try:
                listed = self._ns(router, ["nft", "list", "table", "ip", "prnl_lab_ice_stable"])
                filtering = self._ns(router, ["nft", "list", "chain", "inet", "prnl_lab_filter", "forward"])
                base_nat = self._ns(router, ["nft", "list", "table", "ip", "prnl_lab_nat"])
            except LabError:
                return {"status": "NOT_CONFIGURED", "rule_hits_by_side": sides,
                        "raw_addresses_retained": False}
            hits = [int(value) for value in re.findall(r"counter packets ([0-9]+)", listed)]
            sides[endpoint[-1]] = max(hits, default=0)
            if ("policy drop" in filtering and "ct state established,related accept" in filtering
                    and 'iifname "lan0" oifname "wan0" accept' in filtering
                    and 'iifname "wan0"' not in filtering and "dnat" not in listed
                    and "prerouting" not in listed and "dnat" not in base_nat):
                continue
            return {"status": "FAIL", "rule_hits_by_side": sides,
                    "filtering_policy_verified": False, "inbound_exception_absent": False,
                    "raw_addresses_retained": False}
        return {"status": "PASS" if all(value > 0 for value in sides.values()) else "INCONCLUSIVE",
                "rule_hits_by_side": sides, "filtering_policy_verified": True,
                "inbound_exception_absent": True, "raw_addresses_retained": False}

    def snapshot_ice_mapping_mismatch(self) -> dict[str, Any]:
        if set(self.nat_routers) != {"peer-a", "peer-b"}:
            return {"status": "NOT_APPLICABLE"}
        sides = {}
        for endpoint in ("peer-a", "peer-b"):
            router = self.nat_routers[endpoint][-1]
            try:
                listed = self._ns(router, ["nft", "list", "chain", "ip", "prnl_lab_ice_mismatch", "postrouting"])
            except LabError:
                return {"status": "NOT_CONFIGURED", "mapping_rule_hits_by_side": sides,
                        "raw_addresses_retained": False}
            hits = [int(value) for value in re.findall(r"counter packets ([0-9]+)", listed)]
            sides[endpoint[-1]] = max(hits, default=0)
        return {"status": "PASS" if all(value > 0 for value in sides.values()) else "INCONCLUSIVE",
                "mapping_rule_hits_by_side": sides, "raw_addresses_retained": False}

    def verify_static_port_forwards(self, topology_name: str) -> dict[str, Any]:
        topology = TOPOLOGIES[topology_name]
        side = topology.static_port_forward_side
        if not side:
            return {"status": "NOT_APPLICABLE", "side": "NONE", "router_layers_verified": 0}
        side_index = 1 if side == "A" else 2
        expected_layers = topology.nat_layers_a if side == "A" else topology.nat_layers_b
        verified_layers = 0
        for index in range(expected_layers):
            router = f"r{side_index}{index}"
            nat_rules = self._ns(router, ["nft", "list", "chain", "ip", "prnl_lab_nat", "prerouting"])
            filter_rules = self._ns(router, ["nft", "list", "chain", "inet", "prnl_lab_filter", "forward"])
            if (f"udp dport {LAB_STATIC_QUIC_FORWARD_PORT}" not in nat_rules
                    or " dnat to " not in nat_rules
                    or f"udp dport {LAB_STATIC_QUIC_FORWARD_PORT} accept" not in filter_rules):
                return {"status": "FAIL", "side": side, "router_layers_verified": verified_layers}
            verified_layers += 1
        return {"status": "PASS", "side": side, "router_layers_verified": verified_layers,
                "external_network_access": False}

    def namespace_map(self, path: Path, profiles: list[tuple[str, str]], *, enable_stun: bool = True,
                      stun_endpoints: set[str] | None = None) -> None:
        if len(profiles) > 6:
            raise LabError("profile-to-namespace map exceeds the lab limit", "profile_limit")
        mapping = {}
        for profile, endpoint in profiles:
            if endpoint not in self.holders:
                raise LabError("profile map refers to an unknown namespace", "namespace_map_invalid")
            item: dict[str, Any] = {
                "pid": self.holders[endpoint].pid,
                "listen_ip": self.endpoint_ips[endpoint],
            }
            if enable_stun and (stun_endpoints is None or endpoint in stun_endpoints):
                target = "peer-b" if endpoint == "peer-a" else "peer-a"
                item["observer_ip"] = self.endpoint_public_ips[target]
                item["expected_mapped_ip"] = self.endpoint_public_ips[endpoint]
            mapping[profile] = item
        path.write_text(json.dumps(mapping, sort_keys=True, separators=(",", ":")) + "\n", encoding="ascii")
        os.chmod(path, 0o600)

    def start_packet_captures(self, directory: Path, *, service_address: str = "",
                              service_port: int = 443) -> dict[str, Any]:
        tcpdump = shutil.which("tcpdump")
        if not tcpdump:
            raise LabError("bounded packet evidence requires local tcpdump", "packet_capture_unavailable")
        if (not directory.is_dir() or directory.is_symlink()
                or directory.resolve().parent != TASK_TEMP_ROOT.resolve()
                or directory.stat().st_uid != os.geteuid()
                or directory.stat().st_mode & 0o077):
            raise LabError("packet capture output must be a task-owned directory", "packet_capture_path_invalid")
        routers = sorted(name for name in self.holders if name.startswith("r"))
        if not routers:
            return {"status": "NOT_APPLICABLE", "capture_count": 0}
        started: list[str] = []
        try:
            for router in routers:
                side = "A" if router.startswith("r1") else "B"
                router_index = int(router[2:])
                layer = str(router_index + 1)
                pid = self.holders[router].pid
                for interface in ("lan0", "wan0"):
                    address_output = self._ns(router, ["ip", "-j", "addr", "show", "dev", interface])
                    address_data = json.loads(address_output)
                    local_addresses = {
                        str(address["local"])
                        for link in address_data
                        for address in link.get("addr_info", [])
                        if address.get("family") in {"inet", "inet6"} and address.get("local")
                    }
                    if not local_addresses:
                        raise LabError("router capture interface has no assigned address", "packet_capture_interface_invalid")
                    if interface == "lan0":
                        side_number = "1" if side == "A" else "2"
                        if router_index == 0:
                            peer_namespace, peer_interface = f"peer-{side.lower()}", "eth0"
                        else:
                            peer_namespace, peer_interface = f"r{side_number}{router_index - 1}", "wan0"
                        peer_output = self._ns(peer_namespace, ["ip", "-j", "addr", "show", "dev", peer_interface])
                        peer_data = json.loads(peer_output)
                        peer_addresses = {
                            str(address["local"])
                            for link in peer_data
                            for address in link.get("addr_info", [])
                            if address.get("family") in {"inet", "inet6"} and address.get("local")
                        }
                        if not peer_addresses:
                            raise LabError("router capture peer interface has no assigned address",
                                           "packet_capture_interface_invalid")
                        outbound_addresses = inbound_addresses = peer_addresses
                    else:
                        outbound_addresses = inbound_addresses = local_addresses
                    peer_addresses: set[str] = set()
                    if router == self.nat_routers.get(f"peer-{side.lower()}", [None])[-1]:
                        remote = "peer-b" if side == "A" else "peer-a"
                        peer_addresses = {self.endpoint_public_ips[remote]}
                    service_addresses = {service_address} if service_address else set()
                    key = f"peer-{side.lower()}-layer-{layer}-{interface}"
                    path = directory / f"{key}.pcap"
                    command = ["nsenter", f"--net=/proc/{pid}/ns/net", "--", tcpdump,
                               "-n", "-U", "-s", "256", "-c", str(MAX_CAPTURE_PACKETS),
                               "-i", interface, "-w", str(path), "udp or tcp"]
                    process = subprocess.Popen(command, stdin=subprocess.DEVNULL,
                                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                               start_new_session=True)
                    self.packet_captures[key] = {
                        "process": process, "path": path, "local_addresses": local_addresses,
                        "outbound_addresses": outbound_addresses,
                        "inbound_addresses": inbound_addresses,
                        "peer_addresses": peer_addresses,
                        "service_addresses": service_addresses,
                        "service_ports": {service_port} if service_addresses else set(),
                        "side": side, "layer": layer, "interface": interface,
                    }
                    started.append(key)
                    for _ in range(10):
                        if process.poll() is not None:
                            raise LabError("packet capture could not attach inside its router namespace",
                                           "packet_capture_start_failed")
                        time.sleep(0.02)
            return {"status": "PASS", "capture_count": len(started),
                    "interfaces": [{"side": self.packet_captures[key]["side"],
                                    "layer": self.packet_captures[key]["layer"],
                                    "interface": self.packet_captures[key]["interface"]}
                                   for key in started],
                    "packet_limit_per_interface": MAX_CAPTURE_PACKETS,
                    "snap_length_bytes": 256}
        except BaseException:
            self.stop_packet_captures()
            raise

    def stop_packet_captures(self) -> dict[str, Any]:
        captures = self.packet_captures
        if not captures:
            return {"status": "NOT_RUN", "capture_count": 0}
        summaries = []
        clean = True
        for key, item in list(captures.items()):
            process = item["process"]
            try:
                if process.poll() is None:
                    process.send_signal(signal.SIGINT)
                process.wait(timeout=4)
            except (OSError, subprocess.TimeoutExpired):
                clean = False
                try:
                    if process.poll() is None:
                        process.terminate()
                    process.wait(timeout=2)
                except (OSError, subprocess.TimeoutExpired):
                    try:
                        process.kill()
                        process.wait(timeout=2)
                    except (OSError, subprocess.TimeoutExpired):
                        pass
            summary = _summarize_pcap(item["path"], item["outbound_addresses"], item["interface"],
                                      item["inbound_addresses"], item["peer_addresses"],
                                      item.get("service_addresses"), item.get("service_ports"))
            if process.returncode not in {0, -signal.SIGINT} or summary.get("status") != "PASS":
                clean = False
            summaries.append({"side": item["side"], "layer": item["layer"],
                              "interface": item["interface"], **summary})
            captures.pop(key, None)
        return {"status": "PASS" if clean else "INCONCLUSIVE",
                "capture_count": len(summaries), "captures": summaries,
                "raw_packets_retained": False}

    def capture_conntrack_summaries(self, *, observed_candidate_ports: dict[str, int] | None = None,
                                    peer_flow_evidence: bool = False) -> dict[str, Any]:
        routers = sorted(name for name in self.holders if name.startswith("r"))
        if not routers:
            return {"status": "NOT_APPLICABLE", "router_count": 0, "routers": []}
        reader = (
            "import json,pathlib; paths=(pathlib.Path('/proc/net/nf_conntrack'),"
            "pathlib.Path('/proc/net/ip_conntrack')); p=next((x for x in paths if x.is_file()),None); "
            "print(json.dumps({'status':'UNAVAILABLE','reason':'proc_entry_missing'})) if p is None else "
            "print(json.dumps({'status':'PASS','snapshot':p.open(encoding='ascii',errors='replace').read(262145)}))"
        )
        results = []
        for router in routers:
            side = "A" if router.startswith("r1") else "B"
            layer = str(int(router[2:]) + 1)
            try:
                output = self._ns(router, ["python3", "-B", "-c", reader], timeout=5)
                if len(output.encode("utf-8", errors="replace")) > 272 * 1024:
                    summary = {"status": "INCONCLUSIVE", "reason": "conntrack_snapshot_oversized"}
                else:
                    snapshot = json.loads(output)
                    if snapshot.get("status") != "PASS":
                        summary = {"status": "UNAVAILABLE", "reason": "proc_entry_missing"}
                    elif len(snapshot.get("snapshot", "").encode("utf-8")) > 256 * 1024:
                        summary = {"status": "INCONCLUSIVE", "reason": "conntrack_snapshot_oversized"}
                    else:
                        candidate_port = None
                        remote_public_ip = None
                        if ((observed_candidate_ports is not None or peer_flow_evidence)
                                and router == self.nat_routers.get(f"peer-{side.lower()}", [None])[-1]):
                            candidate_port = (observed_candidate_ports.get(side.casefold())
                                              if observed_candidate_ports is not None else None)
                            remote_side = "peer-b" if side == "A" else "peer-a"
                            remote_public_ip = self.endpoint_public_ips.get(remote_side)
                        summary = _summarize_conntrack(
                            snapshot["snapshot"], observed_candidate_port=candidate_port,
                            peer_public_ip=remote_public_ip)
            except (LabError, OSError, ValueError, json.JSONDecodeError, KeyError):
                summary = {"status": "UNAVAILABLE", "reason": "conntrack_snapshot_read_failed"}
            results.append({"side": side, "layer": layer, **summary})
        statuses = {item.get("status") for item in results}
        overall = "PASS" if statuses == {"PASS"} else "UNAVAILABLE" if statuses == {"UNAVAILABLE"} else "INCONCLUSIVE"
        return {"status": overall, "router_count": len(results), "routers": results,
                "raw_conntrack_retained": False}

    def assert_isolated_fabric(self) -> None:
        links = json.loads(self._run(["ip", "-j", "link", "show"]))
        names = {str(item.get("ifname", "")) for item in links}
        if not names.issubset(self.host_ifaces) or "lo" not in names:
            raise LabError("unexpected interface found in the isolated lab fabric", "isolation_check_failed")
        routes = json.loads(self._run(["ip", "-j", "route", "show", "default"]))
        if routes:
            raise LabError("isolated lab fabric unexpectedly has a default route", "isolation_check_failed")

    def cleanup(self) -> bool:
        clean = True
        if getattr(self, "packet_captures", None):
            # Packet evidence may be incomplete without affecting whether
            # task-owned namespace/process cleanup itself succeeded.
            self.stop_packet_captures()
        for name, process in reversed(list(self.workers.items())):
            if process.poll() is None:
                try:
                    process.send_signal(signal.SIGTERM)
                    process.wait(timeout=3)
                except (OSError, subprocess.TimeoutExpired):
                    clean = False
                    try:
                        process.kill()
                        process.wait(timeout=2)
                    except (OSError, subprocess.TimeoutExpired):
                        pass
            if process.poll() is None:
                clean = False
            if process.stdout is not None:
                process.stdout.close()
            self.workers.pop(name, None)
        for name, process in reversed(list(self.holders.items())):
            if process.poll() is None:
                try:
                    process.send_signal(signal.SIGTERM)
                    process.wait(timeout=3)
                except (OSError, subprocess.TimeoutExpired):
                    clean = False
                    try:
                        process.kill()
                        process.wait(timeout=2)
                    except (OSError, subprocess.TimeoutExpired):
                        pass
            if process.poll() is None:
                clean = False
            self.holders.pop(name, None)
        return clean


def verify_task_temp() -> None:
    if shutil.disk_usage(TASK_TEMP_ROOT).free < MIN_FREE_BYTES:
        raise LabError("task temporary filesystem has less than 5 GiB free", "disk_space_low")
