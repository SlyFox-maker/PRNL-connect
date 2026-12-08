"""Exec only harness-owned Core start commands inside their assigned namespace."""

from __future__ import annotations

import json
import ipaddress
import os
import re
import stat
import sys
from pathlib import Path


PROFILE_RE = re.compile(r"[a-z0-9][a-z0-9-]{0,47}\Z")
MAX_MAP_BYTES = 4096


def namespace_command(arguments: list[str], profile: str, mapping: dict[str, object]) -> list[str] | None:
    value = mapping.get(profile)
    if not isinstance(value, dict):
        return None
    pid = value.get("pid")
    listen_ip = value.get("listen_ip")
    if not isinstance(pid, int) or pid < 2 or not isinstance(listen_ip, str):
        return None
    try:
        parsed_ip = ipaddress.ip_address(listen_ip)
    except ValueError:
        return None
    if parsed_ip.version != 4 or parsed_ip.is_loopback or parsed_ip.is_unspecified:
        return None
    prepared = list(arguments)
    replaced = 0
    for index, argument in enumerate(prepared[:-1]):
        if argument == "-listen" and prepared[index + 1].startswith("/ip4/0.0.0.0/"):
            prepared[index + 1] = prepared[index + 1].replace("/ip4/0.0.0.0/", f"/ip4/{parsed_ip}/", 1)
            replaced += 1
    if replaced != 2 or not Path(f"/proc/{pid}/ns/net").exists():
        return None
    return ["nsenter", f"--net=/proc/{pid}/ns/net", "--", *prepared]


def main() -> int:
    profile = os.environ.get("PRNL_HARNESS_CORE_PROFILE", "")
    map_name = os.environ.get("PRNL_LAB_NAMESPACE_MAP", "")
    if not PROFILE_RE.fullmatch(profile) or not map_name or len(sys.argv) < 2:
        return 64
    map_path = Path(map_name)
    try:
        info = map_path.lstat()
        if not stat.S_ISREG(info.st_mode) or info.st_size > MAX_MAP_BYTES or info.st_mode & 0o077:
            return 65
        mapping = json.loads(map_path.read_text(encoding="ascii"))
        command = namespace_command(sys.argv[1:], profile, mapping)
        if command is None:
            return 66
    except (OSError, UnicodeError, json.JSONDecodeError, AttributeError):
        return 67
    try:
        os.execvpe(command[0], command, os.environ.copy())
    except OSError:
        return 68
    return 69


if __name__ == "__main__":
    raise SystemExit(main())
