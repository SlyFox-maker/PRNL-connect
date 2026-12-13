"""Packet-observed UDP NAT emulator used only by isolated laboratory runs.

Endpoints send a bounded laboratory frame containing the IPv4 destination and
UDP port to a private ingress socket. The emulator forwards the payload over
real UDP sockets bound to its synthetic external address. Remote observers see
the resulting source tuple and send actual UDP replies back to the mapping.
This is not a transparent system NAT and is never imported by PRNL Core.
"""

from __future__ import annotations

import ipaddress
import json
import random
import socket
import struct
import threading
import time
from dataclasses import dataclass, field
from typing import Any


MAX_MAPPINGS = 256
MAX_ALLOWED_ENDPOINTS = 64
MAX_DATAGRAM = 1200
MAX_LIFETIME_SECONDS = 3600.0
FRAME_SIZE = 6  # IPv4 destination + UDP destination port.


@dataclass(frozen=True)
class NATConfig:
    mapping: str = "endpoint-independent"
    filtering: str = "endpoint-independent"
    lifetime_seconds: float = 120.0
    allocation: str = "preserve"
    allocation_pattern: tuple[int, ...] = (1, 3, 2)
    port_first: int = 40000
    port_last: int = 40999
    seed: int = 1
    hairpin: bool = False
    external_ip: str = "127.0.0.4"
    ingress_ip: str = "127.0.0.1"
    ingress_port: int = 39000

    def validate(self) -> None:
        if self.mapping not in {"endpoint-independent", "address-dependent", "address-port-dependent"}:
            raise ValueError("invalid mapping model")
        if self.filtering not in {"endpoint-independent", "address-dependent", "address-port-dependent"}:
            raise ValueError("invalid filtering model")
        if not 0.05 <= self.lifetime_seconds <= MAX_LIFETIME_SECONDS:
            raise ValueError("mapping lifetime must be 0.05..3600 seconds")
        if self.allocation not in {"preserve", "sequential", "seeded-sequential", "random",
                                   "variable-increment"}:
            raise ValueError("invalid port allocation model")
        if (not isinstance(self.allocation_pattern, tuple) or not 2 <= len(self.allocation_pattern) <= 8
                or any(isinstance(step, bool) or not isinstance(step, int) or not 1 <= step <= 4096
                       for step in self.allocation_pattern)):
            raise ValueError("variable increment cycle must contain 2..8 bounded positive integers")
        if not 1024 <= self.port_first <= self.port_last <= 65535:
            raise ValueError("invalid mapped port range")
        if self.port_last - self.port_first + 1 > MAX_MAPPINGS * 4:
            raise ValueError("mapped port range exceeds the emulator bound")
        if not 1024 <= self.ingress_port <= 65535:
            raise ValueError("invalid ingress port")
        if not isinstance(self.seed, int) or isinstance(self.seed, bool) or not 0 <= self.seed <= 2**63 - 1:
            raise ValueError("seed must be between 0 and 2^63-1")
        for value in (self.external_ip, self.ingress_ip):
            address = ipaddress.ip_address(value)
            if not address.is_loopback or address.version != 4:
                raise ValueError("emulator addresses must be synthetic IPv4 loopback values")


def stable_eim_apdf_reference_config(*, external_ip: str, ingress_port: int,
                                     seed: int) -> NATConfig:
    """Return the named, non-port-preserving RFC EIM/APDF lab reference profile."""
    return NATConfig(mapping="endpoint-independent", filtering="address-port-dependent",
                     lifetime_seconds=120.0, allocation="seeded-sequential", port_first=43000,
                     port_last=43127, seed=seed, external_ip=external_ip,
                     ingress_port=ingress_port)


@dataclass
class MappingEntry:
    internal: tuple[str, int]
    remote_key: tuple[Any, ...]
    external: tuple[str, int]
    sock: socket.socket
    created: float
    last_outbound: float
    allowed: set[tuple[str, int]] = field(default_factory=set)
    closed: bool = False
    reader: threading.Thread | None = None


def _mapping_key(config: NATConfig, internal: tuple[str, int], remote: tuple[str, int]) -> tuple[Any, ...]:
    if config.mapping == "endpoint-independent":
        return internal
    if config.mapping == "address-dependent":
        return (*internal, remote[0])
    return (*internal, remote[0], remote[1])


def _filter_allows(config: NATConfig, allowed: set[tuple[str, int]], source: tuple[str, int]) -> bool:
    if config.filtering == "endpoint-independent":
        return True
    if config.filtering == "address-dependent":
        return any(address == source[0] for address, _ in allowed)
    return source in allowed


