"""Test-only transparent IPv4 UDP NAT model over a task-owned TUN device."""

from __future__ import annotations

import fcntl
import hashlib
import ipaddress
import json
import os
import random
import re
import select
import signal
import socket
import struct
import subprocess
import threading
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable


MAX_MAPPINGS = 256
MAX_ALLOWED_ENDPOINTS = 64
MAX_UDP_PAYLOAD = 1472
MAX_LIFETIME_SECONDS = 3600.0
TUNSETIFF = 0x400454CA
IFF_TUN = 0x0001
IFF_NO_PI = 0x1000


@dataclass
class MappingEntry:
    key: tuple[Any, ...]
    internal: tuple[str, int]
    external: tuple[str, int]
    sock: socket.socket
    created: float
    last_outbound: float
    allowed: set[tuple[str, int]] = field(default_factory=set)
    contacted_remote_ports: set[int] = field(default_factory=set)
    contacted_remote_ip_hashes: set[str] = field(default_factory=set)
    outbound_packets: int = 0
    inbound_allowed: int = 0
    inbound_injected: int = 0
    inbound_filtered: int = 0
    closed: bool = False
    reader: threading.Thread | None = None


def _mapping_key(mapping: str, internal: tuple[str, int],
                 remote: tuple[str, int]) -> tuple[Any, ...]:
    if mapping == "endpoint-independent":
        return internal
    if mapping == "address-dependent":
        return (*internal, remote[0])
    return (*internal, remote[0], remote[1])


def _filter_allows(filtering: str, allowed: set[tuple[str, int]],
                   source: tuple[str, int]) -> bool:
    if filtering == "endpoint-independent":
        return True
    if filtering == "address-dependent":
        return any(address == source[0] for address, _ in allowed)
    return source in allowed


def parse_ipv4_udp(packet: bytes) -> tuple[str, int, str, int, bytes] | None:
    """Extract an unfragmented IPv4 UDP datagram without changing its payload."""
    if len(packet) < 28 or packet[0] >> 4 != 4:
        return None
    header_length = (packet[0] & 0x0F) * 4
    total_length = struct.unpack_from("!H", packet, 2)[0]
    fragment = struct.unpack_from("!H", packet, 6)[0]
    if (header_length < 20 or total_length < header_length + 8 or total_length > len(packet)
            or packet[9] != socket.IPPROTO_UDP or fragment & 0x3FFF):
        return None
    source_port, destination_port, udp_length, _checksum = struct.unpack_from("!HHHH", packet, header_length)
    if (udp_length < 8 or header_length + udp_length > total_length or source_port == 0
            or destination_port == 0):
        return None
    source_ip = str(ipaddress.IPv4Address(packet[12:16]))
    destination_ip = str(ipaddress.IPv4Address(packet[16:20]))
    payload = packet[header_length + 8:header_length + udp_length]
    return source_ip, source_port, destination_ip, destination_port, payload


def _internet_checksum(packet: bytes) -> int:
    if len(packet) % 2:
        packet += b"\0"
    total = sum(struct.unpack(f"!{len(packet) // 2}H", packet))
    while total >> 16:
        total = (total & 0xFFFF) + (total >> 16)
    return (~total) & 0xFFFF


def build_reverse_ipv4_udp_packet(remote: tuple[str, int], internal: tuple[str, int],
                                  payload: bytes) -> bytes:
    """Build the original peer tuple for delivery back through the task TUN."""
    remote_ip = ipaddress.IPv4Address(remote[0]).packed
    internal_ip = ipaddress.IPv4Address(internal[0]).packed
    remote_port, internal_port = int(remote[1]), int(internal[1])
    if (not 1 <= remote_port <= 65535 or not 1 <= internal_port <= 65535
            or len(payload) > MAX_UDP_PAYLOAD):
        raise ValueError("reverse UDP packet is outside the laboratory bounds")
    udp_length = 8 + len(payload)
    udp_header = struct.pack("!HHHH", remote_port, internal_port, udp_length, 0)
    total_length = 20 + udp_length
    ip_header = struct.pack("!BBHHHBBH4s4s", 0x45, 0, total_length, 0, 0, 64,
                            socket.IPPROTO_UDP, 0, remote_ip, internal_ip)
    checksum = _internet_checksum(ip_header)
    ip_header = ip_header[:10] + struct.pack("!H", checksum) + ip_header[12:]
    return ip_header + udp_header + payload


