"""Minimal RFC 5389 Binding observer for isolated NAT-lab fixtures only."""

from __future__ import annotations

import argparse
import ipaddress
import signal
import socket
import struct
import threading


MAGIC_COOKIE = 0x2112A442
MAX_PACKET = 1200
MAX_REQUESTS = 5000
LAB_IX_NETWORK = ipaddress.IPv4Network("8.8.8.0/24")


def response_for(request: bytes, source: tuple[str, int]) -> bytes | None:
    if len(request) < 20 or len(request) > MAX_PACKET:
        return None
    message_type, length, cookie = struct.unpack("!HHI", request[:8])
    if message_type != 0x0001 or cookie != MAGIC_COOKIE or length != len(request) - 20 or length % 4:
        return None
    try:
        address = ipaddress.IPv4Address(source[0])
    except ipaddress.AddressValueError:
        return None
    if not 1 <= source[1] <= 65535:
        return None
    transaction = request[8:20]
    xport = source[1] ^ (MAGIC_COOKIE >> 16)
    xaddress = int(address) ^ MAGIC_COOKIE
    attribute = struct.pack("!HHBBHI", 0x0020, 8, 0, 0x01, xport, xaddress)
    header = struct.pack("!HHI", 0x0101, len(attribute), MAGIC_COOKIE) + transaction
    return header + attribute


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bind-ip", required=True)
    parser.add_argument("--port", type=int, required=True)
    args = parser.parse_args()
    import os

    parent_inode = os.environ.get("PRNL_LAB_PARENT_NETNS_INO", "")
    if not os.environ.get("PRNL_LAB_INNER") or not parent_inode:
        return 64
    if str(os.stat("/proc/self/ns/net").st_ino) == parent_inode:
        return 65
    address = ipaddress.ip_address(args.bind_ip)
    if address.version != 4 or address not in LAB_IX_NETWORK or not 1024 <= args.port <= 65535:
        return 66
    stopping = threading.Event()
    for signum in (signal.SIGTERM, signal.SIGINT):
        signal.signal(signum, lambda *_: stopping.set())
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        sock.bind((args.bind_ip, args.port))
        sock.settimeout(0.1)
        print("READY", flush=True)
        requests = 0
        while not stopping.is_set() and requests < MAX_REQUESTS:
            try:
                packet, source = sock.recvfrom(MAX_PACKET + 1)
            except socket.timeout:
                continue
            if len(packet) > MAX_PACKET:
                continue
            response = response_for(packet, (str(source[0]), int(source[1])))
            if response is None:
                continue
            requests += 1
            try:
                sock.sendto(response, source)
            except OSError:
                continue
        return 0
    except OSError:
        return 67
    finally:
        sock.close()


if __name__ == "__main__":
    raise SystemExit(main())
