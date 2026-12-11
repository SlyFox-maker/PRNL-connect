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
LAB_IX_NETWORK = ipaddress.ip_network("8.8.8.0/24")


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
    if any(argument in {"-external-stun-provider", "--external-stun-provider"}
           for argument in prepared):
        return None
    external_mode = "disabled"
    for index, argument in enumerate(prepared[:-1]):
        if argument in {"-external-stun-mode", "--external-stun-mode"}:
            external_mode = prepared[index + 1]
    observer_ip = value.get("observer_ip")
    expected_mapped_ip = value.get("expected_mapped_ip")
    if observer_ip is not None:
        try:
            observer = ipaddress.ip_address(observer_ip)
            mapped = ipaddress.ip_address(expected_mapped_ip)
        except (ValueError, TypeError):
            return None
        executable_name = Path(prepared[0]).name
        is_lab_binary = (executable_name == "pornaul-lab"
                         or executable_name.startswith("pornaul-lab-"))
        if (not is_lab_binary or observer.version != 4 or mapped.version != 4
                or observer not in LAB_IX_NETWORK or mapped not in LAB_IX_NETWORK
                or external_mode != "manual"
                or any(argument in {"-lab-local-stun-provider", "--lab-local-stun-provider"}
                       for argument in prepared)):
            return None
        prepared.extend(["-lab-local-stun-provider", f"{observer}:3478"])
    elif external_mode != "disabled" or any(
            argument in {"-lab-local-stun-provider", "--lab-local-stun-provider"}
            for argument in prepared):
        return None
    listen_indices = [index for index, argument in enumerate(prepared[:-1]) if argument == "-listen"]
    if not 1 <= len(listen_indices) <= 2:
        return None
    replaced = 0
    for index, argument in enumerate(prepared[:-1]):
        if argument == "-listen":
            if not prepared[index + 1].startswith("/ip4/0.0.0.0/"):
                return None
            prepared[index + 1] = prepared[index + 1].replace("/ip4/0.0.0.0/", f"/ip4/{parsed_ip}/", 1)
            replaced += 1
    if replaced != len(listen_indices) or not Path(f"/proc/{pid}/ns/net").exists():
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