class TransparentUDPReference:
    """Transparent UDP model with independently selected mapping and filtering.

    Each mapping owns a bounded external UDP socket and expiry. Mapping reuse
    and inbound filtering are independent controls. This is a laboratory
    model, not a general-purpose IP NAT implementation.
    """

    def __init__(self, *, internal_ip: str, external_ip: str, remote_ips: set[str],
                 mapping: str = "endpoint-independent",
                 filtering: str = "address-port-dependent",
                 block_peer_quic: bool = False,
                 peer_ips: set[str] | None = None,
                 port_first: int = 43000, port_last: int = 43127,
                 lifetime_seconds: float = 120.0, seed: int = 1,
                 maximum_mappings: int = MAX_MAPPINGS,
                 deliver_packet: Callable[[bytes], None]) -> None:
        self.internal_ip = str(ipaddress.IPv4Address(internal_ip))
        self.external_ip = str(ipaddress.IPv4Address(external_ip))
        # A Core may need the eight isolated STUN aliases plus its peer.
        if not 1 <= len(remote_ips) <= 9:
            raise ValueError("remote endpoint allowlist is outside the lab bound")
        self.remote_ips = {str(ipaddress.IPv4Address(value)) for value in remote_ips}
        if mapping not in {"endpoint-independent", "address-dependent", "address-port-dependent"}:
            raise ValueError("unsupported transparent UDP mapping model")
        if filtering not in {"endpoint-independent", "address-dependent", "address-port-dependent"}:
            raise ValueError("unsupported transparent UDP filtering model")
        self.mapping = mapping
        self.filtering = filtering
        self.block_peer_quic = bool(block_peer_quic)
        self.peer_ips = {str(ipaddress.IPv4Address(value)) for value in (peer_ips or set())}
        if self.block_peer_quic and (not self.peer_ips or not self.peer_ips.issubset(self.remote_ips)):
            raise ValueError("QUIC filter requires a peer-only subset of the isolated endpoint allowlist")
        if not (1024 <= port_first <= port_last <= 65535):
            raise ValueError("external port range is invalid")
        if not 0.05 <= lifetime_seconds <= MAX_LIFETIME_SECONDS:
            raise ValueError("mapping lifetime is outside the lab bound")
        if not 1 <= maximum_mappings <= MAX_MAPPINGS:
            raise ValueError("mapping count is outside the lab bound")
        self.port_first = port_first
        self.port_last = port_last
        self.lifetime_seconds = lifetime_seconds
        self.maximum_mappings = maximum_mappings
        self._deliver_packet = deliver_packet
        self._lock = threading.RLock()
        self._stopping = threading.Event()
        self._rng = random.Random(seed)
        self._next_port = port_first + (seed % (port_last - port_first + 1))
        self._entries: dict[tuple[Any, ...], MappingEntry] = {}
        self._ports: dict[int, MappingEntry] = {}
        self.counters = {
            "outbound_packets": 0, "inbound_allowed": 0, "inbound_filtered": 0,
            "inbound_injected": 0,
            "mapping_created": 0, "mapping_expired": 0, "malformed_packets": 0,
            "out_of_scope_packets": 0, "send_errors": 0, "resource_drops": 0,
            "peer_quic_outbound_drops": 0, "peer_quic_inbound_drops": 0,
        }

    def _allocate_socket(self, internal_port: int) -> tuple[int, socket.socket]:
        width = self.port_last - self.port_first + 1
        start = self._next_port
        for offset in range(width):
            port = self.port_first + ((start - self.port_first + offset) % width)
            if port in self._ports or port == internal_port:
                continue
            sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
            try:
                sock.bind((self.external_ip, port))
                sock.settimeout(0.2)
            except OSError:
                sock.close()
                continue
            self._next_port = self.port_first + ((port - self.port_first + 1) % width)
            return port, sock
        raise RuntimeError("transparent UDP reference external port pool is exhausted")

    def _close_entry_locked(self, entry: MappingEntry, *, expired: bool = False) -> None:
        if entry.closed:
            return
        entry.closed = True
        self._entries.pop(entry.key, None)
        self._ports.pop(entry.external[1], None)
        if expired:
            self.counters["mapping_expired"] += 1
        try:
            entry.sock.close()
        except OSError:
            pass

    def _entry_locked(self, internal: tuple[str, int], remote: tuple[str, int],
                      now: float) -> MappingEntry:
        key = _mapping_key(self.mapping, internal, remote)
        entry = self._entries.get(key)
        if entry is not None and now - entry.last_outbound >= self.lifetime_seconds:
            self._close_entry_locked(entry, expired=True)
            entry = None
        if entry is not None:
            return entry
        if len(self._entries) >= self.maximum_mappings:
            for existing in list(self._entries.values()):
                if now - existing.last_outbound >= self.lifetime_seconds:
                    self._close_entry_locked(existing, expired=True)
        if len(self._entries) >= self.maximum_mappings:
            self.counters["resource_drops"] += 1
            raise RuntimeError("transparent UDP reference mapping limit reached")
        port, sock = self._allocate_socket(internal[1])
        entry = MappingEntry(key=key, internal=internal, external=(self.external_ip, port), sock=sock,
                             created=now, last_outbound=now)
        self._entries[key] = entry
        self._ports[port] = entry
        self.counters["mapping_created"] += 1
        entry.reader = threading.Thread(target=self._mapping_reader, args=(entry,),
                                        name="prnl-lab-eim-mapping", daemon=True)
        entry.reader.start()
        return entry

    def outbound(self, internal_ip: str, internal_port: int, remote_ip: str,
                 remote_port: int, payload: bytes) -> bool:
        """Forward one raw Core datagram through the endpoint's stable EIM socket."""
        if (self._stopping.is_set() or str(ipaddress.IPv4Address(internal_ip)) != self.internal_ip
                or str(ipaddress.IPv4Address(remote_ip)) not in self.remote_ips
                or not 1 <= internal_port <= 65535 or not 1 <= remote_port <= 65535
                or len(payload) > MAX_UDP_PAYLOAD):
            with self._lock:
                self.counters["out_of_scope_packets"] += 1
            return False
        remote = (str(ipaddress.IPv4Address(remote_ip)), remote_port)
        if (self.block_peer_quic and remote[0] in self.peer_ips and payload
                and payload[0] & 0x40):
            with self._lock:
                self.counters["peer_quic_outbound_drops"] += 1
            return False
        now = time.monotonic()
        try:
            with self._lock:
                entry = self._entry_locked((self.internal_ip, internal_port), remote, now)
                if remote not in entry.allowed and len(entry.allowed) >= MAX_ALLOWED_ENDPOINTS:
                    self.counters["resource_drops"] += 1
                    return False
                if self.filtering != "endpoint-independent":
                    entry.allowed.add(remote)
                entry.contacted_remote_ports.add(remote_port)
                entry.contacted_remote_ip_hashes.add(
                    hashlib.sha256(remote[0].encode("ascii")).hexdigest()[:16])
                entry.last_outbound = now
                entry.outbound_packets += 1
                self.counters["outbound_packets"] += 1
                sock = entry.sock
            sock.sendto(payload, remote)
            return True
        except (OSError, RuntimeError):
            with self._lock:
                self.counters["send_errors"] += 1
            return False

    def _mapping_reader(self, entry: MappingEntry) -> None:
        while not self._stopping.is_set():
            with self._lock:
                if entry.closed:
                    return
                if time.monotonic() - entry.last_outbound >= self.lifetime_seconds:
                    self._close_entry_locked(entry, expired=True)
                    return
            try:
                payload, source = entry.sock.recvfrom(MAX_UDP_PAYLOAD + 1)
            except socket.timeout:
                continue
            except OSError:
                return
            source_endpoint = (str(source[0]), int(source[1]))
            with self._lock:
                if entry.closed:
                    return
                if (self.block_peer_quic and source_endpoint[0] in self.peer_ips and payload
                        and payload[0] & 0x40):
                    self.counters["peer_quic_inbound_drops"] += 1
                    continue
                if len(payload) > MAX_UDP_PAYLOAD or not _filter_allows(
                        self.filtering, entry.allowed, source_endpoint):
                    entry.inbound_filtered += 1
                    self.counters["inbound_filtered"] += 1
                    continue
                entry.inbound_allowed += 1
                self.counters["inbound_allowed"] += 1
                destination = entry.internal
                outbound_socket = entry.sock
            # Preserve the real remote tuple when delivering the packet to the
            # internal endpoint. Sending with the mapped socket would expose
            # the NAT's external address as the source and is not transparent.
            try:
                self._deliver_packet(build_reverse_ipv4_udp_packet(
                    source_endpoint, destination, payload))
                with self._lock:
                    if not entry.closed:
                        entry.inbound_injected += 1
                    self.counters["inbound_injected"] += 1
            except OSError:
                with self._lock:
                    self.counters["send_errors"] += 1

    def snapshot(self) -> dict[str, Any]:
        with self._lock:
            mappings = [{
                "local_port": entry.internal[1], "mapped_port": entry.external[1],
                "contacted_remote_ports": sorted(entry.contacted_remote_ports),
                "contacted_remote_ip_hashes": sorted(entry.contacted_remote_ip_hashes),
                "allowed_remote_count": len(entry.allowed),
                "outbound_packets": entry.outbound_packets,
                "inbound_allowed": entry.inbound_allowed,
                "inbound_injected": entry.inbound_injected,
                "inbound_filtered": entry.inbound_filtered,
            } for entry in self._entries.values()]
            return {"mapping": self.mapping, "filtering": self.filtering,
                    "peer_quic_blocked": self.block_peer_quic,
                    "allocation": "sequential-nonpreserving", "active_mappings": len(mappings),
                    "mappings": mappings, **self.counters,
                    "raw_addresses_retained": False, "raw_payload_retained": False}

    def close(self) -> None:
        if self._stopping.is_set():
            return
        self._stopping.set()
        with self._lock:
            entries = list(self._entries.values())
            for entry in entries:
                self._close_entry_locked(entry)
        for entry in entries:
            if entry.reader is not None:
                entry.reader.join(timeout=1)