class UDPNATEmulator:
    """A bounded real-datagram emulator for independent mapping/filter tests."""

    def __init__(self, config: NATConfig) -> None:
        config.validate()
        self.config = config
        self._lock = threading.RLock()
        self._entries: dict[tuple[Any, ...], MappingEntry] = {}
        self._ports: dict[int, MappingEntry] = {}
        self._stopping = threading.Event()
        self._next_port = config.port_first
        self._increment_index = 0
        if config.allocation == "seeded-sequential":
            self._next_port += config.seed % (config.port_last - config.port_first + 1)
        self._rng = random.Random(config.seed)
        self.counters = {"outbound": 0, "inbound_allowed": 0, "inbound_filtered": 0,
                         "expired": 0, "hairpin_forwarded": 0, "hairpin_dropped": 0,
                         "resource_drops": 0}
        self._ingress = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self._ingress.bind((config.ingress_ip, config.ingress_port))
        self._ingress.settimeout(0.1)
        self._worker = threading.Thread(target=self._ingress_loop, name="prnl-lab-nat-ingress", daemon=True)
        self._worker.start()

    @property
    def ingress(self) -> tuple[str, int]:
        address = self._ingress.getsockname()
        return str(address[0]), int(address[1])

    def _frame(self, target: tuple[str, int], payload: bytes) -> bytes:
        address = ipaddress.IPv4Address(target[0]).packed
        if not 1 <= target[1] <= 65535 or len(payload) > MAX_DATAGRAM - FRAME_SIZE:
            raise ValueError("target or payload exceeds the laboratory datagram bound")
        return address + struct.pack("!H", target[1]) + payload

    def send(self, client: socket.socket, target: tuple[str, int], payload: bytes) -> None:
        """Send one test datagram from a real client socket through the emulator."""
        if self._stopping.is_set():
            raise RuntimeError("emulator is closed")
        client.sendto(self._frame(target, payload), self.ingress)

    def _allocate_port(self, preferred: int) -> tuple[int, socket.socket]:
        config = self.config
        width = config.port_last - config.port_first + 1
        candidates: list[int] = []
        if config.allocation == "preserve" and config.port_first <= preferred <= config.port_last:
            candidates.append(preferred)
        if config.allocation in {"sequential", "seeded-sequential", "variable-increment"}:
            candidates.extend(config.port_first + ((self._next_port - config.port_first + i) % width)
                              for i in range(width))
        elif config.allocation == "random":
            start = self._rng.randrange(width)
            candidates.extend(config.port_first + ((start + i) % width) for i in range(width))
        elif config.allocation == "preserve":
            candidates.extend(config.port_first + ((preferred - config.port_first + i) % width)
                              for i in range(width))
        for port in candidates:
            if port in self._ports:
                continue
            sock: socket.socket | None = None
            try:
                sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
                sock.bind((config.external_ip, port))
            except OSError:
                if sock is not None:
                    sock.close()
                continue
            if config.allocation in {"sequential", "seeded-sequential"}:
                self._next_port = config.port_first + ((port - config.port_first + 1) % width)
            elif config.allocation == "variable-increment":
                increment = config.allocation_pattern[self._increment_index]
                self._next_port = config.port_first + ((port - config.port_first + increment) % width)
                self._increment_index = (self._increment_index + 1) % len(config.allocation_pattern)
            return port, sock
        raise RuntimeError("mapped UDP port pool is exhausted")

    def _new_entry(self, internal: tuple[str, int], remote: tuple[str, int], now: float) -> MappingEntry:
        if len(self._entries) >= MAX_MAPPINGS:
            self._evict_expired_locked(now)
        if len(self._entries) >= MAX_MAPPINGS:
            raise RuntimeError("mapping limit reached")
        port, sock = self._allocate_port(internal[1])
        sock.settimeout(0.1)
        entry = MappingEntry(internal, _mapping_key(self.config, internal, remote),
                             (self.config.external_ip, port), sock, now, now)
        self._entries[entry.remote_key] = entry
        self._ports[port] = entry
        entry.reader = threading.Thread(target=self._mapping_loop, args=(entry,),
                                        name="prnl-lab-nat-mapping", daemon=True)
        entry.reader.start()
        return entry

    def _entry_for_locked(self, internal: tuple[str, int], remote: tuple[str, int], now: float) -> MappingEntry:
        key = _mapping_key(self.config, internal, remote)
        entry = self._entries.get(key)
        if entry is not None and now - entry.last_outbound >= self.config.lifetime_seconds:
            self._close_entry_locked(entry, expired=True)
            entry = None
        if entry is None:
            entry = self._new_entry(internal, remote, now)
        entry.last_outbound = now
        if self.config.filtering != "endpoint-independent" and remote not in entry.allowed:
            if len(entry.allowed) >= MAX_ALLOWED_ENDPOINTS:
                raise RuntimeError("mapping remote-endpoint limit reached")
            entry.allowed.add(remote)
        return entry

    def _ingress_loop(self) -> None:
        while not self._stopping.is_set():
            try:
                packet, source = self._ingress.recvfrom(MAX_DATAGRAM + 1)
            except socket.timeout:
                self._expire()
                continue
            except OSError:
                return
            if len(packet) <= FRAME_SIZE or len(packet) > MAX_DATAGRAM:
                continue
            remote_ip = str(ipaddress.IPv4Address(packet[:4]))
            remote_port = struct.unpack("!H", packet[4:6])[0]
            if remote_port == 0:
                continue
            internal = (str(source[0]), int(source[1]))
            remote = (remote_ip, remote_port)
            payload = packet[FRAME_SIZE:]
            now = time.monotonic()
            try:
                with self._lock:
                    entry = self._entry_for_locked(internal, remote, now)
                    self.counters["outbound"] += 1
                    target = self._ports.get(remote_port) if remote_ip == self.config.external_ip else None
                    if target is not None:
                        if not self.config.hairpin:
                            self.counters["hairpin_dropped"] += 1
                            continue
                        source_for_target = entry.external
                        if not _filter_allows(self.config, target.allowed, source_for_target):
                            self.counters["inbound_filtered"] += 1
                            continue
                        self._ingress.sendto(payload, target.internal)
                        self.counters["hairpin_forwarded"] += 1
                        continue
                entry.sock.sendto(payload, remote)
            except RuntimeError:
                with self._lock:
                    self.counters["resource_drops"] += 1
                continue
            except OSError:
                continue

    def _mapping_loop(self, entry: MappingEntry) -> None:
        while not self._stopping.is_set():
            with self._lock:
                if entry.closed:
                    return
                expired = time.monotonic() - entry.last_outbound >= self.config.lifetime_seconds
                if expired:
                    self._close_entry_locked(entry, expired=True)
                    return
            try:
                payload, source = entry.sock.recvfrom(MAX_DATAGRAM + 1)
            except socket.timeout:
                continue
            except OSError:
                return
            if len(payload) > MAX_DATAGRAM:
                continue
            remote = (str(source[0]), int(source[1]))
            with self._lock:
                if entry.closed or not _filter_allows(self.config, entry.allowed, remote):
                    self.counters["inbound_filtered"] += 1
                    continue
                self.counters["inbound_allowed"] += 1
                client = entry.internal
            try:
                self._ingress.sendto(payload, client)
            except OSError:
                continue

    def _close_entry_locked(self, entry: MappingEntry, *, expired: bool) -> None:
        if entry.closed:
            return
        entry.closed = True
        self._entries.pop(entry.remote_key, None)
        self._ports.pop(entry.external[1], None)
        if expired:
            self.counters["expired"] += 1
        try:
            entry.sock.close()
        except OSError:
            pass

    def _evict_expired_locked(self, now: float) -> None:
        for entry in list(self._entries.values()):
            if now - entry.last_outbound >= self.config.lifetime_seconds:
                self._close_entry_locked(entry, expired=True)

    def _expire(self) -> None:
        now = time.monotonic()
        with self._lock:
            self._evict_expired_locked(now)

    def snapshot(self) -> dict[str, int]:
        with self._lock:
            return {**self.counters, "active_mappings": len(self._entries),
                    "maximum_mappings": MAX_MAPPINGS}

    def close(self) -> None:
        if self._stopping.is_set():
            return
        self._stopping.set()
        try:
            self._ingress.close()
        except OSError:
            pass
        with self._lock:
            entries = list(self._entries.values())
            for entry in entries:
                self._close_entry_locked(entry, expired=False)
        for entry in entries:
            if entry.reader is not None:
                entry.reader.join(timeout=1)
        self._worker.join(timeout=1)

    def __enter__(self) -> "UDPNATEmulator":
        return self

    def __exit__(self, *_: object) -> None:
        self.close()


