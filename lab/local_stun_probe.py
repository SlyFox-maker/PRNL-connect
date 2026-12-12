"""One bounded STUN Binding probe to a synthetic endpoint inside the lab IX."""

from __future__ import annotations

import argparse
import hashlib
import ipaddress
import json
import os
import socket
import struct
import time
from typing import Any


MAGIC_COOKIE = 0x2112A442
IX_NETWORK = ipaddress.IPv4Network("8.8.8.0/24")


def decode_binding_response(packet: bytes, transaction: bytes) -> tuple[str, int] | None:
    if len(packet) < 20 or len(packet) > 1200:
        return None
    message_type, length, cookie = struct.unpack("!HHI", packet[:8])
    if message_type != 0x0101 or cookie != MAGIC_COOKIE or packet[8:20] != transaction:
        return None
    if length != len(packet) - 20 or length % 4:
        return None
    offset = 20
    while offset + 4 <= len(packet):
        kind, size = struct.unpack("!HH", packet[offset:offset + 4])
        value = packet[offset + 4:offset + 4 + size]
        if len(value) != size:
            return None
        if kind == 0x0020 and size == 8 and value[1] == 0x01:
            port = struct.unpack("!H", value[2:4])[0] ^ (MAGIC_COOKIE >> 16)
            address = int.from_bytes(value[4:8], "big") ^ MAGIC_COOKIE
            return str(ipaddress.IPv4Address(address)), port
        offset += 4 + ((size + 3) & ~3)
    return None


def probe(source_ip: str, target_ip: str, expected_mapped_ip: str, *,
          source_port: int = 3478, target_port: int = 3478,
          seed: int = 1, timeout: float = 2.0,
          include_mapped_port: bool = False) -> dict[str, Any]:
    parent = os.environ.get("PRNL_LAB_PARENT_NETNS_INO", "")
    if not os.environ.get("PRNL_LAB_INNER") or not parent:
        raise RuntimeError("probe must run inside the task-owned network namespace")
    if str(os.stat("/proc/self/ns/net").st_ino) == parent:
        raise RuntimeError("probe is running in the caller network namespace")
    source = ipaddress.IPv4Address(source_ip)
    target = ipaddress.IPv4Address(target_ip)
    expected = ipaddress.IPv4Address(expected_mapped_ip)
    if (target not in IX_NETWORK or not 1024 <= source_port <= 65535
            or not 1024 <= target_port <= 65535 or not 0.1 <= timeout <= 5.0
            or not 0 <= seed <= 2**63 - 1):
        raise ValueError("probe endpoint or bound is invalid")
    seed_material = seed.to_bytes(8, "big") + source.packed + target.packed + source_port.to_bytes(2, "big")
    transaction = hashlib.sha256(seed_material).digest()[:12]
    request = struct.pack("!HHI", 0x0001, 0, MAGIC_COOKIE) + transaction
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    started = time.monotonic()
    try:
        try:
            sock.bind((str(source), source_port))
        except OSError:
            return {"status": "FAIL", "response": "NOT_SENT", "reason_code": "source_bind_failed",
                    "external_network_access": False}
        sock.settimeout(timeout)
        try:
            sock.sendto(request, (str(target), target_port))
        except OSError:
            return {"status": "FAIL", "response": "NOT_SENT", "reason_code": "send_failed",
                    "external_network_access": False}
        try:
            packet, response_source = sock.recvfrom(1201)
        except socket.timeout:
            return {"status": "FAIL", "response": "NOT_RECEIVED", "reason_code": "response_timeout",
                    "external_network_access": False}
    except OSError:
        return {"status": "FAIL", "response": "NOT_RECEIVED", "reason_code": "socket_error",
                "external_network_access": False}
    finally:
        sock.close()
    mapped = decode_binding_response(packet, transaction)
    source_matches = response_source == (str(target), target_port)
    mapping_matches_expected = mapped is not None and mapped[0] == str(expected) and mapped[1] > 0
    result = {
        "status": "PASS" if source_matches and mapping_matches_expected else "FAIL",
        "response": "RECEIVED" if mapped else "INVALID",
        "provider_source_matches_target": source_matches,
        "mapped_address_matches_expected_lab_endpoint": mapping_matches_expected,
        "mapped_port_present": bool(mapped and mapped[1] > 0),
        "duration_ms": max(0, round((time.monotonic() - started) * 1000)),
        "external_network_access": False,
    }
    if include_mapped_port:
        result["mapped_port"] = mapped[1] if mapped is not None else 0
    return result


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source-ip", required=True)
    parser.add_argument("--target-ip", required=True)
    parser.add_argument("--expected-mapped-ip", required=True)
    parser.add_argument("--source-port", type=int, default=3478)
    parser.add_argument("--target-port", type=int, default=3478)
    parser.add_argument("--seed", type=int, default=1)
    parser.add_argument("--timeout", type=float, default=2.0)
    parser.add_argument("--include-mapped-port", action="store_true",
                        help="test-only isolated caller may compare the tuple with its reference mapper")
    args = parser.parse_args()
    try:
        result = probe(args.source_ip, args.target_ip, args.expected_mapped_ip,
                       source_port=args.source_port, target_port=args.target_port,
                       seed=args.seed, timeout=args.timeout,
                       include_mapped_port=args.include_mapped_port)
    except (RuntimeError, ValueError, OSError) as exc:
        print(json.dumps({"status": "FAIL", "reason_code": type(exc).__name__.casefold(),
                          "external_network_access": False}, sort_keys=True, separators=(",", ":")))
        return 1
    print(json.dumps(result, sort_keys=True, separators=(",", ":")))
    return 0 if result["status"] == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