# Retain the original name for the calibrated NAT.6.3 control profile.
StableEIMAPDFReference = TransparentUDPReference


def _run_ip(*arguments: str) -> str:
    result = subprocess.run(["ip", *arguments], stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                            text=True, timeout=3, check=False)
    if result.returncode != 0:
        raise RuntimeError("task namespace TUN route setup failed")
    return result.stdout


def _configure_tun(name: str, external_ip: str, internal_ip: str, remote_ips: set[str],
                   table: int) -> int:
    fd = os.open("/dev/net/tun", os.O_RDWR | os.O_CLOEXEC)
    try:
        ifreq = struct.pack("16sH", name.encode("ascii"), IFF_TUN | IFF_NO_PI)
        result = fcntl.ioctl(fd, TUNSETIFF, ifreq)
        tun_name = result[:16].split(b"\0", 1)[0].decode("ascii")
        if tun_name != name:
            raise RuntimeError("task namespace TUN name did not match")
        _run_ip("addr", "add", "198.18.255.1/32", "dev", name)
        _run_ip("link", "set", "dev", name, "mtu", "1500", "up")
        # Endpoint-originated packets use the main table and enter the TUN.
        for remote_ip in sorted(remote_ips):
            _run_ip("route", "replace", f"{remote_ip}/32", "dev", name)
        # EIM sockets bind the mapped public source tuple. Route their sends
        # through the WAN interface, avoiding a TUN loop while preserving the
        # Core endpoint's isolated route through the task-owned TUN.
        for remote_ip in sorted(remote_ips):
            _run_ip("route", "replace", "table", str(table), f"{remote_ip}/32", "dev", "wan0",
                    "src", external_ip)
        _run_ip("rule", "add", "priority", str(table), "from", f"{external_ip}/32",
                "table", str(table))
        for remote_ip in sorted(remote_ips):
            internal_route = json.loads(_run_ip("-j", "route", "get", remote_ip, "from", internal_ip,
                                                "iif", "lan0"))
            external_route = json.loads(_run_ip("-j", "route", "get", remote_ip, "from", external_ip))
            if (not internal_route or internal_route[0].get("dev") != name
                    or not external_route or external_route[0].get("dev") != "wan0"):
                raise RuntimeError("stable EIM reference route did not verify")
        nft_destination = (str(next(iter(remote_ips))) if len(remote_ips) == 1
                           else "{ " + ", ".join(sorted(remote_ips)) + " }")
        nft_rule = (
            "add rule inet prnl_lab_filter forward "
            f'iifname "lan0" oifname "{name}" ip saddr {internal_ip} '
            f"ip daddr {nft_destination} ip protocol udp accept "
            "comment \"prnl-stable-eim-apdf-reference\"\n"
        )
        nft_result = subprocess.run(["nft", "-f", "-"], input=nft_rule.encode("ascii"),
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                    timeout=3, check=False)
        if nft_result.returncode != 0:
            raise subprocess.CalledProcessError(nft_result.returncode, "nft -f -",
                                                output=nft_result.stdout,
                                                stderr=nft_result.stderr[:1024])
        rules = subprocess.run(["nft", "list", "chain", "inet", "prnl_lab_filter", "forward"],
                               stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                               stderr=subprocess.DEVNULL, text=True, timeout=3, check=True).stdout
        if ("policy drop" not in rules or "ct state established,related accept" not in rules
                or "prnl-stable-eim-apdf-reference" not in rules
                or 'iifname "wan0"' in rules):
            raise RuntimeError("stable EIM reference forwarding rule did not verify")
        return fd
    except BaseException:
        os.close(fd)
        raise