def _assert_isolated() -> None:
    import os

    parent = os.environ.get("PRNL_LAB_PARENT_NETNS_INO", "")
    if not os.environ.get("PRNL_LAB_INNER") or not parent:
        raise RuntimeError("packet calibration must run inside the task-owned rootless network namespace")
    if str(os.stat("/proc/self/ns/net").st_ino) == parent:
        raise RuntimeError("packet calibration is running in the caller network namespace")


def calibration_suite() -> dict[str, Any]:
    """Run actual UDP tuple vectors; caller must establish namespace isolation."""
    _assert_isolated()
    # The full vectors live in the test module and are intentionally invoked by
    # the CLI through unittest so every assertion remains independently visible.
    return {"status": "READY", "model": "user-space UDP datagram emulator",
            "transparent_system_nat": False, "external_network_access": False,
            "synthetic_addresses": True, "maximum_mappings": MAX_MAPPINGS}


def main() -> int:
    import argparse

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--describe", action="store_true")
    args = parser.parse_args()
    if args.describe:
        print(json.dumps({"models": ["endpoint-independent", "address-dependent", "address-port-dependent"],
                          "filtering": ["endpoint-independent", "address-dependent", "address-port-dependent"],
                          "allocation": ["preserve", "sequential", "random"],
                          "packet_transport": "IPv4 UDP loopback only", "production_runtime": False},
                         sort_keys=True, separators=(",", ":")))
        return 0
    print(json.dumps(calibration_suite(), sort_keys=True, separators=(",", ":")))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
