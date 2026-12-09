#!/usr/bin/env python3
"""Bounded development harness for PRNL's real CLI and profile IPC.

The harness never creates a second libp2p host itself. Core processes are
started through `daemon start`; every operation goes through the Automation
CLI and the profile-local IPC endpoint. It writes sanitized JSONL only.
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import ipaddress
import json
import os
import platform
import re
import secrets
import shlex
import signal
import shutil
import subprocess
import sys
import tempfile
import time
import traceback
from pathlib import Path
from typing import Any

REPOSITORY_ROOT = Path(__file__).resolve().parents[1]
if str(REPOSITORY_ROOT) not in sys.path:
    sys.path.insert(0, str(REPOSITORY_ROOT))
from lab.models import LAB_STATIC_QUIC_FORWARD_PORT

MAX_INVITE_BYTES = 32 * 1024
MAX_WAN_ATTEMPTS = 3
TASK_TEMP_ROOT = Path(tempfile.gettempdir()) if os.name == "nt" else Path("/var/tmp")
SSH_CONNECT_TIMEOUT_SECONDS = 20
# Read-only VM control round trips measured about 26 seconds on this Windows link.
SSH_CONTROL_DEADLINE_SECONDS = 45
# The profile-local API permits 120 requests in a rolling minute. Keep v3
# polling well below that limit even when no peer connection is progressing.
V3_IPC_POLL_INTERVAL_SECONDS = 2.0


def field(value: Any, name: str, default: Any = None) -> Any:
    if isinstance(value, dict):
        if name in value:
            return value[name]
        folded = name.casefold()
        for key, item in value.items():
            if str(key).casefold() == folded:
                return item
    return default


def classify_error(code: str, message: str) -> str:
    """Conservative error categorizer; unknown input remains unknown."""
    text = (code + " " + message).casefold()
    categories: tuple[tuple[str, tuple[str, ...]], ...] = (
        ("context-cancellation", ("context canceled", "context cancelled", "operation canceled", "request canceled")),
        ("connection-timeout", ("wait_timeout", "deadline exceeded", "timed out", "connection timeout")),
        ("resource-limit", ("resource limit", "too many streams", "capacity limit", "limit reached",
                            "budget is exhausted", "budget exhausted")),
        ("input-framing", ("single line", "one complete token", "trailing whitespace", "input framing", "utf-8 bom")),
        ("unsupported-version", ("unsupported interactive session schema", "unsupported version", "unsupported schema")),
        ("invalid-encoding", ("base64", "illegal base64", "payload is malformed or oversized")),
        ("invalid-wire-format", ("expected prnlconnect://session", "interactive uri must be", "trailing json data", "json is not canonical")),
        ("invalid-signature", ("signature", "public key does not match", "signature verification")),
        ("expired-invitation", ("expired", "deadline expired", "outside the signed invite interaction deadline")),
        ("candidate-freshness", ("candidate set is stale", "candidate freshness", "fresh endpoint", "remain fresh")),
        ("session-mismatch", ("session id", "session transcript", "transcript", "no live local v2 invite matches", "not bound to this exact invite")),
        ("unexpected-message-type", ("message type does not match", "unexpected message type")),
        ("network-mismatch", ("network id", "different network")),
        ("identity-mismatch", ("peer id", "identity", "signer", "this node")),
        ("no-route", ("no usable candidates", "all bounded direct candidate attempts failed", "no candidate could be dialed")),
    )
    for category, needles in categories:
        if any(needle in text for needle in needles):
            return category
    return "unknown"


def safe_error(code: str, message: str) -> dict[str, Any]:
    raw = message.encode("utf-8", errors="replace")
    return {
        "category": classify_error(code, message),
        "code": code or "unknown",
        "fingerprint_sha256": hashlib.sha256(raw).hexdigest()[:16],
        "message_bytes": len(raw),
    }


def safe_cli_operation(args: list[str]) -> str:
    if not args:
        return "unknown"
    if args[0] == "invite" and len(args) > 1:
        return "invite." + args[1]
    if args[0] in {"session", "stun", "chat", "daemon"} and len(args) > 1:
        return args[0] + "." + args[1]
    if args[0] in {"status", "connections", "ping"}:
        return args[0]
    return "other"


def load_lab_namespace_map(env: dict[str, str]) -> dict[str, dict[str, Any]]:
    path_text = env.get("PRNL_LAB_NAMESPACE_MAP", "")
    if not path_text:
        raise HarnessError("isolated Core namespace map is required", "lab_namespace_map_missing")
    path = Path(path_text)
    try:
        info = path.lstat()
        if not path.is_file() or path.is_symlink() or info.st_size > 4096 or info.st_mode & 0o077:
            raise ValueError("unsafe map file")
        value = json.loads(path.read_text(encoding="ascii"))
    except (OSError, UnicodeError, json.JSONDecodeError, ValueError) as exc:
        raise HarnessError("isolated Core namespace map is invalid", "lab_namespace_map_invalid") from exc
    if not isinstance(value, dict) or not 1 <= len(value) <= 4:
        raise HarnessError("isolated Core namespace map has an invalid size", "lab_namespace_map_invalid")
    allowed_ix = ipaddress.ip_network("8.8.8.0/24")
    allowed_lan = ipaddress.ip_network("10.64.0.0/16")
    result: dict[str, dict[str, Any]] = {}
    for profile, item in value.items():
        if (not isinstance(profile, str) or not re.fullmatch(r"[a-z0-9][a-z0-9-]{0,47}", profile)
                or not isinstance(item, dict) or not isinstance(item.get("pid"), int)
                or item["pid"] < 2):
            raise HarnessError("isolated Core namespace entry is invalid", "lab_namespace_map_invalid")
        normalized = dict(item)
        for name in ("listen_ip", "observer_ip", "expected_mapped_ip"):
            raw = normalized.get(name)
            if raw is None and name != "listen_ip":
                continue
            try:
                address = ipaddress.ip_address(raw)
            except (ValueError, TypeError):
                raise HarnessError("isolated Core namespace address is invalid", "lab_namespace_map_invalid")
            allowed = address in allowed_ix or (name == "listen_ip" and address in allowed_lan)
            if address.version != 4 or not allowed:
                raise HarnessError("isolated Core namespace address is outside the lab IX", "lab_namespace_map_invalid")
            normalized[name] = str(address)
        if (normalized.get("observer_ip") is None) != (normalized.get("expected_mapped_ip") is None):
            raise HarnessError("local observer mapping facts are incomplete", "lab_namespace_map_invalid")
        result[profile] = normalized
    return result


def nft_udp_drop_counter(output: bytes) -> tuple[int, int] | None:
    """Parse the exact task-owned UDP counter/drop rule rendered by nft."""
    match = re.search(
        rb"meta\s+l4proto\s+udp\s+counter\s+packets\s+([0-9]+)\s+bytes\s+([0-9]+)\s+drop",
        output,
    )
    if not match:
        return None
    return int(match.group(1)), int(match.group(2))


def peer_evidence_summary(profile: dict[str, Any], target_peer: str) -> dict[str, Any]:
    """Summarize local evidence for one target without exposing identity or endpoints."""
    entries = field(profile, "peer_connectivity", [])
    entries = entries if isinstance(entries, list) else []
    target = [item for item in entries if field(item, "peer_id", "") == target_peer]
    authenticated_direct = [item for item in target
                            if field(item, "authenticated_connection", False) is True
                            and field(item, "connection_type", "") == "direct"
                            and field(item, "outcome", "") == "authenticated-connection-success"]
    freshness: dict[str, int] = {}
    for item in authenticated_direct:
        label = str(field(item, "freshness", "unknown"))
        freshness[label] = freshness.get(label, 0) + 1
    return {
        "profile_evidence_count": len(entries),
        "target_evidence_count": len(target),
        "authenticated_direct_count": len(authenticated_direct),
        "authenticated_direct_freshness": freshness,
    }


def verify_lab_binary(binary: Path) -> None:
    expected = (Path(__file__).resolve().parents[1] / "lab" / "artifacts" / "pornaul-lab").resolve()
    if binary.resolve() != expected or not binary.is_file() or not os.access(binary, os.X_OK):
        raise HarnessError("Core NAT experiments require lab/artifacts/pornaul-lab", "lab_binary_required")
    try:
        completed = subprocess.run([str(binary), "--help"], stdin=subprocess.DEVNULL,
                                   stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                   timeout=5, check=False)
    except (OSError, subprocess.SubprocessError) as exc:
        raise HarnessError("laboratory Core build could not be identified", "lab_binary_invalid") from exc
    if completed.returncode != 0 or b"Pornaul laboratory build only" not in completed.stdout:
        raise HarnessError("selected Core binary lacks the compile-time laboratory interface", "lab_binary_invalid")


def validate_lab_operation(core_mode: str, binary_name: str, args: list[str],
                           profile: dict[str, Any] | None) -> None:
    if core_mode != "lab":
        return
    if args[:1] == ["stun"] and args[1:2] == ["external"]:
        if (args != ["stun", "external"] or binary_name != "pornaul-lab"
                or not profile or not profile.get("observer_ip")):
            raise HarnessError("External STUN is blocked unless the isolated local observer is configured",
                               "lab_operation_blocked")
    elif args[:1] == ["stun"] and args[1:2] not in (["status"],):
        raise HarnessError("unrecognized STUN operation is blocked by the laboratory guard",
                           "lab_operation_blocked")


def validate_token_file(path: Path, expected_prefix: str) -> dict[str, Any]:
    raw = path.read_bytes()
    if not raw or len(raw) > MAX_INVITE_BYTES + 1:
        raise ValueError("token length outside supported bounds")
    if not raw.endswith(b"\n") or raw.endswith(b"\n\n"):
        raise ValueError("token file must contain one terminal LF")
    token = raw[:-1]
    if b"\r" in token or b"\n" in token or token.startswith(b"\xef\xbb\xbf"):
        raise ValueError("token framing contains CR, embedded newline, or BOM")
    try:
        text = token.decode("ascii")
    except UnicodeDecodeError as exc:
        raise ValueError("token encoding is not ASCII") from exc
    if not text.startswith(expected_prefix):
        raise ValueError("token URI framing or type prefix is invalid")
    if len(token) > MAX_INVITE_BYTES:
        raise ValueError("token exceeds protocol maximum")
    return {"bytes": len(token), "sha256": hashlib.sha256(token).hexdigest()}


def resolve_remote_binary(local_binary: Path, remote_binary: Path | None) -> Path:
    """Select the Linux WAN binary while preserving same-binary legacy runs."""
    return remote_binary.resolve() if remote_binary else local_binary.resolve()


def local_platform_label() -> str:
    """Name the local test endpoint accurately in sanitized WAN results."""
    return "Windows" if os.name == "nt" else "Arch"


def binary_compressor_command(binary: Path, gzip_executable: str | None) -> list[str]:
    """Build a streaming gzip command without requiring gzip.exe on Windows."""
    if gzip_executable:
        return [gzip_executable, "-1c", str(binary)]
    python_gzip = (
        "import gzip,sys\n"
        "with open(sys.argv[1], 'rb') as source:\n"
        "  with gzip.GzipFile(fileobj=sys.stdout.buffer, mode='wb', compresslevel=1, mtime=0) as output:\n"
        "    while True:\n"
        "      chunk=source.read(1024*1024)\n"
        "      if not chunk: break\n"
        "      output.write(chunk)\n"
    )
    return [sys.executable, "-B", "-c", python_gzip, str(binary)]


def create_task_temp(prefix: str) -> Path:
    TASK_TEMP_ROOT.mkdir(parents=True, exist_ok=True)
    if shutil.disk_usage(TASK_TEMP_ROOT).free < 5 * 1024**3:
        raise HarnessError("the task temporary filesystem has less than 5 GiB free; refusing the research run", "disk_space_low")
    path = Path(tempfile.mkdtemp(prefix=prefix, dir=TASK_TEMP_ROOT))
    if os.name != "nt":
        os.chmod(path, 0o700)
    return path


def local_resource_summary(path: Path) -> dict[str, Any]:
    root = shutil.disk_usage(path)
    temp = shutil.disk_usage(TASK_TEMP_ROOT)
    memory: dict[str, int] = {}
    meminfo = Path("/proc/meminfo")
    if meminfo.exists():
        for line in meminfo.read_text(encoding="ascii").splitlines():
            key, _, value = line.partition(":")
            fields = value.split()
            if key in ("MemAvailable", "SwapFree") and fields:
                memory[key.casefold() + "_bytes"] = int(fields[0]) * 1024
    elif os.name == "nt":
        import ctypes

        class MemoryStatusEx(ctypes.Structure):
            _fields_ = [
                ("dwLength", ctypes.c_ulong),
                ("dwMemoryLoad", ctypes.c_ulong),
                ("ullTotalPhys", ctypes.c_ulonglong),
                ("ullAvailPhys", ctypes.c_ulonglong),
                ("ullTotalPageFile", ctypes.c_ulonglong),
                ("ullAvailPageFile", ctypes.c_ulonglong),
                ("ullTotalVirtual", ctypes.c_ulonglong),
                ("ullAvailVirtual", ctypes.c_ulonglong),
                ("ullAvailExtendedVirtual", ctypes.c_ulonglong),
            ]

        status = MemoryStatusEx()
        status.dwLength = ctypes.sizeof(status)
        if ctypes.windll.kernel32.GlobalMemoryStatusEx(ctypes.byref(status)):
            memory["memavailable_bytes"] = int(status.ullAvailPhys)
            memory["swapfree_bytes"] = int(status.ullAvailPageFile)
    return {"workspace_free_bytes": root.free, "task_temp_free_bytes": temp.free, "memory": memory}


def application_version(executable: Path) -> str:
    try:
        output = subprocess.run([str(executable), "help"], stdin=subprocess.DEVNULL,
                                 stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                 timeout=5, check=False).stdout.decode("utf-8", errors="replace")
    except (OSError, subprocess.TimeoutExpired):
        return "unknown"
    for line in output.splitlines()[:3]:
        words = line.split()
        for word in words:
            if word.startswith("v") and len(word) > 1 and word[1].isdigit():
                return word
    return "unknown"


def token_candidate_summary(path: Path) -> dict[str, Any]:
    """Decode candidate provenance without returning addresses or Peer IDs."""
    token = path.read_bytes().rstrip(b"\n").decode("ascii")
    payload = token.rsplit("/", 1)[-1]
    padding = "=" * ((4 - len(payload) % 4) % 4)
    document = json.loads(base64.urlsafe_b64decode(payload + padding))
    state = field(document, "state", {})
    candidates = field(state, "candidates", []) or []
    counts: dict[str, dict[str, int]] = {"source": {}, "transport": {}, "family": {}}
    for candidate in candidates:
        for group, name in (("source", "source"), ("transport", "transport"), ("family", "family")):
            value = str(field(candidate, name, "unknown"))
            counts[group][value] = counts[group].get(value, 0) + 1
    return {"candidate_count": len(candidates), "candidate_sources": counts["source"],
            "candidate_transports": counts["transport"], "candidate_families": counts["family"]}


class HarnessError(RuntimeError):
    def __init__(self, message: str, code: str = "harness_error", diagnostic: dict[str, Any] | None = None,
                 operation: str = "") -> None:
        super().__init__(message)
        self.code = code
        self.diagnostic = diagnostic
        self.operation = operation
        self.partial_output: bytes = b""


class ResearchHarness:
    def __init__(self, executable: Path, config_root: Path, results: Path, *,
                 create_config: bool = True, payload_root: Path | None = None,
                 core_launcher: Path | None = None, core_mode: str = "local",
                 run_id: str | None = None) -> None:
        self.executable = executable.resolve()
        self.config_root = config_root.resolve()
        if create_config:
            self.config_root.mkdir(parents=True, exist_ok=True, mode=0o700)
            os.chmod(self.config_root, 0o700)
        self.payload_root = (payload_root or self.config_root).resolve()
        self.payload_root.mkdir(parents=True, exist_ok=True, mode=0o700)
        self.env = os.environ.copy()
        self.env["XDG_CONFIG_HOME"] = str(self.config_root)
        if os.name == "nt":
            # os.UserConfigDir uses APPDATA on Windows; XDG_CONFIG_HOME alone
            # would leave the test profile in the real user's config tree.
            self.env["APPDATA"] = str(self.config_root)
            local_app_data = self.config_root / "local-app-data"
            local_app_data.mkdir(parents=True, exist_ok=True)
            self.env["LOCALAPPDATA"] = str(local_app_data)
            self.env["GOMAXPROCS"] = "1"
            self.env["GOMEMLIMIT"] = "384MiB"
        self.results = results
        self.results.parent.mkdir(parents=True, exist_ok=True)
        self.run_id = run_id or hashlib.sha256(f"{time.time_ns()}-{os.getpid()}".encode()).hexdigest()[:12]
        self.core_launcher = core_launcher.resolve() if core_launcher else None
        self.core_mode = core_mode
        self.lab_namespace_map = load_lab_namespace_map(self.env) if core_mode == "lab" else {}
        self.processes: dict[str, subprocess.Popen[bytes]] = {}
        self.logs: list[Any] = []

    def lab_observer(self, profile: str) -> dict[str, Any] | None:
        item = self.lab_namespace_map.get(profile)
        return item if item and item.get("observer_ip") else None

    def lab_namespace_action(self, profile: str, action: str) -> dict[str, Any]:
        """Apply one fixed warm-Recovery control inside a mapped task namespace."""
        if self.core_mode != "lab" or action not in {
                "block-udp", "udp-drop-counters", "add-network-generation"}:
            raise HarnessError("laboratory namespace action is outside the fixed allowlist",
                               "lab_namespace_action_rejected")
        item = self.lab_namespace_map.get(profile)
        if not isinstance(item, dict) or not isinstance(item.get("pid"), int):
            raise HarnessError("laboratory profile has no task-owned namespace mapping",
                               "lab_namespace_map_invalid")
        namespace_pid = int(item["pid"])
        if namespace_pid < 2 or not Path(f"/proc/{namespace_pid}/ns/net").exists():
            raise HarnessError("task-owned network namespace is no longer available",
                               "lab_namespace_unavailable")
        prefix = ["nsenter", f"--net=/proc/{namespace_pid}/ns/net", "--"]
        if action == "block-udp":
            script = (
                "add table inet prnl_warm_recovery\n"
                "add chain inet prnl_warm_recovery output { type filter hook output priority -300; policy accept; }\n"
                "add rule inet prnl_warm_recovery output meta l4proto udp counter drop\n"
            )
            try:
                completed = subprocess.run([*prefix, "nft", "-f", "-"], input=script.encode("ascii"),
                                           stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                           timeout=4, check=False)
            except (OSError, subprocess.TimeoutExpired) as exc:
                raise HarnessError("task-namespace UDP policy setup was unavailable",
                                   "lab_namespace_policy_unavailable") from exc
            if completed.returncode != 0:
                raise HarnessError("task-namespace UDP policy setup was unavailable",
                                   "lab_namespace_policy_unavailable")
            verify = subprocess.run([*prefix, "nft", "list", "table", "inet", "prnl_warm_recovery"],
                                    stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                    stderr=subprocess.DEVNULL, timeout=4, check=False)
            if verify.returncode != 0 or nft_udp_drop_counter(verify.stdout) is None:
                raise HarnessError("task-namespace UDP policy could not be independently verified",
                                   "lab_namespace_policy_unverified")
            return {"status": "PASS", "control": "outbound_udp_blocked_in_task_namespace",
                    "tcp_policy": "not_blocked_by_rule"}

        if action == "udp-drop-counters":
            counters = subprocess.run([*prefix, "nft", "list", "chain", "inet",
                                       "prnl_warm_recovery", "output"],
                                      stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                      stderr=subprocess.DEVNULL, timeout=4, check=False)
            if counters.returncode != 0:
                raise HarnessError("task-namespace UDP drop counter could not be read",
                                   "lab_namespace_policy_unverified")
            parsed = nft_udp_drop_counter(counters.stdout)
            if parsed is None:
                raise HarnessError("task-namespace UDP drop counter was absent",
                                   "lab_namespace_policy_unverified")
            return {"status": "PASS", "udp_drop_packets": parsed[0],
                    "udp_drop_bytes": parsed[1]}

        address_rows = subprocess.run([*prefix, "ip", "-j", "-4", "addr", "show"],
                                      stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                      stderr=subprocess.DEVNULL, timeout=4, check=False)
        if address_rows.returncode != 0:
            raise HarnessError("task-namespace interface inspection failed", "lab_namespace_interface_unavailable")
        try:
            interfaces = json.loads(address_rows.stdout.decode("ascii"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            raise HarnessError("task-namespace interface inspection was invalid",
                               "lab_namespace_interface_unavailable") from exc
        listen_ip = str(item.get("listen_ip", ""))
        device = ""
        for interface in interfaces if isinstance(interfaces, list) else []:
            for info in field(interface, "addr_info", []) or []:
                if str(field(info, "local", "")) == listen_ip:
                    device = str(field(interface, "ifname", ""))
                    break
            if device:
                break
        if not re.fullmatch(r"[A-Za-z0-9_.-]{1,15}", device):
            raise HarnessError("Core listener interface could not be identified in its task namespace",
                               "lab_namespace_interface_unavailable")
        commands = (
            ["ip", "link", "add", "prnl-lab0", "type", "dummy"],
            ["ip", "addr", "add", "198.18.0.77/32", "dev", "prnl-lab0"],
            ["ip", "link", "set", "prnl-lab0", "up"],
        )
        for command in commands:
            completed = subprocess.run([*prefix, *command], stdin=subprocess.DEVNULL,
                                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                       timeout=4, check=False)
            if completed.returncode != 0:
                raise HarnessError("task-namespace generation fixture setup failed",
                                   "lab_namespace_generation_fixture_unavailable")
        return {"status": "PASS", "control": "task_owned_secondary_interface_added",
                "interface_class": "isolated_dummy", "address_family": "ipv4"}

    def emit(self, stage: str, status: str, started: float, **details: Any) -> None:
        record = {
            "at_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "run_id": self.run_id,
            "stage": stage,
            "status": status,
            "duration_ms": max(0, round((time.monotonic() - started) * 1000)),
            **details,
        }
        with self.results.open("a", encoding="utf-8") as stream:
            stream.write(json.dumps(record, ensure_ascii=True, sort_keys=True) + "\n")

    def cli(self, profile: str, args: list[str], timeout: float = 30.0, allow_error: bool = False) -> dict[str, Any]:
        operation = safe_cli_operation(args)
        validate_lab_operation(self.core_mode, self.executable.name, args, self.lab_namespace_map.get(profile))
        command = [str(self.executable), *args, "--profile", profile, "--json", "--timeout", f"{timeout:g}s"]
        try:
            completed = subprocess.run(command, env=self.env, stdin=subprocess.DEVNULL,
                                       stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                       timeout=timeout + 3, check=False)
        except subprocess.TimeoutExpired as exc:
            raise HarnessError("Automation CLI process exceeded its local deadline", "cli_timeout",
                               operation=operation) from exc
        try:
            response = json.loads(completed.stdout.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            raise HarnessError("Automation CLI did not return valid structured JSON", "invalid_json_response",
                               operation=operation) from exc
        if not isinstance(response, dict):
            raise HarnessError("Automation CLI response was not an object", "invalid_json_response",
                               operation=operation)
        if completed.returncode != 0 or not field(response, "ok", False):
            code = str(field(response, "code", "unknown"))
            message = str(field(response, "error", ""))
            if allow_error:
                response["_safe_error"] = safe_error(code, message)
                return response
            raise HarnessError("Automation CLI operation failed", code, safe_error(code, message), operation)
        return response

    def start_core(self, profile: str, mode: str = "local", *, cwd: Path | None = None,
                   extra_options: list[str] | None = None, disable_hole_punch: bool = True,
                   relay_diagnostic: bool = True, fixed_quic_listener: bool = False,
                   trace_profile: str = "", trace_role: str = "") -> None:
        log_path = self.config_root / f"{profile}.core.log"
        log = log_path.open("wb")
        self.logs.append(log)
        if mode == "local":
            listen = ["/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"]
            options = ["-port-mapping", "disabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
                       "-external-stun-mode", "disabled"]
        elif mode == "lab":
            quic_port = LAB_STATIC_QUIC_FORWARD_PORT if fixed_quic_listener else 0
            listen = ["/ip4/0.0.0.0/tcp/0", f"/ip4/0.0.0.0/udp/{quic_port}/quic-v1"]
            external_mode = "manual" if self.lab_observer(profile) is not None else "disabled"
            options = ["-port-mapping", "disabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
                       "-external-stun-mode", external_mode]
        elif mode == "gateway":
            listen = ["/ip4/0.0.0.0/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"]
            options = ["-port-mapping", "enabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
                       "-external-stun-mode", "disabled"]
        elif mode == "restored":
            listen = []
            options = ["-relay-mode", "disabled", "-stun-mode", "disabled",
                       "-external-stun-mode", "disabled"]
        else:
            listen = ["/ip4/0.0.0.0/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"]
            options = ["-port-mapping", "disabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
                       "-external-stun-mode", "auto", "-external-stun-deny-russian"]
        if disable_hole_punch:
            options.append("-no-hole-punch")
        if relay_diagnostic:
            options.append("-relay-diagnostic")
        options.extend(extra_options or [])
        command = [str(self.executable), "daemon", "start", "-profile", profile, "-headless", *options]
        process_env = self.env
        if self.core_launcher is not None:
            if not self.core_launcher.is_file():
                raise HarnessError("configured Core launcher is not a regular file", "core_launcher_missing")
            process_env = self.env.copy()
            process_env["PRNL_HARNESS_CORE_PROFILE"] = profile
            command = [sys.executable, "-B", str(self.core_launcher), *command]
            if mode == "lab":
                if not trace_profile:
                    trace_profile = "participant-a" if profile.endswith("-a") else (
                        "participant-b" if profile.endswith("-b") else "coordinator")
                if not trace_role:
                    trace_role = "coordinator" if trace_profile == "coordinator" else "invite-responder"
                if not re.fullmatch(r"participant-[ab]|coordinator", trace_profile):
                    raise HarnessError("laboratory trace profile label is invalid", "lab_trace_label_invalid")
                if trace_role not in {"invite-initiator", "invite-responder", "coordinator"}:
                    raise HarnessError("laboratory trace role label is invalid", "lab_trace_label_invalid")
                process_env["PRNL_LAB_DIAL_TRACE_PATH"] = str(self.config_root / f"{profile}.dial-trace.jsonl")
                process_env["PRNL_LAB_TRACE_PROFILE"] = trace_profile
                process_env["PRNL_LAB_TRACE_ROLE"] = trace_role
        for address in listen:
            command.extend(["-listen", address])
        process_options: dict[str, Any] = {
            "env": process_env,
            "stdin": subprocess.DEVNULL,
            "stdout": log,
            "stderr": subprocess.STDOUT,
            "cwd": cwd,
        }
        if os.name == "nt":
            process_options["creationflags"] = subprocess.CREATE_NEW_PROCESS_GROUP
        else:
            process_options["start_new_session"] = True
        process = subprocess.Popen(command, **process_options)
        self.processes[profile] = process

    def wait_ready(self, profile: str, timeout: float = 30.0) -> dict[str, Any]:
        deadline = time.monotonic() + timeout
        generation: Any = None
        stable_since: float | None = None
        last_snapshot: dict[str, Any] = {}
        last_error_code = "unknown"
        last_error_category = "unknown"
        while time.monotonic() < deadline:
            process = self.processes.get(profile)
            if process is not None and process.poll() is not None:
                diagnostic = readiness_summary(last_snapshot, False, local_platform_label(),
                                               last_error_code, last_error_category)
                raise HarnessError("Core process exited before profile IPC became ready", "core_start_failed", diagnostic)
            try:
                response = self.cli(profile, ["status"], timeout=2)
                snapshot = field(response, "data", {})
                last_snapshot = snapshot if isinstance(snapshot, dict) else {}
                network = field(snapshot, "network", {})
                current = field(network, "generation", 0)
                listeners = field(snapshot, "listeningaddresses", []) or []
                ready = (field(network, "monitoring", "") == "active" and int(current or 0) > 0
                         and bool(listeners) and bool(field(snapshot, "controlready", False)))
                if ready:
                    if current != generation:
                        generation = current
                        stable_since = time.monotonic()
                    elif stable_since is not None and time.monotonic() - stable_since >= 0.5:
                        return snapshot
            except HarnessError as exc:
                last_error_code = exc.code
                if isinstance(exc.diagnostic, dict):
                    last_error_category = str(exc.diagnostic.get("category", "unknown"))
            time.sleep(0.15)
        process = self.processes.get(profile)
        diagnostic = readiness_summary(last_snapshot, process is not None and process.poll() is None,
                                       local_platform_label(), last_error_code, last_error_category)
        raise HarnessError("Core readiness conditions were not met before timeout", "readiness_timeout", diagnostic)

    def stop_core(self, profile: str) -> bool:
        started = time.monotonic()
        process = self.processes.get(profile)
        try:
            if process is not None and process.poll() is None:
                try:
                    self.cli(profile, ["daemon", "stop"], timeout=5)
                except HarnessError:
                    # The exact process object was created by this harness; use
                    # its normal interrupt path only when profile IPC is gone.
                    process.send_signal(signal.CTRL_BREAK_EVENT if os.name == "nt" else signal.SIGINT)
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    return False
            return process is None or process.poll() is not None
        finally:
            self.emit("cleanup." + profile, "PASS" if process is None or process.poll() is not None else "FAIL", started,
                      profile_kind="temporary")


def peer_id(snapshot: dict[str, Any]) -> str:
    value = field(snapshot, "peerid", "")
    return value if isinstance(value, str) else ""


def is_connected(snapshot: dict[str, Any], remote: str) -> bool:
    peers = field(snapshot, "knownpeers", []) or []
    for item in peers:
        if field(item, "peerid", "") == remote and bool(field(item, "connected", False)):
            return True
    return False


def active_path(snapshot: dict[str, Any], remote: str) -> dict[str, str]:
    paths = active_paths(snapshot, remote)
    if paths:
        return paths[0]
    return {"connection_type": "unknown", "transport": "unknown", "security_protocol": "unknown",
            "connection_direction": "unknown"}


def active_paths(snapshot: dict[str, Any], remote: str) -> list[dict[str, str]]:
    peers = field(snapshot, "knownpeers", []) or []
    for item in peers:
        if field(item, "peerid", "") != remote:
            continue
        conns = field(item, "activeconnections", []) or []
        return [
            {
                "connection_type": str(field(conn, "connectiontype", "unknown")),
                "transport": str(field(conn, "transport", "unknown")),
                "security_protocol": str(field(conn, "securityprotocol", "unknown")),
                "connection_direction": str(field(conn, "direction", "unknown")).casefold(),
            }
            for conn in conns
        ]
    return []


def infer_connection_dialer(path_a: dict[str, str], path_b: dict[str, str]) -> str:
    direction_a = path_a.get("connection_direction", "unknown").casefold()
    direction_b = path_b.get("connection_direction", "unknown").casefold()
    if direction_a == "outbound" and direction_b == "inbound":
        return "A"
    if direction_a == "inbound" and direction_b == "outbound":
        return "B"
    return "unknown"


def has_control_record(snapshot: dict[str, Any], remote: str) -> bool:
    # Snapshot structs use their exported Go field names; PeerRecord itself
    # uses explicit snake_case JSON tags.
    return any(field(item, "peer_id", "") == remote for item in (field(snapshot, "PeerRecords", []) or []))


def verify_startup_config(snapshot: dict[str, Any], external_mode: str,
                          port_mapping_mode: str = "disabled", relay_mode: str = "disabled",
                          hole_punch_enabled: bool = False,
                          expected_quic_port: int | None = None) -> dict[str, Any]:
    mapping = field(field(snapshot, "portmapping", {}), "mode", "unknown")
    relay = field(field(snapshot, "relay", {}), "mode", "unknown")
    stun = field(field(snapshot, "stun", {}), "mode", "unknown")
    hp = field(field(snapshot, "holepunch", {}), "enabled", None)
    policy = field(field(snapshot, "externalstun", {}), "policy", {})
    external = field(policy, "mode", "unknown")
    deny_russian = bool(field(policy, "denyrussian", False))
    listeners = field(snapshot, "ListeningAddresses", []) or []
    has_tcp = any("/tcp/" in str(value) for value in listeners)
    has_quic = any("/udp/" in str(value) and "/quic-v1" in str(value) for value in listeners)
    fixed_quic = any(f"/udp/{expected_quic_port}/quic-v1" in str(value) for value in listeners) \
        if expected_quic_port is not None else None
    if mapping != port_mapping_mode or relay != relay_mode or stun != "disabled" or hp is not hole_punch_enabled:
        raise HarnessError("Core did not apply the requested mapping/Relay/STUN/DCUtR profile", "startup_config_mismatch")
    if external != external_mode or (external_mode == "auto" and not deny_russian):
        raise HarnessError("Core External STUN policy differs from the bounded research configuration", "startup_config_mismatch")
    if not (has_tcp and has_quic):
        raise HarnessError("Core did not activate both requested TCP and QUIC listeners", "transport_start_incomplete")
    if expected_quic_port is not None and not fixed_quic:
        raise HarnessError("Core did not bind the task-local forwarded QUIC port", "fixed_quic_listener_missing")
    return {"port_mapping": mapping, "relay": relay, "distributed_stun": stun,
            "external_stun": external, "russian_external_stun_denied": deny_russian,
            "hole_punching_enabled": hp, "tcp_listener_active": has_tcp, "quic_listener_active": has_quic,
            "fixed_quic_listener_verified": fixed_quic}


def bootstrap_quic_address(snapshot: dict[str, Any], expected_peer: str) -> str:
    for raw in field(snapshot, "listeningaddresses", []) or []:
        address = str(raw)
        if "/udp/" not in address or "/quic-v1" not in address:
            continue
        if "/p2p/" not in address:
            address += "/p2p/" + expected_peer
        if address.endswith("/p2p/" + expected_peer):
            return address
    raise HarnessError("coordinator has no isolated QUIC listener for the bootstrap hint", "coordinator_listener_missing")


def relay_reservation_count(snapshot: dict[str, Any]) -> int:
    relay = field(snapshot, "relay", {}) or {}
    values = field(relay, "usedrelays", []) or []
    return min(8, len(values)) if isinstance(values, list) else 0


def wait_relay_reservation(h: ResearchHarness, profile: str, timeout: float = 35.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        snapshot = field(h.cli(profile, ["status"], timeout=5), "data", {}) or {}
        count = relay_reservation_count(snapshot)
        if count:
            return snapshot
        time.sleep(V3_IPC_POLL_INTERVAL_SECONDS)
    raise HarnessError("participant did not obtain a bounded libp2p Relay v2 reservation", "relay_reservation_timeout")


def wait_hole_punch_result(h: ResearchHarness, a: str, b: str,
                           timeout: float = 15.0) -> tuple[dict[str, Any], dict[str, Any]]:
    deadline = time.monotonic() + timeout
    sa: dict[str, Any] = {}
    sb: dict[str, Any] = {}
    while time.monotonic() < deadline:
        sa = field(h.cli(a, ["status"], timeout=5), "data", {}) or {}
        sb = field(h.cli(b, ["status"], timeout=5), "data", {}) or {}
        counts = [field(field(snapshot, "holepunch", {}) or {}, name, 0)
                  for snapshot in (sa, sb) for name in ("successes", "failures", "setupfailures")]
        if any(int(value or 0) > 0 for value in counts):
            break
        time.sleep(V3_IPC_POLL_INTERVAL_SECONDS)
    return sa, sb


def dcutr_evidence_summary(h: ResearchHarness, profile: str, target_peer: str) -> list[dict[str, str]]:
    snapshot = field(h.cli(profile, ["nat-profile"], timeout=8), "data", {}) or {}
    evidence = field(snapshot, "peer_connectivity", []) or []
    allowed_failures = {"direct_dial_failed", "dcutr_failed", "candidate_unavailable", "setup_failed"}
    result = []
    for item in evidence:
        if (field(item, "peer_id", "") != target_peer
                or field(item, "evidence_type", "") != "dcutr-tracer"):
            continue
        failure = str(field(item, "failure_reason", ""))
        result.append({
            "outcome": str(field(item, "outcome", "unknown")),
            "dcutr_result": str(field(item, "dcutr_result", "unknown")),
            "failure_category": failure if failure in allowed_failures else "unknown" if failure else "none",
        })
    return result[-8:]


def readiness_summary(snapshot: dict[str, Any], process_alive: bool, endpoint: str,
                      last_error_code: str = "unknown", last_error_category: str = "unknown") -> dict[str, Any]:
    """Report Core readiness facts without publishing peer or address data."""
    network = field(snapshot, "network", {}) or {}
    listeners = field(snapshot, "listeningaddresses", []) or []
    if not isinstance(listeners, list):
        listeners = []
    transports = set()
    for address in listeners:
        value = str(address).casefold()
        if "/tcp/" in value:
            transports.add("tcp")
        if "/quic-v1" in value:
            transports.add("quic")
    try:
        generation = int(field(network, "generation", 0) or 0)
    except (TypeError, ValueError):
        generation = 0
    return {
        "endpoint": endpoint,
        "process_alive": process_alive,
        "network_monitoring": str(field(network, "monitoring", "unknown")),
        "network_generation": generation,
        "control_ready": bool(field(snapshot, "controlready", False)),
        "listener_count": len(listeners),
        "listener_transports": sorted(transports),
        "last_error_code": last_error_code,
        "last_error_category": last_error_category,
    }


def wait_gateway_report(h: ResearchHarness, profile: str, timeout: float = 20.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    snapshot: dict[str, Any] = {}
    gateway: dict[str, Any] = {}
    while time.monotonic() < deadline:
        snapshot = field(h.cli(profile, ["status"], timeout=4), "data", {})
        gateway = field(snapshot, "portmapping", {}) or {}
        state = str(field(gateway, "gatewaystatus", ""))
        if state and state not in ("discovering", "rechecking"):
            break
        time.sleep(0.2)
    capabilities = []
    for item in field(gateway, "protocol_capabilities", []) or []:
        capabilities.append({
            "protocol": str(field(item, "protocol", "unknown")),
            "status": str(field(item, "status", "unknown")),
            "reason": str(field(item, "reason", ""))[:256],
        })
    return {
        "gateway_status": str(field(gateway, "gatewaystatus", "unknown")),
        "protocol": str(field(gateway, "protocol", "")),
        "active_mappings": int(field(gateway, "activemappings", 0) or 0),
        "capabilities": capabilities,
        "last_error": str(field(gateway, "lasterror", ""))[:512],
        "diagnostic_deadline_reached": time.monotonic() >= deadline,
    }


def profile_state_summary(config_root: Path, profile: str) -> dict[str, Any]:
    profile_dir = config_root / "pornaul" / "profiles" / profile
    identity_path = profile_dir / "identity.key"
    settings_path = profile_dir / "last-run.json"
    registry_path = profile_dir / "network-state.json"
    settings: dict[str, Any] = {}
    registry: dict[str, Any] = {}
    try:
        value = json.loads(settings_path.read_text(encoding="utf-8"))
        settings = value if isinstance(value, dict) else {}
    except (OSError, UnicodeDecodeError, json.JSONDecodeError):
        pass
    try:
        value = json.loads(registry_path.read_text(encoding="utf-8"))
        registry = value if isinstance(value, dict) else {}
    except (OSError, UnicodeDecodeError, json.JSONDecodeError):
        pass
    stored_identity = str(field(settings, "identity_path", ""))
    identity_matches_profile = bool(stored_identity) and os.path.normcase(os.path.abspath(stored_identity)) == os.path.normcase(os.path.abspath(identity_path))
    marker = config_root / "pornaul" / "active-profile.json"
    try:
        active_profile = field(json.loads(marker.read_text(encoding="utf-8")), "profile", "")
    except (OSError, UnicodeDecodeError, json.JSONDecodeError):
        active_profile = ""
    peer_records = field(registry, "peers", []) or []
    return {
        "profile_directory_present": profile_dir.is_dir(),
        "identity_file_present": identity_path.is_file(),
        "settings_file_valid": bool(settings),
        "settings_profile_matches": field(settings, "profile", "") == profile,
        "identity_path_matches_profile": identity_matches_profile,
        "port_mapping_mode": str(field(settings, "port_mapping_mode", "")),
        "listen_address_count": len(field(settings, "listen_addresses", []) or []),
        "active_profile_marker_matches": active_profile == profile,
        "wizard_profile_inputs_present": profile_dir.is_dir() and (identity_path.is_file() or bool(settings)),
        "registry_file_valid": bool(registry),
        "registry_peer_count": len(peer_records),
    }


def run_chat_check(h: ResearchHarness, sender: str, recipient: str, sender_id: str,
                   recipient_id: str, name: str) -> dict[str, Any]:
    payload = (f"PRNL-HARNESS-{name}-" + ("x" * 3000)).encode("ascii")
    input_path = h.payload_root / f"{name}.payload"
    input_path.write_bytes(payload)
    os.chmod(input_path, 0o600)
    start = time.monotonic()
    send = h.cli(sender, ["chat", "send", recipient_id, "--input", str(input_path)], timeout=20)
    data = field(send, "data", {})
    if field(data, "delivery_ack", False) is not True:
        raise HarnessError("Chat Protocol did not acknowledge delivery", "chat_ack_failed")
    history = h.cli(recipient, ["chat", "history", sender_id], timeout=8)
    messages = field(history, "data", []) or []
    received = [field(item, "payload", "") for item in messages if field(item, "direction", "") == "incoming"]
    if payload.decode("ascii") not in received:
        raise HarnessError("Delivered Chat payload was not present at the receiver", "chat_payload_missing")
    return {"status": "PASS", "duration_ms": round((time.monotonic() - start) * 1000),
            "payload_bytes": len(payload), "sha256": hashlib.sha256(payload).hexdigest(),
            "delivery_ack": True, "application": "bounded-chat"}


def v3_session(h: ResearchHarness, profile: str, session_id: str | None = None) -> dict[str, Any]:
    response = h.cli(profile, ["session", "status", "v3"], timeout=8)
    sessions = field(response, "data", []) or []
    for item in sessions:
        session = field(item, "session", {}) or {}
        if session_id is None or field(session, "id", "") == session_id:
            return item
    raise HarnessError("Interactive Invite v3 session was not present in structured IPC status", "v3_session_missing")


def wait_v3_state(h: ResearchHarness, profile: str, session_id: str, wanted: str,
                  timeout: float = 30.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        current = v3_session(h, profile, session_id)
        if field(current, "session_state", "") == wanted:
            return current
        if field(current, "session_failure", False):
            raise HarnessError("Interactive Invite v3 session reached a failure state before the expected transition",
                               "v3_session_failed")
        time.sleep(V3_IPC_POLL_INTERVAL_SECONDS)
    raise HarnessError("Interactive Invite v3 did not reach the expected state before its bounded deadline",
                       "v3_state_timeout")


def wait_v3_checks_idle(h: ResearchHarness, profile: str, session_id: str,
                        timeout: float = 10.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        current = v3_session(h, profile, session_id)
        core_session = field(current, "session", {}) or {}
        if not field(core_session, "checks_running", False):
            return current
        time.sleep(V3_IPC_POLL_INTERVAL_SECONDS)
    raise HarnessError("v3 session remained in its bounded connectivity-check worker after authentication",
                       "v3_checks_not_idle")


def wait_v3_connectivity(h: ResearchHarness, a: str, b: str, aid: str, bid: str,
                         session_profile: str, session_id: str,
                         timeout: float = 45.0) -> tuple[dict[str, Any], dict[str, Any], dict[str, Any]]:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        sa = field(h.cli(a, ["status"], timeout=4), "data", {})
        sb = field(h.cli(b, ["status"], timeout=4), "data", {})
        session = v3_session(h, session_profile, session_id)
        if field(session, "session_failure", False):
            core_session = field(session, "session", {}) or {}
            state = str(field(session, "session_state", "unknown"))
            if state not in {"unreachable", "proof failed", "connectivity budget exhausted"}:
                state = "unknown"
            failure_stage = str(field(core_session, "failure_stage", ""))
            if failure_stage not in {"candidate_freshness", "direct_upgrade", "post_connect_validation", "connectivity_check", "session"}:
                failure_stage = "unknown"
            last_error = str(field(core_session, "last_error", ""))
            diagnostic = {
                "session_state": state,
                "failure_stage": failure_stage,
                "candidate_count": max(0, min(32, int(field(core_session, "candidate_count", 0) or 0))),
                "attempts": max(0, min(32, int(field(core_session, "attempts", 0) or 0))),
                "last_error": safe_error("unknown", last_error) if last_error else None,
            }
            raise HarnessError("Interactive Invite v3 proof/checks failed", "v3_session_failed", diagnostic)
        if (is_connected(sa, bid) and is_connected(sb, aid) and has_control_record(sa, bid)
                and has_control_record(sb, aid) and field(session, "transport_authenticated", False)
                and field(session, "proof_state", "") == "completed"
                and field(session, "session_outcome", "") == "authenticated"
                and field(session, "remote_candidate_age", "") == "unknown"):
            return sa, sb, session
        time.sleep(V3_IPC_POLL_INTERVAL_SECONDS)
    raise HarnessError("authenticated v3 transport, Control synchronization, and proof did not complete within the bound",
                       "v3_connectivity_timeout")


def expected_v3_outcome_count(*, three_core_relay: bool, requested_direction: str) -> int:
    return 1 if three_core_relay or requested_direction else 2


def run_warm_state_recovery(h: ResearchHarness, a: str, b: str, aid: str, bid: str,
                            session: dict[str, Any], timeout: float = 45.0, *,
                            change_generation: bool = False) -> dict[str, Any]:
    """Disconnect a live pair under task-namespace UDP loss and observe Core Recovery."""
    started = time.monotonic()
    sa = field(h.cli(a, ["status"], timeout=4), "data", {})
    sb = field(h.cli(b, ["status"], timeout=4), "data", {})
    if not is_connected(sa, bid) or not is_connected(sb, aid):
        raise HarnessError("warm Recovery requires an already authenticated live path",
                           "warm_recovery_initial_path_missing")
    before_a = field(h.cli(a, ["nat-profile"], timeout=8), "data", {}) or {}
    before_b = field(h.cli(b, ["nat-profile"], timeout=8), "data", {}) or {}
    before_evidence_a = peer_evidence_summary(before_a, bid)
    before_evidence_b = peer_evidence_summary(before_b, aid)
    def has_authenticated_direct(profile: dict[str, Any], target: str) -> bool:
        return any(field(item, "peer_id", "") == target
                   and field(item, "authenticated_connection", False) is True
                   and field(item, "connection_type", "") == "direct"
                   and field(item, "outcome", "") == "authenticated-connection-success"
                   for item in field(profile, "peer_connectivity", []) or [])
    if not has_authenticated_direct(before_a, bid) or not has_authenticated_direct(before_b, aid):
        raise HarnessError("warm Recovery has no prior authenticated Direct evidence on both Cores",
                           "warm_recovery_evidence_missing")
    network_before_a = field(field(sa, "network", {}) or {}, "generation", 0)
    network_before_b = field(field(sb, "network", {}) or {}, "generation", 0)
    if not isinstance(network_before_a, int) or not isinstance(network_before_b, int):
        raise HarnessError("warm Recovery could not read network generation", "warm_recovery_generation_missing")

    generation_after_a = network_before_a
    generation_fixture: dict[str, Any] = {"status": "NOT_REQUESTED"}
    after_generation_profile = before_a
    if change_generation:
        generation_fixture = h.lab_namespace_action(a, "add-network-generation")
        generation_deadline = time.monotonic() + 28
        while time.monotonic() < generation_deadline:
            current = field(h.cli(a, ["status"], timeout=4), "data", {})
            generation_after_a = int(field(field(current, "network", {}) or {}, "generation", 0) or 0)
            if generation_after_a > network_before_a:
                break
            time.sleep(0.4)
        if generation_after_a <= network_before_a:
            raise HarnessError("task-owned interface change did not advance Core network generation",
                               "warm_recovery_generation_not_observed")
        current_a = field(h.cli(a, ["status"], timeout=4), "data", {})
        current_b = field(h.cli(b, ["status"], timeout=4), "data", {})
        if not is_connected(current_a, bid) or not is_connected(current_b, aid):
            raise HarnessError("network-generation fixture did not preserve the authenticated path before recovery trigger",
                               "warm_recovery_path_lost_before_trigger")
        after_generation_profile = field(h.cli(a, ["nat-profile"], timeout=8), "data", {}) or {}
    after_generation_evidence = peer_evidence_summary(after_generation_profile, bid)
    peer_evidence = [item for item in field(after_generation_profile, "peer_connectivity", []) or []
                     if field(item, "peer_id", "") == bid
                     and field(item, "authenticated_connection", False) is True
                     and field(item, "connection_type", "") == "direct"]
    freshness_counts: dict[str, int] = {}
    for item in peer_evidence:
        freshness = str(field(item, "freshness", "unknown"))
        freshness_counts[freshness] = freshness_counts.get(freshness, 0) + 1
    prior_stale_count = sum(1 for item in peer_evidence if field(item, "fresh", True) is False)
    policy_a = h.lab_namespace_action(a, "block-udp")
    policy_b = h.lab_namespace_action(b, "block-udp")
    h.emit("warm-recovery.pre-trigger", "PASS", started,
           udp_policy_a=policy_a["status"], udp_policy_b=policy_b["status"],
           tcp_policy="allowed_by_fixture_policy", generation_fixture=generation_fixture["status"],
           network_generation_change_requested=change_generation,
           network_generation_a_before=network_before_a, network_generation_a_after=generation_after_a,
           network_generation_b_before=network_before_b, prior_authenticated_direct_evidence_stale=prior_stale_count > 0,
           prior_stale_evidence_count=prior_stale_count, evidence_freshness_counts=freshness_counts,
           matching_authenticated_evidence_count=len(peer_evidence),
           evidence_summary_a_before=before_evidence_a, evidence_summary_b_before=before_evidence_b,
           evidence_summary_a_after_generation=after_generation_evidence,
           socket_recreation="NOT_REQUESTED")

    recovery_started = time.monotonic()
    h.cli(a, ["disconnect", bid], timeout=10)
    deadline = time.monotonic() + timeout
    recovered_a: dict[str, Any] = {}
    recovered_b: dict[str, Any] = {}
    while time.monotonic() < deadline:
        recovered_a = field(h.cli(a, ["status"], timeout=4), "data", {})
        recovered_b = field(h.cli(b, ["status"], timeout=4), "data", {})
        process_a = h.processes.get(a)
        process_b = h.processes.get(b)
        if (process_a is None or process_a.poll() is not None
                or process_b is None or process_b.poll() is not None):
            raise HarnessError("Core exited during warm Recovery", "warm_recovery_core_exit")
        if is_connected(recovered_a, bid) and is_connected(recovered_b, aid):
            break
        time.sleep(0.25)
    recovery_ms = max(0, round((time.monotonic() - recovery_started) * 1000))
    if not is_connected(recovered_a, bid) or not is_connected(recovered_b, aid):
        raise HarnessError("warm Recovery did not restore both authenticated Core paths before deadline",
                           "warm_recovery_timeout")
    paths_a, paths_b = active_paths(recovered_a, bid), active_paths(recovered_b, aid)
    path_a = next((path for path in paths_a if path["connection_type"].casefold() == "direct"
                   and path["transport"].casefold() == "tcp"), None)
    path_b = next((path for path in paths_b if path["connection_type"].casefold() == "direct"
                   and path["transport"].casefold() == "tcp"), None)
    if path_a is None or path_b is None:
        raise HarnessError("warm Recovery did not expose authenticated Direct TCP on both Cores under UDP block",
                           "warm_recovery_unexpected_path",
                           {"paths_a": paths_a, "paths_b": paths_b})
    dialer = infer_connection_dialer(path_a, path_b)
    h.cli(a, ["ping", bid], timeout=12)
    h.cli(b, ["ping", aid], timeout=12)
    udp_drops_a = h.lab_namespace_action(a, "udp-drop-counters")
    udp_drops_b = h.lab_namespace_action(b, "udp-drop-counters")
    control_ready = bool(field(recovered_a, "controlready", False) and field(recovered_b, "controlready", False))
    chat = run_chat_check(h, a, b, aid, bid, "warm-recovery-chat")
    after_a = field(h.cli(a, ["nat-profile"], timeout=8), "data", {}) or {}
    after_b = field(h.cli(b, ["nat-profile"], timeout=8), "data", {}) or {}
    recovered_evidence = (has_authenticated_direct(after_a, bid) and has_authenticated_direct(after_b, aid))
    proof_complete = field(session, "proof_state", "") == "completed"
    status = "PASS" if control_ready and recovered_evidence and proof_complete else "INCONCLUSIVE"
    h.emit("warm-recovery.result", status, started,
           initial_authenticated_direct=True, previous_session_proof_completed=proof_complete,
           udp_block_verified=True, recovery_direct=True, recovery_transport="tcp",
           actual_transport_dialer=dialer, network_generation_changed=generation_after_a > network_before_a,
           authenticated_direct_tcp_paths_both_cores=True,
           additional_active_paths={"a": len(paths_a) - 1, "b": len(paths_b) - 1},
           prior_authenticated_direct_evidence_stale=prior_stale_count > 0,
           recovered_authenticated_direct_evidence=recovered_evidence,
           task_namespace_udp_drop_packets_a=udp_drops_a["udp_drop_packets"],
           task_namespace_udp_drop_packets_b=udp_drops_b["udp_drop_packets"],
           control_ready_both_directions=control_ready, ping_both_directions=True,
           chat_acknowledged=chat["delivery_ack"], recovery_elapsed_ms=recovery_ms,
           relayed_fallback="NOT_EXERCISED_IN_TWO_CORE_FIXTURE")
    if status != "PASS":
        raise HarnessError("warm Recovery postconditions were incomplete", "warm_recovery_inconclusive")
    return {"status": status, "transport": "tcp", "connection_type": "direct",
            "actual_transport_dialer": dialer, "recovery_elapsed_ms": recovery_ms,
            "network_generation_changed": generation_after_a > network_before_a,
            "stale_prior_path_evidence_count": prior_stale_count,
            "udp_drop_packets_a": udp_drops_a["udp_drop_packets"],
            "udp_drop_packets_b": udp_drops_b["udp_drop_packets"],
            "session_proof_preserved": proof_complete}


def run_v3_pair(h: ResearchHarness, scenario: str, timeout: float = 45.0, *,
                coordinator_peer: str = "", bootstrap_address: str = "",
                requested_direction: str = "", core_start_order: str = "a-first",
                fixed_quic_listener_side: str = "", warm_recovery: bool = False,
                warm_generation_change: bool = False) -> dict[str, Any]:
    """Exercise the production CLI/IPC v3 workflow over two isolated Cores."""
    relay_fixture = bool(coordinator_peer and bootstrap_address)
    prefix = "relay" if relay_fixture else scenario
    a, b = f"v3-{prefix}-a", f"v3-{prefix}-b"
    started = time.monotonic()
    try:
        previous_a = profile_state_summary(h.config_root, a)
        previous_b = profile_state_summary(h.config_root, b)
        if any(state["profile_directory_present"] or state["identity_file_present"]
               or state["registry_file_valid"] for state in (previous_a, previous_b)):
            raise HarnessError("Cold Genesis requires profiles without prior identity or registry state",
                               "cold_genesis_state_not_clean")
        bootstrap_options = ["-bootstrap-peer", bootstrap_address] if relay_fixture else []
        if core_start_order not in {"a-first", "b-first"}:
            raise HarnessError("Core startup order is outside the laboratory allowlist", "invalid_start_order")
        if requested_direction not in {"", "a-to-b", "b-to-a"}:
            raise HarnessError("requested connection direction is outside the laboratory allowlist",
                               "invalid_connection_direction")
        if warm_recovery and (h.core_mode != "lab" or relay_fixture):
            raise HarnessError("warm Recovery currently requires a two-Core isolated lab run",
                               "warm_recovery_unsupported")
        default_initiator_side = "a" if scenario == "pinned" else "b"
        initiator_side = ({"a-to-b": "a", "b-to-a": "b"}.get(requested_direction)
                          or default_initiator_side)
        invite_is_pinned = scenario == "pinned"
        if fixed_quic_listener_side not in {"", "a", "b"} or (fixed_quic_listener_side and
                                                                   (h.core_mode != "lab" or relay_fixture)):
            raise HarnessError("static lab UDP forwarding requires one isolated NAT participant",
                               "invalid_static_port_forward")
        start_order = (a, b) if core_start_order == "a-first" else (b, a)
        for profile in start_order:
            fixed_listener = ((fixed_quic_listener_side == "a" and profile == a)
                              or (fixed_quic_listener_side == "b" and profile == b))
            participant = "participant-a" if profile == a else "participant-b"
            profile_side = "a" if profile == a else "b"
            h.start_core(profile, mode=h.core_mode, extra_options=bootstrap_options,
                         disable_hole_punch=not relay_fixture, relay_diagnostic=not relay_fixture,
                         fixed_quic_listener=fixed_listener,
                         trace_profile=participant,
                         trace_role="invite-initiator" if profile_side == initiator_side else "invite-responder")
        sa, sb = h.wait_ready(a), h.wait_ready(b)
        external_a = "manual" if h.lab_observer(a) is not None else "disabled"
        external_b = "manual" if h.lab_observer(b) is not None else "disabled"
        config_a = verify_startup_config(
            sa, external_a, relay_mode="disabled", hole_punch_enabled=relay_fixture,
            expected_quic_port=(LAB_STATIC_QUIC_FORWARD_PORT if fixed_quic_listener_side == "a" else None))
        config_b = verify_startup_config(
            sb, external_b, relay_mode="disabled", hole_punch_enabled=relay_fixture,
            expected_quic_port=(LAB_STATIC_QUIC_FORWARD_PORT if fixed_quic_listener_side == "b" else None))
        aid, bid = peer_id(sa), peer_id(sb)
        if not aid or not bid or aid == bid:
            raise HarnessError("temporary v3 profiles did not create independent identities", "identity_check_failed")
        h.emit(f"{scenario}.readiness", "PASS", started,
               profile_count=3 if relay_fixture else 2,
               max_parallel_cores=3 if relay_fixture else 2,
               config_a=config_a, config_b=config_b, temporary_profiles=True,
               cold_genesis=True, registry_history_present=False,
               requested_direction=requested_direction or "legacy-paired-suite",
               requested_initiator_side=initiator_side.upper(),
               peer_id_order="A_LT_B" if aid < bid else "B_LT_A",
               core_start_order=core_start_order, invite_pinning="pinned" if invite_is_pinned else "unpinned",
               static_port_forward_side=fixed_quic_listener_side.upper() or "NONE",
               coordinator="local-public-relay" if relay_fixture else "none")
        relay_before = {a: 0, b: 0}
        if relay_fixture:
            h.cli(a, ["wait", "peer-connected", coordinator_peer], timeout=35)
            h.cli(b, ["wait", "peer-connected", coordinator_peer], timeout=35)
            h.emit(f"{scenario}.coordinator-links", "PASS", started,
                   authenticated_participant_links=2, coordinator_and_peer_ids_redacted=True)
            reserved_a = wait_relay_reservation(h, a)
            reserved_b = wait_relay_reservation(h, b)
            relay_before = {a: relay_reservation_count(reserved_a), b: relay_reservation_count(reserved_b)}
            if not all(relay_before.values()):
                raise HarnessError("both NAT participants must have an active Relay v2 reservation before Invite",
                                   "relay_reservation_missing")
            h.emit(f"{scenario}.relay-reservations", "PASS", started,
                   participant_a_reservation_count=relay_before[a],
                   participant_b_reservation_count=relay_before[b],
                   reservation_candidates_redacted=True)
            h.emit(f"{scenario}.coordinator", "PASS", started,
                   authenticated_bootstrap_connections=2,
                   relay_reservations={"participant_a": relay_before[a] > 0,
                                       "participant_b": relay_before[b] > 0},
                   relay_role_verified=True, peer_ids_and_addresses_redacted=True)
        if h.core_mode == "lab":
            for profile in (a, b):
                if h.lab_observer(profile) is not None:
                    observe_lab_stun(h, profile, started, f"{scenario}.local_stun.{profile[-1]}")

        initiator, responder = (a, b) if initiator_side == "a" else (b, a)
        responder_id = bid if initiator_side == "a" else aid
        expected = [responder_id] if invite_is_pinned else []
        invite_path = h.config_root / f"{scenario}.v3-invite"
        accept_path = h.config_root / f"{scenario}.v3-accept"
        create_args = ["invite", "create", "v3", *expected, "--output", str(invite_path)]
        created = h.cli(initiator, create_args, timeout=20)
        invite_meta = validate_token_file(invite_path, "prnlconnect://session/v3/invite/")
        invite_candidates = token_candidate_summary(invite_path)
        h.emit(f"{scenario}.invite-candidates", "PASS" if invite_candidates["candidate_count"] else "INCONCLUSIVE",
               started, candidate_count=invite_candidates["candidate_count"],
               candidate_sources=invite_candidates["candidate_sources"],
               candidate_transports=invite_candidates["candidate_transports"],
               candidate_families=invite_candidates["candidate_families"],
               candidate_values_redacted=True)
        invite_session = field(field(created, "data", {}), "session", {}) or {}
        session_id = str(field(invite_session, "id", ""))
        if not session_id:
            raise HarnessError("v3 Invite creation returned no session identifier", "v3_session_missing")
        h.cli(responder, ["invite", "import", "v3", "--input", str(invite_path)], timeout=15)
        imported = v3_session(h, responder, session_id)
        if field(imported, "action_required", "") != "explicitly_accept_or_cancel":
            raise HarnessError("v3 Invite import did not leave an explicit Accept action", "v3_import_state_invalid")
        before_accept_a = field(h.cli(a, ["status"], timeout=4), "data", {})
        before_accept_b = field(h.cli(b, ["status"], timeout=4), "data", {})
        if is_connected(before_accept_a, bid) or is_connected(before_accept_b, aid):
            raise HarnessError("importing a v3 Invite created a connection before explicit acceptance",
                               "v3_import_dialed")
        h.emit(f"{scenario}.invite_import", "PASS", started, invite_bytes=invite_meta["bytes"],
               invite_sha256=invite_meta["sha256"], import_did_not_connect=True, explicit_accept_required=True,
               candidate_summary=invite_candidates)

        accept_result = h.cli(responder, ["invite", "accept", "v3", session_id,
                                          "--output", str(accept_path)], timeout=30)
        accept_meta = validate_token_file(accept_path, "prnlconnect://session/v3/accept/")
        accepted = field(field(accept_result, "data", {}), "session", {}) or {}
        if field(accepted, "id", "") != session_id:
            raise HarnessError("v3 Accept was not bound to the imported session", "v3_session_mismatch")
        connectivity_started = time.monotonic()
        imported_accept = h.cli(initiator, ["invite", "import-accept", "v3", "--input", str(accept_path)], timeout=20)
        import_data = field(imported_accept, "data", {}) or {}
        if not invite_is_pinned:
            pending = v3_session(h, initiator, session_id)
            core_session = field(pending, "session", {}) or {}
            if (field(pending, "session_state", "") != "awaiting responder identity confirmation"
                    or field(pending, "action_required", "") != "confirm_exact_responder_peer_id_or_cancel"
                    or int(field(core_session, "attempts", 0) or 0) != 0):
                raise HarnessError("unpinned Accept did not wait for explicit responder identity confirmation",
                                   "v3_identity_confirmation_missing")
            h.cli(initiator, ["invite", "confirm-responder", "v3", session_id, responder_id], timeout=15)
            h.emit(f"{scenario}.identity_confirmation", "PASS", started,
                   exact_responder_confirmation_required=True, attempts_before_confirmation=0)
        elif field(import_data, "session_outcome", "") not in ("accepted_connecting", "authenticated", "proof_pending"):
            raise HarnessError("pinned responder was not accepted by the expected Peer ID", "v3_pinned_identity_invalid")

        sa, sb, session = wait_v3_connectivity(h, a, b, aid, bid, initiator, session_id, timeout)
        core_session = field(session, "session", {}) or {}
        h.emit(f"{scenario}.session-proof", "PASS", started,
               expected_peer_authenticated=True,
               candidate_count=max(0, min(32, int(field(core_session, "candidate_count", 0) or 0))),
               attempt_count=max(0, min(32, int(field(core_session, "attempts", 0) or 0))),
               proof_state=str(field(session, "proof_state", "unknown")),
               session_outcome=str(field(session, "session_outcome", "unknown")),
               raw_session_and_identity_values_redacted=True)
        connectivity_duration_ms = max(0, round((time.monotonic() - connectivity_started) * 1000))
        if relay_fixture:
            sa, sb = wait_hole_punch_result(h, a, b)
        path_a, path_b = active_path(sa, bid), active_path(sb, aid)
        actual_dialer = infer_connection_dialer(path_a, path_b)
        valid_paths = {"direct", "relayed", "direct + relayed"}
        if (path_a["connection_type"].casefold() not in valid_paths
                or path_b["connection_type"].casefold() not in valid_paths):
            raise HarnessError("local v3 scenario did not use an authenticated direct or Relay path",
                               "v3_path_not_direct")
        if not relay_fixture and (path_a["connection_type"].casefold() != "direct"
                                  or path_b["connection_type"].casefold() != "direct"):
            raise HarnessError("local v3 scenario did not use authenticated direct paths", "v3_path_not_direct")
        ping_a = h.cli(a, ["ping", bid], timeout=15)
        ping_b = h.cli(b, ["ping", aid], timeout=15)
        ping_rtt = [field(field(ping_a, "data", {}), "rtt_ms", None),
                    field(field(ping_b, "data", {}), "rtt_ms", None)]
        final_relay_a = relay_reservation_count(sa)
        final_relay_b = relay_reservation_count(sb)
        hp_a = field(sa, "holepunch", {}) or {}
        hp_b = field(sb, "holepunch", {}) or {}
        dcutr_successes = max(int(field(hp_a, "successes", 0) or 0),
                              int(field(hp_b, "successes", 0) or 0))
        dcutr_failures = max(int(field(hp_a, "failures", 0) or 0),
                             int(field(hp_b, "failures", 0) or 0))
        dcutr_evidence = (dcutr_evidence_summary(h, a, bid) + dcutr_evidence_summary(h, b, aid)
                          if relay_fixture else [])
        if any(item["dcutr_result"] == "succeeded" for item in dcutr_evidence) or dcutr_successes:
            dcutr_outcome = "SUCCEEDED"
        elif any(item["dcutr_result"] in {"failed", "setup-failed", "candidate-unavailable"}
                 for item in dcutr_evidence) or dcutr_failures:
            dcutr_outcome = "FAILED"
        else:
            dcutr_outcome = "NOT_OBSERVED" if relay_fixture else "DISABLED"
        dcutr_failure_categories = sorted({item["failure_category"] for item in dcutr_evidence
                                           if item["failure_category"] != "none"})
        h.emit(f"{scenario}.authentication", "PASS", started,
               expected_peer_authenticated=True, transport_authenticated=True,
               proof_complete=(field(session, "proof_state", "") == "completed"),
               proof_state=str(field(session, "proof_state", "unknown")),
               control_synced_both_directions=True, ping_both_directions=True, ping_rtt_ms=ping_rtt,
               connectivity_duration_ms=connectivity_duration_ms,
               path_a=path_a, path_b=path_b, actual_connection_dialer=actual_dialer,
               requested_initiator_side=initiator_side.upper(),
               peer_id_order="A_LT_B" if aid < bid else "B_LT_A",
               core_start_order=core_start_order, accept_bytes=accept_meta["bytes"],
               invite_exchange_count=2,
               relay="enabled" if relay_fixture else "disabled",
               relay_preserved_after_connect=(not relay_fixture or (final_relay_a > 0 and final_relay_b > 0)),
               dcutr_outcome=dcutr_outcome,
               dcutr_failure_categories=dcutr_failure_categories,
               dcutr_events=len(dcutr_evidence),
               direct_upgrade_confirmed=dcutr_outcome == "SUCCEEDED",
               port_mapping="disabled",
               static_port_forward_side=fixed_quic_listener_side.upper() or "NONE")
        if relay_fixture and (final_relay_a == 0 or final_relay_b == 0):
            raise HarnessError("Relay reservation was not preserved after authenticated connectivity",
                               "relay_reservation_lost")

        chat_a = run_chat_check(h, a, b, aid, bid, f"{scenario}-chat-ab")
        chat_b = run_chat_check(h, b, a, bid, aid, f"{scenario}-chat-ba")
        h.emit(f"{scenario}.chat", "PASS", started, bidirectional=True, acknowledged=True,
               payload_bytes_each_direction=chat_a["payload_bytes"], sha256_verified=True)

        if scenario == "pinned":
            # Candidate Update is sent through the already authenticated Core
            # path. Import creates a pending action; only explicit approval
            # can start checks for the updated set.
            wait_v3_checks_idle(h, responder, session_id)
            h.cli(responder, ["invite", "update", "v3", "send", session_id], timeout=20)
            pending_update = wait_v3_state(h, initiator, session_id,
                                           "candidate update awaiting local consent", 15)
            if field(pending_update, "action_required", "") != "approve_candidate_update_or_cancel":
                raise HarnessError("Candidate Update did not require explicit local approval",
                                   "v3_update_approval_missing")
            approved = h.cli(initiator, ["invite", "update", "v3", "approve", session_id], timeout=20)
            approved_state = field(field(approved, "data", {}), "session_state", "")
            if approved_state == "candidate update awaiting local consent":
                raise HarnessError("Candidate Update remained pending after explicit approval",
                                   "v3_update_not_approved")
            h.emit(f"{scenario}.candidate_update", "PASS", started,
                   sent_over_existing_authenticated_path=True, explicit_local_approval=True,
                   freshness="existing Core fake-clock tests verify the original observation deadline is not renewed")

            # Cancel a separate pending session and prove it does not tear down
            # the established connection. Expiry itself is covered by fake-clock
            # tests; this run never waits for the real 90-minute lifetime.
            cancel_invite = h.config_root / "pending-cancel.v3-invite"
            cancel_created = h.cli(a, ["invite", "create", "v3", bid, "--output", str(cancel_invite)], timeout=20)
            cancel_meta = validate_token_file(cancel_invite, "prnlconnect://session/v3/invite/")
            h.cli(b, ["invite", "import", "v3", "--input", str(cancel_invite)], timeout=15)
            cancel_core = field(field(cancel_created, "data", {}), "session", {}) or {}
            cancel_id = str(field(cancel_core, "id", ""))
            if not cancel_id:
                raise HarnessError("pending cancellation scenario has no v3 session", "v3_session_missing")
            h.cli(a, ["session", "cancel", "v3", cancel_id], timeout=15)
            cancelled = wait_v3_state(h, a, cancel_id, "cancelled", 5)
            post_cancel = field(h.cli(a, ["status"], timeout=4), "data", {})
            if not is_connected(post_cancel, bid):
                raise HarnessError("cancelling a pending v3 session disrupted the independent authenticated peer",
                                   "v3_cancel_disrupted_connection")
            h.emit(f"{scenario}.cancellation", "PASS", started,
                   selected_session_cancelled=True, existing_connection_preserved=True,
                   token_bytes=cancel_meta["bytes"], state=field(cancelled, "session_state", ""))

        h.emit(f"{scenario}.expiry", "NOT_RUN", started,
               reason="real 90-minute expiry was not awaited; application expiry is covered by fake-clock regressions",
               system_clock_unchanged=True)
        warm_result: dict[str, Any] | None = None
        if warm_recovery:
            try:
                warm_result = run_warm_state_recovery(
                    h, a, b, aid, bid, session, change_generation=warm_generation_change)
            except HarnessError as exc:
                unsupported_codes = {
                    "warm_recovery_unsupported", "lab_namespace_action_rejected", "lab_namespace_map_invalid",
                    "lab_namespace_unavailable", "lab_namespace_policy_unavailable",
                    "lab_namespace_policy_unverified", "lab_namespace_interface_unavailable",
                    "lab_namespace_generation_fixture_unavailable", "warm_recovery_generation_not_observed",
                }
                status = "UNSUPPORTED" if exc.code in unsupported_codes else (
                    "TIMEOUT" if "timeout" in exc.code else "INCONCLUSIVE")
                h.emit("warm-recovery.result", status, started,
                       reason_code=exc.code, failure_facts=exc.diagnostic or safe_error(exc.code, str(exc)),
                       prior_processes_kept_running=True, application_status="SKIPPED")
                warm_result = {"status": status, "reason_code": exc.code}
        pair_status = "PASS" if warm_result is None or warm_result.get("status") == "PASS" else warm_result["status"]
        return {"scenario": scenario, "status": pair_status,
                "transport_a": path_a["transport"], "transport_b": path_b["transport"],
                "security_a": path_a["security_protocol"], "security_b": path_b["security_protocol"],
                "dcutr_outcome": dcutr_outcome,
                "dcutr_failure_categories": dcutr_failure_categories,
                "peer_assisted_candidates": invite_candidates["candidate_sources"].get("peer-assisted", 0),
                "relay_preserved": not relay_fixture or (final_relay_a > 0 and final_relay_b > 0),
                "warm_recovery": warm_result}
    finally:
        clean_a = h.stop_core(a)
        clean_b = h.stop_core(b)
        if not (clean_a and clean_b):
            raise HarnessError("one or more v3 harness-owned Core processes did not stop cleanly", "cleanup_failed")


def local_v3_suite(args: argparse.Namespace) -> int:
    owned_root = not args.work_dir
    run_root = Path(args.work_dir).resolve() if args.work_dir else create_task_temp("prnl-v05177-v3-")
    run_root.mkdir(parents=True, exist_ok=True, mode=0o700)
    config_root = run_root / "config"
    binary = Path(args.binary).resolve()
    if args.core_mode == "lab":
        verify_lab_binary(binary)
    h = ResearchHarness(binary, config_root, Path(args.results).resolve(),
                        core_launcher=Path(args.core_launcher) if args.core_launcher else None,
                        core_mode=args.core_mode, run_id=args.run_id)
    started = time.monotonic()
    h.emit("environment", "PASS", started, commit=args.commit, source_state=args.source_state,
           binary_sha256=hashlib.sha256(binary.read_bytes()).hexdigest(), architecture=platform.machine(),
           config_isolated=True, max_parallel_cores=3 if args.three_core_relay else 2, invite_protocol="v3",
           resources=local_resource_summary(binary.parent))
    outcomes: list[dict[str, Any]] = []
    failed = False
    coordinator = "v3-relay-coordinator"
    try:
        if args.three_core_relay:
            if args.core_mode != "lab":
                raise HarnessError("three-Core Relay mode is available only in the isolated lab build", "lab_mode_required")
            h.start_core(coordinator, mode="lab", trace_profile="coordinator", trace_role="coordinator",
                         extra_options=["-bootstrap", "-relay-mode", "enabled"],
                         disable_hole_punch=True, relay_diagnostic=False)
            coordinator_snapshot = h.wait_ready(coordinator)
            coordinator_id = peer_id(coordinator_snapshot)
            if not coordinator_id:
                raise HarnessError("temporary coordinator did not expose its local Peer ID", "coordinator_identity_missing")
            verify_startup_config(coordinator_snapshot, "disabled", relay_mode="enabled")
            bootstrap_address = bootstrap_quic_address(coordinator_snapshot, coordinator_id)
            h.emit("coordinator.readiness", "PASS", started, relay_service_enabled=True,
                   bootstrap_role_declared=True, isolated_public_ix=True,
                   listener_transport="QUIC", peer_id_and_address_redacted=True)
            try:
                outcomes.append(run_v3_pair(h, "pinned", args.connect_timeout,
                                            coordinator_peer=coordinator_id,
                                            bootstrap_address=bootstrap_address))
            except HarnessError as exc:
                if exc.code not in {"v3_session_failed", "v3_connectivity_timeout", "v3_path_not_direct",
                                    "relay_reservation_timeout", "relay_reservation_missing"}:
                    raise
                status = "TIMEOUT" if "timeout" in exc.code else "INCONCLUSIVE"
                outcomes.append({"scenario": "relay-pinned", "status": status,
                                 "failure_category": str(field(exc.diagnostic, "last_error_category", "unknown"))
                                 if exc.diagnostic else "unknown", "application_status": "SKIPPED"})
                h.emit("relay-pinned.connectivity", status, started, reason_code=exc.code,
                       failure_facts=exc.diagnostic or safe_error(exc.code, str(exc)),
                       application_status="SKIPPED")
        else:
            requested_direction = getattr(args, "direction", None) or ""
            if requested_direction and args.core_mode != "lab":
                raise HarnessError("directional NAT runs require the isolated laboratory Core build",
                                   "lab_mode_required")
            invite_modes = ((getattr(args, "invite_pinning", "pinned"),)
                            if requested_direction else ("pinned", "unpinned"))
            core_start_order = getattr(args, "core_start_order", "a-first")
            for scenario in invite_modes:
                try:
                    outcomes.append(run_v3_pair(h, scenario, args.connect_timeout,
                                                requested_direction=requested_direction,
                                                core_start_order=core_start_order,
                                                fixed_quic_listener_side=args.lab_fixed_quic_listener_side,
                                                warm_recovery=getattr(args, "warm_recovery", False),
                                                warm_generation_change=getattr(args, "warm_generation_change", False)))
                except HarnessError as exc:
                    if args.core_mode != "lab" or exc.code not in {
                            "v3_session_failed", "v3_connectivity_timeout", "v3_path_not_direct"}:
                        raise
                    status = "TIMEOUT" if exc.code == "v3_connectivity_timeout" else "INCONCLUSIVE"
                    outcomes.append({"scenario": scenario, "status": status,
                                     "failure_category": str(field(exc.diagnostic, "last_error_category", "unknown"))
                                     if exc.diagnostic else "unknown",
                                     "application_status": "SKIPPED"})
                    h.emit(f"{scenario}.connectivity", status, started,
                           reason_code=exc.code,
                           failure_facts=exc.diagnostic or safe_error(exc.code, str(exc)),
                           application_status="SKIPPED")
    except HarnessError as exc:
        failed = True
        h.emit("local-v3.failure", "FAIL", started,
               operation=exc.operation or "workflow", reason_code=exc.code,
               error=exc.diagnostic or safe_error(exc.code, str(exc)))
    except Exception as exc:
        failed = True
        frames = traceback.extract_tb(exc.__traceback__)[-3:]
        h.emit("local-v3.failure", "FAIL", started,
               error_type=type(exc).__name__,
               operation=exc.operation or "workflow",
               exception_site=[{"file": Path(frame.filename).name, "function": frame.name,
                                "line": frame.lineno} for frame in frames],
               error=safe_error("harness_internal_error", str(exc)))
    finally:
        if coordinator in h.processes:
            coordinator_clean = h.stop_core(coordinator)
            h.emit("cleanup." + coordinator, "PASS" if coordinator_clean else "FAIL", started,
                   profile_kind="temporary")
        for log in h.logs:
            log.close()
    live = [name for name, process in h.processes.items() if process.poll() is None]
    if failed or live:
        final = "FAIL"
    elif (len(outcomes) == expected_v3_outcome_count(
            three_core_relay=args.three_core_relay,
            requested_direction=getattr(args, "direction", "") or "")
          and all(item.get("status") == "PASS" for item in outcomes)):
        final = "PASS"
    elif any(item.get("status") == "TIMEOUT" for item in outcomes):
        final = "TIMEOUT"
    elif outcomes and all(item.get("status") in {"NO_ROUTE", "INCONCLUSIVE", "UNSUPPORTED", "NOT_RUN"}
                          for item in outcomes):
        final = "INCONCLUSIVE"
    else:
        final = "FAIL"
    removed = False
    if not args.keep and owned_root and not live:
        shutil.rmtree(run_root, ignore_errors=True)
        removed = not run_root.exists()
    h.emit("local-v3", final, started, scenarios=outcomes, config_root_removed_after_run=removed,
           config_root_owned_by_caller=not owned_root,
           leftover_process_count=len(live), bounded_scenarios=len(outcomes))
    if args.keep or not owned_root or live:
        print(f"Research data retained at {run_root}")
    return 0 if final == "PASS" or (args.core_mode == "lab" and final in {
        "TIMEOUT", "INCONCLUSIVE", "NO_ROUTE", "UNSUPPORTED"}) else 1


def run_pair_cycle(h: ResearchHarness, index: int, timeout: float = 45.0, *,
                   mode_a: str = "local", mode_b: str = "local") -> dict[str, Any]:
    prefix = f"cycle-{index:02d}"
    a, b = prefix + "-a", prefix + "-b"
    started = time.monotonic()
    try:
        h.start_core(a, mode=mode_a)
        h.start_core(b, mode=mode_b)
        sa, sb = h.wait_ready(a), h.wait_ready(b)
        expected_mapping_a = "enabled" if mode_a == "gateway" else "disabled"
        config_a = verify_startup_config(sa, "disabled", expected_mapping_a)
        config_b = verify_startup_config(sb, "disabled", "enabled" if mode_b == "gateway" else "disabled")
        aid, bid = peer_id(sa), peer_id(sb)
        if not aid or not bid or aid == bid:
            raise HarnessError("temporary profiles did not create independent identities", "identity_check_failed")
        gateway_report = None
        if mode_a == "gateway":
            gateway_report = wait_gateway_report(h, a)
            h.emit(prefix + ".gateway_diagnostic", "PASS", started, **gateway_report)
        h.emit(prefix + ".readiness", "PASS", started, profile_count=2,
               network_generation_stable=True, listeners_ready=True, control_ready=True,
               applied_config_a=config_a, applied_config_b=config_b)

        invite_path = h.config_root / f"{prefix}.invite"
        accept_path = h.config_root / f"{prefix}.accept"
        create_started = time.monotonic()
        h.cli(a, ["invite", "create", "v2", "--output", str(invite_path)], timeout=45)
        invite_meta = validate_token_file(invite_path, "prnlconnect://session/v2/invite/")
        # Self-accept is intentionally rejected only after the production parser
        # verifies URI framing, schema, expiry, candidate structure and signature.
        self_check = h.cli(a, ["invite", "accept", "--input", str(invite_path)], timeout=20, allow_error=True)
        self_error = field(self_check, "_safe_error", {})
        self_message = str(field(self_check, "error", ""))
        self_parsed = "cannot accept an invite created by this node" in self_message.casefold()
        if not self_parsed:
            raise HarnessError("locally created Interactive Invite failed its production parser self-check", "invite_self_validation_failed")
        h.emit(prefix + ".invite_create_validate", "PASS", create_started,
               invite_bytes=invite_meta["bytes"], invite_sha256=invite_meta["sha256"],
               self_parser_check="passed-before-expected-identity-rejection", error_category=self_error.get("category", "unknown"))

        accept_started = time.monotonic()
        h.cli(b, ["invite", "accept", "--input", str(invite_path), "--output", str(accept_path)], timeout=45)
        accept_meta = validate_token_file(accept_path, "prnlconnect://session/v2/accept/")
        h.emit(prefix + ".invite_accept", "PASS", accept_started,
               accept_bytes=accept_meta["bytes"], accept_sha256=accept_meta["sha256"], framing="one-line-ascii")

        import_started = time.monotonic()
        update_path = h.config_root / f"{prefix}.candidate-update"
        h.cli(a, ["invite", "connect", "--input", str(accept_path), "--output", str(update_path)], timeout=45)
        if update_path.exists():
            update_meta = validate_token_file(update_path, "prnlconnect://session/v2/candidate-update/")
            h.cli(b, ["invite", "update", "--input", str(update_path)], timeout=20)
        else:
            update_meta = None
        h.emit(prefix + ".candidate_update", "PASS" if update_meta else "SKIPPED", import_started,
               reason="signed-update-returned-by-Core" if update_meta else "existing candidates passed freshness checks",
               update_bytes=update_meta["bytes"] if update_meta else 0)

        connectivity_started = time.monotonic()
        deadline = time.monotonic() + timeout
        connected_a = connected_b = False
        control_a = control_b = False
        while time.monotonic() < deadline:
            sa = field(h.cli(a, ["status"], timeout=4), "data", {})
            sb = field(h.cli(b, ["status"], timeout=4), "data", {})
            connected_a, connected_b = is_connected(sa, bid), is_connected(sb, aid)
            control_a, control_b = has_control_record(sa, bid), has_control_record(sb, aid)
            if connected_a and connected_b and control_a and control_b:
                break
            time.sleep(0.2)
        if not (connected_a and connected_b):
            h.emit(prefix + ".connectivity", "INCONCLUSIVE", connectivity_started,
                   reason="authenticated peer connection not observed before bounded timeout",
                   application_status="SKIPPED")
            return {"cycle": index, "connectivity": "INCONCLUSIVE", "application": "SKIPPED",
                    "peer_a": aid, "peer_b": bid, "gateway_diagnostic": gateway_report}
        if not (control_a and control_b):
            h.emit(prefix + ".connectivity", "INCONCLUSIVE", connectivity_started,
                   reason="peer Control record synchronization not confirmed before bounded timeout",
                   application_status="SKIPPED", connection=active_path(sa, bid)["connection_type"])
            return {"cycle": index, "connectivity": "INCONCLUSIVE", "application": "SKIPPED",
                    "peer_a": aid, "peer_b": bid, "gateway_diagnostic": gateway_report}
        path = active_path(sa, bid)
        if path["connection_type"].casefold().startswith("relay"):
            connection_kind = "relayed"
        else:
            connection_kind = "direct"
        # Control readiness is confirmed by peer registry synchronization and
        # successful libp2p Ping; no address claims are included in the record.
        ping_a = h.cli(a, ["ping", bid], timeout=15)
        ping_b = h.cli(b, ["ping", aid], timeout=15)
        h.emit(prefix + ".connectivity", "PASS", connectivity_started,
               expected_peer_authenticated=True, control_synced=True, ping_both_directions=True,
               ping_rtt_ms=[field(field(ping_a, "data", {}), "rtt_ms", None),
                            field(field(ping_b, "data", {}), "rtt_ms", None)],
               connection=connection_kind, **path)

        app_started = time.monotonic()
        chat_ab = run_chat_check(h, a, b, aid, bid, prefix + "-ab")
        chat_ba = run_chat_check(h, b, a, bid, aid, prefix + "-ba")
        h.emit(prefix + ".application", "PASS", app_started, connectivity_dependency="PASS",
               chat_both_directions=True, payload_each_direction=chat_ab["payload_bytes"],
               sha256_verified=True, payload_sha256=[chat_ab["sha256"], chat_ba["sha256"]],
               chat_acknowledged=True)
        # Production has no general app-data stream. The existing throughput
        # protocol is compiled only into Go tests and cannot attach to this IPC
        # daemon; the harness reports that boundary instead of adding a runtime protocol.
        h.emit(prefix + ".throughput_stream", "SKIPPED", app_started,
               reason="existing throughput protocol is test-only and not exposed by ordinary Core IPC",
               production_protocol_added=False)
        return {"cycle": index, "connectivity": "PASS", "application": "PASS",
                "connection": connection_kind, "transport": path["transport"],
                "peer_a": aid, "peer_b": bid, "gateway_diagnostic": gateway_report}
    finally:
        clean_a = h.stop_core(a)
        clean_b = h.stop_core(b)
        if not (clean_a and clean_b):
            raise HarnessError("one or more harness-started Core processes did not stop cleanly", "cleanup_failed")


def local_suite(args: argparse.Namespace) -> int:
    owned_root = not args.work_dir
    run_root = Path(args.work_dir).resolve() if args.work_dir else create_task_temp("prnl-research-v05161-")
    run_root.mkdir(parents=True, exist_ok=True, mode=0o700)
    config_root = run_root / "config"
    results = Path(args.results).resolve()
    h = ResearchHarness(Path(args.binary), config_root, results)
    start = time.monotonic()
    reported_version = args.version if args.version != "auto" else application_version(Path(args.binary).resolve())
    h.emit("environment", "PASS", start, commit=args.commit, source_state=args.source_state, version=reported_version,
           binary_sha256=hashlib.sha256(Path(args.binary).read_bytes()).hexdigest(),
           architecture=platform.machine(), config_isolated=True, max_parallel_cores=2,
           resources=local_resource_summary(Path(args.binary).resolve().parent))
    failures = 0
    inconclusive = 0
    for index in range(1, args.runs + 1):
        cycle_started = time.monotonic()
        try:
            result = run_pair_cycle(h, index, args.connect_timeout)
            if result["connectivity"] != "PASS" or result["application"] != "PASS":
                inconclusive += 1
                h.emit(f"cycle-{index:02d}.result", "INCONCLUSIVE", cycle_started,
                       connectivity=result["connectivity"], application=result["application"])
            else:
                h.emit(f"cycle-{index:02d}.result", "PASS", cycle_started,
                       connectivity=result["connectivity"], application=result["application"],
                       connection=result["connection"], transport=result["transport"])
        except HarnessError as exc:
            failures += 1
            h.emit(f"cycle-{index:02d}.result", "FAIL", cycle_started,
                   error=exc.diagnostic or safe_error(exc.code, str(exc)))
        except Exception as exc:
            failures += 1
            h.emit(f"cycle-{index:02d}.result", "FAIL", cycle_started,
                   error=safe_error("harness_internal_error", str(exc)))
    live_processes = [name for name, process in h.processes.items() if process.poll() is None]
    removed = False
    for log in h.logs:
        log.close()
    final_status = "FAIL" if failures or live_processes else "INCONCLUSIVE" if inconclusive else "PASS"
    if not args.keep and owned_root and not live_processes:
        shutil.rmtree(run_root, ignore_errors=True)
        removed = not run_root.exists()
    h.emit("local-suite", final_status, start,
           independent_runs=args.runs, failed_runs=failures, inconclusive_runs=inconclusive,
           config_root_removed_after_run=removed,
           leftover_process_count=len(live_processes))
    if args.keep or not owned_root or live_processes:
        print(f"Research data retained at {run_root}")
    return 0 if failures == 0 and inconclusive == 0 and not live_processes else 1


def windows_gateway_profile(args: argparse.Namespace) -> int:
    if os.name != "nt":
        raise HarnessError("this diagnostic mode requires native Windows", "windows_runtime_required")
    run_root = create_task_temp("prnl-win-gateway-profile-")
    config_root = run_root / "config"
    result_path = Path(args.results).resolve()
    if result_path.is_relative_to(run_root):
        raise HarnessError("results must be outside the temporary profile root", "invalid_results_path")
    binary = Path(args.binary).resolve()
    resources = local_resource_summary(binary.parent)
    minimum_disk = 5 * 1024**3
    if resources["workspace_free_bytes"] < minimum_disk or resources["task_temp_free_bytes"] < minimum_disk:
        shutil.rmtree(run_root, ignore_errors=True)
        raise HarnessError("a Windows filesystem used by the diagnostic has less than 5 GiB free", "disk_space_low")
    if resources.get("memory", {}).get("memavailable_bytes", 0) < 1024**3:
        shutil.rmtree(run_root, ignore_errors=True)
        raise HarnessError("Windows has less than 1 GiB available RAM for two isolated Cores", "memory_low")
    h = ResearchHarness(Path(args.binary), config_root, result_path)
    started = time.monotonic()
    h.emit("windows.environment", "PASS", started,
           binary_sha256=hashlib.sha256(binary.read_bytes()).hexdigest(),
           architecture=platform.machine(), config_isolated=True, appdata_isolated=True,
           external_stun="disabled", russian_external_stun="not-used", vps2="not-used",
           resources=resources)
    cycle: dict[str, Any] = {}
    restore_ok = False
    restore_stop_ok = False
    gateway_probe_stop_ok = False
    gateway: dict[str, Any] = {}
    restored_config: dict[str, Any] = {}
    after_state: dict[str, Any] = {}
    profile_lifecycle_ok = False
    registry_persisted = False
    error: dict[str, Any] | None = None
    gateway_profile = "gateway-check"
    profile_a = "cycle-01-a"
    profile_b = "cycle-01-b"
    alternate_cwd = run_root / "alternate-working-directory"
    alternate_cwd.mkdir()
    try:
        # Probe mapping in isolation. Wildcard listeners do not provide an
        # eligible local Invite candidate when no mapping or public observation
        # exists, so they must not be combined with the local lifecycle pair.
        h.start_core(gateway_profile, mode="gateway")
        gateway_snapshot = h.wait_ready(gateway_profile)
        gateway_config = verify_startup_config(gateway_snapshot, "disabled", "enabled")
        gateway = wait_gateway_report(h, gateway_profile, timeout=12.0)
        h.emit("windows.gateway_probe", "PASS", started,
               applied_config=gateway_config, **gateway)
        gateway_probe_stop_ok = h.stop_core(gateway_profile)
        if not gateway_probe_stop_ok:
            raise HarnessError("gateway diagnostic Core did not stop cleanly", "cleanup_failed")

        # Use two loopback diagnostic Cores for the production Automation CLI
        # Invite/Accept flow and profile registry persistence checks.
        cycle = run_pair_cycle(h, 1, args.connect_timeout, mode_a="local", mode_b="local")
        before_a = profile_state_summary(config_root, profile_a)
        before_b = profile_state_summary(config_root, profile_b)
        h.emit("windows.profile.after_first_shutdown", "PASS", started,
               profile_a=before_a, profile_b=before_b,
               authenticated_pair=cycle.get("connectivity") == "PASS")

        h.start_core(profile_a, mode="restored", cwd=alternate_cwd)
        restored_snapshot = h.wait_ready(profile_a)
        restored_config = verify_startup_config(restored_snapshot, "disabled", "disabled")
        restore_ok = bool(peer_id(restored_snapshot)) and peer_id(restored_snapshot) == cycle.get("peer_a")
        restore_stop_ok = h.stop_core(profile_a)
        after_state = profile_state_summary(config_root, profile_a)
        wizard_inputs = after_state["wizard_profile_inputs_present"]
        settings_restored = (after_state["settings_file_valid"]
                             and after_state["settings_profile_matches"]
                             and after_state["identity_path_matches_profile"]
                             and after_state["port_mapping_mode"] == "disabled"
                             and after_state["listen_address_count"] >= 2)
        registry_persisted = (cycle.get("connectivity") == "PASS"
                              and before_a["registry_file_valid"] and before_a["registry_peer_count"] > 0
                              and after_state["registry_file_valid"] and after_state["registry_peer_count"] > 0)
        profile_lifecycle_ok = (before_a["identity_file_present"] and settings_restored and restore_ok
                                and wizard_inputs and after_state["active_profile_marker_matches"])
        h.emit("windows.profile.restart", "PASS" if profile_lifecycle_ok else "INCONCLUSIVE", started,
               identity_file_persisted=before_a["identity_file_present"],
               settings_restored=settings_restored, same_peer_id=restore_ok,
               startup_wizard_profile_inputs_present=wizard_inputs,
               active_profile_marker_matches=after_state["active_profile_marker_matches"],
               registry_peer_records_persisted=registry_persisted,
               restarted_from_alternate_working_directory=True,
               restored_config=restored_config)
    except HarnessError as exc:
        error = exc.diagnostic or safe_error(exc.code, str(exc))
        h.emit("windows.diagnostic.failure", "INCONCLUSIVE", started, error=error)
    except Exception as exc:
        error = safe_error("harness_internal_error", str(exc))
        h.emit("windows.diagnostic.failure", "INCONCLUSIVE", started, error=error)
    finally:
        for profile in (profile_a, profile_b):
            process = h.processes.get(profile)
            if process is not None and process.poll() is None:
                h.stop_core(profile)
        for log in h.logs:
            log.close()

    live = [name for name, process in h.processes.items() if process.poll() is None]
    profile_complete = (profile_lifecycle_ok and registry_persisted and restore_stop_ok
                        and gateway_probe_stop_ok and not live)
    connectivity = cycle.get("connectivity", "INCONCLUSIVE")
    final_status = "PASS" if profile_complete and connectivity == "PASS" else "INCONCLUSIVE"
    mapping_outcome = "ACTIVE" if int(gateway.get("active_mappings", 0) or 0) > 0 else "NO_ACTIVE_MAPPING"
    removed = False
    if not args.keep and not live:
        shutil.rmtree(run_root, ignore_errors=True)
        removed = not run_root.exists()
    h.emit("windows-gateway-profile", final_status, started,
           connectivity=connectivity, application=cycle.get("application", "SKIPPED"),
           profile_lifecycle="PASS" if profile_complete else "INCONCLUSIVE",
           registry_peer_records="PERSISTED" if after_state.get("registry_peer_count", 0) > 0 else "NOT_CONFIRMED",
           automatic_mapping=mapping_outcome, gateway_status=gateway.get("gateway_status", "unknown"),
           gateway_probe_stopped=gateway_probe_stop_ok, error=error, leftover_process_count=len(live),
           temporary_profiles_removed=removed)
    if args.keep or live:
        print(f"Research data retained at {run_root}")
    return 0 if final_status == "PASS" else 1


def existing_mode(args: argparse.Namespace) -> int:
    config_root = Path(args.config_root).resolve()
    if not config_root.is_dir():
        raise HarnessError("the supplied existing profile config root does not exist", "config_root_missing")
    scratch = create_task_temp("prnl-existing-check-")
    h = ResearchHarness(Path(args.binary), config_root, Path(args.results), create_config=False,
                        payload_root=scratch)
    start = time.monotonic()
    try:
        sa = field(h.cli(args.profile_a, ["status"], timeout=8), "data", {})
        sb = field(h.cli(args.profile_b, ["status"], timeout=8), "data", {})
        if peer_id(sa) != args.peer_a or peer_id(sb) != args.peer_b:
            raise HarnessError("profile identity did not match the supplied expected Peer ID", "identity_mismatch")
        if not is_connected(sa, args.peer_b) or not is_connected(sb, args.peer_a):
            h.emit("existing.connectivity", "INCONCLUSIVE", start, reason="expected authenticated connection is not active",
                   application_status="SKIPPED", cores_restarted=False)
            return 1
        h.cli(args.profile_a, ["ping", args.peer_b], timeout=15)
        h.cli(args.profile_b, ["ping", args.peer_a], timeout=15)
        chat_ab = run_chat_check(h, args.profile_a, args.profile_b, args.peer_a, args.peer_b, "existing-ab")
        chat_ba = run_chat_check(h, args.profile_b, args.profile_a, args.peer_b, args.peer_a, "existing-ba")
        h.emit("existing.application", "PASS", start, identity_verified=True, connected_before_test=True,
               ping_both_directions=True, chat_sha256_both_directions=True, processes_restarted=False,
               payload_bytes_each_direction=chat_ab["payload_bytes"])
        return 0
    except HarnessError as exc:
        h.emit("existing", "FAIL", start, error=safe_error(exc.code, str(exc)), processes_restarted=False)
        return 1
    except Exception as exc:
        h.emit("existing", "FAIL", start, error=safe_error("harness_internal_error", str(exc)), processes_restarted=False)
        return 1
    finally:
        shutil.rmtree(scratch, ignore_errors=True)


class SSHProfileAgent:
    """A bounded Automation CLI adapter for the one explicitly authorized VM."""

    def __init__(self, host: str, user: str, port: int, key: Path | None, remote_root: str,
                 local_binary: Path, timeout: float = SSH_CONTROL_DEADLINE_SECONDS,
                 use_ssh_config_alias: bool = False) -> None:
        self.host, self.user, self.port, self.key = host, user, port, key
        self.root = remote_root
        self.binary = remote_root + "/pornaul"
        self.config = remote_root + "/config"
        self.local_binary = local_binary
        self.timeout = timeout
        self.pids: dict[str, str] = {}
        self.test_worker = False
        self.root_created = False
        self.use_ssh_config_alias = use_ssh_config_alias
        self.remote_target = host if use_ssh_config_alias else f"{user}@{host}"
        if use_ssh_config_alias:
            self._base = ["ssh", "-o", "BatchMode=yes", "-o", f"ConnectTimeout={SSH_CONNECT_TIMEOUT_SECONDS}",
                          self.remote_target]
            self._scp_base = ["scp", "-o", "BatchMode=yes", "-o", f"ConnectTimeout={SSH_CONNECT_TIMEOUT_SECONDS}"]
        else:
            if key is None:
                raise ValueError("an explicit SSH identity file is required without a config alias")
            self._base = ["ssh", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
                          "-o", f"ConnectTimeout={SSH_CONNECT_TIMEOUT_SECONDS}", "-i", str(key), "-p", str(port),
                          self.remote_target]
            self._scp_base = ["scp", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
                              "-o", f"ConnectTimeout={SSH_CONNECT_TIMEOUT_SECONDS}", "-i", str(key), "-P", str(port)]

    def _ssh_result(self, command: str, timeout: float | None = None) -> tuple[bytes, int]:
        request_timeout = self.timeout if timeout is None else timeout
        if request_timeout <= 0:
            raise HarnessError("SSH control request exceeded its deadline", "ssh_timeout")
        try:
            result = subprocess.run([*self._base, command], stdin=subprocess.DEVNULL,
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                    timeout=request_timeout, check=False)
        except subprocess.TimeoutExpired as exc:
            error = HarnessError("SSH control request timed out", "ssh_timeout")
            partial = exc.stdout or b""
            error.partial_output = partial.encode("utf-8", errors="replace") if isinstance(partial, str) else partial
            raise error from exc
        return result.stdout, result.returncode

    def ssh(self, command: str, timeout: float | None = None) -> bytes:
        output, returncode = self._ssh_result(command, timeout)
        if returncode != 0:
            raise HarnessError("SSH control request failed", "ssh_or_remote_command_failed")
        return output

    def preflight_and_install(self) -> dict[str, Any]:
        command = (
            "set -eu; command -v gzip >/dev/null; printf 'REMOTE_USER '; id -un; printf 'ARCH '; uname -m; printf 'ROOT_FREE_KB '; "
            "df -Pk / | awk 'NR==2 {print $4}'; printf 'TMP_FREE_KB '; "
            "df -Pk /var/tmp | awk 'NR==2 {print $4}'; "
            "printf 'TMPFS_FREE_KB '; df -Pk /tmp | awk 'NR==2 {print $4}'; "
            "printf 'MEM_AVAILABLE_KIB '; awk '/MemAvailable:/ {print $2}' /proc/meminfo; "
            "printf 'SWAP_FREE_KIB '; awk '/SwapFree:/ {print $2}' /proc/meminfo"
        )
        raw = self.ssh(command).decode("ascii", errors="strict")
        values: dict[str, str] = {}
        for line in raw.splitlines():
            key, _, value = line.partition(" ")
            values[key] = value.strip()
        if values.get("REMOTE_USER") != "prnl-research":
            raise HarnessError("SSH alias resolved to an unexpected remote user; refusing to touch the VM", "remote_user_mismatch")
        if values.get("ARCH") not in ("x86_64", "amd64"):
            raise HarnessError("Pornaul VM is not Linux amd64; refusing an incompatible binary transfer", "remote_architecture")
        for key_name in ("ROOT_FREE_KB", "TMP_FREE_KB"):
            if int(values.get(key_name, "0")) < 5 * 1024 * 1024:
                raise HarnessError("Pornaul VM has less than 5 GiB free on a filesystem used by the research", "remote_disk_low")
        if int(values.get("MEM_AVAILABLE_KIB", "0")) < 512 * 1024:
            raise HarnessError("Pornaul VM has less than 512 MiB available RAM; refusing to start two test Cores", "remote_memory_low")
        self.ssh("set -eu; test ! -e " + shlex.quote(self.root) + "; mkdir -m 700 " + shlex.quote(self.root) +
                 "; mkdir -m 700 " + shlex.quote(self.config))
        self.root_created = True
        temporary_binary = self.binary + ".partial"
        remote_command = ("set -eu; gzip -dc > " + shlex.quote(temporary_binary) +
                          "; chmod 700 " + shlex.quote(temporary_binary) +
                          "; mv -- " + shlex.quote(temporary_binary) + " " + shlex.quote(self.binary))
        producer = subprocess.Popen(binary_compressor_command(self.local_binary, shutil.which("gzip")),
                                    stdin=subprocess.DEVNULL,
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        assert producer.stdout is not None
        consumer = subprocess.Popen([*self._base, remote_command], stdin=producer.stdout,
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        producer.stdout.close()
        try:
            _, ssh_stderr = consumer.communicate(timeout=180)
            _, gzip_stderr = producer.communicate(timeout=5)
        except subprocess.TimeoutExpired as exc:
            consumer.kill()
            producer.kill()
            consumer.communicate()
            producer.communicate()
            raise HarnessError("single compressed binary stream exceeded its 180 second deadline", "binary_transfer_timeout") from exc
        if consumer.returncode != 0 or producer.returncode != 0:
            # stderr contents are deliberately excluded from logs; they can contain paths or host details.
            raise HarnessError("single compressed binary stream failed", "binary_transfer_failed")
        self.ssh("chmod 700 " + shlex.quote(self.binary))
        local_hash = hashlib.sha256(self.local_binary.read_bytes()).hexdigest()
        remote_hash = self.ssh("sha256sum " + shlex.quote(self.binary)).decode("ascii", errors="strict").split()[0]
        if local_hash != remote_hash:
            raise HarnessError("transferred Linux binary SHA-256 did not match", "binary_hash_mismatch")
        return {"remote_user": values["REMOTE_USER"], "architecture": values["ARCH"], "root_free_kib": int(values["ROOT_FREE_KB"]),
                "var_tmp_free_kib": int(values["TMP_FREE_KB"]),
                "tmpfs_free_kib": int(values["TMPFS_FREE_KB"]),
                "memory_available_kib": int(values["MEM_AVAILABLE_KIB"]),
                "swap_free_kib": int(values["SWAP_FREE_KIB"]), "binary_sha256_match": True}

    def cli(self, profile: str, args: list[str], timeout: float = 30.0, allow_error: bool = False) -> dict[str, Any]:
        argv = [self.binary, *args, "--profile", profile, "--json", "--timeout", f"{timeout:g}s"]
        command = "XDG_CONFIG_HOME=" + shlex.quote(self.config) + " " + " ".join(map(shlex.quote, argv))
        # PRNL's own CLI deadline remains unchanged; SSH gets enough room for
        # the measured Windows-to-VM control-channel setup and response.
        raw, ssh_returncode = self._ssh_result(command, timeout=max(timeout + 3, self.timeout))
        try:
            response = json.loads(raw.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            if ssh_returncode != 0:
                raise HarnessError("SSH control request failed", "ssh_or_remote_command_failed") from exc
            raise HarnessError("remote Automation CLI did not return structured JSON", "invalid_json_response") from exc
        if not isinstance(response, dict):
            if ssh_returncode != 0:
                raise HarnessError("SSH control request failed", "ssh_or_remote_command_failed")
            raise HarnessError("remote Automation CLI response was not an object", "invalid_json_response")
        if not field(response, "ok", False):
            code, message = str(field(response, "code", "unknown")), str(field(response, "error", ""))
            if allow_error:
                response["_safe_error"] = safe_error(code, message)
                return response
            raise HarnessError("remote Automation CLI operation failed", code, safe_error(code, message))
        if ssh_returncode != 0:
            raise HarnessError("remote Automation CLI exited unsuccessfully", "remote_cli_exit_nonzero",
                               safe_error("remote_cli_exit_nonzero", "remote Automation CLI exited unsuccessfully"))
        return response

    def _parse_readiness_sample(self, raw: bytes, *, allow_partial: bool = False) -> tuple[bool, dict[str, Any], HarnessError | None]:
        try:
            lines = raw.decode("utf-8").splitlines()
        except UnicodeDecodeError as exc:
            raise HarnessError("remote readiness response was not UTF-8", "invalid_json_response") from exc
        if not lines:
            raise HarnessError("remote readiness response was empty", "invalid_json_response")
        if lines[0] == "PRNL_PROCESS_EXITED":
            return False, {}, None
        if lines[0] != "PRNL_PROCESS_ALIVE":
            raise HarnessError("remote readiness response omitted its process marker", "invalid_json_response")

        exit_index = next((index for index, line in enumerate(lines[1:], start=1)
                           if line.startswith("PRNL_CLI_EXIT_CODE=")), None)
        if exit_index is None and not allow_partial:
            raise HarnessError("remote readiness response omitted its CLI exit marker", "invalid_json_response")
        response_lines = lines[1:] if exit_index is None else lines[1:exit_index]
        try:
            response = json.loads("\n".join(response_lines))
        except json.JSONDecodeError as exc:
            raise HarnessError("remote Automation CLI did not return structured JSON", "invalid_json_response") from exc
        if not isinstance(response, dict):
            raise HarnessError("remote Automation CLI response was not an object", "invalid_json_response")

        cli_error: HarnessError | None = None
        if not field(response, "ok", False):
            code, message = str(field(response, "code", "unknown")), str(field(response, "error", ""))
            cli_error = HarnessError("remote Automation CLI operation failed", code, safe_error(code, message))
        elif exit_index is not None:
            try:
                exit_code = int(lines[exit_index].partition("=")[2])
            except ValueError as exc:
                raise HarnessError("remote readiness response had an invalid CLI exit code", "invalid_json_response") from exc
            if exit_code != 0:
                cli_error = HarnessError("remote Automation CLI exited unsuccessfully", "remote_cli_exit_nonzero")
        return True, response, cli_error

    def readiness_sample(self, profile: str, timeout: float) -> tuple[bool, dict[str, Any], HarnessError | None]:
        """Read Core liveness and Automation CLI status in one bounded SSH request."""
        pid = self.pids.get(profile, "")
        if not pid.isdecimal():
            return False, {}, None
        if timeout <= 0:
            raise HarnessError("readiness deadline expired before SSH polling", "ssh_timeout")

        cli_timeout = min(4.0, timeout)
        argv = [self.binary, "status", "--profile", profile, "--json", "--timeout", f"{cli_timeout:g}s"]
        status_command = "XDG_CONFIG_HOME=" + shlex.quote(self.config) + " " + " ".join(map(shlex.quote, argv))
        command = (
            "if kill -0 " + shlex.quote(pid) + " 2>/dev/null; then "
            "printf '%s\\n' PRNL_PROCESS_ALIVE; if " + status_command + "; "
            "then prnl_cli_rc=0; else prnl_cli_rc=$?; fi; "
            "printf '\\n%s%d\\n' PRNL_CLI_EXIT_CODE= \"$prnl_cli_rc\"; "
            "else printf '%s\\n' PRNL_PROCESS_EXITED; fi"
        )
        raw = self.ssh(command, timeout=timeout)
        return self._parse_readiness_sample(raw)

    def start_core(self, profile: str) -> None:
        listen = ["/ip4/0.0.0.0/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"]
        options = ["-port-mapping", "disabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
                   "-external-stun-mode", "auto", "-external-stun-deny-russian", "-no-hole-punch"]
        argv = [self.binary, "daemon", "start", "-profile", profile, "-headless", *options]
        for address in listen:
            argv += ["-listen", address]
        pidfile = self.root + "/" + profile + ".pid"
        logfile = self.root + "/" + profile + ".log"
        command = ("umask 077; nohup env GOMAXPROCS=1 GOMEMLIMIT=384MiB XDG_CONFIG_HOME=" + shlex.quote(self.config) + " " +
                   " ".join(map(shlex.quote, argv)) + " >" + shlex.quote(logfile) +
                   " 2>&1 </dev/null & p=$!; printf '%s\\n' \"$p\" >" + shlex.quote(pidfile) +
                   "; printf '%s' \"$p\"")
        pid = self.ssh(command).decode("ascii", errors="strict").strip()
        if not pid.isdigit():
            raise HarnessError("remote daemon did not return a process ID", "core_start_failed")
        self.pids[profile] = pid

    def start_test_worker(self, role: str, workdir: str, token_path: Path) -> str:
        if role not in ("initiator", "responder"):
            raise HarnessError("invalid test-agent role", "test_agent_role")
        self.ssh("umask 077; mkdir -m 700 " + shlex.quote(workdir))
        remote_token = workdir + "/stream-token.bin"
        self.copy_to(token_path, remote_token)
        pidfile = workdir + "/agent.pid"
        logfile = workdir + "/agent.log"
        argv = [self.binary, "-test.run=^TestThroughputWANAgent$", "-test.v"]
        command = ("umask 077; nohup env GOMAXPROCS=1 GOMEMLIMIT=384MiB PRNL_THROUGHPUT_WAN_AGENT=1 "
                   "PRNL_THROUGHPUT_WAN_ROLE=" + shlex.quote(role) +
                   " PRNL_THROUGHPUT_WAN_DIR=" + shlex.quote(workdir) + " " +
                   " ".join(map(shlex.quote, argv)) + " >" + shlex.quote(logfile) +
                   " 2>&1 </dev/null & p=$!; printf '%s\\n' \"$p\" >" + shlex.quote(pidfile) +
                   "; printf '%s' \"$p\"")
        pid = self.ssh(command).decode("ascii", errors="strict").strip()
        if not pid.isdigit():
            raise HarnessError("remote test agent did not return a process ID", "test_agent_start_failed")
        self.pids[workdir] = pid
        self.test_worker = True
        return workdir

    def test_worker_status(self, workdir: str) -> dict[str, Any] | None:
        raw = self.ssh("test -f " + shlex.quote(workdir + "/status.json") + " && cat " +
                       shlex.quote(workdir + "/status.json") + " || true", timeout=8)
        if not raw.strip():
            return None
        try:
            value = json.loads(raw.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            raise HarnessError("remote test agent status is invalid JSON", "test_agent_status_invalid") from exc
        if not isinstance(value, dict):
            raise HarnessError("remote test agent status is not an object", "test_agent_status_invalid")
        return value

    def stop_test_worker(self, workdir: str) -> bool:
        pid = self.pids.get(workdir)
        if not pid:
            return True
        try:
            marker = workdir + "/stop"
            self.ssh("umask 077; printf stop > " + shlex.quote(marker), timeout=8)
            deadline = time.monotonic() + 12
            while time.monotonic() < deadline:
                if not self._is_owned_running(pid):
                    return True
                time.sleep(0.3)
            self._interrupt_owned(pid)
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                if not self._is_owned_running(pid):
                    return True
                time.sleep(0.3)
            return False
        except HarnessError:
            return False

    def wait_ready(self, profile: str, timeout: float = 30.0) -> dict[str, Any]:
        deadline = time.monotonic() + timeout
        generation: Any = None
        stable_since: float | None = None
        last_snapshot: dict[str, Any] = {}
        last_error_code = "unknown"
        last_error_category = "unknown"
        process_alive = False

        def observe(snapshot: dict[str, Any]) -> bool:
            nonlocal generation, stable_since
            network = field(snapshot, "network", {})
            current = field(network, "generation", 0)
            ready = (field(network, "monitoring", "") == "active" and int(current or 0) > 0
                     and bool(field(snapshot, "listeningaddresses", []))
                     and bool(field(snapshot, "controlready", False)))
            if not ready:
                stable_since = None
                return False
            now = time.monotonic()
            if current != generation or stable_since is None:
                generation, stable_since = current, now
                return False
            return stable_since is not None and now - stable_since >= 0.5

        while True:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                break
            try:
                # Keep each SSH subprocess bounded independently while preserving
                # the larger overall budget needed for two stable-generation samples.
                alive, response, cli_error = self.readiness_sample(profile, min(remaining, self.timeout))
            except HarnessError as exc:
                if exc.partial_output:
                    try:
                        partial_alive, partial_response, partial_error = self._parse_readiness_sample(
                            exc.partial_output, allow_partial=True
                        )
                        process_alive = partial_alive
                        partial_snapshot = field(partial_response, "data", {})
                        if isinstance(partial_snapshot, dict) and partial_snapshot:
                            last_snapshot = partial_snapshot
                            if partial_error is None and observe(partial_snapshot):
                                return partial_snapshot
                            if partial_error is not None:
                                stable_since = None
                        else:
                            stable_since = None
                        if partial_error is not None:
                            last_error_code = partial_error.code
                            if isinstance(partial_error.diagnostic, dict):
                                last_error_category = str(partial_error.diagnostic.get("category", "unknown"))
                        if not partial_alive:
                            diagnostic = readiness_summary(last_snapshot, False, "PornaulVM",
                                                           last_error_code, last_error_category)
                            raise HarnessError("remote Core exited before profile IPC became ready",
                                               "core_start_failed", diagnostic) from exc
                    except HarnessError as partial_error:
                        stable_since = None
                        if partial_error.code == "core_start_failed":
                            raise
                else:
                    stable_since = None
                last_error_code = exc.code
                if isinstance(exc.diagnostic, dict):
                    last_error_category = str(exc.diagnostic.get("category", "unknown"))
            else:
                process_alive = alive
                if not alive:
                    diagnostic = readiness_summary(last_snapshot, False, "PornaulVM",
                                                   last_error_code, last_error_category)
                    raise HarnessError("remote Core exited before profile IPC became ready",
                                       "core_start_failed", diagnostic)
                snapshot = field(response, "data", {})
                if isinstance(snapshot, dict) and snapshot:
                    last_snapshot = snapshot
                if cli_error is not None:
                    stable_since = None
                    last_error_code = cli_error.code
                    if isinstance(cli_error.diagnostic, dict):
                        last_error_category = str(cli_error.diagnostic.get("category", "unknown"))
                elif isinstance(snapshot, dict) and snapshot and time.monotonic() < deadline:
                    if observe(snapshot):
                        return snapshot
                else:
                    stable_since = None
            remaining = deadline - time.monotonic()
            if remaining > 0:
                time.sleep(min(0.2, remaining))
        diagnostic = readiness_summary(last_snapshot, process_alive, "PornaulVM",
                                       last_error_code, last_error_category)
        raise HarnessError("remote Core readiness conditions were not met before timeout", "readiness_timeout", diagnostic)

    def copy_to(self, local: Path, remote: str) -> None:
        result = subprocess.run([*self._scp_base, str(local), f"{self.remote_target}:{remote}"],
                                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                timeout=60, check=False)
        if result.returncode != 0:
            raise HarnessError("bounded invitation file transfer to Pornaul VM failed", "invite_file_transfer_failed")

    def copy_from(self, remote: str, local: Path) -> None:
        result = subprocess.run([*self._scp_base, f"{self.remote_target}:{remote}", str(local)],
                                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                timeout=60, check=False)
        if result.returncode != 0:
            raise HarnessError("bounded invitation file transfer from Pornaul VM failed", "invite_file_transfer_failed")

    def stop_core(self, profile: str) -> bool:
        pid = self.pids.get(profile)
        try:
            if not pid:
                return True
            try:
                self.cli(profile, ["daemon", "stop"], timeout=5)
            except HarnessError:
                self._interrupt_owned(pid)
            deadline = time.monotonic() + 10
            while time.monotonic() < deadline:
                if not self._is_owned_running(pid):
                    return True
                time.sleep(0.2)
            self._interrupt_owned(pid)
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                if not self._is_owned_running(pid):
                    return True
                time.sleep(0.2)
            return False
        except HarnessError:
            return False

    def _is_owned_running(self, pid: str) -> bool:
        output = self.ssh("ps -p " + shlex.quote(pid) + " -o args= 2>/dev/null || true").decode("utf-8", errors="replace")
        if self.test_worker:
            return self.binary in output and "TestThroughputWANAgent" in output
        return self.binary in output and "daemon start" in output

    def _interrupt_owned(self, pid: str) -> None:
        if self._is_owned_running(pid):
            self.ssh("kill -INT " + shlex.quote(pid) + " 2>/dev/null || true")

    def cleanup_root(self) -> bool:
        if not self.root_created:
            return True
        try:
            for pid in self.pids.values():
                if self._is_owned_running(pid):
                    return False
            self.ssh("rm -rf -- " + shlex.quote(self.root), timeout=self.timeout)
            self.root_created = False
            return True
        except HarnessError:
            return False


def exchange_file(source_agent: Any, destination_agent: Any, source_path: Path,
                  destination_path: str, transfer_dir: Path) -> dict[str, Any]:
    if isinstance(destination_agent, SSHProfileAgent):
        destination_agent.copy_to(source_path, destination_path)
        copied = transfer_dir / (Path(destination_path).name + ".verified")
        destination_agent.copy_from(destination_path, copied)
        if source_path.read_bytes() != copied.read_bytes():
            raise HarnessError("invitation bytes changed during file exchange", "invite_hash_mismatch")
        copied.unlink(missing_ok=True)
    else:
        copied = transfer_dir / (Path(destination_path).name + ".local")
        shutil.copyfile(source_path, copied)
        os.chmod(copied, 0o600)
        if source_path.read_bytes() != copied.read_bytes():
            raise HarnessError("invitation bytes changed during file exchange", "invite_hash_mismatch")
        shutil.move(copied, destination_path)
    return {"bytes": source_path.stat().st_size - 1,
            "sha256": hashlib.sha256(source_path.read_bytes().rstrip(b"\n")).hexdigest()}


def external_stun_summary(snapshot: dict[str, Any]) -> dict[str, Any]:
    state = field(snapshot, "ExternalSTUN", {}) or {}
    observations = field(state, "Observations", []) or []
    providers = sorted({str(field(item, "Provider", "unknown")) for item in observations})
    return {"requests": int(field(state, "Requests", 0) or 0),
            "result": str(field(state, "LastResult", "unknown")),
            "in_flight": bool(field(state, "InFlight", False)),
            "observed_provider_names": providers,
            "observation_count": len(observations)}


def observe_lab_stun(h: ResearchHarness, profile: str, started: float, stage: str) -> dict[str, Any]:
    fixture = h.lab_observer(profile)
    if fixture is None:
        raise HarnessError("local STUN observer is missing from the isolated profile map", "lab_observer_missing")
    h.cli(profile, ["stun", "external"], timeout=12)
    snapshot = field(h.cli(profile, ["status"], timeout=5), "data", {}) or {}
    state = field(snapshot, "ExternalSTUN", {}) or {}
    observations = field(state, "Observations", []) or []
    observation = next((item for item in observations
                        if field(item, "Status", "") == "observed · unverified"), None)
    endpoint = str(field(observation, "Endpoint", "")) if observation else ""
    match = re.fullmatch(r"/ip4/(8\.8\.8\.\d{1,3})/udp/(\d{1,5})/quic-v1", endpoint)
    try:
        mapped_port = int(match.group(2)) if match else 0
        mapped_ip = ipaddress.ip_address(match.group(1)) if match else None
        expected_ip = ipaddress.ip_address(fixture["expected_mapped_ip"])
        observer_ip = ipaddress.ip_address(fixture["observer_ip"])
        provider_host = str(field(observation, "Provider", "")).rsplit(":", 1)[0] if observation else ""
        provider_ip = ipaddress.ip_address(provider_host)
    except (ValueError, TypeError):
        mapped_port = 0
        mapped_ip = None
        expected_ip = ipaddress.ip_address(fixture["expected_mapped_ip"])
        provider_ip = None
        observer_ip = ipaddress.ip_address(fixture["observer_ip"])
    network_generation = int(field(field(snapshot, "network", {}), "generation", 0) or 0)
    socket_generation = int(field(observation, "SocketGeneration", 0) or 0) if observation else 0
    observed_generation = int(field(observation, "NetworkGeneration", 0) or 0) if observation else 0
    socket_id_present = bool(field(observation, "SocketID", "")) if observation else False
    matched = (observation is not None and mapped_ip == expected_ip and 1 <= mapped_port <= 65535
               and provider_ip == observer_ip and socket_id_present and socket_generation == 1
               and network_generation > 0 and observed_generation == network_generation)
    if not matched:
        raise HarnessError("Core did not retain a fresh mapped endpoint from the configured local observer",
                           "lab_stun_observation_failed",
                           {"observation_count": min(len(observations), 8),
                            "mapped_endpoint_matches_fixture": mapped_ip == expected_ip,
                            "shared_socket_provenance_present": socket_id_present,
                            "network_generation_matches": observed_generation == network_generation})
    result = {"source": "isolated-local-STUN-observer",
              "provider_is_configured_observer": True,
              "mapped_ip_matches_fixture": True, "mapped_udp_port_observed": True,
              "observation_status": "observed-unverified",
              "shared_socket_provenance_present": True,
              "network_generation_matches": True,
              "candidate_is_not_reachability_proof": True,
              "request_count": int(field(state, "Requests", 0) or 0)}
    h.emit(stage, "PASS", started, **result)
    result["status"] = "PASS"
    return result


def validate_raw_invite(path: Path, prefix: str) -> dict[str, Any]:
    raw = path.read_bytes()
    if not raw or len(raw) > MAX_INVITE_BYTES:
        raise HarnessError("test-agent invitation size is outside protocol bounds", "invite_size_invalid")
    if raw.startswith(b"\xef\xbb\xbf") or any(byte in raw for byte in (b"\r", b"\n")):
        raise HarnessError("test-agent invitation contains invalid line framing", "input_framing")
    try:
        token = raw.decode("ascii")
    except UnicodeDecodeError as exc:
        raise HarnessError("test-agent invitation is not ASCII", "invalid_encoding") from exc
    if not token.startswith(prefix):
        raise HarnessError("test-agent invitation has an unexpected wire prefix", "invalid_wire_format")
    return {"bytes": len(raw), "sha256": hashlib.sha256(raw).hexdigest()}


def safe_worker_failure(status: dict[str, Any]) -> dict[str, Any]:
    allowed = {
        "context-cancellation", "connection-timeout", "resource-limit", "invalid-encoding",
        "invalid-wire-format", "unsupported-version", "invalid-signature", "expired-invitation",
        "candidate-freshness", "session-mismatch", "unexpected-message-type", "network-mismatch",
        "identity-mismatch", "input-framing", "no-eligible-public-candidate",
        "cancelled-on-authenticated-peer-or-request", "no-addresses", "connection-refused", "unknown", "",
    }
    category = str(field(status, "error_class", "unknown"))
    return {"stage": str(field(status, "stage", "unknown")),
            "error_category": category if category in allowed else "unknown"}


def local_worker_status(path: Path, process: subprocess.Popen[bytes]) -> dict[str, Any] | None:
    if not (path / "status.json").is_file():
        if process.poll() is not None:
            raise HarnessError("local throughput test worker exited before writing status", "test_agent_exited")
        return None
    try:
        value = json.loads((path / "status.json").read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise HarnessError("local throughput worker status is invalid", "test_agent_status_invalid") from exc
    if not isinstance(value, dict):
        raise HarnessError("local throughput worker status is not an object", "test_agent_status_invalid")
    return value


def worker_command(agent: Any, workdir: Path | str, transfer_id: str, mib: int) -> None:
    raw = f"{transfer_id}\n{mib}\n".encode("ascii")
    if isinstance(agent, SSHProfileAgent):
        local_file = TASK_TEMP_ROOT / f"prnl-transfer-{transfer_id}.cmd"
        local_file.write_bytes(raw)
        os.chmod(local_file, 0o600)
        try:
            agent.copy_to(local_file, str(workdir) + "/transfer.txt")
        finally:
            local_file.unlink(missing_ok=True)
    else:
        target = Path(workdir) / "transfer.txt"
        target.write_bytes(raw)
        os.chmod(target, 0o600)


def read_transfer_result(agent: Any, workdir: Path | str, transfer_id: str,
                         process: subprocess.Popen[bytes] | None, timeout: float) -> dict[str, Any]:
    remote_path = str(workdir) + "/transfer-result-" + transfer_id + ".json" if isinstance(agent, SSHProfileAgent) else Path(workdir) / ("transfer-result-" + transfer_id + ".json")
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if isinstance(agent, SSHProfileAgent):
            raw = agent.ssh("test -f " + shlex.quote(remote_path) + " && cat " + shlex.quote(remote_path) + " || true", timeout=8)
            if raw.strip():
                try:
                    result = json.loads(raw.decode("utf-8"))
                except (UnicodeDecodeError, json.JSONDecodeError) as exc:
                    raise HarnessError("remote transfer result is invalid JSON", "transfer_result_invalid") from exc
                if isinstance(result, dict):
                    return result
        else:
            result_path = Path(remote_path)
            if result_path.exists():
                try:
                    result = json.loads(result_path.read_text(encoding="utf-8"))
                except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
                    raise HarnessError("local transfer result is invalid JSON", "transfer_result_invalid") from exc
                if isinstance(result, dict):
                    return result
            if process is not None and process.poll() is not None:
                raise HarnessError("local throughput test worker exited during a transfer", "test_agent_exited")
        time.sleep(1)
    raise HarnessError("test-only streaming transfer exceeded its bounded deadline", "transfer_timeout")


def summarize_transfer(result: dict[str, Any]) -> dict[str, Any]:
    safe = {key: field(result, key) for key in (
        "direction", "size_mib", "bytes_sent", "bytes_received_verified", "duration_ms",
        "mib_per_second", "sha256", "verified", "connection", "ping_before_ms",
        "ping_after_ms", "ping_before_error_class", "ping_after_error_class",
        "control_ok", "external_stun_requests", "cumulative_payload_bytes",
        "resources_before", "resources_peak", "resources_after") if field(result, key) is not None}
    if field(result, "error"):
        safe["error"] = safe_error("throughput_transfer_failed", str(field(result, "error")))
    if not isinstance(safe.get("connection"), dict):
        safe["connection"] = {}
    else:
        connection = safe["connection"]
        safe["connection"] = {key: connection[key] for key in ("type", "transports", "ip_families") if key in connection}
    return safe


def wan_attempt(args: argparse.Namespace, local: ResearchHarness, remote: SSHProfileAgent,
                transfer_dir: Path, attempt: int, initiator_remote: bool) -> dict[str, Any]:
    local_label = local_platform_label()
    local_profile = f"wan-{attempt:02d}-{local_label.casefold()}"
    remote_profile = f"wan-{attempt:02d}-vm"
    initiator = remote if initiator_remote else local
    responder = local if initiator_remote else remote
    initiator_profile = remote_profile if initiator_remote else local_profile
    responder_profile = local_profile if initiator_remote else remote_profile
    started = time.monotonic()
    try:
        local.start_core(local_profile, mode="wan")
        remote.start_core(remote_profile)
        try:
            sa = local.wait_ready(local_profile)
        except HarnessError as exc:
            diagnostic = dict(exc.diagnostic or {})
            diagnostic["failure_code"] = exc.code
            raise HarnessError("local Windows Core readiness failed", "local_readiness_failed", diagnostic) from exc
        try:
            # A stable generation needs two status samples. Reserve one bounded
            # SSH control deadline per sample; the 45-second RPC bound reflects
            # measured Windows-to-VM control latency.
            sb = remote.wait_ready(remote_profile, timeout=2 * remote.timeout + 1.0)
        except HarnessError as exc:
            diagnostic = dict(exc.diagnostic or {})
            diagnostic["failure_code"] = exc.code
            raise HarnessError("Pornaul VM Core readiness failed", "remote_readiness_failed", diagnostic) from exc
        local_config = verify_startup_config(sa, "auto")
        remote_config = verify_startup_config(sb, "auto")
        local.emit(f"wan.attempt-{attempt}.startup", "PASS", started,
                   **{f"{local_label.casefold()}_config": local_config}, pornaul_vm_config=remote_config)
        local_id, remote_id = peer_id(sa), peer_id(sb)
        if not local_id or not remote_id or local_id == remote_id:
            raise HarnessError("WAN profiles did not create separate identities", "identity_check_failed")

        invite_local = transfer_dir / f"wan-{attempt:02d}.invite"
        accept_local = transfer_dir / f"wan-{attempt:02d}.accept"
        invite_remote = remote.root + f"/wan-{attempt:02d}.invite"
        accept_remote = remote.root + f"/wan-{attempt:02d}.accept"
        update_local = transfer_dir / f"wan-{attempt:02d}.candidate-update"
        update_remote = remote.root + f"/wan-{attempt:02d}.candidate-update"

        create_path = invite_remote if initiator_remote else str(invite_local)
        initiator.cli(initiator_profile, ["invite", "create", "v2", "--output", create_path], timeout=60)
        if initiator_remote:
            remote.copy_from(invite_remote, invite_local)
        invite_summary = validate_token_file(invite_local, "prnlconnect://session/v2/invite/")
        invite_candidates = token_candidate_summary(invite_local)
        if responder is remote:
            remote_invite = invite_remote
            remote.copy_to(invite_local, remote_invite)
            accept_path = accept_remote
        else:
            remote_invite = str(invite_local)
            accept_path = str(accept_local)
        responder.cli(responder_profile, ["invite", "accept", "--input", remote_invite,
                                          "--output", accept_path], timeout=60)
        if responder is remote:
            remote.copy_from(accept_remote, accept_local)
        accept_summary = validate_token_file(accept_local, "prnlconnect://session/v2/accept/")
        accept_candidates = token_candidate_summary(accept_local)
        if initiator is remote:
            remote.copy_to(accept_local, accept_remote)
            connect_input = accept_remote
            connect_output = update_remote
        else:
            connect_input = str(accept_local)
            connect_output = str(update_local)
        initiator.cli(initiator_profile, ["invite", "connect", "--input", connect_input,
                                          "--output", connect_output], timeout=60)
        update_exists = False
        if initiator_remote:
            present = remote.ssh("test -f " + shlex.quote(update_remote) + " && echo yes || echo no").decode().strip() == "yes"
            if present:
                remote.copy_from(update_remote, update_local)
                update_exists = update_local.exists()
        else:
            update_exists = update_local.exists()
        if update_exists:
            validate_token_file(update_local, "prnlconnect://session/v2/candidate-update/")
            if responder is remote:
                remote.copy_to(update_local, update_remote)
                responder.cli(responder_profile, ["invite", "update", "--input", update_remote], timeout=30)
            else:
                responder.cli(responder_profile, ["invite", "update", "--input", str(update_local)], timeout=30)

        deadline = time.monotonic() + args.connect_timeout
        connected_local = connected_remote = control_local = control_remote = False
        while time.monotonic() < deadline:
            sa = field(local.cli(local_profile, ["status"], timeout=5), "data", {})
            sb = field(remote.cli(remote_profile, ["status"], timeout=5), "data", {})
            connected_local = is_connected(sa, remote_id)
            connected_remote = is_connected(sb, local_id)
            control_local = has_control_record(sa, remote_id)
            control_remote = has_control_record(sb, local_id)
            if connected_local and connected_remote and control_local and control_remote:
                break
            time.sleep(0.3)
        if not (connected_local and connected_remote):
            local.emit(f"wan.attempt-{attempt}.connectivity", "INCONCLUSIVE", started,
                       initiator="PornaulVM" if initiator_remote else local_label, invite_bytes=invite_summary["bytes"],
                       invite_sha256=invite_summary["sha256"], accept_bytes=accept_summary["bytes"],
                       accept_sha256=accept_summary["sha256"], reason="authenticated peer connection not observed",
                       invitation_candidates=invite_candidates, accept_candidates=accept_candidates,
                       application_status="SKIPPED",
                       external_stun_ru_denied=True)
            return {"status": "INCONCLUSIVE", "application": "SKIPPED"}
        if not (control_local and control_remote):
            raise HarnessError("Control Protocol state synchronization was not confirmed", "control_sync_failed")

        local_id_expected, remote_id_expected = local_id, remote_id
        selected = active_path(sa, remote_id_expected)
        ping_local = local.cli(local_profile, ["ping", remote_id], timeout=20)
        ping_remote = remote.cli(remote_profile, ["ping", local_id], timeout=20)
        ping_data_a, ping_data_b = field(ping_local, "data", {}), field(ping_remote, "data", {})
        ext_at_connected_local = external_stun_summary(sa)
        ext_at_connected_remote = external_stun_summary(sb)

        app_start = time.monotonic()
        payload = (f"PRNL-WAN-{attempt}-" + "w" * 3000).encode("ascii")
        payload_local = transfer_dir / f"wan-{attempt:02d}.payload"
        payload_local.write_bytes(payload)
        os.chmod(payload_local, 0o600)

        def chat_one(sender: Any, receiver: Any, sender_profile: str, receiver_profile: str,
                     sender_id: str, receiver_id: str, direction: str) -> None:
            if sender is remote:
                remote_payload = remote.root + f"/wan-{attempt:02d}-{direction}.payload"
                remote.copy_to(payload_local, remote_payload)
                send_path = remote_payload
            else:
                send_path = str(payload_local)
            sent = sender.cli(sender_profile, ["chat", "send", receiver_id, "--input", send_path], timeout=30)
            if field(field(sent, "data", {}), "delivery_ack", False) is not True:
                raise HarnessError("WAN Chat message was not acknowledged", "chat_ack_failed")
            history = receiver.cli(receiver_profile, ["chat", "history", sender_id], timeout=10)
            messages = field(history, "data", []) or []
            if payload.decode("ascii") not in [field(item, "payload", "") for item in messages if field(item, "direction", "") == "incoming"]:
                raise HarnessError("WAN Chat payload could not be hash-verified at receiver", "chat_payload_missing")

        chat_one(local, remote, local_profile, remote_profile, local_id, remote_id, "a-to-b")
        chat_one(remote, local, remote_profile, local_profile, remote_id, local_id, "b-to-a")
        final_local = field(local.cli(local_profile, ["status"], timeout=5), "data", {})
        final_remote = field(remote.cli(remote_profile, ["status"], timeout=5), "data", {})
        ext_after_local = external_stun_summary(final_local)
        ext_after_remote = external_stun_summary(final_remote)
        local.emit(f"wan.attempt-{attempt}.connectivity", "PASS", started,
                   initiator="PornaulVM" if initiator_remote else local_label, authenticated=True,
                   control_both_directions=True, ping_both_directions=True,
                   connection_type=selected["connection_type"], transport=selected["transport"],
                   invite_bytes=invite_summary["bytes"], invite_sha256=invite_summary["sha256"],
                   accept_bytes=accept_summary["bytes"], accept_sha256=accept_summary["sha256"],
                   invitation_candidates=invite_candidates, accept_candidates=accept_candidates,
                   candidate_update_exchanged=update_exists,
                   external_stun_ru_denied=True, external_stun_requests_at_connection=[ext_at_connected_local, ext_at_connected_remote],
                   external_stun_requests_after_application=[ext_after_local, ext_after_remote],
                   external_requests_stopped_after_connection=(ext_after_local["requests"] == ext_at_connected_local["requests"] and ext_after_remote["requests"] == ext_at_connected_remote["requests"]),
                   ping_rtt_ms=[field(ping_data_a, "rtt_ms", None), field(ping_data_b, "rtt_ms", None)],
                   exact_multiaddress_redacted=True)
        local.emit(f"wan.attempt-{attempt}.application", "PASS", app_start,
                   chat_both_directions=True, payload_bytes_each_direction=len(payload),
                   sha256=hashlib.sha256(payload).hexdigest(), p2p_payload_bytes=2 * len(payload),
                   chat_roundtrip_duration_ms=round((time.monotonic() - app_start) * 1000),
                   large_stream="SKIPPED", large_stream_reason="ordinary Core exposes bounded Chat only; throughput protocol is test-only")
        return {"status": "PASS", "application": "PASS", "transport": selected["transport"],
                "connection_type": selected["connection_type"]}
    finally:
        stop_local = local.stop_core(local_profile)
        stop_remote = remote.stop_core(remote_profile)
        local.emit(f"wan.attempt-{attempt}.cleanup", "PASS" if stop_local and stop_remote else "FAIL",
                   started, arch_core_stopped=stop_local, pornaul_vm_core_stopped=stop_remote)
        if not (stop_local and stop_remote):
            raise HarnessError("one or more WAN test daemons did not stop cleanly", "cleanup_failed")


def wan_throughput_agent(args: argparse.Namespace) -> int:
    """Use the existing Linux-only _test.go stream protocol for one WAN pair."""
    scratch = create_task_temp("prnl-wan-stream-v05161-")
    local_dir = scratch / "arch-agent"
    local_dir.mkdir(mode=0o700)
    result_path = Path(args.results).resolve()
    h = ResearchHarness(Path(args.test_binary), scratch / "unused-config", result_path)
    run_started = time.monotonic()
    h.emit("wan_stream.environment", "PASS", run_started, commit=args.commit,
           source_state=args.source_state,
           test_binary_sha256=hashlib.sha256(Path(args.test_binary).read_bytes()).hexdigest(),
           local_architecture=platform.machine(), max_full_connect_attempts=1,
           protocol="test-only-throughput", russian_external_stun="denied", vps2="not-used",
           resource_budget_bytes=500 * 1024**2)
    suffix = hashlib.sha256(f"{time.time_ns()}-{os.getpid()}-stream".encode()).hexdigest()[:10]
    remote_root = f"/var/tmp/prnl-research-v05161-stream-{suffix}"
    remote = SSHProfileAgent(args.ssh_host, args.ssh_user, args.ssh_port, Path(args.ssh_key),
                             remote_root, Path(args.test_binary))
    remote_dir = remote_root + "/vm-agent"
    local_log = (scratch / "arch-agent.log").open("wb")
    local_process: subprocess.Popen[bytes] | None = None
    token_path = scratch / "stream-token.bin"
    token_path.write_bytes(secrets.token_bytes(32))
    os.chmod(token_path, 0o600)
    local_token_path = local_dir / "stream-token.bin"
    shutil.copyfile(token_path, local_token_path)
    os.chmod(local_token_path, 0o600)
    transfers: list[dict[str, Any]] = []
    total_payload = 0
    local_stopped = remote_stopped = False
    try:
        preflight = remote.preflight_and_install()
        h.emit("wan_stream.remote_preflight", "PASS", time.monotonic(), **preflight)
        remote.start_test_worker("responder", remote_dir, token_path)
        env = os.environ.copy()
        env["GOMAXPROCS"] = "1"
        env["GOMEMLIMIT"] = "384MiB"
        env["PRNL_THROUGHPUT_WAN_AGENT"] = "1"
        env["PRNL_THROUGHPUT_WAN_ROLE"] = "initiator"
        env["PRNL_THROUGHPUT_WAN_DIR"] = str(local_dir)
        local_process = subprocess.Popen([str(Path(args.test_binary).resolve()),
                                          "-test.run=^TestThroughputWANAgent$", "-test.v"],
                                         env=env, stdin=subprocess.DEVNULL, stdout=local_log,
                                         stderr=subprocess.STDOUT, start_new_session=True)
        h.emit("wan_stream.workers_started", "PASS", time.monotonic(),
               independent_test_cores=2, identity_profiles_temporary=True,
               port_mapping="disabled", relay="disabled", hole_punching="disabled",
               external_stun="Cloudflare-only test catalog; Russian denied")

        invite_path = local_dir / "invite.uri"
        invite_sent = accept_sent = update_sent = False
        invite_meta: dict[str, Any] | None = None
        accept_meta: dict[str, Any] | None = None
        invite_candidates: dict[str, Any] = {}
        accept_candidates: dict[str, Any] = {}
        update_candidates: dict[str, Any] = {}
        local_status: dict[str, Any] | None = None
        remote_status: dict[str, Any] | None = None
        connection_deadline = time.monotonic() + args.connect_timeout
        while time.monotonic() < connection_deadline:
            local_status = local_worker_status(local_dir, local_process)
            remote_status = remote.test_worker_status(remote_dir)
            for label, status in (("Arch", local_status), ("PornaulVM", remote_status)):
                if status is not None:
                    stage = str(field(status, "stage", "unknown"))
                    if stage.endswith("-error") or stage in ("connect-failed", "not-direct", "post-connect-validation-failed"):
                        raise HarnessError(f"{label} test worker stopped at {stage}", "test_agent_connect_failed",
                                           safe_worker_failure(status))
            if not invite_sent and local_status and field(local_status, "stage", "") == "invite-ready" and invite_path.exists():
                invite_meta = validate_raw_invite(invite_path, "prnlconnect://session/v2/invite/")
                invite_candidates = token_candidate_summary(invite_path)
                remote_invite = remote_dir + "/invite.uri"
                remote.copy_to(invite_path, remote_invite)
                roundtrip = scratch / "invite.roundtrip"
                remote.copy_from(remote_invite, roundtrip)
                if roundtrip.read_bytes() != invite_path.read_bytes():
                    raise HarnessError("WAN test-agent Invite changed during SSH file exchange", "invite_hash_mismatch")
                roundtrip.unlink(missing_ok=True)
                invite_sent = True
                h.emit("wan_stream.invite", "PASS", run_started, bytes=invite_meta["bytes"],
                       sha256=invite_meta["sha256"], candidates=invite_candidates,
                       file_exchange_verified=True)
            remote_accept = remote_dir + "/accept.uri"
            if invite_sent and not accept_sent and remote_status and field(remote_status, "stage", "") == "accept-ready":
                local_accept = scratch / "accept.uri"
                remote.copy_from(remote_accept, local_accept)
                accept_meta = validate_raw_invite(local_accept, "prnlconnect://session/v2/accept/")
                accept_candidates = token_candidate_summary(local_accept)
                local_path_accept = local_dir / "accept.uri"
                shutil.copyfile(local_accept, local_path_accept)
                os.chmod(local_path_accept, 0o600)
                accept_sent = True
                h.emit("wan_stream.accept", "PASS", run_started, bytes=accept_meta["bytes"],
                       sha256=accept_meta["sha256"], candidates=accept_candidates,
                       file_exchange_verified=True)
            update_path = local_dir / "candidate-update.uri"
            if accept_sent and not update_sent and update_path.exists():
                update_candidates = token_candidate_summary(update_path)
                remote.copy_to(update_path, remote_dir + "/candidate-update.uri")
                update_sent = True
                h.emit("wan_stream.candidate_update", "PASS", run_started,
                       candidates=update_candidates, file_exchange_verified=True)
            local_connected = local_status is not None and field(local_status, "stage", "") == "connected"
            remote_connected = remote_status is not None and field(remote_status, "stage", "") == "connected"
            if local_connected and remote_connected:
                break
            time.sleep(0.5)
        else:
            raise HarnessError("test-agent Interactive Invite v2 did not establish a connection before its deadline",
                               "test_agent_connect_timeout")

        assert local_status is not None and remote_status is not None
        local_connection = field(local_status, "connection", {}) or {}
        remote_connection = field(remote_status, "connection", {}) or {}
        local_transports = field(local_connection, "transports", {}) or {}
        remote_transports = field(remote_connection, "transports", {}) or {}
        is_direct_quic = (field(local_connection, "type", "") == "Direct" and
                          field(remote_connection, "type", "") == "Direct" and
                          sum(local_transports.values()) > 0 and sum(remote_transports.values()) > 0 and
                          all("quic" in key.casefold() for key in (*local_transports.keys(), *remote_transports.keys())))
        control_ok = bool(field(local_status, "control_ok", False) and field(remote_status, "control_ok", False))
        ping_ok = float(field(local_status, "ping_ms", 0) or 0) > 0 and float(field(remote_status, "ping_ms", 0) or 0) > 0
        if not is_direct_quic or not control_ok or not ping_ok:
            raise HarnessError("test-agent connection did not satisfy Direct QUIC, Control, and Ping gates",
                               "test_agent_connectivity_gate_failed")
        local_stun_at_connect = field(local_status, "external_stun", {}) or {}
        remote_stun_at_connect = field(remote_status, "external_stun", {}) or {}
        h.emit("wan_stream.connectivity", "PASS", run_started, connection="Direct",
               transport="QUIC", control_both_directions=True,
               ping_ms=[field(local_status, "ping_ms", None), field(remote_status, "ping_ms", None)],
               external_stun_at_connect=[external_stun_summary({"ExternalSTUN": local_stun_at_connect}),
                                         external_stun_summary({"ExternalSTUN": remote_stun_at_connect})],
               invite_candidates=invite_candidates, accept_candidates=accept_candidates,
               signed_candidate_update_exchanged=update_sent,
               full_connect_attempts=1)

        current_status = {"Arch": local_status, "PornaulVM": remote_status}
        for mib in (1, 10, 50, 100):
            if mib == 50 and any(not item.get("verified") for item in transfers if item.get("size_mib") == 10):
                break
            if mib == 100 and any(not item.get("verified") for item in transfers if item.get("size_mib") == 50):
                break
            if total_payload + 2 * mib * 1024**2 > 500 * 1024**2:
                raise HarnessError("next bidirectional size would exceed the authorized 500 MiB payload budget",
                                   "wan_payload_budget")
            size_results = []
            for sender_name, sender, sender_dir, sender_process in (
                ("Arch", None, local_dir, local_process),
                ("PornaulVM", remote, remote_dir, None),
            ):
                transfer_id = f"v05161-{mib}-{sender_name.lower()}"
                worker_command(sender, sender_dir, transfer_id, mib)
                transfer = read_transfer_result(sender, sender_dir, transfer_id, sender_process,
                                                timeout={1: 120, 10: 180, 50: 300, 100: 600}[mib])
                summary = summarize_transfer(transfer)
                summary["size_mib"] = mib
                summary["sender"] = sender_name
                summary["verified"] = bool(field(transfer, "verified", False))
                transfers.append(summary)
                size_results.append(summary)
                total_payload += int(field(transfer, "bytes_sent", 0) or 0)
                h.emit(f"wan_stream.transfer_{mib}mib_{sender_name.lower()}",
                       "PASS" if summary["verified"] else "FAIL", run_started,
                       **summary, cumulative_p2p_payload_bytes=total_payload)
                if not summary["verified"]:
                    break
            if len(size_results) != 2 or any(not item["verified"] for item in size_results):
                break
            # Query latest status once per size to verify no new external probes after P2P.
            local_status = local_worker_status(local_dir, local_process)
            remote_status = remote.test_worker_status(remote_dir)
            if local_status is None or remote_status is None:
                raise HarnessError("test-agent status disappeared during streaming measurements", "test_agent_status_missing")
            current_status = {"Arch": local_status, "PornaulVM": remote_status}
        final_stun = [field(current_status[name], "external_stun", {}) or {} for name in ("Arch", "PornaulVM")]
        h.emit("wan_stream.summary", "PASS" if transfers and all(item.get("verified") for item in transfers) else "INCONCLUSIVE",
               run_started, full_connect_attempts=1, transfers=len(transfers),
               verified_transfers=sum(bool(item.get("verified")) for item in transfers),
               total_p2p_payload_bytes=total_payload, total_p2p_payload_mib=round(total_payload / 1024**2, 3),
               budget_mib=500, external_stun_requests_at_connect=[
                   field(local_stun_at_connect, "requests", 0), field(remote_stun_at_connect, "requests", 0)],
               external_stun_requests_after_transfers=[field(item, "requests", 0) for item in final_stun],
               external_stun_request_counts_unchanged=all(
                   field(final_stun[i], "requests", 0) == field((local_stun_at_connect, remote_stun_at_connect)[i], "requests", 0)
                   for i in range(2)))
        return 0 if transfers and all(item.get("verified") for item in transfers) else 1
    except HarnessError as exc:
        h.emit("wan_stream.failure", "INCONCLUSIVE", run_started,
               error=exc.diagnostic or safe_error(exc.code, str(exc)), application_status="SKIPPED")
        return 1
    except Exception as exc:
        h.emit("wan_stream.failure", "INCONCLUSIVE", run_started,
               error=safe_error("harness_internal_error", str(exc)), application_status="SKIPPED")
        return 1
    finally:
        if local_process is not None and local_process.poll() is None:
            try:
                (local_dir / "stop").write_text("stop", encoding="ascii")
                os.chmod(local_dir / "stop", 0o600)
                local_process.wait(timeout=12)
                local_stopped = True
            except (OSError, subprocess.TimeoutExpired):
                try:
                    local_process.send_signal(signal.SIGINT)
                    local_process.wait(timeout=5)
                    local_stopped = True
                except (OSError, subprocess.TimeoutExpired):
                    local_stopped = False
        elif local_process is None or local_process.poll() is not None:
            local_stopped = True
        remote_stopped = remote.stop_test_worker(remote_dir)
        local_log.close()
        removed_remote = remote.cleanup_root() if remote_stopped else False
        h.emit("wan_stream.cleanup", "PASS" if local_stopped and remote_stopped and removed_remote else "FAIL",
               time.monotonic(), arch_test_worker_stopped=local_stopped,
               vm_test_worker_stopped=remote_stopped, remote_task_directory_removed=removed_remote)
        if not getattr(args, "keep", False):
            shutil.rmtree(scratch, ignore_errors=True)


def wan_mode(args: argparse.Namespace) -> int:
    if args.attempts < 1 or args.attempts > MAX_WAN_ATTEMPTS:
        raise HarnessError(f"WAN attempts must be between 1 and {MAX_WAN_ATTEMPTS}", "attempt_limit")
    local_binary = Path(args.binary).resolve()
    remote_binary = resolve_remote_binary(local_binary, Path(args.remote_binary) if args.remote_binary else None)
    if not local_binary.is_file() or not remote_binary.is_file():
        raise HarnessError("local or remote WAN binary is unavailable", "binary_missing")
    scratch = create_task_temp("prnl-wan-research-v05161-")
    local_config = scratch / "config"
    result_path = Path(args.results).resolve()
    local = ResearchHarness(local_binary, local_config, result_path)
    reported_version = args.version if args.version != "auto" else application_version(local_binary)
    local.emit("wan.environment", "PASS", time.monotonic(), commit=args.commit, source_state=args.source_state,
               version=reported_version,
               binary_sha256=hashlib.sha256(local_binary.read_bytes()).hexdigest(),
               local_binary_sha256=hashlib.sha256(local_binary.read_bytes()).hexdigest(),
               remote_binary_sha256=hashlib.sha256(remote_binary.read_bytes()).hexdigest(),
               local_architecture=platform.machine(), max_full_connect_attempts=args.attempts,
               russian_external_stun="denied", vps2="not-used")
    suffix = hashlib.sha256(f"{time.time_ns()}-{os.getpid()}".encode()).hexdigest()[:10]
    remote_root = f"/var/tmp/prnl-research-v05161-{suffix}"
    if args.ssh_alias:
        if args.ssh_host or args.ssh_user:
            raise HarnessError("use either an SSH config alias or explicit host/user/key options", "ssh_auth_options_conflict")
        remote = SSHProfileAgent(args.ssh_alias, "", 22, None, remote_root, remote_binary,
                                 use_ssh_config_alias=True)
    else:
        if not args.ssh_host or not args.ssh_user or not args.ssh_key:
            raise HarnessError("explicit SSH mode requires host, user, and key", "ssh_auth_options_missing")
        remote = SSHProfileAgent(args.ssh_host, args.ssh_user, args.ssh_port, Path(args.ssh_key),
                                 remote_root, remote_binary)
    try:
        preflight = remote.preflight_and_install()
        local.emit("wan.remote_preflight", "PASS", time.monotonic(), **preflight)
        outcomes = []
        # Alternate the inviter to avoid repeating one-sided candidate behavior.
        directions = [False, True, False]
        for index in range(1, args.attempts + 1):
            try:
                outcomes.append(wan_attempt(args, local, remote, scratch, index, directions[index - 1]))
            except HarnessError as exc:
                local.emit(f"wan.attempt-{index}.failure", "INCONCLUSIVE", time.monotonic(),
                           error=exc.diagnostic or safe_error(exc.code, str(exc)), application_status="SKIPPED")
                outcomes.append({"status": "INCONCLUSIVE", "application": "SKIPPED"})
            except Exception as exc:
                local.emit(f"wan.attempt-{index}.failure", "INCONCLUSIVE", time.monotonic(),
                           error=safe_error("harness_internal_error", str(exc)), application_status="SKIPPED")
                outcomes.append({"status": "INCONCLUSIVE", "application": "SKIPPED"})
        local.emit("wan.summary", "PASS" if outcomes and all(item["status"] == "PASS" for item in outcomes) else "INCONCLUSIVE",
                   time.monotonic(), attempts=args.attempts,
                   passed=sum(item["status"] == "PASS" for item in outcomes),
                   inconclusive=sum(item["status"] != "PASS" for item in outcomes),
                   application_skipped=sum(item.get("application") == "SKIPPED" for item in outcomes))
        return 0 if outcomes and all(item["status"] == "PASS" for item in outcomes) else 1
    finally:
        clean_remote = remote.cleanup_root()
        local.emit("wan.cleanup", "PASS" if clean_remote else "FAIL", time.monotonic(),
                   remote_task_directory_removed=clean_remote, local_task_directory_owned=True)
        if not getattr(args, "keep", False):
            shutil.rmtree(scratch, ignore_errors=True)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    subs = parser.add_subparsers(dest="mode", required=True)
    local = subs.add_parser("local-suite", help="run isolated local Automation CLI cycles")
    local.add_argument("--binary", required=True)
    local.add_argument("--results", required=True)
    local.add_argument("--work-dir")
    local.add_argument("--commit", default="unknown")
    local.add_argument("--source-state", default="working-tree-with-local-changes")
    local.add_argument("--version", default="auto")
    local.add_argument("--runs", type=int, default=5)
    local.add_argument("--connect-timeout", type=float, default=45.0)
    local.add_argument("--keep", action="store_true")
    local.set_defaults(func=local_suite)
    windows_gateway = subs.add_parser("windows-gateway-profile",
                                     help="diagnose Windows Automatic Port Mapping and isolated profile persistence")
    windows_gateway.add_argument("--binary", required=True)
    windows_gateway.add_argument("--results", required=True)
    windows_gateway.add_argument("--connect-timeout", type=float, default=45.0)
    windows_gateway.add_argument("--keep", action="store_true")
    windows_gateway.set_defaults(func=windows_gateway_profile)
    local_v3 = subs.add_parser("local-v3", help="run bounded pinned and unpinned Interactive Invite v3 CLI/IPC scenarios")
    local_v3.add_argument("--binary", required=True)
    local_v3.add_argument("--results", required=True)
    local_v3.add_argument("--work-dir")
    local_v3.add_argument("--commit", default="unknown")
    local_v3.add_argument("--source-state", default="working-tree-with-local-changes")
    local_v3.add_argument("--connect-timeout", type=float, default=45.0)
    local_v3.add_argument("--direction", choices=("a-to-b", "b-to-a"),
                          help="run one cold Interactive Invite initiator direction")
    local_v3.add_argument("--invite-pinning", choices=("pinned", "unpinned"), default="pinned")
    local_v3.add_argument("--core-start-order", choices=("a-first", "b-first"), default="a-first")
    local_v3.add_argument("--lab-fixed-quic-listener-side", choices=("", "a", "b"), default="",
                          help="test-only fixed QUIC listener used by the isolated static-forward fixture")
    local_v3.add_argument("--three-core-relay", action="store_true",
                          help="use two isolated NAT participants and one local public coordinator/Relay Core")
    local_v3.add_argument("--warm-recovery", action="store_true",
                          help="after v3 success, keep both Cores alive, block task-namespace UDP, and verify Recovery")
    local_v3.add_argument("--warm-generation-change", action="store_true",
                          help="also add a task-owned interface and wait for network-generation change before UDP block")
    local_v3.add_argument("--core-mode", choices=("local", "lab"), default="local")
    local_v3.add_argument("--core-launcher", help="optional argv-safe launcher used only for harness-owned Core processes")
    local_v3.add_argument("--run-id", help="caller-supplied sanitized run identifier for reproducible result grouping")
    local_v3.add_argument("--keep", action="store_true")
    local_v3.set_defaults(func=local_v3_suite)
    existing = subs.add_parser("existing", help="test only an already running, explicitly named profile pair")
    existing.add_argument("--binary", required=True)
    existing.add_argument("--config-root", required=True)
    existing.add_argument("--results", required=True)
    existing.add_argument("--profile-a", required=True)
    existing.add_argument("--peer-a", required=True)
    existing.add_argument("--profile-b", required=True)
    existing.add_argument("--peer-b", required=True)
    existing.set_defaults(func=existing_mode)
    wan = subs.add_parser("wan", help="run at most three Arch-to-authorized-VM invite attempts")
    wan.add_argument("--binary", required=True)
    wan.add_argument("--results", required=True)
    wan.add_argument("--commit", default="unknown")
    wan.add_argument("--source-state", default="working-tree-with-local-changes")
    wan.add_argument("--version", default="auto")
    wan.add_argument("--remote-binary", help="Linux amd64 binary for the Pornaul VM; defaults to --binary")
    wan.add_argument("--ssh-host")
    wan.add_argument("--ssh-user")
    wan.add_argument("--ssh-port", type=int, default=22)
    wan_auth = wan.add_mutually_exclusive_group(required=True)
    wan_auth.add_argument("--ssh-key", help="explicit identity file; never read SSH config keys")
    wan_auth.add_argument("--ssh-alias", help="use the named host from the standard OpenSSH config and agent")
    wan.add_argument("--attempts", type=int, default=3)
    wan.add_argument("--connect-timeout", type=float, default=90.0)
    wan.add_argument("--keep", action="store_true")
    wan.set_defaults(func=wan_mode)
    stream = subs.add_parser("wan-stream", help="one bounded WAN test-agent run for test-only bulk streaming")
    stream.add_argument("--test-binary", required=True, help="Linux test binary containing TestThroughputWANAgent")
    stream.add_argument("--results", required=True)
    stream.add_argument("--commit", default="unknown")
    stream.add_argument("--source-state", default="working-tree-with-local-changes")
    stream.add_argument("--ssh-host", required=True)
    stream.add_argument("--ssh-user", required=True)
    stream.add_argument("--ssh-port", type=int, default=22)
    stream.add_argument("--ssh-key", required=True, help="explicit identity file; never read SSH config keys")
    stream.add_argument("--connect-timeout", type=float, default=180.0)
    stream.add_argument("--keep", action="store_true")
    stream.set_defaults(func=wan_throughput_agent)
    args = parser.parse_args()
    if args.mode == "local-suite" and (args.runs < 1 or args.runs > 20 or args.connect_timeout < 5 or args.connect_timeout > 180):
        parser.error("runs must be 1..20 and connect-timeout must be 5..180 seconds")
    if args.mode == "local-v3" and (args.connect_timeout < 5 or args.connect_timeout > 90):
        parser.error("connect-timeout must be 5..90 seconds")
    if args.mode == "local-v3" and args.core_mode == "lab" and not args.core_launcher:
        parser.error("--core-mode lab requires --core-launcher")
    if args.mode == "local-v3" and args.warm_recovery and (
            args.core_mode != "lab" or args.three_core_relay or not args.direction):
        parser.error("--warm-recovery requires a two-Core lab run with one explicit --direction")
    if args.mode == "local-v3" and args.warm_generation_change and not args.warm_recovery:
        parser.error("--warm-generation-change requires --warm-recovery")
    if args.mode == "local-v3" and args.lab_fixed_quic_listener_side and (
            args.core_mode != "lab" or args.three_core_relay):
        parser.error("lab fixed QUIC listener requires a two-Core isolated lab run")
    if args.mode == "local-v3" and args.run_id and not re.fullmatch(r"[A-Za-z0-9_-]{8,64}", args.run_id):
        parser.error("run-id must contain 8..64 ASCII letters, digits, '_' or '-'")
    if args.mode == "windows-gateway-profile" and (args.connect_timeout < 5 or args.connect_timeout > 90):
        parser.error("connect-timeout must be 5..90 seconds")
    try:
        return args.func(args)
    except HarnessError as exc:
        print("research harness:", json.dumps(safe_error(exc.code, str(exc)), sort_keys=True), file=sys.stderr)
        return 1


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except HarnessError as exc:
        print("research harness:", json.dumps(safe_error(exc.code, str(exc)), sort_keys=True), file=sys.stderr)
        raise SystemExit(1)