def _atomic_status(path: Path, value: dict[str, Any]) -> None:
    content = json.dumps(value, separators=(",", ":")).encode("ascii")
    temp = path.with_suffix(".tmp")
    fd = os.open(temp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_CLOEXEC | os.O_NOFOLLOW, 0o600)
    try:
        os.write(fd, content)
        os.fsync(fd)
    finally:
        os.close(fd)
    os.replace(temp, path)


def tun_worker_main(argv: list[str] | None = None) -> int:
    import argparse

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--internal-ip", required=True)
    parser.add_argument("--external-ip", required=True)
    parser.add_argument("--remote-ip", action="append", required=True)
    parser.add_argument("--status-file", type=Path, required=True)
    parser.add_argument("--tun-name", default="prnl-nat")
    parser.add_argument("--seed", type=int, default=1)
    parser.add_argument("--mapping", choices=("endpoint-independent", "address-dependent",
                                                "address-port-dependent"),
                        default="endpoint-independent")
    parser.add_argument("--filtering", choices=("endpoint-independent", "address-dependent",
                                                  "address-port-dependent"),
                        default="address-port-dependent")
    parser.add_argument("--block-peer-quic", action="store_true",
                        help="test-only policy: drop UDP with the QUIC fixed bit only to peer IPs")
    parser.add_argument("--peer-ip", action="append", default=[],
                        help="target peer IP subject to --block-peer-quic (isolated namespace only)")
    parser.add_argument("--port-first", type=int, default=43000)
    parser.add_argument("--port-last", type=int, default=43127)
    parser.add_argument("--lifetime-seconds", type=float, default=120.0)
    args = parser.parse_args(argv)
    parent_inode = os.environ.get("PRNL_LAB_PARENT_NETNS_INO", "")
    if (os.environ.get("PRNL_LAB_INNER") != "1" or not parent_inode
            or str(os.stat("/proc/self/ns/net").st_ino) == parent_inode):
        print(json.dumps({"status": "UNSUPPORTED", "reason_code": "isolation_not_active"}), flush=True)
        return 2
    status_path = args.status_file
    if (status_path.is_symlink() or not status_path.parent.is_dir()
            or status_path.parent.stat().st_uid != os.geteuid()
            or status_path.parent.stat().st_mode & 0o077 or status_path.exists()):
        print(json.dumps({"status": "UNSUPPORTED", "reason_code": "task_path_invalid"}), flush=True)
        return 2
    remote_ips = {str(ipaddress.IPv4Address(value)) for value in args.remote_ip}
    tun_fd = -1
    engine: TransparentUDPReference | None = None
    tun_write_lock = threading.Lock()
    stop = threading.Event()
    setup_stage = "route_and_firewall_setup"
    signal.signal(signal.SIGTERM, lambda *_: stop.set())
    signal.signal(signal.SIGINT, lambda *_: stop.set())
    try:
        tun_fd = _configure_tun(args.tun_name, args.external_ip, args.internal_ip,
                                remote_ips, 200)
        def inject(packet: bytes) -> None:
            with tun_write_lock:
                if tun_fd < 0 or os.write(tun_fd, packet) != len(packet):
                    raise OSError("short TUN packet write")

        engine = TransparentUDPReference(internal_ip=args.internal_ip,
                                        external_ip=args.external_ip,
                                        remote_ips=remote_ips, mapping=args.mapping,
                                        filtering=args.filtering, port_first=args.port_first,
                                        block_peer_quic=args.block_peer_quic,
                                        peer_ips=set(args.peer_ip),
                                        port_last=args.port_last,
                                        lifetime_seconds=args.lifetime_seconds,
                                        seed=args.seed, deliver_packet=inject)
        setup_stage = "dataplane_running"
        print(json.dumps({"status": "READY"}, separators=(",", ":")), flush=True)
        last_status = 0.0
        while not stop.is_set():
            readable, _, _ = select.select([tun_fd], [], [], 0.1)
            if readable:
                packet = os.read(tun_fd, 65535)
                parsed = parse_ipv4_udp(packet)
                if parsed is None:
                    engine.counters["malformed_packets"] += 1
                else:
                    source_ip, source_port, remote_ip, remote_port, payload = parsed
                    engine.outbound(source_ip, source_port, remote_ip, remote_port, payload)
            now = time.monotonic()
            if now - last_status >= 0.25:
                _atomic_status(status_path, {"status": "RUNNING", **engine.snapshot()})
                last_status = now
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        firewall_error = (exc.stderr.decode("utf-8", errors="replace").casefold()
                          if isinstance(exc, subprocess.CalledProcessError)
                          and isinstance(exc.stderr, bytes) else "")
        syntax_token = re.search(r"syntax error, unexpected ([a-z0-9_]+)", firewall_error)
        reason = (f"reference_nft_syntax_unexpected_{syntax_token.group(1)}" if syntax_token
                  else "reference_nft_rule_syntax_invalid" if "syntax error" in firewall_error
                  else "reference_nft_rule_invalid" if isinstance(exc, subprocess.CalledProcessError)
                  else "reference_route_setup_failed" if isinstance(exc, RuntimeError)
                  else "reference_worker_failed")
        print(json.dumps({"status": "FAIL", "reason_code": reason,
                          "stage": setup_stage}, separators=(",", ":")), flush=True)
        return 1
    finally:
        if tun_fd >= 0:
            try:
                os.close(tun_fd)
            except OSError:
                pass
        if engine is not None:
            engine.close()
            try:
                _atomic_status(status_path, {"status": "STOPPED", **engine.snapshot()})
            except OSError:
                pass


if __name__ == "__main__":
    raise SystemExit(tun_worker_main())
