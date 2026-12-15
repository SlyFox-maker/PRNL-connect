#!/usr/bin/env python3
"""Bounded PCPv2 gateway fixture for the isolated Linux PRNL lab only."""

from __future__ import annotations

import argparse
import ipaddress
import json
import os
import re
import signal
import socket
import struct
import subprocess
import sys
import time
from dataclasses import dataclass
from pathlib import Path

MAX_LEASE_SECONDS = 120
MAX_MAPPINGS = 8
PCP_PORT = 5351
PCP_VERSION = 2
PCP_MAP = 1
PCP_ANNOUNCE = 0
PCP_RESPONSE = 0x80
IX = ipaddress.ip_network("8.8.8.0/24")
LAN = ipaddress.ip_network("10.64.0.0/16")


def v4mapped(value: ipaddress.IPv4Address) -> bytes:
    return b"\0" * 10 + b"\xff\xff" + value.packed


def response_header(opcode: int, result: int, lifetime: int, external: ipaddress.IPv4Address) -> bytearray:
    value = bytearray(24)
    value[0] = PCP_VERSION
    value[1] = PCP_RESPONSE | opcode
    value[3] = result
    struct.pack_into("!I", value, 4, lifetime)
    struct.pack_into("!I", value, 8, int(time.monotonic()))
    return value


def bounded_lifetime(requested: int) -> int:
    return min(requested, MAX_LEASE_SECONDS)


def external_mapping_scope(value: str) -> str:
    address = ipaddress.IPv4Address(value)
    if address in IX:
        return "PUBLIC_EDGE"
    if address in LAN:
        return "PRIVATE_UPSTREAM"
    raise ValueError("PCP external mapping is outside the isolated IX and nested-lab ranges")


@dataclass
class Lease:
    nonce: bytes
    protocol: int
    internal_port: int
    external_port: int
    expires_at: float
    nat_label: str
    filter_label: str


