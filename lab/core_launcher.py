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
    # Provider selection is owned by the protected namespace map. Never accept
    # caller-supplied external providers, provider restrictions, or lab-only
    # provider flags here.
    if any(argument in {"-external-stun-provider", "--external-stun-provider",
                        "-external-stun-only-provider", "--external-stun-only-provider",
                        "-lab-local-stun-provider", "--lab-local-stun-provider"}
           or argument.startswith(("-external-stun-provider=", "--external-stun-provider=",
                                   "-external-stun-only-provider=", "--external-stun-only-provider=",
                                   "-lab-local-stun-provider=", "--lab-local-stun-provider="))
           for argument in prepared):
        return None
    external_modes = []
    for index, argument in enumerate(prepared):
        if argument in {"-external-stun-mode", "--external-stun-mode"}:
            if index + 1 >= len(prepared):
                return None
            external_modes.append(prepared[index + 1])
        elif argument.startswith(("-external-stun-mode=", "--external-stun-mode=")):
            external_modes.append(argument.split("=", 1)[1])
    if len(external_modes) > 1:
        return None
    external_mode = external_modes[0] if external_modes else "disabled"
    observer_ip = value.get("observer_ip")
    expected_mapped_ip = value.get("expected_mapped_ip")
    observer_ports = value.get("observer_ports")
    observer_ips = value.get("observer_ips")
    if observer_ip is not None:
        try:
            observer = ipaddress.ip_address(observer_ip)
            mapped = ipaddress.ip_address(expected_mapped_ip)
        except (ValueError, TypeError):
            return None
        executable_name = Path(prepared[0]).name
        is_lab_binary = (executable_name == "pornaul-lab"
                         or executable_name.startswith("pornaul-lab-"))
        if (observer.version != 4 or mapped.version != 4
                or observer not in LAB_IX_NETWORK or mapped not in LAB_IX_NETWORK
                or observer == parsed_ip or observer == mapped):
            return None
        if observer_ports is not None:
            if (is_lab_binary or not isinstance(observer_ports, list) or len(observer_ports) != 8
                    or any(isinstance(port, bool) or not isinstance(port, int) or not 3478 <= port <= 3499
                           for port in observer_ports)
                    or external_mode not in {"manual", "auto"}):
                return None
            if len(set(observer_ports)) != 8:
                return None
            if any(argument in {"-external-stun-allow-russian", "--external-stun-allow-russian"}
                   or argument.startswith(("-external-stun-allow-russian=",
                                           "--external-stun-allow-russian="))
                   for argument in prepared):
                return None
            prepared = replace_external_stun_mode(prepared, "auto")
            prepared.append("-external-stun-deny-russian")
            for port in observer_ports:
                prepared.extend(["-external-stun-provider", f"{observer}:{port}"])
        elif observer_ips is not None:
            if (is_lab_binary or not isinstance(observer_ips, list) or len(observer_ips) != 8
                    or external_mode != "auto"):
                return None
            parsed_observers = []
            try:
                parsed_observers = [ipaddress.ip_address(item) for item in observer_ips]
            except (TypeError, ValueError):
                return None
            if (len(set(parsed_observers)) != 8
                    or [address.packed[3] for address in parsed_observers] != list(range(10, 18))
                    or any(address.version != 4 or address not in LAB_IX_NETWORK
                           or address in {mapped, parsed_ip} for address in parsed_observers)
                    or parsed_observers[0] != observer):
                return None
            if any(argument in {"-external-stun-allow-russian", "--external-stun-allow-russian"}
                   or argument.startswith(("-external-stun-allow-russian=", "--external-stun-allow-russian="))
                   for argument in prepared):
                return None
            prepared = replace_external_stun_mode(prepared, "auto")
            prepared.append("-external-stun-deny-russian")
            for address in parsed_observers:
                prepared.extend(["-external-stun-provider", f"{address}:3478"])
        elif external_mode not in {"manual", "auto"} or (external_mode == "auto" and is_lab_binary):
            return None
        elif is_lab_binary:
            prepared.extend(["-lab-local-stun-provider", f"{observer}:3478"])
        else:
            # Standard Core uses its ordinary options, constrained to exactly
            # the observer injected from the validated isolated namespace map.
            if external_mode == "auto":
                prepared.append("-external-stun-deny-russian")
            endpoint = f"{observer}:3478"
            prepared.extend(["-external-stun-provider", endpoint,
                             "-external-stun-only-provider", endpoint])
    elif external_mode != "disabled":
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


def replace_external_stun_mode(arguments: list[str], value: str) -> list[str]:
    """Replace the single already-validated mode flag without duplicate CLI flags."""
    result: list[str] = []
    index = 0
    while index < len(arguments):
        argument = arguments[index]
        if argument in {"-external-stun-mode", "--external-stun-mode"}:
            result.extend([argument, value])
            index += 2
            continue
        if argument.startswith(("-external-stun-mode=", "--external-stun-mode=")):
            result.append(argument.split("=", 1)[0] + "=" + value)
        else:
            result.append(argument)
        index += 1
    return result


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
