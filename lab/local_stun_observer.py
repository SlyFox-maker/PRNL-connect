"""Minimal RFC 5389 Binding observer for isolated NAT-lab fixtures only."""

from __future__ import annotations

import argparse
import ipaddress
import signal
import selectors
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


def drop_observer_response(local_port: int, drop_ports: set[int]) -> bool:
    """Model an isolated observer that receives a request but drops selected replies."""
    return local_port in drop_ports


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bind-ip", action="append", required=True)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--port-end", type=int)
    parser.add_argument("--drop-port", action="append", type=int, default=[])
    args = parser.parse_args()
    import os

    parent_inode = os.environ.get("PRNL_LAB_PARENT_NETNS_INO", "")
    if not os.environ.get("PRNL_LAB_INNER") or not parent_inode:
        return 64
    if str(os.stat("/proc/self/ns/net").st_ino) == parent_inode:
        return 65
    addresses = [ipaddress.ip_address(value) for value in args.bind_ip]
    port_end = args.port if args.port_end is None else args.port_end
    drop_ports = set(args.drop_port)
    if (not 1 <= len(addresses) <= 8 or len(set(addresses)) != len(addresses)
            or any(address.version != 4 or address not in LAB_IX_NETWORK for address in addresses)
            or not 1024 <= args.port <= port_end <= 65535
            or port_end - args.port > 31 or len(drop_ports) > 2
            or any(port < args.port or port > port_end for port in drop_ports)):
        return 66
    stopping = threading.Event()
    for signum in (signal.SIGTERM, signal.SIGINT):
        signal.signal(signum, lambda *_: stopping.set())
    sockets: list[socket.socket] = []
    selector = selectors.DefaultSelector()
    try:
        for address in addresses:
            for port in range(args.port, port_end + 1):
                sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
                sock.bind((str(address), port))
                sock.setblocking(False)
                selector.register(sock, selectors.EVENT_READ)
                sockets.append(sock)
        print("READY", flush=True)
        requests = 0
        while not stopping.is_set() and requests < MAX_REQUESTS:
            for key, _ in selector.select(timeout=0.1):
                sock = key.fileobj
                try:
                    packet, source = sock.recvfrom(MAX_PACKET + 1)
                except OSError:
                    continue
                if len(packet) > MAX_PACKET:
                    continue
                response = response_for(packet, (str(source[0]), int(source[1])))
                if response is None:
                    continue
                requests += 1
                if drop_observer_response(sock.getsockname()[1], drop_ports):
                    continue
                try:
                    sock.sendto(response, source)
                except OSError:
                    continue
        return 0
    except OSError:
        return 67
    finally:
        selector.close()
        for sock in sockets:
            sock.close()


if __name__ == "__main__":
    raise SystemExit(main())