class Gateway:
    def __init__(self, bind_ip: str, internal_ip: str, external_ip: str,
                 status_file: Path, *, unsupported: bool = False,
                 gateway_layer: str = "edge") -> None:
        self.bind_ip = ipaddress.IPv4Address(bind_ip)
        self.internal_ip = ipaddress.IPv4Address(internal_ip)
        self.external_ip = ipaddress.IPv4Address(external_ip)
        if (self.bind_ip not in LAN or self.internal_ip not in LAN
                or gateway_layer not in {"edge", "inner"}):
            raise ValueError("PCP fixture addresses are outside the task IX")
        self.status_file = status_file
        self.unsupported = unsupported
        self.gateway_layer = gateway_layer
        self.external_mapping_scope = external_mapping_scope(str(self.external_ip))
        self.status = "RUNNING"
        self.leases: dict[tuple[int, int], Lease] = {}
        self.counters = {"announce_requests": 0, "map_requests": 0, "delete_requests": 0,
                         "mapping_created": 0, "mapping_removed": 0, "mapping_expired": 0,
                         "rejected_requests": 0, "cleanup_on_exit": 0,
                         "max_granted_lifetime_seconds": 0}
        self.running = True
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.settimeout(0.2)
        self.sock.bind((str(self.bind_ip), PCP_PORT))
        if not unsupported:
            self.ensure_nat_chain()
        self.write_status()

    @staticmethod
    def nft(*args: str, check: bool = True) -> subprocess.CompletedProcess[str]:
        result = subprocess.run(["nft", *args], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                stderr=subprocess.DEVNULL, text=True, timeout=3, check=False)
        if check and result.returncode:
            raise RuntimeError("task-owned nft mapping operation failed")
        return result

    def ensure_nat_chain(self) -> None:
        existing = self.nft("-a", "list", "chain", "ip", "prnl_lab_nat", "pcp_prerouting", check=False)
        if existing.returncode:
            script = "add chain ip prnl_lab_nat pcp_prerouting { type nat hook prerouting priority dstnat; }\n"
            result = subprocess.run(["nft", "-f", "-"], input=script, stdout=subprocess.DEVNULL,
                                    stderr=subprocess.DEVNULL, text=True, timeout=3, check=False)
            if result.returncode:
                raise RuntimeError("task-owned PCP DNAT hook could not be installed")

    def install_rules(self, lease: Lease) -> None:
        proto = "udp" if lease.protocol == 17 else "tcp"
        suffix = "u" if lease.protocol == 17 else "t"
        lease.nat_label = f"prnlpcp{suffix}{lease.external_port}"
        lease.filter_label = f"prnlpcf{suffix}{lease.external_port}"
        target = f"{self.internal_ip}:{lease.internal_port}"
        self.nft("add", "rule", "ip", "prnl_lab_nat", "pcp_prerouting",
                 "iifname", "wan0", "ip", "daddr", str(self.external_ip), proto, "dport",
                 str(lease.external_port), "dnat", "to", target, "comment", lease.nat_label)
        try:
            self.nft("add", "rule", "inet", "prnl_lab_filter", "forward",
                     "iifname", "wan0", "oifname", "lan0", "ip", "saddr", str(IX),
                     "ip", "daddr", str(self.internal_ip), proto, "dport", str(lease.internal_port),
                     "ct", "state", "new", "accept", "comment", lease.filter_label)
        except RuntimeError:
            self.delete_rule("ip", "prnl_lab_nat", "pcp_prerouting", lease.nat_label)
            raise

    def delete_rule(self, family: str, table: str, chain: str, label: str) -> None:
        listed = self.nft("-a", "list", "chain", family, table, chain, check=False)
        if listed.returncode:
            return
        for line in listed.stdout.splitlines():
            if f'comment "{label}"' not in line:
                continue
            match = re.search(r"# handle ([0-9]+)$", line)
            if match:
                self.nft("delete", "rule", family, table, chain, "handle", match.group(1), check=False)
                return

    def remove_lease(self, key: tuple[int, int], *, expired: bool = False, exiting: bool = False) -> None:
        lease = self.leases.pop(key, None)
        if lease is None:
            return
        self.delete_rule("inet", "prnl_lab_filter", "forward", lease.filter_label)
        self.delete_rule("ip", "prnl_lab_nat", "pcp_prerouting", lease.nat_label)
        if expired:
            self.counters["mapping_expired"] += 1
        elif exiting:
            self.counters["cleanup_on_exit"] += 1
        else:
            self.counters["mapping_removed"] += 1
        self.write_status()

    def write_status(self) -> None:
        value = {"status": self.status, "supported": not self.unsupported,
                 "gateway_layer": self.gateway_layer,
                 "external_mapping_scope": self.external_mapping_scope,
                 "configured_max_lease_seconds": MAX_LEASE_SECONDS,
                 "active_leases": len(self.leases), **self.counters}
        temp = self.status_file.with_suffix(".partial")
        temp.write_text(json.dumps(value, sort_keys=True, separators=(",", ":")), encoding="ascii")
        os.chmod(temp, 0o600)
        os.replace(temp, self.status_file)

    def choose_external_port(self, protocol: int) -> int:
        used = {lease.external_port for lease in self.leases.values() if lease.protocol == protocol}
        for port in range(46000, 46000 + MAX_MAPPINGS):
            if port not in used:
                return port
        raise RuntimeError("PCP fixture mapping limit reached")

    def process(self, packet: bytes, source: tuple[str, int]) -> bytes | None:
        if len(packet) < 24 or packet[0] != PCP_VERSION or packet[1] not in {PCP_ANNOUNCE, PCP_MAP}:
            self.counters["rejected_requests"] += 1
            self.write_status()
            return None
        opcode = packet[1]
        if source[0] != str(self.internal_ip) or packet[8:24] != v4mapped(self.internal_ip):
            self.counters["rejected_requests"] += 1
            self.write_status()
            return response_header(opcode, 12, 0, self.external_ip)
        if opcode == PCP_ANNOUNCE:
            self.counters["announce_requests"] += 1
            self.write_status()
            return response_header(opcode, 1 if self.unsupported else 0, 0, self.external_ip)
        self.counters["map_requests"] += 1
        if self.unsupported:
            self.write_status()
            return response_header(opcode, 1, 0, self.external_ip) + bytes(36)
        if len(packet) != 60:
            self.counters["rejected_requests"] += 1
            self.write_status()
            return response_header(opcode, 3, 0, self.external_ip) + bytes(36)
        data = packet[24:60]
        nonce, protocol = data[:12], data[12]
        internal_port = struct.unpack_from("!H", data, 16)[0]
        requested = struct.unpack_from("!I", packet, 4)[0]
        if protocol not in {6, 17} or not internal_port:
            self.counters["rejected_requests"] += 1
            self.write_status()
            return response_header(opcode, 9 if protocol not in {6, 17} else 3, 0,
                                   self.external_ip) + data
        key = (protocol, internal_port)
        if requested == 0:
            self.counters["delete_requests"] += 1
            current = self.leases.get(key)
            if current is not None and current.nonce == nonce:
                self.remove_lease(key)
            self.write_status()
            return response_header(opcode, 0, 0, self.external_ip) + data[:18] + b"\0\0" + v4mapped(
                ipaddress.IPv4Address("0.0.0.0"))
        if len(self.leases) >= MAX_MAPPINGS and key not in self.leases:
            self.write_status()
            return response_header(opcode, 8, 0, self.external_ip) + data
        current = self.leases.get(key)
        if current is not None and current.nonce != nonce:
            self.write_status()
            return response_header(opcode, 2, 0, self.external_ip) + data
        lifetime = bounded_lifetime(requested)
        lease = Lease(nonce, protocol, internal_port,
                      current.external_port if current else self.choose_external_port(protocol),
                      time.monotonic() + lifetime, current.nat_label if current else "",
                      current.filter_label if current else "")
        if current is None:
            self.install_rules(lease)
            self.counters["mapping_created"] += 1
        self.counters["max_granted_lifetime_seconds"] = max(
            self.counters["max_granted_lifetime_seconds"], lifetime)
        self.leases[key] = lease
        self.write_status()
        reply = response_header(opcode, 0, lifetime, self.external_ip)
        reply.extend(data[:18])
        reply.extend(struct.pack("!H", lease.external_port))
        reply.extend(v4mapped(self.external_ip))
        return bytes(reply)

    def run(self) -> None:
        print("READY", flush=True)
        while self.running:
            now = time.monotonic()
            for key, lease in list(self.leases.items()):
                if now >= lease.expires_at:
                    self.remove_lease(key, expired=True)
            try:
                packet, source = self.sock.recvfrom(1201)
            except socket.timeout:
                continue
            except OSError:
                break
            try:
                reply = self.process(packet, source)
            except RuntimeError:
                reply = response_header(packet[1] if len(packet) > 1 else PCP_MAP, 8, 0,
                                        self.external_ip)
            if reply is not None:
                try:
                    self.sock.sendto(reply, source)
                except OSError:
                    pass
        for key in list(self.leases):
            self.remove_lease(key, exiting=True)
        if not self.unsupported:
            self.nft("delete", "chain", "ip", "prnl_lab_nat", "pcp_prerouting", check=False)
        self.counters["running"] = 0
        self.status = "STOPPED"
        self.write_status()
        self.sock.close()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bind-ip", required=True)
    parser.add_argument("--internal-ip", required=True)
    parser.add_argument("--external-ip", required=True)
    parser.add_argument("--gateway-layer", choices=("edge", "inner"), default="edge")
    parser.add_argument("--status-file", required=True)
    parser.add_argument("--unsupported", action="store_true")
    args = parser.parse_args()
    path = Path(args.status_file)
    try:
        if not path.is_absolute() or not path.parent.is_dir() or path.parent.stat().st_uid != os.geteuid():
            raise ValueError("status path is not task-owned")
        gateway = Gateway(args.bind_ip, args.internal_ip, args.external_ip, path,
                          unsupported=args.unsupported, gateway_layer=args.gateway_layer)
        for signum in (signal.SIGTERM, signal.SIGINT):
            signal.signal(signum, lambda _signum, _frame: setattr(gateway, "running", False))
        gateway.run()
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError):
        print(json.dumps({"status": "FAIL", "reason_code": "pcp_fixture_start_or_runtime_failed"}),
              file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
