"""Tiny task-only UDP sender used by the isolated NAT/conntrack reproducer."""

from __future__ import annotations

import argparse
import json
import os
import socket
import time
from pathlib import Path


def _write_private(path: Path, value: dict[str, object]) -> None:
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    try:
        os.write(fd, json.dumps(value, separators=(",", ":")).encode("ascii"))
    finally:
        os.close(fd)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--side", choices=("a", "b"), required=True)
    parser.add_argument("--local-ip", required=True)
    parser.add_argument("--local-port", type=int, required=True)
    parser.add_argument("--remote-ip", required=True)
    parser.add_argument("--remote-port", type=int, required=True)
    parser.add_argument("--offset-ms", type=int, choices=(0, 200), required=True)
    parser.add_argument("--send", choices=("yes", "no"), required=True)
    parser.add_argument("--delivery-check", action="store_true",
                        help="send a second permitted-path probe and report bounded peer deliveries")
    parser.add_argument("--phase-ready", type=Path)
    parser.add_argument("--phase-release", type=Path)
    parser.add_argument("--ready", type=Path, required=True)
    parser.add_argument("--release", type=Path, required=True)
    args = parser.parse_args()

    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        try:
            sock.bind((args.local_ip, args.local_port))
        except OSError as exc:
            print(json.dumps({"side": args.side, "status": "FAIL", "reason": "bind_failed",
                              "errno": exc.errno}, separators=(",", ":")))
            return 2
        _write_private(args.ready, {"ready": True, "side": args.side})
        deadline = time.monotonic() + 5
        while not args.release.is_file():
            if time.monotonic() >= deadline:
                print(json.dumps({"side": args.side, "status": "FAIL", "reason": "release_timeout"},
                                 separators=(",", ":")))
                return 2
            time.sleep(0.002)
        release = json.loads(args.release.read_text(encoding="ascii"))
        target_ns = release.get("start_ns")
        if not isinstance(target_ns, int):
            print(json.dumps({"side": args.side, "status": "FAIL", "reason": "release_invalid"},
                             separators=(",", ":")))
            return 2
        target_ns += args.offset_ms * 1_000_000
        while time.monotonic_ns() < target_ns:
            time.sleep(min((target_ns - time.monotonic_ns()) / 1_000_000_000, 0.005))
        sent_at_ns = None
        sent_bytes = 0
        send_errno = None
        inbound_phase1 = False
        inbound_phase2 = False
        if args.send == "yes":
            try:
                sent_bytes = sock.sendto(b"lab-udp-reproducer-phase1", (args.remote_ip, args.remote_port))
                sent_at_ns = time.monotonic_ns()
            except OSError as exc:
                send_errno = exc.errno
        if args.delivery_check:
            sock.settimeout(0.25)
            try:
                packet, source = sock.recvfrom(256)
                inbound_phase1 = packet == b"lab-udp-reproducer-phase1" and source == (
                    args.remote_ip, args.remote_port)
            except socket.timeout:
                pass
            if args.phase_ready is None or args.phase_release is None:
                print(json.dumps({"side": args.side, "status": "FAIL",
                                  "reason": "phase_barrier_missing"}, separators=(",", ":")))
                return 2
            _write_private(args.phase_ready, {"ready": True, "side": args.side})
            phase_deadline = time.monotonic() + 5
            while not args.phase_release.is_file():
                if time.monotonic() >= phase_deadline:
                    print(json.dumps({"side": args.side, "status": "FAIL",
                                      "reason": "phase_release_timeout"}, separators=(",", ":")))
                    return 2
                time.sleep(0.002)
            if args.send == "yes" and send_errno is None:
                try:
                    sock.sendto(b"lab-udp-reproducer-phase2", (args.remote_ip, args.remote_port))
                except OSError as exc:
                    send_errno = exc.errno
            sock.settimeout(0.35)
            try:
                packet, source = sock.recvfrom(256)
                inbound_phase2 = packet == b"lab-udp-reproducer-phase2" and source == (
                    args.remote_ip, args.remote_port)
            except socket.timeout:
                pass
        else:
            time.sleep(0.25)
        print(json.dumps({"side": args.side, "status": "PASS" if send_errno is None else "FAIL",
                          "send_requested": args.send == "yes", "send_errno": send_errno,
                          "bytes_sent": sent_bytes, "sent_at_ns": sent_at_ns,
                          "inbound_phase1": inbound_phase1, "inbound_phase2": inbound_phase2},
                         separators=(",", ":")))
        return 0 if send_errno is None else 2
    finally:
        sock.close()


if __name__ == "__main__":
    raise SystemExit(main())
