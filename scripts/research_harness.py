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
import stat
import subprocess
import sys
import tempfile
import time
import traceback
import zipfile
from datetime import datetime, timezone
from urllib.parse import urlsplit
from pathlib import Path
from typing import Any

REPOSITORY_ROOT = Path(__file__).resolve().parents[1]
if str(REPOSITORY_ROOT) not in sys.path:
    sys.path.insert(0, str(REPOSITORY_ROOT))
from lab.models import LAB_ICE_FIXED_QUIC_PORTS, LAB_STATIC_QUIC_FORWARD_PORT
from lab.linux_backend import stable_udp_egress_rule

MAX_INVITE_BYTES = 64 * 1024
MAX_WAN_ATTEMPTS = 3
MAX_WAN_V3_ATTEMPTS = 2
WAN_V3_QUIC_PORT = 49172
WAN_RESEARCH_ROOT_NAME = "prnl-connectivity-research"
TASK_TEMP_ROOT = Path(tempfile.gettempdir()) if os.name == "nt" else Path("/var/tmp")
SSH_CONNECT_TIMEOUT_SECONDS = 20
# Read-only VM control round trips measured about 26 seconds on this Windows link.
SSH_CONTROL_DEADLINE_SECONDS = 45
# The profile-local API permits 120 requests in a rolling minute. Keep v3
# polling well below that limit even when no peer connection is progressing.
V3_IPC_POLL_INTERVAL_SECONDS = 2.0
V7_IPC_POLL_INTERVAL_SECONDS = 4.0
PRIVATE_AUTONAT_POLL_INTERVAL_SECONDS = 1.0
PRIVATE_AUTONAT_WAIT_SECONDS = 45.0
AUTONAT_REACHABILITY_FRESHNESS_SECONDS = 30 * 60
MAX_V7_MESSAGE_BYTES = 64 * 1024

NAT_RELAY_LIFECYCLE_EVENT_TYPES = {
    "autorelay-candidate-source", "relay-candidate-invite-signed", "relay-candidate-collection",
    "relay-candidate-accept-signed", "relay-candidate-revision-signed",
    "relay-candidate-readiness-signed", "relay-candidate-remote-accepted",
    "relay-candidate-remote-rejected", "relay-reservation-established",
    "relay-reservation-lost", "relay-reservation-served", "relay-reservation-ended",
    "strategy-stage-scheduled", "strategy-stage-started", "strategy-stage-completed",
    "strategy-stage-skipped", "connection-path-observed",
}
NAT_RELAY_LIFECYCLE_REASONS = {
    "unknown", "candidate-present", "no-fresh-candidate", "snapshot-validation-rejected",
    "offered-to-libp2p", "unauthenticated-role", "stale-role", "retry-backoff",
    "no-usable-direct-address", "no-eligible-candidate", "candidate-policy-rejected",
    "candidate-eligible", "diagnostic-candidate-suppressed", "no-relay-address",
    "reservation-unconfirmed", "endpoint-policy-rejected", "candidate-rejected",
    "deadline-expired", "attempt-budget-exhausted", "relay-unavailable", "missing-candidate",
    "capability-disabled", "no-target-candidate",
}
NAT_RELAY_LIFECYCLE_STRATEGIES = {
    "interactive-ice", "interactive-direct", "interactive-webrtc-direct", "interactive-coordination",
    "interactive-direct-retry", "interactive-relay", "recovery-direct", "recovery-refresh",
    "recovery-direct-retry", "recovery-coordination", "relay",
}


def sanitize_nat_relay_lifecycle_event(event: Any) -> dict[str, Any] | None:
    """Keep only the allowlisted fields from Core-sanitized lifecycle events."""
    if not isinstance(event, dict) or event.get("type") not in NAT_RELAY_LIFECYCLE_EVENT_TYPES:
        return None
    attrs = event.get("attributes", {})
    if not isinstance(attrs, dict):
        attrs = {}
    outcomes = {"observed", "offered", "skipped", "signed", "accepted", "rejected", "started",
                "completed", "connected", "failed", "cancelled", "succeeded", "available", "unavailable"}
    value: dict[str, Any] = {
        "type": event["type"],
        "outcome": event.get("outcome") if event.get("outcome") in outcomes else "unknown",
        "reason": event.get("reason_code") if event.get("reason_code") in NAT_RELAY_LIFECYCLE_REASONS else "unknown",
    }
    field_allowlists = {
        "actor": {"local", "remote"},
        "invite_role": {"invite-creator", "invite-recipient", "unknown"},
        "direction": {"inbound", "outbound", "unknown"},
        "dial_initiator": {"local", "remote", "unknown"},
        "path": {"direct", "relayed", "direct + relayed", "unknown"},
        "candidate_origin": {"relay-reservation", "authenticated-control-peer", "unknown"},
        "strategy": NAT_RELAY_LIFECYCLE_STRATEGIES,
    }
    for name, allowed in field_allowlists.items():
        item = attrs.get(name)
        if isinstance(item, str) and item in allowed:
            value[name] = item
    for name in ("candidates", "strategy_index", "candidate_sequence", "attempts",
                 "relay_addresses_advertised", "relay_reservations_confirmed",
                 "relay_endpoints_policy_accepted"):
        item = attrs.get(name)
        if isinstance(item, int) and not isinstance(item, bool):
            value[name] = max(0, min(1024, item))
    return value


def field(value: Any, name: str, default: Any = None) -> Any:
    if isinstance(value, dict):
        if name in value:
            return value[name]
        folded = name.casefold()
        for key, item in value.items():
            if str(key).casefold() == folded:
                return item
    return default


def bounded_deadline_remaining_seconds(value: Any, *, now: datetime | None = None) -> int | None:
    """Reduce an IPC UTC deadline to a bounded integer without retaining it."""
    if not isinstance(value, str) or not value or len(value) > 64:
        return None
    try:
        deadline = datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        return None
    if deadline.tzinfo is None:
        return None
    current = now or datetime.now(timezone.utc)
    if current.tzinfo is None:
        return None
    return max(-5400, min(5400, int((deadline - current).total_seconds())))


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
        ("candidate-unavailable", ("no eligible public candidate", "no eligible candidate",
                                    "public candidate is unavailable")),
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


def classify_ssh_stderr(stderr: bytes) -> str:
    """Reduce OpenSSH stderr to a bounded reason code without retaining its text."""
    text = stderr.decode("utf-8", errors="replace").casefold()
    categories = (
        ("host-key-rejected", ("host key verification failed", "remote host identification has changed")),
        ("authentication-rejected", ("permission denied", "no supported authentication methods available")),
        ("connection-timeout", ("connection timed out", "operation timed out")),
        ("connection-refused", ("connection refused",)),
        ("connection-reset", ("connection reset", "connection closed", "broken pipe", "lost connection")),
        ("no-route", ("no route to host", "network is unreachable")),
        ("name-resolution", ("could not resolve hostname", "name or service not known", "temporary failure in name resolution")),
        ("remote-command-rejected", ("command not found", "exec request failed", "subsystem request failed")),
    )
    for code, needles in categories:
        if any(needle in text for needle in needles):
            return code
    return "unknown"


def validate_git_origin_url(value: str) -> str:
    """Accept credential-free HTTPS or SSH origins suitable for the remote builder."""
    if not value or any(ord(character) < 0x20 for character in value) or any(ch.isspace() for ch in value):
        raise HarnessError("Git origin is empty or malformed", "git_origin_invalid")
    if value.startswith(("https://", "http://", "ssh://")):
        parsed = urlsplit(value)
        if (parsed.scheme not in {"https", "ssh"} or not parsed.hostname or not parsed.path
                or parsed.password is not None or parsed.query or parsed.fragment):
            raise HarnessError("Git origin must use credential-free HTTPS or SSH", "git_origin_invalid")
        return value
    if "://" in value:
        raise HarnessError("Git origin must use credential-free HTTPS or SSH", "git_origin_invalid")
    if re.fullmatch(r"(?:[A-Za-z0-9._-]+@)?[A-Za-z0-9.-]+:[A-Za-z0-9._/-]+", value):
        return value
    raise HarnessError("Git origin must use credential-free HTTPS or SSH", "git_origin_invalid")


def local_git_origin(repository: Path) -> str:
    result = subprocess.run(["git", "-C", str(repository), "remote", "get-url", "origin"],
                            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                            timeout=10, check=False)
    if result.returncode != 0:
        raise HarnessError("local Git origin is unavailable", "git_origin_missing")
    try:
        origin = result.stdout.decode("utf-8").strip()
    except UnicodeDecodeError as exc:
        raise HarnessError("local Git origin is not valid UTF-8", "git_origin_invalid") from exc
    return validate_git_origin_url(origin)


def remote_git_build_script(origin: str, fetch_ref: str, checkpoint: str, run_id: str) -> str:
    origin = validate_git_origin_url(origin)
    if not re.fullmatch(r"refs/(?:heads|tags)/[A-Za-z0-9._/-]+", fetch_ref) or ".." in fetch_ref.split("/"):
        raise HarnessError("remote build ref is outside the branch/tag allowlist", "remote_git_ref_invalid")
    if not re.fullmatch(r"[0-9a-f]{40}", checkpoint):
        raise HarnessError("remote build checkpoint must be a full Git commit SHA", "remote_git_sha_invalid")
    if not re.fullmatch(r"[A-Za-z0-9_-]{12,64}", run_id):
        raise HarnessError("remote research run identifier is invalid", "remote_run_id_invalid")

    return "\n".join((
        "set -eu",
        "umask 077",
        "origin=" + shlex.quote(origin),
        "fetch_ref=" + shlex.quote(fetch_ref),
        "checkpoint=" + shlex.quote(checkpoint),
        "run_id=" + shlex.quote(run_id),
        "marker_value=prnl-connectivity-research-v1",
        "fail() { printf 'PRNL_ERROR_CODE=%s\\n' \"$1\"; exit 70; }",
        "remote_user=$(id -un)",
        "[ \"$remote_user\" = prnl-research ] || fail remote_user_mismatch",
        "command -v git >/dev/null 2>&1 || fail remote_git_unavailable",
        "command -v go >/dev/null 2>&1 || fail remote_go_unavailable",
        "home=$(getent passwd \"$remote_user\" | awk -F: 'NR == 1 {print $6}')",
        "case \"$home\" in /home/*) ;; *) fail remote_home_invalid ;; esac",
        "research_root=$home/" + WAN_RESEARCH_ROOT_NAME,
        "repo=$research_root/repository",
        "builds=$research_root/builds",
        "runs=$research_root/runs",
        "go_tmp=$research_root/go-tmp",
        "run_root=$runs/$run_id",
        "marker=$research_root/.prnl-research-root",
        "if [ -e \"$research_root\" ]; then",
        "  [ -f \"$marker\" ] && [ \"$(cat \"$marker\")\" = \"$marker_value\" ] || fail research_root_conflict",
        "else",
        "  mkdir -m 700 \"$research_root\" || fail research_root_create_failed",
        "  printf '%s\\n' \"$marker_value\" > \"$marker\"",
        "  chmod 600 \"$marker\"",
        "fi",
        "printf 'PRNL_RESEARCH_ROOT=%s\\n' \"$research_root\"",
        "mkdir -m 700 \"$run_root\" || fail remote_run_conflict",
        "mkdir -m 700 \"$run_root/config\"",
        "printf 'PRNL_RUN_ROOT=%s\\n' \"$run_root\"",
        "for directory in \"$repo\" \"$builds\" \"$go_tmp\"; do mkdir -p \"$directory\"; chmod 700 \"$directory\"; done",
        "if [ ! -d \"$repo/.git\" ]; then",
        "  if [ -n \"$(find \"$repo\" -mindepth 1 -maxdepth 1 -print -quit)\" ]; then fail remote_repo_conflict; fi",
        "  git -C \"$repo\" init -q >\"$run_root/git-init.out\" 2>\"$run_root/git-init.err\" || fail remote_git_init_failed",
        "fi",
        "if git -C \"$repo\" remote get-url origin >\"$run_root/origin.out\" 2>\"$run_root/origin.err\"; then",
        "  existing_origin=$(cat \"$run_root/origin.out\")",
        "  [ \"$existing_origin\" = \"$origin\" ] || fail remote_git_origin_mismatch",
        "else",
        "  git -C \"$repo\" remote add origin \"$origin\" >\"$run_root/remote-add.out\" 2>\"$run_root/remote-add.err\" || fail remote_git_origin_add_failed",
        "fi",
        "go_version=$(go version | awk '{print $3}')",
        "gocache=$(go env GOCACHE)",
        "gomodcache=$(go env GOMODCACHE)",
        "[ -n \"$gocache\" ] && [ -n \"$gomodcache\" ] || fail remote_go_cache_unavailable",
        "mkdir -p \"$gocache\" \"$gomodcache\"",
        "case \"$gocache\" in /tmp|/tmp/*|/run/user/*) fail remote_build_cache_ephemeral ;; esac",
        "case \"$gomodcache\" in /tmp|/tmp/*|/run/user/*) fail remote_module_cache_ephemeral ;; esac",
        "for cache_path in \"$gocache\" \"$gomodcache\"; do cache_type=$(stat -f -c %T \"$cache_path\" 2>/dev/null) || fail remote_cache_filesystem_unknown; [ \"$cache_type\" != tmpfs ] || fail remote_cache_filesystem_ephemeral; done",
        "mem_kib=$(awk '/MemAvailable:/ {print $2}' /proc/meminfo)",
        "[ \"$mem_kib\" -ge 1048576 ] || fail remote_memory_low",
        "check_disk() { free_kib=$(df -Pk \"$1\" | awk 'NR == 2 {print $4}'); [ \"$free_kib\" -ge 5242880 ]; }",
        "check_disk \"$research_root\" || fail remote_disk_low",
        "check_disk \"$gocache\" || fail remote_cache_disk_low",
        "check_disk \"$gomodcache\" || fail remote_cache_disk_low",
        "git -C \"$repo\" fetch --no-tags origin \"$fetch_ref\" >\"$run_root/fetch.out\" 2>\"$run_root/fetch.err\" || fail remote_git_fetch_failed",
        "fetched_commit=$(git -C \"$repo\" rev-parse --verify 'FETCH_HEAD^{commit}' 2>/dev/null) || fail remote_git_ref_missing",
        "git -C \"$repo\" cat-file -e \"$checkpoint^{commit}\" 2>/dev/null || fail remote_git_checkpoint_missing",
        "git -C \"$repo\" merge-base --is-ancestor \"$checkpoint\" \"$fetched_commit\" || fail remote_git_checkpoint_not_in_ref",
        "worktree_status=$(git -C \"$repo\" status --porcelain --untracked-files=all) || fail remote_git_status_failed",
        "[ -z \"$worktree_status\" ] || fail remote_git_worktree_dirty",
        "git -C \"$repo\" checkout --detach --quiet \"$checkpoint\" >\"$run_root/checkout.out\" 2>\"$run_root/checkout.err\" || fail remote_git_checkout_failed",
        "head=$(git -C \"$repo\" rev-parse HEAD)",
        "[ \"$head\" = \"$checkpoint\" ] || fail remote_git_checkout_mismatch",
        "worktree_status=$(git -C \"$repo\" status --porcelain --untracked-files=all) || fail remote_git_status_failed",
        "[ -z \"$worktree_status\" ] || fail remote_git_worktree_dirty",
        "cd \"$repo\"",
        "build_dir=$builds/$checkpoint",
        "mkdir -p \"$build_dir\"; chmod 700 \"$build_dir\"",
        "binary=$build_dir/pornaul",
        "build_action=REUSED",
        "build_cache_reused=false",
        "module_cache_reused=false",
        "if [ -n \"$(find \"$gocache\" -mindepth 1 -maxdepth 1 -print -quit)\" ]; then build_cache_reused=true; fi",
        "if [ -n \"$(find \"$gomodcache\" -mindepth 1 -maxdepth 1 -print -quit)\" ]; then module_cache_reused=true; fi",
        "if [ ! -f \"$binary\" ]; then",
        "  [ ! -e \"$binary\" ] || fail remote_binary_path_conflict",
        "  build_action=BUILT",
        "  temp_binary=$build_dir/pornaul.partial.$$",
        "  if ! env CGO_ENABLED=0 GOFLAGS= GOTOOLCHAIN=local GOMAXPROCS=1 GOMEMLIMIT=384MiB GOCACHE=\"$gocache\" GOMODCACHE=\"$gomodcache\" GOTMPDIR=\"$go_tmp\" go build -trimpath -p 1 -o \"$temp_binary\" ./cmd/pornaul >\"$run_root/build.out\" 2>\"$run_root/build.err\"; then fail remote_build_failed; fi",
        "  [ -f \"$temp_binary\" ] || fail remote_build_output_missing",
        "  mv \"$temp_binary\" \"$binary\"",
        "  chmod 700 \"$binary\"",
        "fi",
        "build_info=$(go version -m \"$binary\" 2>/dev/null) || fail remote_build_info_unavailable",
        "revision=$(printf '%s\\n' \"$build_info\" | sed -n 's/^[[:space:]]*build[[:space:]]vcs.revision=//p' | tail -n 1)",
        "modified=$(printf '%s\\n' \"$build_info\" | sed -n 's/^[[:space:]]*build[[:space:]]vcs.modified=//p' | tail -n 1)",
        "[ \"$revision\" = \"$checkpoint\" ] || fail remote_build_revision_mismatch",
        "[ \"$modified\" = false ] || fail remote_build_modified",
        "binary_sha=$(sha256sum \"$binary\" | awk '{print $1}')",
        "printf 'PRNL_BUILD_ACTION=%s\\n' \"$build_action\"",
        "printf 'PRNL_CHECKPOINT=%s\\n' \"$checkpoint\"",
        "printf 'PRNL_VCS_MODIFIED=%s\\n' \"$modified\"",
        "printf 'PRNL_BINARY_SHA256=%s\\n' \"$binary_sha\"",
        "printf 'PRNL_GO_VERSION=%s\\n' \"$go_version\"",
        "printf 'PRNL_MEM_AVAILABLE_KIB=%s\\n' \"$mem_kib\"",
        "printf 'PRNL_BUILD_CACHE_REUSED=%s\\n' \"$build_cache_reused\"",
        "printf 'PRNL_MODULE_CACHE_REUSED=%s\\n' \"$module_cache_reused\"",
        "printf 'PRNL_BINARY_PATH=%s\\n' \"$binary\"",
    ))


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
    if not isinstance(value, dict) or not 1 <= len(value) <= 6:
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
        observer_ips = normalized.get("observer_ips")
        if observer_ips is not None:
            if (not isinstance(observer_ips, list) or len(observer_ips) != 8
                    or any(not isinstance(raw, str) for raw in observer_ips)):
                raise HarnessError("isolated observer address set is invalid", "lab_namespace_map_invalid")
            parsed_observers = []
            for raw in observer_ips:
                try:
                    address = ipaddress.ip_address(raw)
                except ValueError:
                    raise HarnessError("isolated observer address is invalid", "lab_namespace_map_invalid")
                if address.version != 4 or address not in allowed_ix:
                    raise HarnessError("isolated observer address is outside the lab IX", "lab_namespace_map_invalid")
                parsed_observers.append(str(address))
            if (len(set(parsed_observers)) != 8
                    or [ipaddress.ip_address(raw).packed[3] for raw in parsed_observers] != list(range(10, 18))
                    or parsed_observers[0] != normalized.get("observer_ip")):
                raise HarnessError("isolated observer address set does not match its base", "lab_namespace_map_invalid")
            normalized["observer_ips"] = parsed_observers
        if (normalized.get("observer_ip") is None) != (normalized.get("expected_mapped_ip") is None):
            raise HarnessError("local observer mapping facts are incomplete", "lab_namespace_map_invalid")
        if any(key in normalized for key in ("nat_control_pid", "nat_inside_ip", "nat_public_ip")):
            router_pid = normalized.get("nat_control_pid")
            if not isinstance(router_pid, int) or router_pid < 2:
                raise HarnessError("stable mapping controller namespace is invalid", "lab_namespace_map_invalid")
            for name in ("nat_inside_ip", "nat_public_ip"):
                raw = normalized.get(name)
                try:
                    address = ipaddress.ip_address(raw)
                except (ValueError, TypeError):
                    raise HarnessError("stable mapping controller address is invalid", "lab_namespace_map_invalid")
                allowed = allowed_lan if name == "nat_inside_ip" else allowed_ix
                if address.version != 4 or address not in allowed:
                    raise HarnessError("stable mapping controller address is outside the lab", "lab_namespace_map_invalid")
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
    artifact_dir = (Path(__file__).resolve().parents[1] / "lab" / "artifacts").resolve()
    requested = Path(binary).expanduser()
    if requested.is_symlink():
        raise HarnessError("Core NAT experiments reject symlinked laboratory binaries", "lab_binary_required")
    resolved = requested.resolve(strict=False)
    if (resolved.parent != artifact_dir
            or not (resolved.name == "pornaul-lab" or resolved.name.startswith("pornaul-lab-"))
            or not resolved.is_file() or resolved.stat().st_uid != os.geteuid()
            or not os.access(resolved, os.X_OK)):
        raise HarnessError("Core NAT experiments require lab/artifacts/pornaul-lab", "lab_binary_required")
    try:
        completed = subprocess.run([str(resolved), "--help"], stdin=subprocess.DEVNULL,
                                   stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                   timeout=5, check=False)
    except (OSError, subprocess.SubprocessError) as exc:
        raise HarnessError("laboratory Core build could not be identified", "lab_binary_invalid") from exc
    if completed.returncode != 0 or b"Pornaul laboratory build only" not in completed.stdout:
        raise HarnessError("selected Core binary lacks the compile-time laboratory interface", "lab_binary_invalid")


def verify_standard_binary(binary: Path, expected_revision: str) -> None:
    """Verify an exact, unmodified standard Linux Core build for isolated lab use."""
    requested = Path(binary).expanduser()
    if requested.is_symlink():
        raise HarnessError("standard Core experiments reject symlinked binaries", "standard_binary_invalid")
    try:
        resolved = requested.resolve(strict=True)
        info = resolved.stat()
    except OSError as exc:
        raise HarnessError("standard Core binary is unavailable", "standard_binary_invalid") from exc
    artifact_dir = (Path(__file__).resolve().parents[1] / "lab" / "artifacts").resolve()
    if (not resolved.is_file() or info.st_uid != os.geteuid() or not os.access(resolved, os.X_OK)
            or resolved.parent == artifact_dir or resolved.name == "pornaul-lab"
            or resolved.name.startswith("pornaul-lab-")):
        raise HarnessError("selected path is not an owned standard Core executable", "standard_binary_invalid")
    if not re.fullmatch(r"[0-9a-fA-F]{40}", expected_revision):
        raise HarnessError("standard Core validation requires a full source revision", "standard_revision_invalid")
    try:
        help_result = subprocess.run([str(resolved), "--help"], stdin=subprocess.DEVNULL,
                                     stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                     timeout=5, check=False)
        build_result = subprocess.run(["go", "version", "-m", str(resolved)], stdin=subprocess.DEVNULL,
                                      stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                      timeout=10, check=False)
    except (OSError, subprocess.SubprocessError) as exc:
        raise HarnessError("standard Core build metadata could not be checked", "standard_binary_invalid") from exc
    if (help_result.returncode != 0 or b"Pornaul laboratory build only" in help_result.stdout
            or b"-lab-local-stun-provider" in help_result.stdout
            or b"-external-stun-provider" not in help_result.stdout):
        raise HarnessError("binary does not expose the standard Core CLI surface", "standard_binary_invalid")
    if build_result.returncode != 0 or b"pornaul_lab" in build_result.stdout:
        raise HarnessError("standard Core build tags could not be verified", "standard_binary_invalid")
    metadata = build_result.stdout.decode("utf-8", errors="replace").splitlines()
    revision = next((line.split("=", 1)[1] for line in metadata if line.strip().startswith("build\tvcs.revision=")), "")
    modified = next((line.split("=", 1)[1] for line in metadata if line.strip().startswith("build\tvcs.modified=")), "")
    if revision.lower() != expected_revision.lower() or modified != "false":
        raise HarnessError("standard Core revision or source cleanliness does not match the requested checkpoint",
                           "standard_revision_mismatch")


def verify_core_experiment_binary(binary: Path, expected_revision: str, *,
                                  lab_only_required: bool = False) -> None:
    """Accept an exact lab build or standard build, as the scenario requires."""
    name = Path(binary).name
    is_lab_binary = name == "pornaul-lab" or name.startswith("pornaul-lab-")
    if is_lab_binary:
        verify_lab_binary(binary)
        return
    if lab_only_required:
        raise HarnessError("this scenario requires compile-time laboratory Core interfaces",
                           "lab_binary_required")
    verify_standard_binary(binary, expected_revision)


def validate_lab_operation(core_mode: str, binary_name: str, args: list[str],
                           profile: dict[str, Any] | None) -> None:
    if core_mode != "lab":
        return
    if args[:1] == ["stun"] and args[1:2] == ["external"]:
        # LAB Core tests intentionally use the standard production binary.
        # Namespace and observer allowlisting, not the executable filename,
        # prevent this diagnostic request from reaching an external provider.
        del binary_name
        observer_ip = profile.get("observer_ip") if profile else None
        mapped_ip = profile.get("expected_mapped_ip") if profile else None
        try:
            observer = ipaddress.ip_address(observer_ip)
            mapped = ipaddress.ip_address(mapped_ip)
        except (TypeError, ValueError):
            observer = mapped = None
        valid_local_observer = (
            observer is not None and mapped is not None
            and observer.version == 4 and mapped.version == 4
            and observer in ipaddress.ip_network("8.8.8.0/24")
            and mapped in ipaddress.ip_network("8.8.8.0/24")
            and observer != mapped
        )
        if args != ["stun", "external"] or not valid_local_observer:
            raise HarnessError("External STUN is blocked unless the isolated local observer is configured",
                               "lab_operation_blocked")
    elif args[:1] == ["stun"] and args[1:2] not in (["status"],):
        raise HarnessError("unrecognized STUN operation is blocked by the laboratory guard",
                           "lab_operation_blocked")


def validate_token_file(path: Path, expected_prefix: str) -> dict[str, Any]:
    raw = path.read_bytes()
    # The production CLI applies InvitationTextMaxBytes before stripping the
    # exported terminal LF, so the complete file (including that LF) must fit.
    if not raw or len(raw) > MAX_INVITE_BYTES:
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


def verify_standard_binary_revision(binary: Path, expected_revision: str) -> dict[str, str]:
    if not re.fullmatch(r"[0-9a-f]{40}", expected_revision):
        raise HarnessError("expected binary revision must be a full Git SHA", "binary_revision_invalid")
    result = subprocess.run(["go", "version", "-m", str(binary)], stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=10, check=False)
    if result.returncode != 0:
        raise HarnessError("Go build metadata is unavailable for the WAN binary", "binary_metadata_unavailable")
    metadata: dict[str, str] = {}
    for line in result.stdout.decode("utf-8", errors="replace").splitlines():
        match = re.match(r"\s*build\s+vcs\.(revision|modified)=(\S+)", line)
        if match:
            metadata[match.group(1)] = match.group(2)
    if metadata.get("revision") != expected_revision or metadata.get("modified") != "false":
        raise HarnessError("WAN binary is not a clean build of the requested checkpoint",
                           "binary_checkpoint_mismatch")
    return metadata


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


def _decode_session_uri_payload(token: str) -> dict[str, Any]:
    payload = token.rsplit("/", 1)[-1]
    padding = "=" * ((4 - len(payload) % 4) % 4)
    value = json.loads(base64.urlsafe_b64decode(payload + padding))
    if not isinstance(value, dict):
        raise HarnessError("signed invitation payload is not an object", "invite_payload_invalid")
    return value


def token_candidate_summary(path: Path) -> dict[str, Any]:
    """Decode Invite candidates/coordinator count without returning addresses or Peer IDs."""
    token = path.read_bytes().rstrip(b"\n").decode("ascii")
    document = _decode_session_uri_payload(token)
    ice_candidate_count = 0
    prediction_candidate_count = 0
    prediction_models: list[str] = []
    webrtc_direct_candidate_count = 0
    if document.get("type") in {"invite-v5", "accept-v5"}:
        outer = document
        wrapped_key = "core_invite_uri" if outer.get("type") == "invite-v5" else "core_accept_uri"
        wrapped = outer.get(wrapped_key)
        if not isinstance(wrapped, str):
            raise HarnessError("v5 message omitted its signed core envelope", "invite_payload_invalid")
        document = _decode_session_uri_payload(wrapped)
        ice = outer.get("ice", {})
        candidates = ice.get("candidates", []) if isinstance(ice, dict) else []
        ice_candidate_count = min(16, len(candidates)) if isinstance(candidates, list) else 0
    elif document.get("type") in {"invite-v6", "accept-v6", "invite-v6-lab", "accept-v6-lab",
                                   "invite-v6.1", "accept-v6.1"}:
        outer = document
        is_invite = str(outer.get("type", "")).startswith("invite-")
        wrapped_key = "core_invite_v5_uri" if is_invite else "core_accept_v5_uri"
        wrapped = outer.get(wrapped_key)
        if not isinstance(wrapped, str):
            raise HarnessError("v6 message omitted its signed core envelope", "invite_payload_invalid")
        v5_document = _decode_session_uri_payload(wrapped)
        ice = v5_document.get("ice", {})
        candidates = ice.get("candidates", []) if isinstance(ice, dict) else []
        ice_candidate_count = min(16, len(candidates)) if isinstance(candidates, list) else 0
        predictions = outer.get("predictions", [])
        if not isinstance(predictions, list):
            predictions = []
        prediction = outer.get("prediction")
        if isinstance(prediction, dict):
            predictions = [prediction]
        prediction_models_allowed = {"n_plus_1", "evm", "psm", "variable_increment",
                                     "adaptive_statistical", "combined"}
        prediction_candidate_count = min(4, len(predictions))
        for item in predictions[:4]:
            if not isinstance(item, dict):
                continue
            model = item.get("model")
            if model in prediction_models_allowed:
                prediction_models.append(model)
        profile = outer.get("connectivity_profile", {})
        if isinstance(profile, dict):
            web_candidates = profile.get("webrtc_direct_candidates", [])
            webrtc_direct_candidate_count = min(4, len(web_candidates)) if isinstance(web_candidates, list) else 0
        core_key = "core_invite_uri" if is_invite else "core_accept_uri"
        core_uri = v5_document.get(core_key)
        if not isinstance(core_uri, str):
            raise HarnessError("v5 message omitted its signed v4 core envelope", "invite_payload_invalid")
        document = _decode_session_uri_payload(core_uri)
    state = field(document, "state", {})
    candidates = field(state, "candidates", []) or []
    coordinators = field(document, "coordinators", []) or []
    counts: dict[str, dict[str, int]] = {"source": {}, "transport": {}, "family": {}}
    for candidate in candidates:
        for group, name in (("source", "source"), ("transport", "transport"), ("family", "family")):
            value = str(field(candidate, name, "unknown"))
            counts[group][value] = counts[group].get(value, 0) + 1
    return {"candidate_count": len(candidates), "coordinator_count": len(coordinators),
            "ice_candidate_count": ice_candidate_count,
            "prediction_candidate_count": prediction_candidate_count,
            "prediction_models": prediction_models,
            "webrtc_direct_candidate_count": webrtc_direct_candidate_count,
            "candidate_sources": counts["source"],
            "candidate_transports": counts["transport"], "candidate_families": counts["family"]}


def empty_v7_candidate_summary() -> dict[str, Any]:
    """Represent compact-v7 metadata as unavailable without re-parsing its signed wire format."""
    return {"candidate_count": None, "coordinator_count": None, "ice_candidate_count": None,
            "prediction_candidate_count": None, "prediction_models": None,
            "webrtc_direct_candidate_count": None, "candidate_sources": None,
            "candidate_transports": None, "candidate_families": None}


def candidate_summary_for_protocol(path: Path, protocol: str) -> dict[str, Any]:
    """Keep compact-v7 candidate metadata unknown without parsing its signed wire format."""
    if protocol == "v7":
        return empty_v7_candidate_summary()
    return token_candidate_summary(path)


def signed_v7_relay_candidate_count(create_result: dict[str, Any]) -> int | None:
    """Read the Core-reported count from the exact signed snapshot, never parse v7 wire data."""
    session = field(field(create_result, "data", {}), "session", {}) or {}
    value = field(session, "signed_invite_relay_candidate_count")
    if isinstance(value, bool) or not isinstance(value, int) or not 0 <= value <= 16:
        return None
    return value


def bounded_prediction_models(summary: dict[str, Any]) -> list[str] | None:
    """Keep unavailable compact-v7 model metadata unknown in generic result records."""
    models = summary.get("prediction_models")
    return models[:4] if isinstance(models, list) else None


def token_candidate_port_evidence(path: Path) -> list[dict[str, Any]]:
    """Return bounded, non-authoritative UDP port metadata for isolated packet correlation only."""
    if path.is_symlink() or not path.is_file() or path.stat().st_size > 1024 * 1024:
        raise HarnessError("candidate evidence input is unavailable or oversized", "candidate_evidence_input_invalid")
    token = path.read_bytes().rstrip(b"\n").decode("ascii")
    document = _decode_session_uri_payload(token)
    ice_candidates: list[Any] = []
    predictions: list[Any] = []
    if document.get("type") in {"invite-v5", "accept-v5"}:
        outer = document
        wrapped_key = "core_invite_uri" if outer.get("type") == "invite-v5" else "core_accept_uri"
        wrapped = outer.get(wrapped_key)
        if not isinstance(wrapped, str):
            raise HarnessError("v5 message omitted its signed core envelope", "invite_payload_invalid")
        document = _decode_session_uri_payload(wrapped)
        ice = outer.get("ice", {})
        values = ice.get("candidates", []) if isinstance(ice, dict) else []
        ice_candidates = values[:16] if isinstance(values, list) else []
            # v5 has no signed predicted-candidate extension.
    elif document.get("type") in {"invite-v6", "accept-v6", "invite-v6-lab", "accept-v6-lab",
                                   "invite-v6.1", "accept-v6.1"}:
        outer = document
        is_invite = str(outer.get("type", "")).startswith("invite-")
        wrapped_key = "core_invite_v5_uri" if is_invite else "core_accept_v5_uri"
        wrapped = outer.get(wrapped_key)
        if not isinstance(wrapped, str):
            raise HarnessError("v6 message omitted its signed core envelope", "invite_payload_invalid")
        v5_document = _decode_session_uri_payload(wrapped)
        ice = v5_document.get("ice", {})
        values = ice.get("candidates", []) if isinstance(ice, dict) else []
        ice_candidates = values[:16] if isinstance(values, list) else []
        outer_predictions = outer.get("predictions", [])
        if not isinstance(outer_predictions, list):
            outer_predictions = []
        outer_prediction = outer.get("prediction")
        if isinstance(outer_prediction, dict):
            outer_predictions = [outer_prediction]
        prediction_models_allowed = {"n_plus_1", "evm", "psm", "variable_increment",
                                     "adaptive_statistical", "combined"}
        predictions = [item for item in outer_predictions[:4]
                       if isinstance(item, dict) and item.get("model") in prediction_models_allowed]
        core_key = "core_invite_uri" if is_invite else "core_accept_uri"
        core_uri = v5_document.get(core_key)
        if not isinstance(core_uri, str):
            raise HarnessError("v5 message omitted its signed v4 core envelope", "invite_payload_invalid")
        document = _decode_session_uri_payload(core_uri)

    evidence: list[dict[str, Any]] = []
    state = field(document, "state", {})
    candidates = field(state, "candidates", []) or []
    if not isinstance(candidates, list):
        candidates = []
    for candidate in candidates[:32]:
        if not isinstance(candidate, dict):
            continue
        if str(field(candidate, "transport", "")).casefold() != "quic-v1":
            continue
        address = str(field(candidate, "multiaddr", ""))
        match = re.search(r"/udp/([0-9]{1,5})(?:/|$)", address)
        if not match:
            continue
        port = int(match.group(1))
        if not 1 <= port <= 65535:
            continue
        source = str(field(candidate, "source", "other")).casefold()
        if source not in {"stun", "identify", "peer-assisted", "distributed-stun",
                          "authenticated-history", "listener", "autonat", "port-mapping"}:
            source = "other"
        evidence.append({"kind": "core", "source": source, "port": port})

    for value in ice_candidates:
        if not isinstance(value, str):
            continue
        parts = value.split()
        if (len(parts) < 8 or not parts[0] or len(parts[0]) > 64
                or parts[2].casefold() != "udp" or parts[6].casefold() != "typ"):
            continue
        try:
            port = int(parts[5])
        except ValueError:
            continue
        if not 1 <= port <= 65535:
            continue
        candidate_type = parts[7].casefold()
        if candidate_type not in {"host", "srflx", "prflx", "relay"}:
            candidate_type = "other"
        evidence.append({"kind": "ice", "source": f"ice-{candidate_type}", "port": port})

    for prediction in predictions:
        parts = str(prediction.get("candidate", "")).split()
        model = str(prediction.get("model", ""))
        try:
            port = int(parts[5])
        except (IndexError, ValueError):
            port = 0
        if (model in {"n_plus_1", "evm", "psm", "variable_increment",
                      "adaptive_statistical", "combined"} and len(parts) >= 8
                and parts[2].casefold() == "udp" and parts[6].casefold() == "typ"
                and parts[7].casefold() == "srflx" and 1 <= port <= 65535):
            evidence.append({"kind": "predicted", "source": f"predicted-{model}", "port": port})

    unique: list[dict[str, Any]] = []
    seen: set[tuple[str, str, int]] = set()
    for item in evidence:
        key = (item["kind"], item["source"], item["port"])
        if key in seen:
            continue
        seen.add(key)
        unique.append(item)
        if len(unique) >= 32:
            break
    return unique


def write_candidate_correlation_sidecar(run_root: Path, direction: str,
                                        invite_path: Path, accept_path: Path) -> None:
    configured = os.environ.get("PRNL_LAB_CANDIDATE_EVIDENCE_PATH", "")
    if not configured:
        return
    root = run_root.resolve(strict=True)
    target = Path(configured)
    expected = root / "candidate-evidence.json"
    if (target != expected or root.is_symlink() or not root.is_dir()
            or root.stat().st_uid != os.geteuid() or root.stat().st_mode & 0o077
            or target.is_symlink()):
        raise HarnessError("candidate correlation sidecar path failed ownership checks",
                           "candidate_evidence_path_invalid")
    invite_side, accept_side = ("a", "b") if direction == "a-to-b" else ("b", "a")
    candidates: dict[str, list[dict[str, Any]]] = {"a": [], "b": []}
    if target.exists():
        info = target.lstat()
        if (not stat.S_ISREG(info.st_mode) or info.st_uid != os.geteuid()
                or info.st_mode & 0o777 != 0o600 or info.st_size > 4096):
            raise HarnessError("existing candidate correlation sidecar failed ownership checks",
                               "candidate_evidence_path_invalid")
        try:
            prior = json.loads(target.read_text(encoding="ascii"))
        except (OSError, UnicodeError, json.JSONDecodeError) as exc:
            raise HarnessError("existing candidate correlation sidecar is invalid",
                               "candidate_evidence_input_invalid") from exc
        if (not isinstance(prior, dict) or set(prior) != {"schema", "candidates"}
                or prior.get("schema") != "prnl-lab-candidate-ports-v1"
                or not isinstance(prior.get("candidates"), dict)
                or set(prior["candidates"]) != {"a", "b"}):
            raise HarnessError("existing candidate correlation sidecar has an invalid schema",
                               "candidate_evidence_input_invalid")
        for side in ("a", "b"):
            items = prior["candidates"][side]
            if not isinstance(items, list) or len(items) > 32:
                raise HarnessError("existing candidate correlation sidecar exceeded its bounds",
                                   "candidate_evidence_input_invalid")
            for item in items:
                if (not isinstance(item, dict) or set(item) != {"kind", "source", "port"}
                        or item.get("kind") not in {"core", "ice", "predicted"}
                        or not isinstance(item.get("source"), str)
                        or not re.fullmatch(r"[a-z0-9_-]{1,32}", item["source"])
                        or not isinstance(item.get("port"), int)
                        or not 1 <= item["port"] <= 65535):
                    raise HarnessError("existing candidate correlation sidecar contains invalid evidence",
                                       "candidate_evidence_input_invalid")
                candidates[side].append(item)
    incoming = {invite_side: token_candidate_port_evidence(invite_path),
                accept_side: token_candidate_port_evidence(accept_path)}
    for side in ("a", "b"):
        seen = {(item["kind"], item["source"], item["port"]) for item in candidates[side]}
        for item in incoming[side]:
            key = (item["kind"], item["source"], item["port"])
            if key not in seen and len(candidates[side]) < 32:
                candidates[side].append(item)
                seen.add(key)
    value = {"schema": "prnl-lab-candidate-ports-v1", "candidates": candidates}
    encoded = json.dumps(value, separators=(",", ":")).encode("ascii")
    if len(encoded) > 4096:
        raise HarnessError("candidate correlation sidecar exceeded its size bound",
                           "candidate_evidence_oversized")
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL
    if hasattr(os, "O_NOFOLLOW"):
        flags |= os.O_NOFOLLOW
    temporary = root / f".candidate-evidence-{secrets.token_hex(8)}.tmp"
    descriptor = os.open(temporary, flags, 0o600)
    try:
        remaining = memoryview(encoded)
        while remaining:
            remaining = remaining[os.write(descriptor, remaining):]
    finally:
        os.close(descriptor)
    try:
        os.replace(temporary, target)
    finally:
        temporary.unlink(missing_ok=True)


def has_control_capability(snapshot: dict[str, Any], remote: str, capability: str) -> bool:
    for item in field(snapshot, "PeerRecords", []) or []:
        if field(item, "peer_id", "") != remote:
            continue
        capabilities = field(item, "capabilities", []) or []
        return capability in capabilities
    return False


def has_control_role(snapshot: dict[str, Any], remote: str, role: str) -> bool:
    """Confirm a role from the expected peer's authenticated Control record."""
    for item in field(snapshot, "PeerRecords", []) or []:
        if field(item, "peer_id", "") != remote:
            continue
        roles = field(item, "roles", []) or []
        return role in roles
    return False


def sanitized_reachability(snapshot: dict[str, Any]) -> dict[str, str]:
    """Keep only coarse AutoNAT states; never retain addresses or peer identifiers."""
    allowed = {"unknown", "private", "public", "unavailable", "error", "disabled"}
    result = {}
    for target, source in (("global", "Reachability"), ("ipv4", "IPv4Reachability"),
                           ("ipv6", "IPv6Reachability")):
        value = str(field(snapshot, source, "unknown")).casefold()
        result[target] = value if value in allowed else "unknown"
    return result


def private_autonat_observation(snapshot: dict[str, Any], *, now: datetime | None = None) -> dict[str, Any]:
    """Validate the Core's fresh AutoNAT-v1 global private observation without retaining addresses."""
    state = str(field(snapshot, "Reachability", "unknown")).casefold()
    source = str(field(snapshot, "ReachabilitySource", "unknown")).casefold()
    checked = field(snapshot, "ReachabilityChecked", None)
    checked_at: datetime | None = None
    if isinstance(checked, str) and checked and len(checked) <= 64:
        try:
            checked_at = datetime.fromisoformat(checked.replace("Z", "+00:00"))
        except ValueError:
            checked_at = None
    current = now or datetime.now(timezone.utc)
    age: float | None = None
    if (checked_at is not None and checked_at.tzinfo is not None
            and current.tzinfo is not None):
        age = (current - checked_at).total_seconds()
    fresh = age is not None and -60 <= age <= AUTONAT_REACHABILITY_FRESHNESS_SECONDS
    return {
        "state": state if state in {"unknown", "private", "public", "disabled", "error"} else "unknown",
        "source": source if source in {"autonat-v1", "stale", "none"} else "unknown",
        "checked_age_seconds": max(0, min(AUTONAT_REACHABILITY_FRESHNESS_SECONDS, round(age)))
        if age is not None else None,
        "fresh": bool(fresh),
        "confirmed_private": state == "private" and source == "autonat-v1" and bool(fresh),
    }


def wait_private_relay_prerequisites(h: "ResearchHarness", profile: str, remote: str,
                                     initial_snapshot: dict[str, Any],
                                     timeout: float = PRIVATE_AUTONAT_WAIT_SECONDS
                                     ) -> tuple[dict[str, Any] | None, dict[str, Any]]:
    """Wait for real private AutoNAT plus a live Direct Control Relay role; never inject state."""
    started = time.monotonic()
    deadline = started + max(0.0, min(PRIVATE_AUTONAT_WAIT_SECONDS, timeout))
    snapshot = initial_snapshot
    polls = 0
    first_private_ms: int | None = None
    first_reservation_ms: int | None = None
    last_observation: dict[str, Any] = {"state": "unknown", "source": "unknown",
                                        "checked_age_seconds": None, "fresh": False,
                                        "confirmed_private": False}
    last_connected = False
    last_direct = False
    last_role = False
    last_reservations = 0
    while True:
        elapsed_ms = max(0, round((time.monotonic() - started) * 1000))
        polls += 1
        last_observation = private_autonat_observation(snapshot)
        last_connected = is_connected(snapshot, remote)
        paths = active_paths(snapshot, remote)
        last_direct = any(path["connection_type"].casefold() == "direct" for path in paths)
        last_role = has_control_role(snapshot, remote, "relay")
        last_reservations = relay_reservation_count(snapshot)
        if last_observation["confirmed_private"] and first_private_ms is None:
            first_private_ms = elapsed_ms
        if last_reservations > 0 and first_reservation_ms is None:
            first_reservation_ms = elapsed_ms
        if (last_observation["confirmed_private"] and last_connected and last_direct and last_role):
            if first_reservation_ms is None:
                reservation_order = "no-reservation-observed-yet"
            elif first_reservation_ms < (first_private_ms or 0):
                reservation_order = "reservation-observed-before-private"
            else:
                reservation_order = "same-poll-order-unknown"
            return snapshot, {
                "status": "PASS", "reachability_state": "private", "reachability_source": "autonat-v1",
                "reachability_fresh": True, "reachability_age_seconds": last_observation["checked_age_seconds"],
                "authenticated_control_relay_role": True, "connected_to_helper": True,
                "helper_path": "direct", "reservation_count_at_private_observation": last_reservations,
                "reservation_order": reservation_order, "private_observed_after_ms": first_private_ms,
                "reservation_first_observed_after_ms": first_reservation_ms,
                "poll_count": min(128, polls), "bounded_wait_seconds": min(45, round(timeout)),
                "raw_addresses_and_peer_ids_redacted": True,
            }
        if time.monotonic() >= deadline:
            break
        time.sleep(min(PRIVATE_AUTONAT_POLL_INTERVAL_SECONDS, max(0.0, deadline - time.monotonic())))
        snapshot = field(h.cli(profile, ["status"], timeout=5), "data", {}) or {}
    return None, {
        "status": "UNKNOWN", "reachability_state": last_observation["state"],
        "reachability_source": last_observation["source"], "reachability_fresh": last_observation["fresh"],
        "reachability_age_seconds": last_observation["checked_age_seconds"],
        "authenticated_control_relay_role": last_role, "connected_to_helper": last_connected,
        "helper_path": "direct" if last_direct else "unknown",
        "reservation_count_at_last_observation": last_reservations,
        "private_observed_after_ms": first_private_ms,
        "reservation_first_observed_after_ms": first_reservation_ms,
        "poll_count": min(128, polls), "bounded_wait_seconds": min(45, round(timeout)),
        "reason": ("private-observation-missing" if not last_observation["confirmed_private"] else
                   "direct-helper-path-missing" if not last_direct else
                   "authenticated-relay-role-missing" if not last_role else "helper-connection-missing"),
        "raw_addresses_and_peer_ids_redacted": True,
    }


def sanitized_relay_service(snapshot: dict[str, Any]) -> dict[str, Any]:
    """Summarize only the local relay server state and bounded counters."""
    relay = field(snapshot, "relay", {}) or {}
    allowed_status = {"disabled", "active · unverified", "active · reservation verified",
                      "draining · existing circuits retained"}
    status = str(field(relay, "servicestatus", "unknown"))
    if status not in allowed_status:
        status = "unknown"
    def count(name: str, maximum: int) -> int | None:
        value = field(relay, name, None)
        if not isinstance(value, int) or isinstance(value, bool):
            return None
        return max(0, min(maximum, value))
    return {"service_status": status, "served_reservations": count("reservations", 4096),
            "active_circuits": count("circuits", 128)}


def event_kinds(h: ResearchHarness, profile: str) -> set[str]:
    response = h.cli(profile, ["events", "200"], timeout=8)
    values = field(response, "data", []) or []
    return {str(field(item, "kind", "")) for item in values if isinstance(item, dict)}


def v4_coordinator_grant_observation(h: ResearchHarness, initiator: str,
                                    responder: str) -> dict[str, Any]:
    """Read only sanitized grant-related event kinds after a failed v4 session."""
    try:
        initiator_events = event_kinds(h, initiator)
        responder_events = event_kinds(h, responder)
    except HarnessError:
        return {"observation": "UNAVAILABLE"}
    authorized = "interactive-v4-coordinator-grant-authorized" in initiator_events
    authorization_failed = "interactive-v4-coordinator-attempt-failed" in initiator_events
    received = "interactive-v4-coordinator-grant-received" in responder_events
    wait_failed = "interactive-v4-coordinator-wait-failed" in responder_events
    if authorized and received:
        result = "AUTHORIZED_AND_RECEIVED"
    elif authorized:
        result = "AUTHORIZED_RECEIPT_NOT_OBSERVED"
    elif authorization_failed:
        result = "AUTHORIZATION_ATTEMPT_FAILED"
    elif wait_failed:
        result = "RESPONDER_WAIT_FAILED"
    else:
        result = "NO_GRANT_EVENT_OBSERVED"
    return {
        "observation": "CAPTURED",
        "result": result,
        "initiator_authorized": authorized,
        "initiator_authorization_failed": authorization_failed,
        "responder_grant_received": received,
        "responder_wait_failed": wait_failed,
        "event_kinds_only": True,
        "peer_ids_and_event_payloads_redacted": True,
    }


def v7_coordinator_grant_observation(h: ResearchHarness, initiator: str,
                                     responder: str, session_id: str) -> dict[str, Any]:
    """Observe grant events correlated to the one active v7 session.

    Recent event streams are bounded and may include unrelated activity. Match
    the local session ID in memory, but never include it or event payloads in
    the structured result.
    """
    try:
        initiator_response = h.cli(initiator, ["events", "200"], timeout=8)
        responder_response = h.cli(responder, ["events", "200"], timeout=8)
    except HarnessError:
        return {"observation": "UNAVAILABLE", "result": "UNAVAILABLE",
                "session_correlated": True, "event_payloads_retained": False}

    def matching_kinds(response: Any) -> set[str]:
        values = field(response, "data", []) or []
        matched: set[str] = set()
        for item in values:
            if not isinstance(item, dict):
                continue
            session = field(item, "interactive_session", {}) or {}
            if field(session, "id", "") == session_id:
                kind = str(field(item, "kind", ""))
                if kind in {
                    "interactive-v4-coordinator-grant-authorized",
                    "interactive-v4-coordinator-attempt-failed",
                    "interactive-v4-coordinator-grant-received",
                    "interactive-v4-coordinator-wait-failed",
                }:
                    matched.add(kind)
        return matched

    try:
        inviter_events = matching_kinds(initiator_response)
        responder_events = matching_kinds(responder_response)
    except (TypeError, ValueError):
        return {"observation": "UNAVAILABLE", "result": "UNAVAILABLE",
                "session_correlated": True, "event_payloads_retained": False}
    authorized = "interactive-v4-coordinator-grant-authorized" in inviter_events
    authorization_failed = "interactive-v4-coordinator-attempt-failed" in inviter_events
    received = "interactive-v4-coordinator-grant-received" in responder_events
    wait_failed = "interactive-v4-coordinator-wait-failed" in responder_events
    if authorized and received:
        result = "AUTHORIZED_AND_RECEIVED"
    elif authorized:
        result = "AUTHORIZED_RECEIPT_NOT_OBSERVED"
    elif received:
        result = "GRANT_RECEIVED_AUTHORIZATION_NOT_OBSERVED"
    elif authorization_failed:
        result = "AUTHORIZATION_ATTEMPT_FAILED"
    elif wait_failed:
        result = "RESPONDER_WAIT_FAILED"
    else:
        result = "NO_GRANT_EVENT_OBSERVED"
    return {
        "observation": "CAPTURED",
        "result": result,
        "initiator_authorized": authorized,
        "initiator_authorization_failed": authorization_failed,
        "responder_grant_received": received,
        "responder_wait_failed": wait_failed,
        "session_correlated": True,
        "event_payloads_retained": False,
        "event_kinds_only": True,
    }


def wait_control_capability(h: ResearchHarness, profile: str, remote: str, capability: str,
                            timeout: float = 15.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    snapshot: dict[str, Any] = {}
    while time.monotonic() < deadline:
        snapshot = field(h.cli(profile, ["status"], timeout=4), "data", {})
        if is_connected(snapshot, remote) and has_control_capability(snapshot, remote, capability):
            return snapshot
        time.sleep(0.25)
    raise HarnessError("peer did not publish the required authenticated Control capability",
                       "control_capability_timeout")


def wait_pcp_gateway_state(h: ResearchHarness, profile: str, *, supported: bool,
                           timeout: float = 12.0) -> dict[str, Any]:
    """Wait for the Core's actual PCP mapping outcome without sleeping blindly."""
    deadline = time.monotonic() + timeout
    last: dict[str, Any] = {}
    while time.monotonic() < deadline:
        snapshot = field(h.cli(profile, ["status"], timeout=4), "data", {})
        state = field(snapshot, "PortMapping", {}) or {}
        mappings = field(state, "Mappings", []) or []
        capabilities = field(state, "protocol_capabilities", []) or []
        pcp = next((item for item in capabilities if str(field(item, "Protocol", "")).casefold() == "pcp"), {})
        active_pcp = [item for item in mappings
                      if str(field(item, "Protocol", "")).casefold() == "pcp"
                      and str(field(item, "Internal", "")).casefold().endswith("/udp")]
        last = {"protocol": str(field(state, "Protocol", "unknown"))[:16],
                "active_mappings": max(0, min(8, int(field(state, "ActiveMappings", 0) or 0))),
                "active_pcp_udp_mappings": min(8, len(active_pcp)),
                "pcp_capability": str(field(pcp, "Status", "not-reported"))[:24]}
        if supported and last["protocol"].casefold() == "pcp" and active_pcp:
            return last
        if not supported and last["pcp_capability"].casefold() == "unavailable" and not mappings:
            return last
        time.sleep(0.2)
    raise HarnessError("Core did not reach the expected isolated PCP gateway state",
                       "pcp_gateway_state_timeout", last)


def _pcp_gateway_participant_sides(mode: str, gateway_side: str) -> frozenset[str]:
    if mode not in {"supported", "unsupported"} or gateway_side not in {"a", "b", "both"}:
        raise HarnessError("PCP gateway mode or side is outside the laboratory allowlist",
                           "pcp_fixture_side_invalid")
    return frozenset({"a", "b"} if gateway_side == "both" else {gateway_side})


class HarnessError(RuntimeError):
    def __init__(self, message: str, code: str = "harness_error", diagnostic: dict[str, Any] | None = None,
                 operation: str = "") -> None:
        super().__init__(message)
        self.code = code
        self.diagnostic = diagnostic
        self.operation = operation
        self.partial_output: bytes = b""


def v6_prediction_failure_diagnostic(response: dict[str, Any]) -> dict[str, Any]:
    """Keep only bounded scalar predictor evidence from a failed lab v6 IPC call."""
    data = field(response, "data", {})
    prediction = field(data, "prediction", {})
    if not isinstance(prediction, dict):
        prediction = {}
    allowed_models = {"none", "n_plus_1", "evm", "psm"}
    result = {
        "model": str(field(prediction, "model", "unknown"))[:16],
        "status": str(field(prediction, "status", "unknown"))[:32],
    }
    if result["model"] not in allowed_models:
        result["model"] = "unknown"
    for name in ("sample_count", "signed_host_candidate_count", "signed_srflx_candidate_count",
                 "shared_socket_port_match_count", "ipv4_shared_socket_match_count"):
        value = field(prediction, name, 0)
        result[name] = max(0, min(64, value)) if isinstance(value, int) and not isinstance(value, bool) else 0
    error = field(response, "_safe_error", {})
    if isinstance(error, dict):
        result["error_category"] = str(field(error, "category", "unknown"))[:32]
    return {"prediction": result}


class ResearchHarness:
    def __init__(self, executable: Path, config_root: Path, results: Path, *,
                 create_config: bool = True, payload_root: Path | None = None,
                 core_launcher: Path | None = None, core_mode: str = "local",
                 run_id: str | None = None, tcp_only: bool = False) -> None:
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
        self.tcp_only = tcp_only
        self.lab_v5_check_barrier_dir: Path | None = None
        self.lab_predictive_method = "none"
        self.lab_predictive_side = "both"
        self.lab_predictive_seed = 0
        self._lab_observed_candidate_ports: dict[str, int] = {}
        self.required_transports = ("tcp",) if tcp_only else ("tcp", "quic")
        self.lab_namespace_map = load_lab_namespace_map(self.env) if core_mode == "lab" else {}
        self.processes: dict[str, subprocess.Popen[bytes]] = {}
        self.logs: list[Any] = []
        self.nat_recording_profiles: set[str] = set()
        self.nat_recording_enabled = False

    def start_nat_recording(self, profile: str, started: float) -> dict[str, Any]:
        """Start the Core's bounded recorder; do not inspect raw event payloads here."""
        try:
            response = self.cli(profile, ["nat", "record", "start"], timeout=10)
            status = field(response, "data", {}) or {}
            enabled = field(status, "enabled", False) is True
            if enabled:
                self.nat_recording_profiles.add(profile)
            return {"status": "PASS" if enabled else "INCONCLUSIVE", "enabled": enabled,
                    "event_count": max(0, min(1024, int(field(status, "event_count", 0) or 0))),
                    "dropped_events": max(0, min(1_000_000, int(field(status, "dropped_events", 0) or 0)))}
        except HarnessError as exc:
            return {"status": "INCONCLUSIVE", "enabled": False, "reason_code": exc.code}

    def external_stun_summary(self, profile: str) -> dict[str, Any]:
        """Read bounded counters only; never export provider or endpoint values."""
        try:
            response = self.cli(profile, ["stun", "status"], timeout=10)
            data = field(response, "data", {}) or {}
            external = field(data, "external", {}) or {}
            observations = field(external, "Observations", []) or []
            requests = field(external, "Requests", 0)
            if not isinstance(observations, list) or not isinstance(requests, int) or isinstance(requests, bool):
                raise HarnessError("External STUN status returned an invalid bounded shape",
                                   "external_stun_status_invalid")
            last_result = str(field(external, "LastResult", "unknown")).casefold()
            if last_result not in {"", "idle", "running", "failed", "cancelled", "observed-unverified"}:
                last_result = "unknown"
            return {"status": "CAPTURED", "request_count": max(0, min(1_000_000, requests)),
                    "fresh_observation_count": min(8, len(observations)), "last_result": last_result,
                    "raw_providers_and_endpoints_retained": False}
        except HarnessError as exc:
            return {"status": "INCONCLUSIVE", "reason_code": exc.code,
                    "raw_providers_and_endpoints_retained": False}

    def nat_prediction_observation_summary(self, profile: str) -> dict[str, Any]:
        """Count current external-STUN evidence by shared UDP socket without exporting endpoints."""
        try:
            snapshot = field(self.cli(profile, ["nat-profile"], timeout=10), "data", {}) or {}
            family = field(snapshot, "IPv4", {}) or {}
            transports = field(family, "Mapping", []) or []
            udp = next((item for item in transports
                        if str(field(item, "Transport", "")).casefold() == "udp"), None)
            samples = field(udp, "recent_samples", []) if isinstance(udp, dict) else []
            if not isinstance(samples, list):
                raise HarnessError("NAT profile returned an invalid observation list",
                                   "nat_profile_observations_invalid")
            groups: dict[tuple[str, int, int], list[dict[str, Any]]] = {}
            for item in samples[:128]:
                if (not isinstance(item, dict) or str(field(item, "Source", "")).casefold() != "external-stun"
                        or field(item, "Current", False) is not True):
                    continue
                socket_id = str(field(item, "socket_id", ""))[:32]
                socket_generation = field(item, "socket_generation", 0)
                local_port = field(item, "local_port", 0)
                if (not socket_id or not isinstance(socket_generation, int) or isinstance(socket_generation, bool)
                        or not isinstance(local_port, int) or isinstance(local_port, bool)):
                    continue
                groups.setdefault((socket_id, socket_generation, local_port), []).append(item)
            best: list[dict[str, Any]] = max(groups.values(), key=len, default=[])
            destinations = {str(field(item, "destination", "")).rsplit(":", 1)[0] for item in best
                            if field(item, "destination", "")}
            mapped = {str(field(item, "mapped_endpoint", "")) for item in best
                      if field(item, "mapped_endpoint", "")}
            mapped_addresses = {endpoint.rsplit(":", 1)[0] for endpoint in mapped}
            return {"status": "CAPTURED", "current_external_stun_samples": min(128, sum(map(len, groups.values()))),
                    "max_same_socket_sample_count": min(8, len(best)),
                    "distinct_destination_address_count": min(8, len(destinations)),
                    "distinct_mapped_address_count": min(8, len(mapped_addresses)),
                    "distinct_mapped_endpoint_count": min(8, len(mapped)),
                    "socket_generation_group_count": min(8, len(groups)),
                    "raw_socket_ids_and_endpoints_retained": False}
        except HarnessError as exc:
            return {"status": "INCONCLUSIVE", "reason_code": exc.code,
                    "raw_socket_ids_and_endpoints_retained": False}

    def stop_and_summarize_nat_recording(self, profile: str, started: float) -> dict[str, Any] | None:
        """Export and analyze one task-owned recorder bundle, returning allowlisted aggregates only."""
        if profile not in self.nat_recording_profiles:
            return None
        self.nat_recording_profiles.discard(profile)
        result: dict[str, Any] = {"status": "INCONCLUSIVE", "reason": "recording_export_not_completed"}
        try:
            stopped = self.cli(profile, ["nat", "record", "stop"], timeout=10)
            stop_data = field(stopped, "data", {}) or {}
            bundle = self.config_root.parent / f"nat-inspector-{profile}.zip"
            if bundle.exists() or bundle.is_symlink():
                raise HarnessError("task-owned NAT Inspector export path already exists", "nat_bundle_path_exists")
            exported = self.cli(profile, ["nat", "export", str(bundle)], timeout=20)
            export_data = field(exported, "data", {}) or {}
            if not bundle.is_file() or bundle.is_symlink() or bundle.stat().st_size > 4 * 1024 * 1024:
                raise HarnessError("NAT Inspector export is absent or exceeds its 4 MiB bound", "nat_bundle_invalid")
            completed = subprocess.run([str(self.executable), "nat", "analyze", str(bundle), "--json"],
                                       env=self.env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                       stderr=subprocess.PIPE, timeout=15, check=False)
            if completed.returncode != 0 or len(completed.stdout) > 1024 * 1024:
                raise HarnessError("the production NAT Inspector analyzer rejected the task-owned bundle",
                                   "nat_bundle_analysis_failed")
            analysis = json.loads(completed.stdout.decode("utf-8"))
            if not isinstance(analysis, dict):
                raise HarnessError("NAT Inspector analyzer returned a non-object result", "nat_bundle_analysis_invalid")
            # Consume only Core-produced, already-sanitized Inspector events.
            # This is not an Invite parser and never reads invitation values.
            lifecycle_events: list[dict[str, Any]] = []
            try:
                with zipfile.ZipFile(bundle) as archive:
                    event_blob = archive.read("events.jsonl")
                if len(event_blob) > 512 * 1024:
                    raise HarnessError("sanitized NAT event file exceeds its recorder bound", "nat_events_oversized")
                for line in event_blob.splitlines()[:1024]:
                    event = json.loads(line)
                    value = sanitize_nat_relay_lifecycle_event(event)
                    if value is None:
                        continue
                    lifecycle_events.append(value)
                    if len(lifecycle_events) >= 64:
                        break
            except (KeyError, OSError, ValueError, zipfile.BadZipFile):
                lifecycle_events = []
            def bounded_map(value: Any, allowed: set[str], maximum: int = 1024) -> dict[str, int]:
                if not isinstance(value, dict):
                    return {}
                return {str(key): max(0, min(maximum, int(count))) for key, count in value.items()
                        if key in allowed and isinstance(count, int) and not isinstance(count, bool)}
            components_allowed = {"core", "planner", "predictor", "candidate", "invite", "recovery",
                                  "transport", "session", "coordination", "relay", "ice", "network"}
            outcomes_allowed = {"started", "completed", "succeeded", "failed", "skipped", "unknown",
                                "available", "unavailable", "selected", "rejected", "authenticated"}
            strategy_allowed = {"interactive-ice", "interactive-direct", "interactive-webrtc-direct",
                                "interactive-coordination", "interactive-direct-retry", "interactive-relay",
                                "recovery-direct", "recovery-refresh", "recovery-direct-retry",
                                "recovery-coordination", "ice", "direct", "webrtc-direct",
                                "coordination", "direct-retry", "relay"}
            model_allowed = {"n_plus_1", "evm", "psm", "variable_increment", "adaptive_statistical",
                             "combined", "combined_portfolio"}
            paths_allowed = {"direct", "relayed", "direct + relayed", "unknown"}
            transports_allowed = {"quic", "quic-v1", "tcp", "wss", "libp2p-wss", "webrtc", "unknown"}
            def enum_values(items: Any, allowed: set[str]) -> list[str]:
                if not isinstance(items, list):
                    return []
                return sorted({item for item in items if isinstance(item, str) and item in allowed})[:8]
            sessions = []
            raw_sessions = analysis.get("sessions", [])
            if isinstance(raw_sessions, list):
                for session in raw_sessions[:16]:
                    if not isinstance(session, dict):
                        continue
                    sessions.append({
                        "event_count": max(0, min(1024, int(session.get("event_count", 0) or 0))),
                        "first_boundary": str(session.get("first_observed_boundary", "unknown"))[:64],
                        "last_boundary": str(session.get("last_observed_boundary", "unknown"))[:64],
                        "last_confirmed_boundary": str(session.get("last_confirmed_boundary", "unknown"))[:64],
                        "proof_state": str(session.get("last_proof_state", "unknown"))[:32],
                        "authorization_state": str(session.get("last_authorization_state", "unknown"))[:32],
                        "directions": enum_values(session.get("connection_directions"), {"inbound", "outbound", "unknown"}),
                        "dial_initiators": enum_values(session.get("dial_initiators"), {"local", "remote", "unknown"}),
                        "paths": enum_values(session.get("paths"), paths_allowed),
                        "transports": enum_values(session.get("transports"), transports_allowed),
                    })
            strategies = []
            raw_strategies = analysis.get("strategies", [])
            if isinstance(raw_strategies, list):
                for strategy in raw_strategies[:16]:
                    if not isinstance(strategy, dict) or strategy.get("name") not in strategy_allowed:
                        continue
                    strategies.append({key: max(0, min(1024, int(strategy.get(source, 0) or 0)))
                                       for key, source in (("scheduled", "scheduled_events"),
                                                           ("started", "started_events"),
                                                           ("finished", "finished_events"),
                                                           ("skipped", "skipped_events"))} |
                                       {"name": strategy["name"],
                                        "skip_reasons": bounded_map(strategy.get("skip_reasons"), {
                                            "missing-candidate", "capability-disabled", "insufficient-evidence",
                                            "relay-unavailable", "attempt-budget-exhausted", "unknown"})})
            predictors = []
            raw_predictors = analysis.get("predictors", [])
            if isinstance(raw_predictors, list):
                for predictor in raw_predictors[:8]:
                    if isinstance(predictor, dict) and predictor.get("model") in model_allowed:
                        model = "combined" if predictor["model"] == "combined_portfolio" else predictor["model"]
                        predictors.append({"model": model,
                                           "evaluated": max(0, min(1024, int(predictor.get("evaluated_events", 0) or 0))),
                                           "generated": max(0, min(1024, int(predictor.get("generated_candidates", 0) or 0))),
                                           "reasons": bounded_map(predictor.get("reason_counts"), {
                                               "insufficient-evidence", "unknown", "attempt-budget-exhausted",
                                               "mapping-address-varied", "allocation-sequence-not-unit-step",
                                               "allocation-sequence-not-monotonic", "allocation-gaps-not-identifiable",
                                               "increment-pattern-not-repeated", "increment-out-of-range",
                                               "allocation-rate-unavailable", "allocation-rate-unstable",
                                               "allocation-rate-out-of-range", "observation-window-invalid",
                                               "prediction-out-of-range", "model-consensus-unavailable",
                                               "random-source-unavailable"})})
            relay_capabilities = []
            raw_capabilities = analysis.get("capabilities", [])
            if isinstance(raw_capabilities, list):
                for capability in raw_capabilities[:16]:
                    if not isinstance(capability, dict) or capability.get("name") != "relay-v2":
                        continue
                    relay_capabilities.append({
                        "name": "relay-v2",
                        **{key: max(0, min(1024, int(capability.get(source, 0) or 0)))
                           for key, source in (("local_profile_snapshots", "local_profile_snapshots"),
                                               ("local_advertised_snapshots", "local_advertised_snapshots"),
                                               ("local_enabled_snapshots", "local_enabled_snapshots"),
                                               ("local_available_snapshots", "local_available_snapshots"),
                                               ("remote_profile_snapshots", "remote_profile_snapshots"),
                                               ("remote_advertised_snapshots", "remote_advertised_snapshots"),
                                               ("remote_enabled_snapshots", "remote_enabled_snapshots"),
                                               ("remote_available_snapshots", "remote_available_snapshots"),
                                               ("scheduled_stages", "scheduled_stages"),
                                               ("started_stages", "started_stages"),
                                               ("attempts", "attempts"),
                                               ("authenticated_paths", "authenticated_paths"))
                           if isinstance(capability.get(source, 0), int)
                           and not isinstance(capability.get(source, 0), bool)}})
            result = {
                "status": "PASS" if int(analysis.get("schema_version", 0) or 0) == 1 else "INCONCLUSIVE",
                "schema_version": max(0, min(16, int(analysis.get("schema_version", 0) or 0))),
                "event_count": max(0, min(1024, int(analysis.get("event_count", 0) or 0))),
                "session_count": max(0, min(64, int(analysis.get("session_count", 0) or 0))),
                "dropped_events": max(0, min(1_000_000, int(analysis.get("dropped_events", 0) or 0))),
                "exported_event_count": max(0, min(1024, int(export_data.get("event_count", 0) or 0))),
                "recording_stop_event_count": max(0, min(1024, int(stop_data.get("event_count", 0) or 0))),
                "components": bounded_map(analysis.get("components"), components_allowed),
                "outcomes": bounded_map(analysis.get("outcomes"), outcomes_allowed),
                "strategies": strategies, "predictors": predictors, "sessions": sessions,
                "relay_capabilities": relay_capabilities,
                "relay_lifecycle_events": lifecycle_events,
                "diagnostic_gaps": enum_values(analysis.get("diagnostic_gaps"), {
                    "no diagnostic events were recorded",
                    "one or more events were dropped at the configured resource bound",
                    "some event outcomes remain unknown",
                    "planner and predictor traces report recorded execution boundaries only; absence of an event is not evidence that a mechanism was eligible, attempted, rejected, or causally selected",
                }),
                "raw_bundle_retained_only_in_task_run_directory": True,
            }
        except (HarnessError, OSError, subprocess.SubprocessError, UnicodeDecodeError, json.JSONDecodeError,
                TypeError, ValueError, AttributeError) as exc:
            result = {"status": "INCONCLUSIVE", "reason": str(exc.code) if isinstance(exc, HarnessError)
                      else type(exc).__name__, "raw_values_retained": False}
        return result

    def lab_observer(self, profile: str) -> dict[str, Any] | None:
        item = self.lab_namespace_map.get(profile)
        return item if item and (item.get("observer_ip") or item.get("observer_ips")) else None

    def expected_external_stun_mode(self, profile: str) -> str:
        """Return the policy applied by the isolated namespace launcher."""
        observer = self.lab_observer(profile)
        if observer is None:
            return "disabled"
        if profile.startswith("v7-"):
            # Match the production v7 Auto fallback while the launcher confines
            # requests to this profile's task-owned observer only.
            return "auto"
        # The bounded multi-port fixture needs Auto mode for the production
        # predictive probe path. The launcher replaces the requested Manual
        # mode and injects only the task-local observers from the protected map.
        return "auto" if observer.get("observer_ports") is not None else "manual"

    def needs_pre_invite_observer_probe(self, profile: str) -> bool:
        """Multi-port v6 evidence is gathered by the ordinary Invite lifecycle."""
        observer = self.lab_observer(profile)
        return (observer is not None and observer.get("observer_ports") is None
                and observer.get("observer_ips") is None)

    def lab_namespace_action(self, profile: str, action: str,
                             candidate_port: int | None = None, *,
                             peer_profile: str | None = None,
                             peer_candidate_port: int | None = None) -> dict[str, Any]:
        """Apply one fixed warm-Recovery control inside a mapped task namespace."""
        if action == "meter-observed-peer-flow":
            item = self.lab_namespace_map.get(profile)
            peer = self.lab_namespace_map.get(peer_profile or "")
            if (self.core_mode != "lab"
                    or self.env.get("PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION") != "1"
                    or not isinstance(item, dict) or not isinstance(peer, dict)
                    or peer_profile == profile
                    or not isinstance(candidate_port, int) or not 1 <= candidate_port <= 65535
                    or not isinstance(peer_candidate_port, int) or not 1 <= peer_candidate_port <= 65535
                    or item.get("nat_inside_ip") != item.get("listen_ip")
                    or item.get("nat_public_ip") != item.get("expected_mapped_ip")
                    or not isinstance(peer.get("expected_mapped_ip"), str)
                    or item.get("nat_control_pid") == peer.get("nat_control_pid")):
                raise HarnessError("peer-flow counters are outside the isolated stable-mapping fixture",
                                   "lab_namespace_action_rejected")
            router_pid = item.get("nat_control_pid")
            if (not isinstance(router_pid, int) or router_pid < 2
                    or not Path(f"/proc/{router_pid}/ns/net").exists()):
                raise HarnessError("task-owned NAT controller namespace is unavailable",
                                   "lab_namespace_unavailable")
            local_ip = item["nat_inside_ip"]
            peer_ip = peer["expected_mapped_ip"]
            try:
                local_address = ipaddress.ip_address(local_ip)
                peer_address = ipaddress.ip_address(peer_ip)
            except ValueError as exc:
                raise HarnessError("peer-flow counter endpoints are invalid",
                                   "lab_namespace_map_invalid") from exc
            if (local_address not in ipaddress.ip_network("10.64.0.0/16")
                    or peer_address not in ipaddress.ip_network("8.8.8.0/24")):
                raise HarnessError("peer-flow counter endpoints are outside the lab IX",
                                   "lab_namespace_action_rejected")
            prefix = ["nsenter", f"--net=/proc/{router_pid}/ns/net", "--"]
            try:
                forward = subprocess.run([*prefix, "nft", "-a", "list", "chain", "inet",
                                          "prnl_lab_filter", "forward"],
                                         stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                         stderr=subprocess.DEVNULL, timeout=4, check=False)
                postrouting = subprocess.run([*prefix, "nft", "-a", "list", "chain", "ip",
                                              "prnl_lab_ice_stable", "postrouting"],
                                             stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                             stderr=subprocess.DEVNULL, timeout=4, check=False)
            except (OSError, subprocess.TimeoutExpired) as exc:
                raise HarnessError("peer-flow counter chains could not be inspected",
                                   "lab_namespace_policy_unavailable") from exc
            if forward.returncode != 0 or postrouting.returncode != 0:
                raise HarnessError("peer-flow counter chains are unavailable",
                                   "lab_namespace_policy_unavailable")
            try:
                forward_text = forward.stdout.decode("ascii")
                postrouting_text = postrouting.stdout.decode("ascii")
            except UnicodeDecodeError as exc:
                raise HarnessError("peer-flow counter chain output was invalid",
                                   "lab_namespace_policy_unverified") from exc
            allow_handle = None
            for line in forward_text.splitlines():
                if 'iifname "lan0" oifname "wan0" accept' in line:
                    match = re.search(r"\bhandle ([0-9]+)\b", line)
                    if match:
                        allow_handle = match.group(1)
                        break
            if allow_handle is None:
                raise HarnessError("peer-flow meter could not locate the existing outbound filter rule",
                                   "lab_namespace_policy_unverified")
            snat_handle = None
            for line in postrouting_text.splitlines():
                if (f"ip saddr {local_ip}" in line and f"udp sport {candidate_port}" in line
                        and f"snat to {item['nat_public_ip']}:{candidate_port}" in line):
                    match = re.search(r"\bhandle ([0-9]+)\b", line)
                    if match:
                        snat_handle = match.group(1)
                        break
            if snat_handle is None:
                raise HarnessError("peer-flow meter could not locate the observed egress mapping",
                                   "lab_namespace_policy_unverified")
            # Insert counter-only rules immediately before the already-existing
            # allow and SNAT rules. Neither rule has a verdict or opens a path.
            commands = (
                [*prefix, "nft", "insert", "rule", "inet", "prnl_lab_filter", "forward",
                 "position", allow_handle, "iifname", "lan0", "oifname", "wan0", "ip", "saddr", local_ip,
                 "ip", "daddr", peer_ip, "meta", "l4proto", "udp", "udp", "sport", str(candidate_port),
                 "udp", "dport", str(peer_candidate_port), "counter", "comment", "prnl-v5-peer-forward-observer"],
                [*prefix, "nft", "insert", "rule", "ip", "prnl_lab_ice_stable", "postrouting",
                 "position", snat_handle, "oifname", "wan0", "ip", "saddr", local_ip, "ip", "daddr", peer_ip,
                 "ip", "protocol", "udp", "udp", "sport", str(candidate_port), "udp", "dport",
                 str(peer_candidate_port), "counter", "comment", "prnl-v5-peer-postrouting-observer"],
            )
            try:
                installed = [subprocess.run(command, stdin=subprocess.DEVNULL,
                                            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                            timeout=4, check=False) for command in commands]
            except (OSError, subprocess.TimeoutExpired) as exc:
                raise HarnessError("peer-flow counters could not be installed",
                                   "lab_namespace_policy_unavailable") from exc
            if any(result.returncode != 0 for result in installed):
                raise HarnessError("peer-flow counters could not be installed",
                                   "lab_namespace_policy_unavailable")
            verified_forward = subprocess.run(
                [*prefix, "nft", "list", "chain", "inet", "prnl_lab_filter", "forward"],
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                timeout=4, check=False)
            verified_postrouting = subprocess.run(
                [*prefix, "nft", "list", "chain", "ip", "prnl_lab_ice_stable", "postrouting"],
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                timeout=4, check=False)
            if (verified_forward.returncode != 0 or verified_postrouting.returncode != 0
                    or b"prnl-v5-peer-forward-observer" not in verified_forward.stdout
                    or b"prnl-v5-peer-postrouting-observer" not in verified_postrouting.stdout):
                raise HarnessError("peer-flow counter installation could not be verified",
                                   "lab_namespace_policy_unverified")
            return {"status": "PASS", "forward_counter_only": True,
                    "pre_snat_counter_only": True,
                    "existing_policy_unchanged": True,
                    "candidate_values_redacted": True}
        if action == "preserve-observed-udp-mapping":
            item = self.lab_namespace_map.get(profile)
            if (self.core_mode != "lab"
                    or self.env.get("PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION") != "1"
                    or not isinstance(item, dict)
                    or not isinstance(candidate_port, int)
                    or not 1 <= candidate_port <= 65535
                    or item.get("nat_inside_ip") != item.get("listen_ip")
                    or item.get("nat_public_ip") != item.get("expected_mapped_ip")):
                raise HarnessError("observed UDP mapping action is outside the isolated fixture",
                                   "lab_namespace_action_rejected")
            router_pid = item.get("nat_control_pid")
            if (not isinstance(router_pid, int) or router_pid < 2
                    or not Path(f"/proc/{router_pid}/ns/net").exists()):
                raise HarnessError("task-owned NAT controller namespace is unavailable",
                                   "lab_namespace_unavailable")
            rule = stable_udp_egress_rule(item["nat_inside_ip"], item["nat_public_ip"], candidate_port)
            prefix = ["nsenter", f"--net=/proc/{router_pid}/ns/net", "--"]
            try:
                completed = subprocess.run([*prefix, "nft", "-f", "-"], input=rule.encode("ascii"),
                                           stdout=subprocess.PIPE,
                                           stderr=subprocess.DEVNULL, timeout=4, check=False)
            except (OSError, subprocess.TimeoutExpired) as exc:
                raise HarnessError("task-owned source-port mapping rule could not be installed",
                                   "lab_namespace_policy_unavailable") from exc
            if completed.returncode != 0:
                raise HarnessError("task-owned source-port mapping rule could not be installed",
                                   "lab_namespace_policy_unavailable")
            inspected = subprocess.run([*prefix, "nft", "list", "table", "ip", "prnl_lab_ice_stable"],
                                       stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                       stderr=subprocess.DEVNULL, timeout=4, check=False)
            filtering = subprocess.run([*prefix, "nft", "list", "chain", "inet",
                                        "prnl_lab_filter", "forward"],
                                       stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                       stderr=subprocess.DEVNULL, timeout=4, check=False)
            try:
                table_text = inspected.stdout.decode("ascii")
                filter_text = filtering.stdout.decode("ascii")
            except UnicodeDecodeError as exc:
                raise HarnessError("task-owned NAT rule inspection was invalid",
                                   "lab_namespace_policy_unverified") from exc
            rule_valid = (inspected.returncode == 0 and table_text.count("snat to") == 1
                          and 'oifname "wan0"' in table_text
                          and f'ip saddr {item["nat_inside_ip"]}' in table_text
                          and f"udp sport {candidate_port}" in table_text
                          and f"snat to {item['nat_public_ip']}:{candidate_port}" in table_text
                          and "dport" not in table_text and "prerouting" not in table_text
                          and "dnat" not in table_text)
            filter_valid = (filtering.returncode == 0 and "policy drop" in filter_text
                            and "ct state established,related accept" in filter_text
                            and 'iifname "lan0" oifname "wan0" accept' in filter_text
                            and 'iifname "wan0"' not in filter_text)
            if not rule_valid or not filter_valid:
                raise HarnessError("task-owned source-port mapping or stateful filter failed verification",
                                   "lab_namespace_policy_unverified")
            return {"status": "PASS", "control": "observed_listener_outbound_mapping_installed",
                    "egress_only": True, "inbound_mapping": False, "stateful_filtering_preserved": True}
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

    def cli(self, profile: str, args: list[str], timeout: float = 30.0, allow_error: bool = False,
            *, token_input: str | None = None) -> dict[str, Any]:
        operation = safe_cli_operation(args)
        validate_lab_operation(self.core_mode, self.executable.name, args, self.lab_namespace_map.get(profile))
        if token_input is not None:
            if args != ["connect", "--input", "-"]:
                raise HarnessError("stdin token input is limited to the ordinary connect command",
                                   "cli_token_input_invalid")
            try:
                encoded_token = token_input.encode("ascii")
            except UnicodeEncodeError as exc:
                raise HarnessError("connect token input is not ASCII", "cli_token_input_invalid") from exc
            if not encoded_token or len(encoded_token) > MAX_V7_MESSAGE_BYTES or any(
                    byte in b" \t\r\n" for byte in encoded_token):
                raise HarnessError("connect token input framing is outside the v7 bound",
                                   "cli_token_input_invalid")
        command = [str(self.executable), *args, "--profile", profile, "--json", "--timeout", f"{timeout:g}s"]
        run_options: dict[str, Any] = {
            "stdout": subprocess.PIPE,
            "stderr": subprocess.PIPE,
            "timeout": timeout + 3,
            "check": False,
        }
        if token_input is None:
            run_options["stdin"] = subprocess.DEVNULL
        else:
            # Keep signed messages out of argv, logs and task evidence. The
            # production CLI remains the only protocol parser/validator.
            run_options["input"] = encoded_token
        try:
            completed = subprocess.run(command, env=self.env, **run_options)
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
                   fixed_quic_port: int | None = None,
                   trace_profile: str = "", trace_role: str = "",
                   wss_relay: bool = False) -> None:
        log_path = self.config_root / f"{profile}.core.log"
        log = log_path.open("wb")
        self.logs.append(log)
        if mode == "local":
            listen = ["/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"]
            options = ["-port-mapping", "disabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
                       "-external-stun-mode", "disabled"]
        elif mode == "lab":
            if fixed_quic_port is not None and not 1024 <= fixed_quic_port <= 65535:
                raise HarnessError("fixed test QUIC listener port is outside the allowed range",
                                   "invalid_listener_port")
            if fixed_quic_listener and fixed_quic_port is not None:
                raise HarnessError("static-forward and fixed-control listener modes cannot be combined",
                                   "invalid_listener_mode")
            quic_port = (fixed_quic_port if fixed_quic_port is not None else
                         LAB_STATIC_QUIC_FORWARD_PORT if fixed_quic_listener else 0)
            listen = ["/ip4/0.0.0.0/tcp/0"]
            if not self.tcp_only:
                listen.append(f"/ip4/0.0.0.0/udp/{quic_port}/quic-v1")
            external_mode = ("auto" if profile.startswith("v7-") else "manual") \
                if self.lab_observer(profile) is not None else "disabled"
            options = ["-port-mapping", "disabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
                       "-external-stun-mode", external_mode]
            if wss_relay:
                if not profile.endswith("-relay-coordinator") or self.tcp_only:
                    raise HarnessError("WSS is limited to the isolated unpinned coordinator profile",
                                       "invalid_wss_relay_profile")
                listen = ["/ip4/0.0.0.0/tcp/443/wss"]
        elif mode == "gateway":
            listen = ["/ip4/0.0.0.0/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"]
            options = ["-port-mapping", "enabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
                       "-external-stun-mode", "disabled"]
        elif mode == "restored":
            listen = []
            options = ["-relay-mode", "disabled", "-stun-mode", "disabled",
                       "-external-stun-mode", "disabled"]
        elif mode == "wan":
            listen = ["/ip4/0.0.0.0/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"]
            options = ["-port-mapping", "disabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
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
            if self.core_mode == "lab":
                side = "a" if profile.endswith("-a") else "b" if profile.endswith("-b") else ""
                active_model = (self.lab_predictive_method
                                if side and self.lab_predictive_side in {"both", side} else "none")
                process_env["PRNL_LAB_PREDICTOR_MODEL"] = active_model
                process_env["PRNL_LAB_PREDICTOR_SEED"] = str(self.lab_predictive_seed)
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
                if self.lab_v5_check_barrier_dir is not None:
                    process_env["PRNL_LAB_V5_CHECK_BARRIER_DIR"] = str(self.lab_v5_check_barrier_dir)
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
                exit_code = process.poll()
                diagnostic = readiness_summary(last_snapshot, False, local_platform_label(),
                                               last_error_code, last_error_category,
                                               process_exit_code=exit_code)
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
        stop_signal_sent = False
        profile_role = ("coordinator" if profile.endswith("-relay-coordinator") else
                        "participant-a" if profile.endswith("-a") else
                        "participant-b" if profile.endswith("-b") else "temporary-core")
        try:
            if process is not None and process.poll() is None:
                try:
                    self.cli(profile, ["daemon", "stop"], timeout=5)
                except HarnessError:
                    # The exact process object was created by this harness; use
                    # its normal interrupt path only when profile IPC is gone.
                    process.send_signal(signal.CTRL_BREAK_EVENT if os.name == "nt" else signal.SIGINT)
                    stop_signal_sent = True
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    self.emit("core-process-health." + profile_role, "FAIL", started,
                              pid=process.pid, process_alive=process.poll() is None,
                              exit_status=process.poll(), termination="stop-timeout",
                              log_scan="NOT_SCANNED", log_bytes_scanned=0,
                              panic_detected=False, fatal_error_detected=False,
                              profile_names_and_log_contents_redacted=True)
                    return False
            exited = process is None or process.poll() is not None
            exit_code = process.returncode if process is not None else None
            expected_signal_exit = (0xC000013A if os.name == "nt" else -int(signal.SIGINT))
            acceptable_exit = (process is None or exit_code == 0
                               or stop_signal_sent and exit_code == expected_signal_exit)
            log_path = self.config_root / f"{profile}.core.log"
            log_bytes = 0
            panic_detected = False
            fatal_detected = False
            log_scan_status = "INCONCLUSIVE"
            try:
                if log_path.is_symlink() or not log_path.is_file() or log_path.parent.resolve() != self.config_root.resolve():
                    raise OSError("task-owned Core log is unavailable")
                overlap = b""
                with log_path.open("rb") as stream:
                    while chunk := stream.read(64 * 1024):
                        log_bytes += len(chunk)
                        sample = (overlap + chunk).lower()
                        panic_detected |= b"panic:" in sample
                        fatal_detected |= (b"fatal error:" in sample or b"fatal:" in sample
                                           or b"runtime: out of memory" in sample)
                        overlap = sample[-32:]
                log_scan_status = "PASS"
            except OSError:
                pass
            healthy = exited and acceptable_exit and not panic_detected and not fatal_detected
            health_status = ("FAIL" if not healthy else
                             "PASS" if log_scan_status == "PASS" else "INCONCLUSIVE")
            self.emit("core-process-health." + profile_role, health_status, started,
                      pid=process.pid if process is not None else None,
                      process_alive=not exited, exit_status=exit_code,
                      termination=("signal-fallback" if stop_signal_sent else "profile-ipc-stop"),
                      log_scan=log_scan_status, log_bytes_scanned=min(log_bytes, 2**63 - 1),
                      panic_detected=panic_detected, fatal_error_detected=fatal_detected,
                      profile_names_and_log_contents_redacted=True)
            return healthy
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


def warm_recovery_control_ready(status_a: dict[str, Any], status_b: dict[str, Any],
                                peer_a: str, peer_b: str) -> bool:
    """Wait for authenticated paths and Control before post-Recovery app checks."""
    return (is_connected(status_a, peer_b) and is_connected(status_b, peer_a)
            and bool(field(status_a, "controlready", False))
            and bool(field(status_b, "controlready", False)))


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


def coordinator_external_stun_mode(protocol: str, observer_configured: bool) -> str:
    """Use the current default Auto policy for v7; retain legacy lab behavior."""
    if not observer_configured:
        return "disabled"
    return "auto" if protocol == "v7" else "manual"


def verify_startup_config(snapshot: dict[str, Any], external_mode: str,
                          port_mapping_mode: str = "disabled", relay_mode: str = "disabled",
                          hole_punch_enabled: bool = False,
                          expected_quic_port: int | None = None,
                          required_transports: tuple[str, ...] = ("tcp", "quic")) -> dict[str, Any]:
    mapping = field(field(snapshot, "portmapping", {}), "mode", "unknown")
    relay = field(field(snapshot, "relay", {}), "mode", "unknown")
    stun = field(field(snapshot, "stun", {}), "mode", "unknown")
    hp = field(field(snapshot, "holepunch", {}), "enabled", None)
    policy = field(field(snapshot, "externalstun", {}), "policy", {})
    external = field(policy, "mode", "unknown")
    deny_russian = bool(field(policy, "denyrussian", False))
    listeners = field(snapshot, "ListeningAddresses", []) or []
    has_tcp = any("/tcp/" in str(value) and "/ws" not in str(value) for value in listeners)
    has_quic = any("/udp/" in str(value) and "/quic-v1" in str(value) for value in listeners)
    has_wss = any("/tcp/" in str(value) and "/tls/" in str(value) and "/ws" in str(value)
                  for value in listeners)
    fixed_quic = any(f"/udp/{expected_quic_port}/quic-v1" in str(value) for value in listeners) \
        if expected_quic_port is not None else None
    if mapping != port_mapping_mode or relay != relay_mode or stun != "disabled" or hp is not hole_punch_enabled:
        raise HarnessError("Core did not apply the requested mapping/Relay/STUN/DCUtR profile", "startup_config_mismatch")
    if external != external_mode or (external_mode == "auto" and not deny_russian):
        raise HarnessError("Core External STUN policy differs from the bounded research configuration", "startup_config_mismatch")
    if any(transport not in {"tcp", "quic", "wss"} for transport in required_transports):
        raise HarnessError("Core transport readiness request is invalid", "transport_requirement_invalid")
    if (("tcp" in required_transports and not has_tcp)
            or ("quic" in required_transports and not has_quic)
            or ("wss" in required_transports and not has_wss)):
        raise HarnessError("Core did not activate the requested listeners", "transport_start_incomplete")
    if expected_quic_port is not None and not fixed_quic:
        raise HarnessError("Core did not bind the task-local forwarded QUIC port", "fixed_quic_listener_missing")
    return {"port_mapping": mapping, "relay": relay, "distributed_stun": stun,
            "external_stun": external, "russian_external_stun_denied": deny_russian,
            "hole_punching_enabled": hp, "tcp_listener_active": has_tcp, "quic_listener_active": has_quic,
            "wss_listener_active": has_wss,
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


def fixed_quic_control_requires_lab(args: argparse.Namespace) -> bool:
    """Keep the fixed-port control scoped without assuming optional parser fields exist."""
    return (args.core_mode != "lab" or args.three_core_relay or args.wss_relay
            or getattr(args, "tcp_only", False))


def bootstrap_tcp_address(snapshot: dict[str, Any], expected_peer: str) -> str:
    """Return only the task-local TCP listener used to observe TCP NAT mappings."""
    for raw in field(snapshot, "listeningaddresses", []) or []:
        address = str(raw)
        if "/tcp/" not in address or "/udp/" in address:
            continue
        if "/p2p/" not in address:
            address += "/p2p/" + expected_peer
        if address.endswith("/p2p/" + expected_peer):
            return address
    raise HarnessError("coordinator has no isolated TCP listener for the bootstrap hint",
                       "coordinator_listener_missing")


def bootstrap_coordinator_address(snapshot: dict[str, Any], expected_peer: str,
                                  transport: str) -> str:
    """Select only an existing coordinator listener allowed by this lab run."""
    if transport == "quic":
        return bootstrap_quic_address(snapshot, expected_peer)
    if transport == "tcp":
        return bootstrap_tcp_address(snapshot, expected_peer)
    raise HarnessError("coordinator entry transport is outside the lab allowlist",
                       "coordinator_entry_transport_invalid")


def bootstrap_wss_address(snapshot: dict[str, Any], expected_peer: str) -> str:
    """Return the automatic Peer-ID-bound WSS listener for the expected fixture peer."""
    expected_hash = hashlib.sha256(expected_peer.encode("ascii")).digest()
    expected_sni = "p" + base64.b32encode(expected_hash).decode("ascii").lower().rstrip("=") + ".p2p.invalid"
    for raw in field(snapshot, "listeningaddresses", []) or []:
        address = str(raw)
        if "/tcp/" not in address or "/tls/" not in address or "/ws" not in address:
            continue
        if f"/sni/{expected_sni}/" not in address:
            continue
        if "/p2p/" not in address:
            address += "/p2p/" + expected_peer
        if address.endswith("/p2p/" + expected_peer):
            return address
    raise HarnessError("coordinator has no isolated WSS listener for the bootstrap hint",
                       "coordinator_listener_missing")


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
                      last_error_code: str = "unknown", last_error_category: str = "unknown",
                      process_exit_code: int | None = None) -> dict[str, Any]:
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
        "process_exit_code": process_exit_code,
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
    sa: dict[str, Any] = {}
    sb: dict[str, Any] = {}
    session: dict[str, Any] = {}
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
    core_session = field(session, "session", {}) or {}
    state = str(field(session, "session_state", "unknown"))
    if state not in {"unreachable", "proof failed", "connectivity budget exhausted", "checking connectivity",
                     "waiting for peer", "accepted"}:
        state = "unknown"
    failure_stage = str(field(core_session, "failure_stage", ""))
    if failure_stage not in {"candidate_freshness", "direct_upgrade", "post_connect_validation",
                             "connectivity_check", "session"}:
        failure_stage = "unknown"
    last_error = str(field(core_session, "last_error", ""))
    paths_a = active_paths(sa, bid)
    paths_b = active_paths(sb, aid)
    diagnostic = {
        "session_state": state,
        "failure_stage": failure_stage,
        "candidate_count": max(0, min(32, int(field(core_session, "candidate_count", 0) or 0))),
        "attempts": max(0, min(32, int(field(core_session, "attempts", 0) or 0))),
        "transport_authenticated": bool(field(session, "transport_authenticated", False)),
        "proof_state": str(field(session, "proof_state", "unknown"))[:32],
        "session_outcome": str(field(session, "session_outcome", "unknown"))[:32],
        "target_connected_a": is_connected(sa, bid),
        "target_connected_b": is_connected(sb, aid),
        "target_paths_a": paths_a[:4],
        "target_paths_b": paths_b[:4],
        "last_error": safe_error("unknown", last_error) if last_error else None,
    }
    raise HarnessError("authenticated v3 transport, Control synchronization, and proof did not complete within the bound",
                       "v3_connectivity_timeout", diagnostic)


def expected_v3_outcome_count(*, three_core_relay: bool, requested_direction: str) -> int:
    return 1 if three_core_relay or requested_direction else 2


def _core_rss_kib(h: ResearchHarness, profile: str) -> int | None:
    """Return only the bounded resident-size scalar for a live harness-owned Core."""
    process = h.processes.get(profile)
    if process is None or process.poll() is not None:
        return None
    try:
        for line in Path(f"/proc/{process.pid}/status").read_text(encoding="ascii").splitlines():
            if line.startswith("VmRSS:"):
                value = line.split()[1]
                return max(0, min(2**31 - 1, int(value)))
    except (OSError, ValueError, IndexError):
        return None
    return None


def run_v7_long_session_hold(h: ResearchHarness, a: str, b: str, aid: str, bid: str,
                             hold_seconds: int, *, interval_seconds: int = 60) -> dict[str, Any]:
    """Keep an authenticated two-Core v7 path live and sample it at a bounded cadence."""
    if not 1 <= hold_seconds <= 1500 or interval_seconds != 60:
        raise HarnessError("long-session hold is outside the registered 25-minute bound",
                           "long_session_bound_invalid")
    started = time.monotonic()
    deadline = started + hold_seconds
    checkpoints: list[dict[str, Any]] = []
    while time.monotonic() < deadline:
        time.sleep(min(interval_seconds, max(0.0, deadline - time.monotonic())))
        process_a, process_b = h.processes.get(a), h.processes.get(b)
        if (process_a is None or process_a.poll() is not None
                or process_b is None or process_b.poll() is not None):
            raise HarnessError("Core exited during the bounded v7 long session", "long_session_core_exit")
        status_a = field(h.cli(a, ["status"], timeout=4), "data", {})
        status_b = field(h.cli(b, ["status"], timeout=4), "data", {})
        if (not is_connected(status_a, bid) or not is_connected(status_b, aid)
                or not field(status_a, "controlready", False)
                or not field(status_b, "controlready", False)):
            raise HarnessError("authenticated Core path or Control readiness was lost during long session",
                               "long_session_path_lost")
        paths_a, paths_b = active_paths(status_a, bid), active_paths(status_b, aid)
        path_a = next((path for path in paths_a if path["connection_type"].casefold() == "direct"), None)
        path_b = next((path for path in paths_b if path["connection_type"].casefold() == "direct"), None)
        if path_a is None or path_b is None:
            raise HarnessError("long session no longer has authenticated Direct paths on both peers",
                               "long_session_path_changed")
        ping_a = h.cli(a, ["ping", bid], timeout=12)
        ping_b = h.cli(b, ["ping", aid], timeout=12)
        checkpoint = {
            "elapsed_seconds": max(0, min(1500, round(time.monotonic() - started))),
            "direct_path_both_peers": True,
            "transport_a": str(path_a.get("transport", "unknown"))[:16].lower(),
            "transport_b": str(path_b.get("transport", "unknown"))[:16].lower(),
            "ping_both_directions": True,
            "ping_rtt_ms": [
                field(field(ping_a, "data", {}), "rtt_ms", None),
                field(field(ping_b, "data", {}), "rtt_ms", None),
            ],
            "core_rss_kib": {"a": _core_rss_kib(h, a), "b": _core_rss_kib(h, b)},
        }
        checkpoints.append(checkpoint)
        h.emit("long-session.checkpoint", "PASS", started,
               checkpoint=len(checkpoints), **checkpoint)
    chat_a = run_chat_check(h, a, b, aid, bid, "long-session-chat-ab")
    chat_b = run_chat_check(h, b, a, bid, aid, "long-session-chat-ba")
    elapsed = max(0, round(time.monotonic() - started))
    result = {"status": "PASS", "requested_hold_seconds": hold_seconds,
              "actual_hold_seconds": min(1500, elapsed), "checkpoint_count": len(checkpoints),
              "all_checkpoints_direct_and_authenticated": True,
              "all_checkpoint_pings_passed": True,
              "bidirectional_chat_acknowledged": bool(chat_a.get("delivery_ack")
                                                        and chat_b.get("delivery_ack")),
              "final_core_rss_kib": checkpoints[-1]["core_rss_kib"] if checkpoints else {},
              "checkpoints": checkpoints}
    if not result["bidirectional_chat_acknowledged"]:
        result["status"] = "INCONCLUSIVE"
        h.emit("long-session.result", result["status"], started,
               reason_code="long_session_chat_unconfirmed",
               **{key: value for key, value in result.items() if key != "status"})
        raise HarnessError("long session ended without bidirectional acknowledged Chat",
                           "long_session_chat_unconfirmed")
    h.emit("long-session.result", result["status"], started,
           **{key: value for key, value in result.items() if key != "status"})
    return result


def run_warm_state_recovery(h: ResearchHarness, a: str, b: str, aid: str, bid: str,
                            session: dict[str, Any], timeout: float = 45.0, *,
                            change_generation: bool = False, cycles: int = 1) -> dict[str, Any]:
    """Disconnect a live pair under task-namespace UDP loss and observe Core Recovery."""
    if not 1 <= cycles <= 3:
        raise HarnessError("warm Recovery cycle count is outside the registered bound",
                           "warm_recovery_cycle_bound_invalid")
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
    prior_path_a = active_path(sa, bid)
    prior_path_b = active_path(sb, aid)
    h.emit("warm-recovery.pre-trigger", "PASS", started,
           udp_policy_a=policy_a["status"], udp_policy_b=policy_b["status"],
           authenticated_direct_path_a=prior_path_a,
           authenticated_direct_path_b=prior_path_b,
           tcp_policy="allowed_by_fixture_policy", generation_fixture=generation_fixture["status"],
           network_generation_change_requested=change_generation,
           network_generation_a_before=network_before_a, network_generation_a_after=generation_after_a,
           network_generation_b_before=network_before_b, prior_authenticated_direct_evidence_stale=prior_stale_count > 0,
           prior_stale_evidence_count=prior_stale_count, evidence_freshness_counts=freshness_counts,
           matching_authenticated_evidence_count=len(peer_evidence),
           evidence_summary_a_before=before_evidence_a, evidence_summary_b_before=before_evidence_b,
           evidence_summary_a_after_generation=after_generation_evidence,
           socket_recreation="NOT_REQUESTED")

    raw_proof_state = field(session, "proof_state", "")
    # `session status` exposes the node's raw proof lifecycle value, whereas
    # `interactiveV4Result` maps the same terminal local states to its compact
    # CLI vocabulary. Do not require impossible confirmation that the remote
    # peer received the final response write.
    proof_complete = interactive_proof_locally_complete(raw_proof_state)
    proof_state = (raw_proof_state if raw_proof_state in {
        "completed", "response verified locally", "response sent · peer receipt unknown",
        "request created", "request sent · awaiting signed response", "response prepared for write",
        "response write failed", "failed",
    } else "unknown")
    cycle_results: list[dict[str, Any]] = []
    for cycle in range(1, cycles + 1):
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
            if warm_recovery_control_ready(recovered_a, recovered_b, aid, bid):
                break
            # Each profile's local IPC endpoint has a 120-request rolling
            # minute limit. Polling both Cores every 250 ms can exceed that
            # limit during a bounded Recovery timeout and hide the actual
            # connectivity outcome behind `rate_limited`.
            time.sleep(V7_IPC_POLL_INTERVAL_SECONDS)
        recovery_ms = max(0, round((time.monotonic() - recovery_started) * 1000))
        if not is_connected(recovered_a, bid) or not is_connected(recovered_b, aid):
            raise HarnessError("warm Recovery did not restore both authenticated Core paths before deadline",
                               "warm_recovery_timeout")
        if not (field(recovered_a, "controlready", False) and field(recovered_b, "controlready", False)):
            raise HarnessError("warm Recovery restored peer paths but Control was not ready before deadline",
                               "warm_recovery_control_timeout")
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
        ping_a = h.cli(a, ["ping", bid], timeout=12)
        ping_b = h.cli(b, ["ping", aid], timeout=12)
        udp_drops_a = h.lab_namespace_action(a, "udp-drop-counters")
        udp_drops_b = h.lab_namespace_action(b, "udp-drop-counters")
        control_ready = bool(field(recovered_a, "controlready", False)
                             and field(recovered_b, "controlready", False))
        chat_a = run_chat_check(h, a, b, aid, bid, f"warm-recovery-cycle-{cycle}-chat-ab")
        chat_b = run_chat_check(h, b, a, bid, aid, f"warm-recovery-cycle-{cycle}-chat-ba")
        after_a = field(h.cli(a, ["nat-profile"], timeout=8), "data", {}) or {}
        after_b = field(h.cli(b, ["nat-profile"], timeout=8), "data", {}) or {}
        recovered_evidence = (has_authenticated_direct(after_a, bid)
                              and has_authenticated_direct(after_b, aid))
        cycle_status = ("PASS" if control_ready and recovered_evidence and proof_complete
                        and chat_a["delivery_ack"] and chat_b["delivery_ack"] else "INCONCLUSIVE")
        cycle_result = {
            "cycle": cycle,
            "status": cycle_status,
            "transport": "tcp",
            "connection_type": "direct",
            "actual_transport_dialer": dialer,
            "recovery_elapsed_ms": recovery_ms,
            "authenticated_direct_tcp_paths_both_cores": True,
            "recovered_authenticated_direct_evidence": recovered_evidence,
            "control_ready_both_directions": control_ready,
            "ping_both_directions": True,
            "chat_acknowledged_both_directions": bool(chat_a["delivery_ack"] and chat_b["delivery_ack"]),
            "task_namespace_udp_drop_packets_a": udp_drops_a["udp_drop_packets"],
            "task_namespace_udp_drop_packets_b": udp_drops_b["udp_drop_packets"],
        }
        cycle_results.append(cycle_result)
        h.emit("warm-recovery.cycle", cycle_status, started,
               **{key: value for key, value in cycle_result.items() if key != "status"})
        if cycle_status != "PASS":
            raise HarnessError("warm Recovery postconditions were incomplete", "warm_recovery_inconclusive")

    h.emit("warm-recovery.result", "PASS", started,
           initial_authenticated_direct=True, previous_session_proof_completed=proof_complete,
           previous_session_proof_state=proof_state,
           udp_block_verified=True, recovery_direct=True, recovery_transport="tcp",
           cycle_count=len(cycle_results), cycles=cycle_results,
           network_generation_changed=generation_after_a > network_before_a,
           prior_authenticated_direct_evidence_stale=prior_stale_count > 0,
           relayed_fallback="NOT_EXERCISED_IN_TWO_CORE_FIXTURE")
    last = cycle_results[-1]
    return {"status": "PASS", "transport": "tcp", "connection_type": "direct",
            "actual_transport_dialer": last["actual_transport_dialer"],
            "recovery_elapsed_ms": last["recovery_elapsed_ms"],
            "cycle_count": len(cycle_results), "cycles": cycle_results,
            "network_generation_changed": generation_after_a > network_before_a,
            "stale_prior_path_evidence_count": prior_stale_count,
            "udp_drop_packets_a": last["task_namespace_udp_drop_packets_a"],
            "udp_drop_packets_b": last["task_namespace_udp_drop_packets_b"],
            "session_proof_preserved": proof_complete,
            "session_proof_state": proof_state}


def interactive_proof_locally_complete(value: Any) -> bool:
    """Match raw session.status proof values accepted by the CLI's summary."""
    return value in {"completed", "response verified locally", "response sent · peer receipt unknown"}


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
        external_a = h.expected_external_stun_mode(a)
        external_b = h.expected_external_stun_mode(b)
        config_a = verify_startup_config(
            sa, external_a, relay_mode="disabled", hole_punch_enabled=relay_fixture,
            expected_quic_port=(LAB_STATIC_QUIC_FORWARD_PORT if fixed_quic_listener_side == "a" else None),
            required_transports=h.required_transports)
        config_b = verify_startup_config(
            sb, external_b, relay_mode="disabled", hole_punch_enabled=relay_fixture,
            expected_quic_port=(LAB_STATIC_QUIC_FORWARD_PORT if fixed_quic_listener_side == "b" else None),
            required_transports=h.required_transports)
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
               required_transports=list(h.required_transports),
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
        paths_a, paths_b = active_paths(sa, bid), active_paths(sb, aid)
        path_a = next((path for path in paths_a if path["connection_type"].casefold() == "direct"),
                      paths_a[0] if paths_a else active_path(sa, bid))
        path_b = next((path for path in paths_b if path["connection_type"].casefold() == "direct"),
                      paths_b[0] if paths_b else active_path(sb, aid))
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
        direct_tcp_a = any(path["connection_type"].casefold() == "direct"
                           and path["transport"].casefold() == "tcp" for path in paths_a)
        direct_tcp_b = any(path["connection_type"].casefold() == "direct"
                           and path["transport"].casefold() == "tcp" for path in paths_b)
        relay_target_a = any(path["connection_type"].casefold() in {"relayed", "direct + relayed"}
                             for path in paths_a)
        relay_target_b = any(path["connection_type"].casefold() in {"relayed", "direct + relayed"}
                             for path in paths_b)
        tcp_dcutr_confirmed = (relay_fixture and dcutr_outcome == "SUCCEEDED"
                               and direct_tcp_a and direct_tcp_b)
        relay_target_path_preserved = relay_fixture and relay_target_a and relay_target_b
        relay_fallback_after_dcutr_failure = (dcutr_outcome == "FAILED" and relay_target_path_preserved)
        h.emit(f"{scenario}.authentication", "PASS", started,
               expected_peer_authenticated=True, transport_authenticated=True,
               proof_complete=(field(session, "proof_state", "") == "completed"),
               proof_state=str(field(session, "proof_state", "unknown")),
               control_synced_both_directions=True, ping_both_directions=True, ping_rtt_ms=ping_rtt,
               connectivity_duration_ms=connectivity_duration_ms,
               path_a=path_a, path_b=path_b, actual_connection_dialer=actual_dialer,
               all_authenticated_paths_a=paths_a, all_authenticated_paths_b=paths_b,
               direct_tcp_path_a=direct_tcp_a, direct_tcp_path_b=direct_tcp_b,
               tcp_dcutr_upgrade_confirmed=tcp_dcutr_confirmed,
               relay_target_path_a=relay_target_a, relay_target_path_b=relay_target_b,
               relay_target_path_preserved=relay_target_path_preserved,
               relay_fallback_after_dcutr_failure=relay_fallback_after_dcutr_failure,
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
                "direct_tcp_path_a": direct_tcp_a, "direct_tcp_path_b": direct_tcp_b,
                "tcp_dcutr_upgrade_confirmed": tcp_dcutr_confirmed,
                "relay_target_path_preserved": relay_target_path_preserved,
                "relay_fallback_after_dcutr_failure": relay_fallback_after_dcutr_failure,
                "dcutr_failure_categories": dcutr_failure_categories,
                "peer_assisted_candidates": invite_candidates["candidate_sources"].get("peer-assisted", 0),
                "relay_preserved": not relay_fixture or (final_relay_a > 0 and final_relay_b > 0),
                "warm_recovery": warm_result}
    finally:
        clean_a = h.stop_core(a)
        clean_b = h.stop_core(b)
        if not (clean_a and clean_b):
            raise HarnessError("one or more v3 harness-owned Core processes did not stop cleanly", "cleanup_failed")


def v4_session(h: ResearchHarness, profile: str, session_id: str, protocol_version: int = 4) -> dict[str, Any]:
    response = h.cli(profile, ["session", "status"], timeout=8)
    for item in field(response, "data", []) or []:
        if field(item, "protocol_version", 0) == protocol_version and field(item, "id", "") == session_id:
            return item
    raise HarnessError(f"Interactive Invite v{protocol_version} session is absent from structured IPC status",
                       f"v{protocol_version}_session_missing")


def interactive_session_diagnostics(session: dict[str, Any]) -> dict[str, Any]:
    """Return only bounded, allowlisted local Core diagnostics for LAB evidence."""
    models = {"n_plus_1", "evm", "psm", "variable_increment", "adaptive_statistical", "combined",
              "combined_portfolio"}
    origins = {"ordinary", "predicted", "unattributed"}
    strategy_names = {
        "interactive-ice", "interactive-direct", "interactive-webrtc-direct",
        "interactive-coordination", "interactive-direct-retry", "interactive-relay",
        "recovery-direct", "recovery-refresh", "recovery-direct-retry", "recovery-coordination",
    }
    outcomes = {"running", "connected", "completed", "failed", "cancelled"}

    def bounded_int(name: str, maximum: int) -> int | None:
        value = field(session, name, None)
        return value if isinstance(value, int) and not isinstance(value, bool) and 0 <= value <= maximum else None

    available = field(session, "ice_pair_stats_available", None)
    counters_available = field(session, "ice_pair_counters_available", None)
    selected_model = field(session, "ice_selected_prediction_model", "")
    selected_origin = field(session, "ice_selected_candidate_origin", "")
    pair_state = field(session, "ice_pair_state", "")
    raw_trace = field(session, "connectivity_strategy_trace", "")
    trace = []
    if isinstance(raw_trace, str):
        for item in raw_trace[:1024].split(";")[:8]:
            parts = item.split("|", 2)
            if len(parts) != 3:
                continue
            name, outcome, elapsed_raw = parts
            try:
                elapsed = int(elapsed_raw)
            except ValueError:
                elapsed = None
            if name not in strategy_names or outcome not in outcomes:
                continue
            trace.append({
                "name": name,
                "outcome": outcome,
                "elapsed_ms": elapsed if isinstance(elapsed, int) and not isinstance(elapsed, bool)
                and 0 <= elapsed <= 120_000 else None,
            })
    nominated = field(session, "ice_nominated", None)
    quic_path_matched = field(session, "ice_quic_path_matched", None)
    result: dict[str, Any] = {
        "attempt_count": bounded_int("attempts", 32),
        "candidate_count": bounded_int("candidate_count", 32),
        "ice_candidate_count": bounded_int("ice_candidate_count", 16),
        "ice_nominated": nominated if isinstance(nominated, bool) else None,
        "ice_quic_path_matched": quic_path_matched if isinstance(quic_path_matched, bool) else None,
        "ice_elapsed_ms": bounded_int("ice_elapsed_ms", 120_000),
        "ice_pair_stats_available": available if isinstance(available, bool) else None,
        "ice_pair_counters_available": counters_available if isinstance(counters_available, bool) else None,
        "ice_pair_state": pair_state if isinstance(pair_state, str) and pair_state in {
            "frozen", "waiting", "in-progress", "succeeded", "failed", "selected",
        } else None,
        "ice_selected_candidate_origin": selected_origin if isinstance(selected_origin, str) and selected_origin in origins else "unattributed",
        "ice_selected_prediction_model": ("combined" if selected_model == "combined_portfolio" else selected_model)
        if isinstance(selected_model, str) and selected_model in models else None,
        "strategy_observations": trace,
        "endpoint_data_retained": False,
    }
    if counters_available is True:
        for field_name in ("ice_pair_requests_sent", "ice_pair_requests_received",
                           "ice_pair_responses_sent", "ice_pair_responses_received"):
            result[field_name] = bounded_int(field_name, 1_000_000)
    else:
        result["ice_pair_counters"] = "NOT_AVAILABLE"
    return result


def wait_v4_connectivity(h: ResearchHarness, a: str, b: str, aid: str, bid: str,
                         session_profile: str, session_id: str, expected_peer: str,
                         timeout: float = 45.0, protocol_version: int = 4) -> tuple[dict[str, Any], dict[str, Any], dict[str, Any]]:
    deadline = time.monotonic() + timeout
    terminal_failures = {"unreachable", "proof failed", "connectivity budget exhausted", "cancelled", "expired"}
    while time.monotonic() < deadline:
        sa = field(h.cli(a, ["status"], timeout=4), "data", {})
        sb = field(h.cli(b, ["status"], timeout=4), "data", {})
        session = v4_session(h, session_profile, session_id, protocol_version)
        state = str(field(session, "state", "unknown"))
        if state in terminal_failures:
            core_session = session
            last_error = str(field(core_session, "last_error", ""))
            raise HarnessError(f"Interactive Invite v{protocol_version} ended before authenticated target proof",
                               f"v{protocol_version}_session_failed", {
                                   "session_state": state[:40],
                                   "candidate_count": max(0, min(32, int(field(core_session, "candidate_count", 0) or 0))),
                                   "attempts": max(0, min(32, int(field(core_session, "attempts", 0) or 0))),
                                   "failure_stage": str(field(core_session, "failure_stage", "unknown"))[:40],
                                   "ice_status": str(field(core_session, "ice_status", "not_reported"))[:64],
                                   "ice_candidate_count": max(0, min(16, int(field(core_session, "ice_candidate_count", 0) or 0))),
                                   "ice_nominated": bool(field(core_session, "ice_nominated", False)),
                                   "ice_quic_path_matched": bool(field(core_session, "ice_quic_path_matched", False)),
                                   "core_session_diagnostics": interactive_session_diagnostics(core_session),
                                   "last_error": safe_error("unknown", last_error) if last_error else None,
                               })
        if (state == "session authenticated" and field(session, "peer_id", "") == expected_peer
                and bool(field(session, "transport", ""))
                and is_connected(sa, bid) and is_connected(sb, aid)
                and has_control_record(sa, bid) and has_control_record(sb, aid)):
            return sa, sb, session
        # v7 status polling reads both participant snapshots plus session
        # status from the initiator profile. Keep this under localapi's
        # per-profile 120-request rolling-minute bound, leaving headroom for
        # setup and application checks without changing Core policy.
        poll_interval = (V7_IPC_POLL_INTERVAL_SECONDS if protocol_version >= 7
                         else V3_IPC_POLL_INTERVAL_SECONDS)
        time.sleep(poll_interval)
    last_error = str(field(session, "last_error", ""))
    diagnostic = {
        "session_state": str(field(session, "state", "unknown"))[:40],
        "candidate_count": max(0, min(32, int(field(session, "candidate_count", 0) or 0))),
        "attempts": max(0, min(32, int(field(session, "attempts", 0) or 0))),
        "failure_stage": str(field(session, "failure_stage", "unknown"))[:40],
        "ice_status": str(field(session, "ice_status", "not_reported"))[:64],
        "ice_candidate_count": max(0, min(16, int(field(session, "ice_candidate_count", 0) or 0))),
        "ice_nominated": bool(field(session, "ice_nominated", False)),
        "ice_quic_path_matched": bool(field(session, "ice_quic_path_matched", False)),
        "core_session_diagnostics": interactive_session_diagnostics(session),
        "transport_authenticated": bool(field(session, "transport", "")),
        "target_connected_a": is_connected(sa, bid),
        "target_connected_b": is_connected(sb, aid),
        "target_paths_a": active_paths(sa, bid)[:4],
        "target_paths_b": active_paths(sb, aid)[:4],
        "last_error": safe_error("unknown", last_error) if last_error else None,
    }
    raise HarnessError(f"authenticated v{protocol_version} target connection, Control, and proof did not complete within the bound",
                       f"v{protocol_version}_connectivity_timeout", diagnostic)


def _v7_session_transfer_facts(response: dict[str, Any], session_id: str) -> dict[str, Any]:
    data = field(response, "data", {})
    session = field(data, "session", {})
    if not isinstance(session, dict) or field(session, "id", "") != session_id:
        raise HarnessError("v7 signed-message transfer changed its bound session",
                           "v7_transfer_session_mismatch")
    sequence = field(session, "candidate_sequence", 0)
    if isinstance(sequence, bool) or not isinstance(sequence, int) or not 0 <= sequence <= 4:
        sequence = None
    proof = field(data, "proof_state", field(session, "proof_state", "unknown"))
    if proof not in {"pending", "response_prepared", "response_sent_peer_receipt_unknown",
                     "completed", "failed", "not_completed"}:
        proof = "unknown"
    state = field(session, "state", "unknown")
    if not isinstance(state, str):
        state = "unknown"
    return {
        "candidate_sequence": sequence,
        "candidate_fresh_remaining_seconds": bounded_deadline_remaining_seconds(
            field(session, "candidate_fresh_until")),
        "session_state": state[:80],
        "checks_running": bool(field(session, "checks_running", False)),
        "attempts": max(0, min(32, int(field(session, "attempts", 0) or 0))),
        "transport_authenticated": bool(field(session, "transport", "")),
        "proof_state": proof,
        "local_authorization_state": str(field(session, "local_authorization_state", "unknown"))[:48],
    }


def _v7_response_token(response: dict[str, Any]) -> str | None:
    token = field(field(response, "data", {}), "token")
    if token is None or token == "":
        return None
    if not isinstance(token, str):
        raise HarnessError("v7 follow-up token was not text", "v7_transfer_token_invalid")
    try:
        encoded = token.encode("ascii")
    except UnicodeEncodeError as exc:
        raise HarnessError("v7 follow-up token was not ASCII", "v7_transfer_token_invalid") from exc
    if not encoded or len(encoded) > MAX_V7_MESSAGE_BYTES or any(byte in b" \t\r\n" for byte in encoded):
        raise HarnessError("v7 follow-up token framing was outside its bound", "v7_transfer_token_invalid")
    return token


def exchange_delayed_v7_refresh(h: ResearchHarness, initiator: str, responder: str,
                                initial_response: dict[str, Any], session_id: str,
                                scenario: str, started: float) -> dict[str, Any]:
    """Pass the signed v7 candidate revision through ordinary CLI stdin.

    A delayed Accept causes the inviter to create a fresh signed revision.
    Processing that revision starts the shared bounded Genesis planner on the
    responder; the current production lifecycle does not return a readiness
    token from this operation. The harness does not parse or validate the
    revision: production ``connect --input -`` performs its signature,
    transcript, identity, freshness and replay checks.
    """
    token = _v7_response_token(initial_response)
    if token is None:
        current = _v7_session_transfer_facts(initial_response, session_id)
        if current["proof_state"] in {"completed", "response_sent_peer_receipt_unknown"} or current["transport_authenticated"]:
            return {"status": "NOT_REQUIRED", "out_of_band_followup_transfers": 0,
                    "messages": [], "token_values_retained": False,
                    "production_parser_and_signature_checks": True}
        raise HarnessError("delayed v7 Accept did not produce the expected fresh candidate revision",
                           "v7_transfer_token_missing", {"message_kind": "candidate_revision", **current})

    message_size = len(token.encode("ascii"))
    response = h.cli(responder, ["connect", "--input", "-"], timeout=30,
                     token_input=token)
    current = _v7_session_transfer_facts(response, session_id)
    if not response.get("ok"):
        raise HarnessError("production CLI rejected the delayed v7 candidate revision",
                           str(field(response, "code", "v7_revision_rejected")), current)
    if current["candidate_sequence"] is None or current["candidate_sequence"] < 1:
        raise HarnessError("production CLI did not install the signed v7 candidate revision",
                           "v7_revision_not_installed", current)
    h.emit(f"{scenario}.v7-out-of-band-candidate_revision", "PASS", started,
           message_bytes=message_size, candidate_sequence=current["candidate_sequence"],
           sender_role="initiator", receiver_role="responder", token_value_redacted=True,
           protocol_validation_by_production_cli=True, planner_started_or_session_advanced=True,
           checks_running=current["checks_running"], attempts=current["attempts"],
           transport_authenticated=current["transport_authenticated"],
           parent_lifetime_seconds=5400)
    unexpected = _v7_response_token(response)
    if unexpected is not None:
        raise HarnessError("candidate revision processing returned an unregistered follow-up token",
                           "v7_transfer_sequence_invalid")
    return {"status": "PASS", "out_of_band_followup_transfers": 1,
            "messages": [{"message_kind": "candidate_revision", "sender_role": "initiator",
                          "receiver_role": "responder", "message_bytes": message_size, **current}],
            "token_values_retained": False, "production_parser_and_signature_checks": True,
            "readiness_message_required_by_current_lifecycle": False}


def _v4_relay_reservations_required(coordinator_fixture: bool, direct_control: bool) -> bool:
    return coordinator_fixture and not direct_control


def _active_connect_cli_timeout(connect_timeout: float) -> float:
    """Leave IPC time to return the session result after its active window."""
    return max(30.0, connect_timeout + 15.0)


def wait_v7_fast_path_identity_review(h: ResearchHarness, profile: str, session_id: str,
                                      responder_id: str, timeout: float = 5.0) -> dict[str, Any]:
    """Wait for a signed v7 Accept staged through the already authenticated peer channel."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        process = h.processes.get(profile)
        if process is None or process.poll() is not None:
            raise HarnessError("Core exited while awaiting the authenticated v7 Fast Path Accept",
                               "warm_fast_path_core_exit")
        response = h.cli(profile, ["session", "status"], timeout=4)
        sessions = field(response, "data", []) or []
        for item in sessions if isinstance(sessions, list) else []:
            if field(item, "id", "") != session_id:
                continue
            if (field(item, "protocol_version", 0) == 7
                    and field(item, "state", "") == "awaiting responder identity confirmation"
                    and field(item, "peer_id", "") == responder_id):
                return item
        time.sleep(0.1)
    raise HarnessError("the signed v7 Fast Path Accept was not staged for explicit identity review",
                       "warm_fast_path_stage_timeout", {"session_state": "not_staged_or_unobserved"})


def warm_fast_path_failure_status(exc: HarnessError) -> str:
    """Keep terminal Core failures distinct from timeouts and process/IPC setup failures."""
    if exc.code in {"daemon_unavailable", "ipc_unavailable", "core_not_running", "core_process_exited"}:
        return "SETUP_FAILURE"
    if "timeout" in exc.code:
        return "TIMEOUT"
    diagnostic = exc.diagnostic if isinstance(exc.diagnostic, dict) else {}
    if exc.code == "v7_session_failed" and diagnostic.get("session_state") == "proof failed":
        return "FAIL"
    return "INCONCLUSIVE"


def verify_delayed_accept_core_health(h: ResearchHarness, profiles: tuple[str, str]) -> None:
    """Make the long manual Invite delay a process/IPC setup gate, not a network wait."""
    for profile in profiles:
        process = h.processes.get(profile)
        if process is None or process.poll() is not None:
            raise HarnessError("Core exited during the controlled Invite delay",
                               "delayed_accept_core_process_exited")
        h.cli(profile, ["status"], timeout=5)


def run_v7_warm_fast_path(h: ResearchHarness, scenario: str, direction: str, a: str, b: str,
                          aid: str, bid: str, initiator: str, responder: str,
                          invite_creator_id: str, responder_id: str, timeout: float,
                          start_delay_ms: int = 0) -> dict[str, Any]:
    """Start a second v7 session over an existing authenticated Direct connection."""
    started = time.monotonic()
    invite_path = h.config_root / f"warm-fast-path-{direction}-invite"
    accept_path = h.config_root / f"warm-fast-path-{direction}-accept"
    try:
        before_a = field(h.cli(a, ["status"], timeout=5), "data", {})
        before_b = field(h.cli(b, ["status"], timeout=5), "data", {})
        before_paths_a = active_paths(before_a, bid)
        before_paths_b = active_paths(before_b, aid)
        if (not is_connected(before_a, bid) or not is_connected(before_b, aid)
                or not any(path["connection_type"].casefold() == "direct" for path in before_paths_a)
                or not any(path["connection_type"].casefold() == "direct" for path in before_paths_b)):
            raise HarnessError("warm Fast Path requires the prior authenticated Direct connection on both peers",
                               "warm_fast_path_direct_prerequisite_missing")
        if start_delay_ms:
            time.sleep(start_delay_ms / 1000)
            after_a = field(h.cli(a, ["status"], timeout=5), "data", {})
            after_b = field(h.cli(b, ["status"], timeout=5), "data", {})
            paths_after_a = active_paths(after_a, bid)
            paths_after_b = active_paths(after_b, aid)
            if (not is_connected(after_a, bid) or not is_connected(after_b, aid)
                    or not any(path["connection_type"].casefold() == "direct" for path in paths_after_a)
                    or not any(path["connection_type"].casefold() == "direct" for path in paths_after_b)):
                raise HarnessError("the prior authenticated Direct route did not survive the controlled warm-start interval",
                                   "warm_fast_path_direct_expired_during_controlled_wait")
            h.emit(f"{scenario}.v7.warm-fast-path.cooldown-control", "PASS", started,
                   controlled_wait_ms=start_delay_ms, direct_route_reverified_both_peers=True,
                   peer_ids_and_endpoint_data_redacted=True)

        created = h.cli(initiator, ["invite", "--output", str(invite_path)], timeout=30)
        invite_meta = validate_token_file(invite_path, "prnlconnect://session/v7/invite/")
        invite_uri = invite_path.read_text(encoding="ascii").rstrip("\n")
        session = field(field(created, "data", {}), "session", {}) or {}
        session_id = str(field(session, "id", ""))
        if not session_id or field(session, "peer_id", ""):
            raise HarnessError("warm v7 Invite did not create an unpinned session", "warm_fast_path_invite_invalid")
        h.emit(f"{scenario}.v7.warm-fast-path.invite", "PASS", started,
               invite_bytes=invite_meta["bytes"], invite_sha256=invite_meta["sha256"],
               prior_direct_present_both_peers=True, invite_transfer_count=1,
               invite_values_and_peer_ids_redacted=True)

        accepted = h.cli(responder, ["connect", invite_uri, "--confirm-peer", invite_creator_id,
                                     "--output", str(accept_path)], timeout=30)
        accept_meta = validate_token_file(accept_path, "prnlconnect://session/v7/accept/")
        responder_session = field(field(accepted, "data", {}), "session", {}) or {}
        if (field(responder_session, "id", "") != session_id
                or field(responder_session, "peer_id", "") != invite_creator_id):
            raise HarnessError("warm v7 Accept lost its reviewed session or expected peer binding",
                               "warm_fast_path_accept_binding_invalid")
        # The Accept file is retained only inside the task-owned run directory and is
        # deliberately not used as an out-of-band input in this warm control.
        staged = wait_v7_fast_path_identity_review(h, initiator, session_id, responder_id)
        if field(staged, "direction", "") != "initiator":
            raise HarnessError("staged Fast Path Accept is not attached to the active Invite initiator",
                               "warm_fast_path_role_mismatch")
        h.emit(f"{scenario}.v7.warm-fast-path.accept-staged", "PASS", started,
               authenticated_channel_delivery=True, explicit_identity_confirmation_pending=True,
               accept_token_not_transferred_out_of_band=True, accept_bytes=accept_meta["bytes"],
               peer_identity_and_token_redacted=True)

        confirmed = h.cli(initiator, ["connect", invite_uri, "--confirm-peer", responder_id],
                          timeout=_active_connect_cli_timeout(timeout))
        confirmed_session = field(field(confirmed, "data", {}), "session", {}) or {}
        if field(confirmed_session, "id", "") != session_id:
            raise HarnessError("Fast Path identity review changed the active Invite session",
                               "warm_fast_path_session_binding_invalid")
        sa, sb, final_session = wait_v4_connectivity(
            h, a, b, aid, bid, initiator, session_id, responder_id, timeout, 7)
        path_a = active_path(sa, bid)
        path_b = active_path(sb, aid)
        if any(path["connection_type"].casefold() != "direct" for path in (path_a, path_b)):
            raise HarnessError("warm Fast Path did not retain an authenticated Direct target path",
                               "warm_fast_path_path_not_direct")
        ping_a = h.cli(a, ["ping", bid], timeout=15)
        ping_b = h.cli(b, ["ping", aid], timeout=15)
        chat_a = run_chat_check(h, a, b, aid, bid, "warm-fast-path-chat-ab")
        chat_b = run_chat_check(h, b, a, bid, aid, "warm-fast-path-chat-ba")
        elapsed = max(0, round((time.monotonic() - started) * 1000))
        h.emit(f"{scenario}.v7.warm-fast-path.authentication", "PASS", started,
               authenticated_expected_peer=True, transport_authenticated=True,
               invite_session_proof="PASS", proof_complete=True,
               connectivity_duration_ms=elapsed, prior_authenticated_connection_reused=True,
               target_path_a=path_a, target_path_b=path_b,
               control_synced_both_directions=True,
               ping_both_directions=True,
               elapsed_ms=elapsed, oob_invite_transfer_count=1,
               oob_accept_transfer_count=0, identity_confirmation="EXPLICIT_PASS",
               session_diagnostics=interactive_session_diagnostics(final_session),
               peer_ids_and_invite_values_redacted=True)
        h.emit(f"{scenario}.v7.warm-fast-path.chat", "PASS", started,
               bidirectional=True, acknowledged=True,
               payload_bytes_each_direction=[chat_a["payload_bytes"], chat_b["payload_bytes"]],
               sha256_verified=True)
        return {"status": "PASS", "session_proof": "PASS", "path_a": path_a, "path_b": path_b,
                "elapsed_ms": elapsed, "oob_invite_transfer_count": 1,
                "controlled_start_delay_ms": start_delay_ms,
                "oob_accept_transfer_count": 0,
                "direct_connection_preexisted": True, "accept_delivered_over_authenticated_channel": True}
    except HarnessError as exc:
        diagnostic = exc.diagnostic if isinstance(exc.diagnostic, dict) else {}
        h.emit(f"{scenario}.v7.warm-fast-path.result", warm_fast_path_failure_status(exc),
               started, reason_code=exc.code,
               session_state=str(diagnostic.get("session_state", "unknown"))[:40],
               failure_stage=str(diagnostic.get("failure_stage", "unknown"))[:40],
               attempt_count=max(0, min(32, int(diagnostic.get("attempts", 0) or 0))),
               candidate_count=max(0, min(32, int(diagnostic.get("candidate_count", 0) or 0))),
               application_status="SKIPPED",
               invitation_and_peer_data_redacted=True)
        raise


def run_v4_pair(h: ResearchHarness, scenario: str, direction: str, timeout: float = 45.0, *,
                core_start_order: str = "a-first", coordinator_peer: str = "",
                coordinator_profile: str = "", coordinator_remove_before_recovery: bool = False,
                bootstrap_address: str = "", coordinator_direct_control: bool = False,
                wss_relay: bool = False, protocol: str = "v4",
                require_private_autonat: bool = False,
                fixed_quic_listener_ports: bool = False,
                warm_recovery: bool = False, warm_recovery_cycles: int = 1,
                warm_generation_change: bool = False, session_hold_seconds: int = 0,
                warm_fast_path: bool = False, warm_fast_path_delay_ms: int = 0,
                invite_accept_delay_ms: int = 0,
                invite_accept_delay_seconds: int = 0,
                relay_invite_without_reservation_wait: bool = False,
                pcp_gateway_mode: str = "disabled",
                pcp_gateway_side: str = "both",
                pcp_gateway_layer: str = "edge") -> dict[str, Any]:
    """Run the bounded v4-v7 CLI flow or the isolated predictive v6 wrapper."""
    if protocol not in {"v4", "v5", "v6", "v7"}:
        raise HarnessError("interactive protocol is outside the lab allowlist", "invalid_invite_protocol")
    relay_fixture = bool(coordinator_peer and bootstrap_address)
    v6_lab_predictor = protocol == "v6" and getattr(h, "lab_predictive_method", "none") != "none"
    stage = "v6-lab" if v6_lab_predictor else protocol
    wire_protocol = "v6-lab" if v6_lab_predictor else protocol
    protocol_version = int(protocol[1:])
    if direction not in {"a-to-b", "b-to-a"}:
        raise HarnessError("v4 direction is outside the allowlist", "invalid_connection_direction")
    if not 0 <= invite_accept_delay_ms <= 10000 or (invite_accept_delay_ms and protocol != "v5"):
        raise HarnessError("Invite-to-Accept delay is limited to 0..10000 ms for Invite v5",
                           "invalid_invite_accept_delay")
    if not 0 <= invite_accept_delay_seconds <= 5280 or (
            invite_accept_delay_seconds and (protocol != "v7" or invite_accept_delay_ms
                                             or relay_fixture or wss_relay)):
        raise HarnessError("long Invite-to-Accept delay is limited to isolated no-coordinator Invite v7 runs",
                           "invalid_invite_accept_delay")
    if pcp_gateway_mode not in {"disabled", "supported", "unsupported"}:
        raise HarnessError("PCP fixture mode is outside the laboratory allowlist", "pcp_fixture_mode_invalid")
    if pcp_gateway_side not in {"a", "b", "both"} or (
            pcp_gateway_side != "both" and pcp_gateway_mode == "disabled"):
        raise HarnessError("PCP gateway side is outside the laboratory allowlist", "pcp_fixture_side_invalid")
    if pcp_gateway_layer not in {"edge", "inner"} or (
            pcp_gateway_layer != "edge" and pcp_gateway_mode == "disabled"):
        raise HarnessError("PCP gateway layer is outside the laboratory allowlist", "pcp_fixture_layer_invalid")
    if core_start_order not in {"a-first", "b-first"}:
        raise HarnessError("Core startup order is outside the laboratory allowlist", "invalid_start_order")
    if bool(coordinator_peer) != bool(bootstrap_address):
        raise HarnessError("v4 coordinator fixture requires both an identity and entry address",
                           "coordinator_fixture_invalid")
    if require_private_autonat and (protocol != "v7" or not relay_fixture or not wss_relay
                                    or direction != "b-to-a" or not h.nat_recording_enabled):
        raise HarnessError("measured-private AutoNAT requires one recorded v7 B-to-A WSS Relay run",
                           "private_autonat_fixture_invalid")
    if relay_invite_without_reservation_wait and (
            protocol != "v7" or not relay_fixture or not wss_relay or not h.nat_recording_enabled
            or coordinator_direct_control):
        raise HarnessError("reservation-timing control requires one recorded v7 WSS Relay run",
                           "relay_invite_timing_fixture_invalid")
    if coordinator_direct_control and not relay_fixture:
        raise HarnessError("direct coordinator control requires the three-Core coordinator fixture",
                           "coordinator_fixture_invalid")
    if coordinator_remove_before_recovery and (
            not coordinator_direct_control or not coordinator_profile or wss_relay):
        raise HarnessError("coordinator removal and warm Recovery require the non-Relay direct-control fixture",
                           "coordinator_fixture_invalid")
    if warm_generation_change and not warm_recovery:
        raise HarnessError("network-generation Recovery requires warm Recovery",
                           "warm_generation_fixture_invalid")
    if not 1 <= warm_recovery_cycles <= 3 or (warm_recovery_cycles > 1 and not warm_recovery):
        raise HarnessError("warm Recovery cycle count is outside the registered bound",
                           "warm_recovery_cycle_bound_invalid")
    if not 0 <= session_hold_seconds <= 1500 or (session_hold_seconds and (
            protocol != "v7" or relay_fixture or wss_relay or coordinator_remove_before_recovery
            or invite_accept_delay_ms or invite_accept_delay_seconds or warm_recovery
            or warm_generation_change or warm_fast_path or pcp_gateway_mode != "disabled")):
        raise HarnessError("bounded long-session hold requires an independent default-transport v7 pair",
                           "unsupported_long_session_scenario")
    if warm_recovery and (protocol != "v7" or relay_fixture or wss_relay
                          or coordinator_remove_before_recovery or invite_accept_delay_seconds
                          or warm_fast_path or session_hold_seconds):
        raise HarnessError("v7 warm Recovery requires an independent two-Core current-default run",
                           "unsupported_v7_lab_scenario")
    if warm_fast_path and (protocol != "v7" or relay_fixture or wss_relay or coordinator_direct_control
                           or coordinator_remove_before_recovery or warm_recovery or warm_generation_change
                           or invite_accept_delay_ms or invite_accept_delay_seconds
                           or pcp_gateway_mode != "disabled"):
        raise HarnessError("v7 warm Fast Path requires a two-Core default-transport run after Direct Genesis",
                           "unsupported_v7_lab_scenario")
    if not 0 <= warm_fast_path_delay_ms <= 5000 or (warm_fast_path_delay_ms and not warm_fast_path):
        raise HarnessError("warm Fast Path diagnostic delay must be 1..5000 ms and requires warm Fast Path",
                           "warm_fast_path_delay_invalid")
    relay_reservations_required = _v4_relay_reservations_required(
        relay_fixture, coordinator_direct_control)
    suffix = direction
    profile_prefix = f"{stage}-relay-{suffix}" if relay_fixture else f"{stage}-{suffix}"
    a, b = f"{profile_prefix}-a", f"{profile_prefix}-b"
    started = time.monotonic()
    try:
        previous_a = profile_state_summary(h.config_root, a)
        previous_b = profile_state_summary(h.config_root, b)
        if any(state["profile_directory_present"] or state["identity_file_present"]
               or state["registry_file_valid"] for state in (previous_a, previous_b)):
            raise HarnessError(f"{stage} cold Genesis requires fresh temporary profiles", "cold_genesis_state_not_clean")
        initiator, responder = (a, b) if direction == "a-to-b" else (b, a)
        start_order = (a, b) if core_start_order == "a-first" else (b, a)
        bootstrap_options = ["-bootstrap-peer", bootstrap_address] if relay_fixture else []
        if pcp_gateway_mode != "disabled":
            bootstrap_options.extend(["-port-mapping", "enabled"])
        for profile in start_order:
            side = "a" if profile == a else "b"
            # A current-v7 Relay cold join needs only the Invite creator to
            # know the helper and hold a reservation. Giving both participants
            # the helper as a bootstrap peer can let DHT/Recovery establish a
            # Relay path before the signed Invite candidate is exercised.
            profile_bootstrap_options = bootstrap_options
            if relay_fixture and protocol == "v7" and profile != initiator and "-bootstrap-peer" in bootstrap_options:
                index = bootstrap_options.index("-bootstrap-peer")
                profile_bootstrap_options = bootstrap_options[:index] + bootstrap_options[index + 2:]
            h.start_core(profile, mode=h.core_mode, disable_hole_punch=not relay_fixture,
                         relay_diagnostic=not relay_fixture,
                         fixed_quic_port=(LAB_ICE_FIXED_QUIC_PORTS[side]
                                          if fixed_quic_listener_ports else None),
                         extra_options=profile_bootstrap_options,
                         trace_profile=f"participant-{side}",
                         trace_role="invite-initiator" if profile == initiator else "invite-responder")
        sa, sb = h.wait_ready(a), h.wait_ready(b)
        if h.nat_recording_enabled:
            for profile in (a, b):
                record_start = h.start_nat_recording(profile, started)
                record_status = record_start.pop("status", "INCONCLUSIVE")
                h.emit(f"{scenario}.{stage}.nat-record-start.{profile[-1]}", record_status, started,
                       **record_start)
        pcp_readiness: dict[str, dict[str, Any]] = {}
        if pcp_gateway_mode != "disabled":
            pcp_sides = _pcp_gateway_participant_sides(pcp_gateway_mode, pcp_gateway_side)
            for side, profile in (("a", a), ("b", b)):
                pcp_readiness[side] = (wait_pcp_gateway_state(
                    h, profile, supported=pcp_gateway_mode == "supported")
                    if side in pcp_sides else {"status": "NOT_APPLICABLE"})
            h.emit(f"{scenario}.{stage}.pcp-gateway", "PASS", started,
                   mode=pcp_gateway_mode, gateway_side=pcp_gateway_side,
                   gateway_layer=pcp_gateway_layer,
                   participants=pcp_readiness,
                   endpoints_and_peer_ids_redacted=True)
        external_a = h.expected_external_stun_mode(a)
        external_b = h.expected_external_stun_mode(b)
        port_mapping_mode = "enabled" if pcp_gateway_mode != "disabled" else "disabled"
        config_a = verify_startup_config(sa, external_a, port_mapping_mode=port_mapping_mode,
                                         relay_mode="disabled",
                                         hole_punch_enabled=relay_fixture,
                                         expected_quic_port=(LAB_ICE_FIXED_QUIC_PORTS["a"]
                                                             if fixed_quic_listener_ports else None))
        config_b = verify_startup_config(sb, external_b, port_mapping_mode=port_mapping_mode,
                                         relay_mode="disabled",
                                         hole_punch_enabled=relay_fixture,
                                         expected_quic_port=(LAB_ICE_FIXED_QUIC_PORTS["b"]
                                                             if fixed_quic_listener_ports else None))
        aid, bid = peer_id(sa), peer_id(sb)
        if not aid or not bid or aid == bid:
            raise HarnessError("temporary v4 profiles did not create independent identities", "identity_check_failed")
        invite_creator_id, responder_id = (aid, bid) if direction == "a-to-b" else (bid, aid)
        h.emit(f"{scenario}.{stage}.readiness", "PASS", started,
               profile_count=3 if relay_fixture else 2,
               max_parallel_cores=3 if relay_fixture else 2,
               temporary_profiles=True, cold_genesis=True,
               requested_invite_direction=direction.upper(),
               core_start_order=core_start_order,
               peer_id_order="A_LT_B" if aid < bid else "B_LT_A",
               config_a=config_a, config_b=config_b,
               coordinator="opted-in-local-relay" if relay_fixture else "none",
               coordinator_direct_control=coordinator_direct_control,
               relay_reservations_required=relay_reservations_required,
               raw_peer_ids_and_addresses_redacted=True)
        relay_before = {a: 0, b: 0}
        coordinator_paths_by_profile: dict[str, list[dict[str, str]]] = {}
        coordinator_relay_role_by_profile: dict[str, bool] = {}
        participant_reachability_before_reservation: dict[str, dict[str, str]] = {}
        private_autonat_by_profile: dict[str, dict[str, Any]] = {}
        coordinator_profiles = ((initiator,) if protocol == "v7" else (a, b)) if relay_fixture else ()
        reservation_profiles = ((initiator,) if protocol == "v7" else (a, b)) if relay_fixture else ()
        if relay_fixture:
            for profile in coordinator_profiles:
                h.cli(profile, ["wait", "peer-connected", coordinator_peer], timeout=35)
                snapshot = wait_control_capability(h, profile, coordinator_peer,
                                                   "connection-coordination-v2")
                private_autonat_evidence: dict[str, Any] | None = None
                if require_private_autonat and profile == initiator:
                    private_snapshot, private_autonat_evidence = wait_private_relay_prerequisites(
                        h, profile, coordinator_peer, snapshot)
                    private_event = dict(private_autonat_evidence)
                    private_status = str(private_event.pop("status", "UNKNOWN"))
                    h.emit(f"{scenario}.{stage}.private-autonat", private_status, started, **private_event)
                    if private_snapshot is None:
                        raise HarnessError("fresh AutoNAT-v1 private reachability and direct Relay helper prerequisites were not observed",
                                           "private_autonat_prerequisite_missing", private_autonat_evidence)
                    private_autonat_by_profile[profile] = private_autonat_evidence
                    snapshot = private_snapshot
                coordinator_paths = active_paths(snapshot, coordinator_peer)
                coordinator_paths_by_profile[profile] = coordinator_paths
                coordinator_relay_role_by_profile[profile] = has_control_role(snapshot, coordinator_peer, "relay")
                participant_reachability_before_reservation[profile] = sanitized_reachability(snapshot)
                if require_private_autonat and profile == initiator and not coordinator_relay_role_by_profile[profile]:
                    raise HarnessError("authenticated helper did not advertise the Relay role in Control",
                                       "relay_control_role_missing", private_autonat_evidence or {})
                if wss_relay and not any(path["transport"].casefold() in {"wss", "libp2p-wss"}
                                         for path in coordinator_paths):
                    raise HarnessError("participant did not authenticate its coordinator over WSS",
                                       "wss_coordinator_path_missing")
                wait_for_reservation = (relay_reservations_required and profile in reservation_profiles
                                        and not relay_invite_without_reservation_wait)
                reservations = wait_relay_reservation(h, profile) if wait_for_reservation else snapshot
                if wait_for_reservation and relay_reservation_count(reservations) < 1:
                    raise HarnessError("participant did not reserve the local coordinator Relay",
                                       "relay_reservation_missing")
                relay_before[profile] = relay_reservation_count(reservations)
                if not is_connected(snapshot, coordinator_peer):
                    raise HarnessError("participant lost its coordinator connection before Invite",
                                       "coordinator_connection_missing")
            coordinator_service = {"service_status": "unknown", "served_reservations": None,
                                   "active_circuits": None}
            if coordinator_profile:
                coordinator_status = field(h.cli(coordinator_profile, ["status"], timeout=5), "data", {}) or {}
                coordinator_service = sanitized_relay_service(coordinator_status)
        if relay_fixture and protocol == "v7":
            for profile, target in ((a, bid), (b, aid)):
                snapshot = field(h.cli(profile, ["status"], timeout=5), "data", {}) or {}
                if is_connected(snapshot, target):
                    raise HarnessError("target peers connected before the signed v7 Invite exchange",
                                       "relay_target_connected_before_invite")
        h.emit(f"{scenario}.{stage}.coordinator-links", "PASS", started,
                   authenticated_participant_links=len(coordinator_profiles), v2_opt_in_capability_verified=True,
                   reservation_candidate_owner=("invite-initiator" if protocol == "v7" and relay_fixture else "both-participants"),
                   coordinator_relay_role_declared_by_a=coordinator_relay_role_by_profile.get(a),
                   coordinator_relay_role_declared_by_b=coordinator_relay_role_by_profile.get(b),
                   participant_reachability_before_reservation={
                       "a": participant_reachability_before_reservation.get(a, {}),
                       "b": participant_reachability_before_reservation.get(b, {})},
                   private_autonat_gate_b=private_autonat_by_profile.get(initiator),
                   relay_reservations_required=relay_reservations_required,
                   relay_reservations_verified=(True if relay_reservations_required
                                                and not relay_invite_without_reservation_wait else None),
                   reservation_wait_bypassed_for_timing_diagnostic=relay_invite_without_reservation_wait,
                   reservation_count_before_invite=relay_before.get(initiator) if relay_invite_without_reservation_wait else None,
                   coordinator_service=coordinator_service if relay_fixture else None,
                   wss_underlay_verified=(all(any(path["transport"].casefold() in {"wss", "libp2p-wss"}
                                                       for path in coordinator_paths_by_profile.get(profile, []))
                                              for profile in coordinator_profiles) if wss_relay else None),
                   coordinator_path_a=coordinator_paths_by_profile.get(a, []),
                   coordinator_path_b=coordinator_paths_by_profile.get(b, []),
                   peer_ids_and_addresses_redacted=True)
        if h.core_mode == "lab":
            for profile in (a, b):
                if h.needs_pre_invite_observer_probe(profile):
                    observe_lab_stun(h, profile, started, f"{scenario}.{stage}.local_stun.{profile[-1]}")

        invite_path = h.config_root / f"{suffix}.{stage}-invite"
        accept_path = h.config_root / f"{suffix}.{stage}-accept"
        multi_observer_profiles = (h.core_mode == "lab" and any(
            (h.lab_observer(profile) or {}).get("observer_ips") is not None for profile in (initiator, responder)))
        external_before = ({profile: h.external_stun_summary(profile) for profile in (initiator, responder)}
                           if multi_observer_profiles else {})
        if v6_lab_predictor:
            creator_side = "a" if initiator == a else "b"
            method = (h.lab_predictive_method
                      if h.lab_predictive_side in {"both", creator_side} else "none")
            seed = h.lab_predictive_seed
            create_command = ["invite", "v6", method, str(seed), "--output", str(invite_path)]
        elif protocol == "v7":
            # Bare `invite` is the supported current user flow. Keep this
            # runner on the standard production binary and do not parse v7's
            # compact signed payload for candidate decisions.
            method = "none"
            create_command = ["invite", "--output", str(invite_path)]
        else:
            method = "none"
            create_command = ["invite", protocol, "--output", str(invite_path)]
        created = h.cli(initiator, create_command, timeout=30, allow_error=v6_lab_predictor)
        if v6_lab_predictor and not field(created, "ok", False):
            raise HarnessError("laboratory v6 prediction could not be bound to its signed socket candidates",
                               str(field(created, "code", "invite_v6_create_failed")),
                               v6_prediction_failure_diagnostic(created))
        if multi_observer_profiles:
            current = h.external_stun_summary(initiator)
            previous = external_before.get(initiator, {})
            request_delta = max(0, current.get("request_count", 0) - previous.get("request_count", 0))
            observation_summary = h.nat_prediction_observation_summary(initiator)
            h.emit(f"{scenario}.{stage}.external-stun-observations",
                   "CAPTURED" if current["status"] == "CAPTURED" else "INCONCLUSIVE", started,
                   participant="initiator", probe_requests_delta=request_delta,
                   fresh_socket_observation_count=current.get("fresh_observation_count"),
                   predictor_input=observation_summary,
                   last_result=current.get("last_result", "unknown"),
                   endpoints_and_provider_values_redacted=True)
        invite_meta = validate_token_file(invite_path, f"prnlconnect://session/{wire_protocol}/invite/")
        invite_candidates = candidate_summary_for_protocol(invite_path, protocol)
        invite_session = field(field(created, "data", {}), "session", {}) or {}
        signed_relay_count = (signed_v7_relay_candidate_count(created) if protocol == "v7"
                              else invite_candidates["candidate_sources"].get("relay-reservation", 0))
        session_id = str(field(invite_session, "id", ""))
        if not session_id or field(invite_session, "peer_id", ""):
            raise HarnessError(f"{stage} Invite did not create an unpinned local session", f"{stage}_invite_contract_invalid")
        if relay_fixture and protocol != "v7" and invite_candidates["coordinator_count"] < 1:
            raise HarnessError("v4 Invite omitted the explicitly opted-in connected coordinator",
                               "v4_coordinator_entry_missing")
        invite_uri = invite_path.read_text(encoding="ascii").rstrip("\n")
        h.emit(f"{scenario}.{stage}.invite", "PASS", started, invite_bytes=invite_meta["bytes"],
               invite_sha256=invite_meta["sha256"], candidate_count=invite_candidates["candidate_count"],
               candidate_sources=invite_candidates["candidate_sources"],
               candidate_transports=invite_candidates["candidate_transports"],
               candidate_families=invite_candidates["candidate_families"],
               ice_candidate_count=invite_candidates["ice_candidate_count"],
               prediction_candidate_count=invite_candidates.get("prediction_candidate_count", 0),
               prediction_models=invite_candidates.get("prediction_models", []),
               webrtc_direct_candidate_count=invite_candidates.get("webrtc_direct_candidate_count", 0),
               prediction_provenance=("unknown" if invite_candidates.get("prediction_candidate_count") is None
                                      else "signed-predicted-unverified"
                                      if invite_candidates.get("prediction_candidate_count", 0) else "none"),
               initial_candidate_fresh_remaining_seconds=bounded_deadline_remaining_seconds(
                   field(invite_session, "candidate_fresh_until")),
               initial_parent_invite_remaining_seconds=bounded_deadline_remaining_seconds(
                   field(invite_session, "expires_at")),
               coordinator_count=invite_candidates["coordinator_count"],
               relay_reservation_count_before_invite=(relay_before.get(initiator)
                                                      if relay_invite_without_reservation_wait else None),
               signed_relay_candidate_count=signed_relay_count,
               signed_relay_candidate_count_source=(
                   ("core-signed-snapshot" if signed_relay_count is not None else "core-session-field-unavailable")
                   if protocol == "v7" else "bounded-token-summary"),
               recipient_preselected=False, invite_values_and_peer_ids_redacted=True)

        if relay_invite_without_reservation_wait:
            current = field(h.cli(initiator, ["status"], timeout=5), "data", {}) or {}
            h.emit(f"{scenario}.{stage}.reservation-after-signed-invite", "CAPTURED", started,
                   reservation_count_after_signing=relay_reservation_count(current),
                   signed_invite_relay_candidate_count=signed_relay_count,
                   current_status_is_not_used_to_rewrite_signed_invite=True,
                   raw_candidates_and_peer_ids_redacted=True)

        if invite_accept_delay_ms:
            time.sleep(invite_accept_delay_ms / 1000.0)
            h.emit(f"{scenario}.{stage}.invite-accept-delay", "PASS", started,
                   delay_ms=invite_accept_delay_ms, invite_values_and_peer_ids_redacted=True)
        if invite_accept_delay_seconds:
            time.sleep(invite_accept_delay_seconds)
            verify_delayed_accept_core_health(h, (a, b))
            h.emit(f"{scenario}.{stage}.invite-accept-delay", "PASS", started,
                   delay_seconds=invite_accept_delay_seconds,
                   parent_lifetime_seconds=5400, active_window_starts_after_accept=True,
                   both_core_processes_alive=True, both_ipc_endpoints_ready=True,
                   invite_values_and_peer_ids_redacted=True)

        accepted = h.cli(responder, ["connect", invite_uri, "--confirm-peer", invite_creator_id,
                                    "--output", str(accept_path)], timeout=30,
                           allow_error=v6_lab_predictor)
        if v6_lab_predictor and not field(accepted, "ok", False):
            raise HarnessError("laboratory v6 prediction could not be bound while accepting signed candidates",
                               str(field(accepted, "code", "invite_v6_accept_failed")),
                               v6_prediction_failure_diagnostic(accepted))
        if multi_observer_profiles:
            current = h.external_stun_summary(responder)
            previous = external_before.get(responder, {})
            request_delta = max(0, current.get("request_count", 0) - previous.get("request_count", 0))
            observation_summary = h.nat_prediction_observation_summary(responder)
            h.emit(f"{scenario}.{stage}.external-stun-observations",
                   "CAPTURED" if current["status"] == "CAPTURED" else "INCONCLUSIVE", started,
                   participant="responder", probe_requests_delta=request_delta,
                   fresh_socket_observation_count=current.get("fresh_observation_count"),
                   predictor_input=observation_summary,
                   last_result=current.get("last_result", "unknown"),
                   endpoints_and_provider_values_redacted=True)
        accept_meta = validate_token_file(accept_path, f"prnlconnect://session/{wire_protocol}/accept/")
        accept_candidates = candidate_summary_for_protocol(accept_path, protocol)
        responder_session = field(field(accepted, "data", {}), "session", {}) or {}
        if (field(responder_session, "id", "") != session_id
                or field(responder_session, "peer_id", "") != invite_creator_id):
            raise HarnessError(f"{stage} Accept did not preserve the confirmed identity and Invite session",
                               f"{stage}_accept_binding_invalid")
        accept_uri = accept_path.read_text(encoding="ascii").rstrip("\n")
        if protocol != "v7":
            write_candidate_correlation_sidecar(h.config_root.parent, direction,
                                                invite_path, accept_path)
        h.emit(f"{scenario}.{stage}.accept", "PASS", started, accept_bytes=accept_meta["bytes"],
               accept_sha256=accept_meta["sha256"], explicit_identity_confirmation=True,
               candidate_count=accept_candidates["candidate_count"],
               candidate_sources=accept_candidates["candidate_sources"],
               candidate_transports=accept_candidates["candidate_transports"],
               candidate_families=accept_candidates["candidate_families"],
               ice_candidate_count=accept_candidates["ice_candidate_count"],
               prediction_candidate_count=accept_candidates.get("prediction_candidate_count", 0),
               prediction_models=accept_candidates.get("prediction_models", []),
               webrtc_direct_candidate_count=accept_candidates.get("webrtc_direct_candidate_count", 0),
               prediction_provenance=("unknown" if accept_candidates.get("prediction_candidate_count") is None
                                      else "signed-predicted-unverified"
                                      if accept_candidates.get("prediction_candidate_count", 0) else "none"),
               accept_candidate_fresh_remaining_seconds=bounded_deadline_remaining_seconds(
                   field(responder_session, "candidate_fresh_until")),
               accept_values_and_peer_ids_redacted=True)

        connectivity_started = time.monotonic()
        connected = h.cli(initiator, ["connect", accept_uri, "--confirm-peer", responder_id],
                          timeout=_active_connect_cli_timeout(timeout))
        v7_delayed_exchange: dict[str, Any] = {"status": "NOT_APPLICABLE"}
        if protocol == "v7" and invite_accept_delay_seconds:
            v7_delayed_exchange = exchange_delayed_v7_refresh(
                h, initiator, responder, connected, session_id, scenario, started)
        barrier_dir = h.lab_v5_check_barrier_dir if protocol in {"v5", "v6"} else None
        if barrier_dir is not None:
            barrier_started = time.monotonic()
            ready_files = [barrier_dir / "invite-initiator.ready", barrier_dir / "invite-responder.ready"]
            while time.monotonic() - barrier_started < 5.0:
                if all(path.is_file() and not path.is_symlink()
                       and path.stat().st_mode & 0o777 == 0o600 and path.stat().st_size == 0
                       for path in ready_files):
                    break
                if any(h.processes.get(profile) is None or h.processes[profile].poll() is not None
                       for profile in (a, b)):
                    raise HarnessError("a Core exited before reaching the test-only ICE barrier",
                                       "v5_ice_barrier_core_exited")
                time.sleep(0.02)
            else:
                raise HarnessError("both v5 ICE workers did not reach the test-only barrier",
                                   "v5_ice_barrier_timeout")
            install_v5_stable_mapping_after_gather(h, (a, b), started,
                                                   f"{scenario}.{stage}.mapping-after-gather")
            release = barrier_dir / "release"
            try:
                descriptor = os.open(release, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
                os.close(descriptor)
            except OSError as exc:
                raise HarnessError("the test-only ICE barrier could not be released",
                                   "v5_ice_barrier_release_failed") from exc
            h.emit(f"{scenario}.{stage}.ice-check-barrier", "PASS", started,
                   both_workers_ready=True, release_after_signed_candidate_exchange=True,
                   production_signaling_unchanged=True)
        initial = field(field(connected, "data", {}), "session", {}) or {}
        if field(initial, "id", "") != session_id:
            raise HarnessError(f"{stage} connect did not remain bound to the local Invite", f"{stage}_session_mismatch")
        try:
            remaining_timeout = timeout
            if protocol == "v7":
                remaining_timeout = max(0.0, timeout - (time.monotonic() - connectivity_started))
                if remaining_timeout <= 0:
                    raise HarnessError("candidate refresh/readiness consumed the active connectivity window",
                                       "v7_connectivity_window_expired")
            sa, sb, session = wait_v4_connectivity(h, a, b, aid, bid, initiator, session_id,
                                                   responder_id, remaining_timeout, protocol_version)
        except HarnessError as exc:
            if relay_fixture and protocol != "v7":
                diagnostic = dict(exc.diagnostic or {})
                diagnostic["coordinator_grant_events"] = v4_coordinator_grant_observation(
                    h, initiator, responder)
                raise HarnessError(str(exc), exc.code, diagnostic, exc.operation) from exc
            if relay_fixture and protocol == "v7":
                diagnostic = dict(exc.diagnostic or {})
                diagnostic["coordinator_grant_events"] = v7_coordinator_grant_observation(
                    h, initiator, responder, session_id)
                raise HarnessError(str(exc), exc.code, diagnostic, exc.operation) from exc
            raise
        if relay_fixture and relay_reservations_required:
            sa, sb = wait_hole_punch_result(h, a, b)
        coordinator_removed = False
        warm_recovery_ms: int | None = None
        if coordinator_remove_before_recovery:
            if h.nat_recording_enabled:
                diagnostic = h.stop_and_summarize_nat_recording(coordinator_profile, started)
                if diagnostic is not None:
                    h.emit(f"coordinator.{stage}.nat-record",
                           str(diagnostic.get("status", "INCONCLUSIVE")), started,
                           diagnostic=diagnostic, profile_name_redacted=True)
            if not h.stop_core(coordinator_profile):
                raise HarnessError("coordinator Core did not stop cleanly after target authentication",
                                   "coordinator_stop_failed")
            h.coordinator_stopped = True
            removal_deadline = time.monotonic() + 10.0
            while time.monotonic() < removal_deadline:
                sa = field(h.cli(a, ["status"], timeout=4), "data", {})
                sb = field(h.cli(b, ["status"], timeout=4), "data", {})
                target_direct = all(
                    is_connected(snapshot, bid if profile == a else aid)
                    and any(path["connection_type"].casefold() == "direct"
                            for path in active_paths(snapshot, bid if profile == a else aid))
                    for profile, snapshot in ((a, sa), (b, sb)))
                coordinator_absent = not is_connected(sa, coordinator_peer) and not is_connected(sb, coordinator_peer)
                if target_direct and coordinator_absent:
                    coordinator_removed = True
                    break
                time.sleep(0.1)
            if not coordinator_removed:
                raise HarnessError("authenticated target Direct did not remain after coordinator shutdown",
                                   "coordinator_removal_direct_not_preserved")
            h.emit(f"{scenario}.{stage}.coordinator-removed", "PASS", started,
                   coordinator_process_stopped=True, coordinator_disconnected_both_peers=True,
                   authenticated_target_direct_preserved_both_peers=True,
                   target_user_payload_not_sent_before_removal=True)
            recovery_started = time.monotonic()
            disconnect_result = h.cli(initiator, ["disconnect", responder_id], timeout=10)
            disconnect_data = field(disconnect_result, "data", {}) or {}
            if field(disconnect_data, "connected", True) is not False:
                raise HarnessError("controlled target disconnect did not close the initiator path",
                                   "warm_recovery_disconnect_not_observed")
            recovery_deadline = recovery_started + 15.0
            connected_again = False
            paths_again: list[dict[str, str]] = []
            while time.monotonic() < recovery_deadline:
                sa = field(h.cli(a, ["status"], timeout=4), "data", {})
                sb = field(h.cli(b, ["status"], timeout=4), "data", {})
                process_a, process_b = h.processes.get(a), h.processes.get(b)
                if (process_a is None or process_a.poll() is not None
                        or process_b is None or process_b.poll() is not None):
                    raise HarnessError("participant Core exited during warm reconnect without coordinator",
                                       "warm_recovery_core_exit")
                connected_again = is_connected(sa, bid) and is_connected(sb, aid)
                paths_again = active_paths(sa, bid) + active_paths(sb, aid)
                if connected_again and paths_again and all(
                        path["connection_type"].casefold() == "direct" for path in paths_again):
                    break
                time.sleep(0.1)
            if not connected_again or not paths_again or any(
                    path["connection_type"].casefold() != "direct" for path in paths_again):
                raise HarnessError("warm Recovery did not restore authenticated Direct without coordinator",
                                   "warm_recovery_without_coordinator_timeout")
            warm_recovery_ms = max(0, round((time.monotonic() - recovery_started) * 1000))
            coordinator_absent = not is_connected(sa, coordinator_peer) and not is_connected(sb, coordinator_peer)
            if not coordinator_absent:
                raise HarnessError("participant reconnected to the coordinator during coordinator-free Recovery",
                                   "coordinator_reconnected_during_warm_recovery")
            h.emit(f"{scenario}.{stage}.warm-reconnect-without-coordinator", "PASS", started,
                   controlled_disconnect_requested=True, disconnected_cli_reported_closed=True,
                   authenticated_direct_restored_both_peers=True, coordinator_absent_both_peers=True,
                   nat_state_preserved=True, elapsed_ms=warm_recovery_ms)
        paths_a, paths_b = active_paths(sa, bid), active_paths(sb, aid)
        path_a = next((path for path in paths_a if path["connection_type"].casefold() == "direct"),
                      paths_a[0] if paths_a else active_path(sa, bid))
        path_b = next((path for path in paths_b if path["connection_type"].casefold() == "direct"),
                      paths_b[0] if paths_b else active_path(sb, aid))
        actual_dialer = infer_connection_dialer(path_a, path_b)
        dcutr_evidence = (dcutr_evidence_summary(h, a, bid) + dcutr_evidence_summary(h, b, aid)
                          if relay_fixture else [])
        hp_a = field(sa, "holepunch", {}) or {}
        hp_b = field(sb, "holepunch", {}) or {}
        dcutr_successes = max(int(field(hp_a, "successes", 0) or 0),
                              int(field(hp_b, "successes", 0) or 0))
        dcutr_failures = max(int(field(hp_a, "failures", 0) or 0),
                             int(field(hp_b, "failures", 0) or 0))
        if any(item["dcutr_result"] == "succeeded" for item in dcutr_evidence) or dcutr_successes:
            dcutr_outcome = "SUCCEEDED"
        elif any(item["dcutr_result"] in {"failed", "setup-failed", "candidate-unavailable"}
                 for item in dcutr_evidence) or dcutr_failures:
            dcutr_outcome = "FAILED"
        else:
            dcutr_outcome = "NOT_OBSERVED" if relay_fixture else "DISABLED"
        dcutr_failure_categories = sorted({item["failure_category"] for item in dcutr_evidence
                                           if item["failure_category"] != "none"})
        direct_tcp_a = any(path["connection_type"].casefold() == "direct"
                           and path["transport"].casefold() == "tcp" for path in paths_a)
        direct_tcp_b = any(path["connection_type"].casefold() == "direct"
                           and path["transport"].casefold() == "tcp" for path in paths_b)
        relay_target_a = any(path["connection_type"].casefold() in {"relayed", "direct + relayed"}
                             for path in paths_a)
        relay_target_b = any(path["connection_type"].casefold() in {"relayed", "direct + relayed"}
                             for path in paths_b)
        tcp_dcutr_confirmed = (relay_fixture and dcutr_outcome == "SUCCEEDED"
                               and direct_tcp_a and direct_tcp_b)
        relay_target_path_preserved = relay_fixture and relay_target_a and relay_target_b
        relay_fallback_after_dcutr_failure = (dcutr_outcome == "FAILED" and relay_target_path_preserved)
        if relay_reservations_required:
            participant_statuses = {a: sa, b: sb}
            relay_preserved = all(relay_reservation_count(participant_statuses[profile]) > 0
                                  for profile in reservation_profiles)
        else:
            relay_preserved = None
        valid_paths = {"direct", "relayed", "direct + relayed"}
        if path_a["connection_type"].casefold() not in valid_paths or path_b["connection_type"].casefold() not in valid_paths:
            raise HarnessError(f"{stage} did not expose an authenticated Direct or Relay target path", f"{stage}_path_not_confirmed")
        if wss_relay and (path_a["connection_type"].casefold() != "relayed"
                          or path_b["connection_type"].casefold() != "relayed"
                          or direct_tcp_a or direct_tcp_b or not relay_target_path_preserved):
            raise HarnessError(f"{stage} target path was not exclusively authenticated through the WSS-backed Relay",
                               "wss_relay_target_path_unconfirmed")
        if not relay_reservations_required and (path_a["connection_type"].casefold() != "direct"
                                                or path_b["connection_type"].casefold() != "direct"):
            raise HarnessError(f"{stage} direct-path control did not establish an authenticated Direct path",
                               f"{stage}_path_not_direct")
        ping_a = h.cli(a, ["ping", bid], timeout=15)
        ping_b = h.cli(b, ["ping", aid], timeout=15)
        chat_a = run_chat_check(h, a, b, aid, bid, f"{scenario}-{stage}-chat-ab")
        chat_b = run_chat_check(h, b, a, bid, aid, f"{scenario}-{stage}-chat-ba")
        long_session_result: dict[str, Any] | None = None
        if session_hold_seconds:
            long_session_result = run_v7_long_session_hold(h, a, b, aid, bid, session_hold_seconds)
        warm_recovery_result: dict[str, Any] | None = None
        if warm_recovery:
            warm_recovery_result = run_warm_state_recovery(
                h, a, b, aid, bid, session, timeout=timeout,
                change_generation=warm_generation_change, cycles=warm_recovery_cycles)
        coordinator_grant_flow = "NOT_APPLICABLE"
        if relay_fixture and protocol == "v7":
            grant_observation = v7_coordinator_grant_observation(h, initiator, responder, session_id)
            coordinator_grant_flow = str(grant_observation.get("result", "UNKNOWN"))
            grant_status = "PASS" if coordinator_grant_flow == "AUTHORIZED_AND_RECEIVED" else (
                "NOT_OBSERVED" if coordinator_grant_flow == "NO_GRANT_EVENT_OBSERVED" else "INCONCLUSIVE")
            h.emit(f"{scenario}.{stage}.coordinator-grant", grant_status, started,
                   result=coordinator_grant_flow,
                   initiator_authorized=bool(grant_observation.get("initiator_authorized", False)),
                   responder_grant_received=bool(grant_observation.get("responder_grant_received", False)),
                   session_correlated=bool(grant_observation.get("session_correlated", False)),
                   event_payloads_retained=False)
        elif relay_fixture:
            inviter_events, responder_events = event_kinds(h, initiator), event_kinds(h, responder)
            grant_authorized = "interactive-v4-coordinator-grant-authorized" in inviter_events
            grant_received = "interactive-v4-coordinator-grant-received" in responder_events
            coordinator_grant_flow = ("PASS" if grant_authorized and grant_received else
                                      "NOT_TRIGGERED" if not grant_authorized and not grant_received else
                                      "INCONCLUSIVE")
            grant_status = "PASS" if coordinator_grant_flow == "PASS" else (
                "NOT_RUN" if coordinator_grant_flow == "NOT_TRIGGERED" else "INCONCLUSIVE")
            h.emit(f"{scenario}.{stage}.coordinator-grant", grant_status, started,
                   inviter_authorization_accepted=grant_authorized,
                   responder_grant_received=grant_received,
                   event_values_and_peer_ids_redacted=True)
        elapsed = max(0, round((time.monotonic() - connectivity_started) * 1000))
        responder_proof_session = v4_session(h, responder, session_id, protocol_version)
        h.emit(f"{scenario}.{stage}.authentication", "PASS", started,
               authenticated_expected_peer=True, transport_authenticated=True, proof_complete=True,
               session_proof="PASS", initiator_session_state=str(field(session, "state", "unknown")),
               responder_proof_response_state=str(field(responder_proof_session, "state", "unknown")),
               path_a=path_a, path_b=path_b, actual_connection_dialer=actual_dialer,
               all_authenticated_paths_a=paths_a, all_authenticated_paths_b=paths_b,
               direct_tcp_path_a=direct_tcp_a, direct_tcp_path_b=direct_tcp_b,
               tcp_dcutr_upgrade_confirmed=tcp_dcutr_confirmed,
               relay_target_path_a=relay_target_a, relay_target_path_b=relay_target_b,
               relay_target_path_preserved=relay_target_path_preserved,
               relay_fallback_after_dcutr_failure=relay_fallback_after_dcutr_failure,
               dcutr_outcome=dcutr_outcome, dcutr_failure_categories=dcutr_failure_categories,
               dcutr_events=len(dcutr_evidence), direct_upgrade_confirmed=dcutr_outcome == "SUCCEEDED",
               requested_invite_direction=direction.upper(), peer_id_order="A_LT_B" if aid < bid else "B_LT_A",
               control_synced_both_directions=True, ping_both_directions=True,
               ping_rtt_ms=[field(field(ping_a, "data", {}), "rtt_ms", None),
                            field(field(ping_b, "data", {}), "rtt_ms", None)],
               chat_both_directions=True, connectivity_duration_ms=elapsed,
               invite_candidate_count=invite_candidates["candidate_count"],
               invite_exchange_count=2,
               v7_delayed_refresh_exchange=v7_delayed_exchange,
               relay="available-on-local-coordinator" if relay_fixture else "disabled",
               coordinator="opted-in-entry-present" if relay_fixture else "none",
               coordinator_grant_flow=coordinator_grant_flow,
               coordinator_removed_after_direct=coordinator_removed,
               warm_reconnect_without_coordinator_ms=warm_recovery_ms,
               wss_relay_underlay=wss_relay,
               core_session_diagnostics={
                   "initiator": interactive_session_diagnostics(session),
                   "responder": interactive_session_diagnostics(responder_proof_session),
               },
               warm_recovery=warm_recovery_result,
               long_session=long_session_result,
               prediction_models_emitted={
                   "invite": bounded_prediction_models(invite_candidates),
                   "accept": bounded_prediction_models(accept_candidates),
               },
               prediction_candidate_counts={
                   "invite": invite_candidates.get("prediction_candidate_count", 0),
                   "accept": accept_candidates.get("prediction_candidate_count", 0),
               },
               coordinator_paths_a=coordinator_paths_by_profile.get(a, []),
               coordinator_paths_b=coordinator_paths_by_profile.get(b, []),
               relay_reservations_before=relay_before,
               relay_reservations_required=relay_reservations_required,
               relay_preserved_after_connect=relay_preserved,
               ice_status=str(field(session, "ice_status", "not reported")),
               ice_nominated=bool(field(session, "ice_nominated", False)),
               ice_quic_path_matched=bool(field(session, "ice_quic_path_matched", False)),
               ice_candidate_count=max(0, min(16, int(field(session, "ice_candidate_count", 0) or 0))),
               raw_peer_ids_and_addresses_redacted=True)
        h.emit(f"{scenario}.{stage}.chat", "PASS", started, bidirectional=True, acknowledged=True,
               payload_bytes_each_direction=[chat_a["payload_bytes"], chat_b["payload_bytes"]],
               sha256_verified=True)
        warm_fast_path_result = None
        if warm_fast_path:
            warm_fast_path_result = run_v7_warm_fast_path(
                h, scenario, direction, a, b, aid, bid, initiator, responder,
                invite_creator_id, responder_id, timeout, warm_fast_path_delay_ms)
        return {"status": "PASS", "direction": direction, "transport_a": path_a["transport"],
                "transport_b": path_b["transport"], "actual_dialer": actual_dialer,
                "proof_complete": True, "connectivity_duration_ms": elapsed,
                "dcutr_outcome": dcutr_outcome, "direct_tcp_path_a": direct_tcp_a,
                "direct_tcp_path_b": direct_tcp_b, "tcp_dcutr_upgrade_confirmed": tcp_dcutr_confirmed,
                "relay_target_path_preserved": relay_target_path_preserved,
                "relay_fallback_after_dcutr_failure": relay_fallback_after_dcutr_failure,
                "coordinator_grant_flow": coordinator_grant_flow,
                "pcp_gateway_state": pcp_readiness,
                "coordinator_removed_after_direct": coordinator_removed,
                "warm_reconnect_without_coordinator_ms": warm_recovery_ms,
                "warm_recovery": warm_recovery_result,
                "long_session": long_session_result,
                "v7_delayed_refresh_exchange": v7_delayed_exchange,
                "warm_fast_path": warm_fast_path_result,
                "wss_relay_underlay": wss_relay,
                "relay_preserved_after_connect": relay_preserved if relay_fixture else None}
    finally:
        if h.nat_recording_enabled:
            for profile in (a, b):
                diagnostic = h.stop_and_summarize_nat_recording(profile, started)
                if diagnostic is not None:
                    h.emit(f"{scenario}.{stage}.nat-record.{profile[-1]}",
                           str(diagnostic.get("status", "INCONCLUSIVE")), started,
                           diagnostic=diagnostic, profile_name_redacted=True)
        clean_a = h.stop_core(a)
        clean_b = h.stop_core(b)
        h.emit(f"{scenario}.{stage}.cleanup.{direction}", "PASS" if clean_a and clean_b else "FAIL", started,
               temporary_profiles_only=True, core_a_stopped=clean_a, core_b_stopped=clean_b)
        if not (clean_a and clean_b):
            raise HarnessError(f"one or more {stage} harness-owned Core processes did not stop cleanly", "cleanup_failed")


def local_v4_suite(args: argparse.Namespace) -> int:
    protocol = getattr(args, "invite_protocol", "v4")
    require_private_autonat = bool(getattr(args, "require_private_autonat", False))
    if protocol not in {"v4", "v5", "v6", "v7"}:
        raise HarnessError("local interactive suite is outside the allowlist", "invalid_invite_protocol")
    predictive_method = getattr(args, "predictive_method", "none")
    predictive_side = getattr(args, "predictive_side", "both")
    predictive_seed = getattr(args, "predictive_seed", 0)
    if (predictive_method not in {"none", "n_plus_1", "evm", "psm"}
            or predictive_side not in {"a", "b", "both"} or not 0 <= predictive_seed <= 2**63 - 1):
        raise HarnessError("laboratory predictive method, side, or seed is outside bounds",
                           "predictive_argument_invalid")
    if protocol in {"v6", "v7"} and args.core_mode != "lab":
        raise HarnessError("Invite v6/v7 Core validation requires an isolated laboratory network",
                           "lab_mode_required")
    if require_private_autonat and (
            protocol != "v7" or args.core_mode != "lab" or not args.three_core_relay
            or not args.wss_relay or args.direction != "b-to-a" or not args.nat_inspector_record):
        raise HarnessError("measured-private AutoNAT requires one recorded v7 B-to-A WSS three-Core lab run",
                           "private_autonat_fixture_invalid")
    if getattr(args, "relay_invite_without_reservation_wait", False) and (
            protocol != "v7" or args.core_mode != "lab" or not args.three_core_relay
            or not args.wss_relay or not args.direction or not args.nat_inspector_record
            or args.coordinator_direct_control):
        raise HarnessError("reservation-timing control requires one recorded directional v7 WSS three-Core lab run",
                           "relay_invite_timing_fixture_invalid")
    if protocol == "v6" and predictive_method != "none" and args.core_mode != "lab":
        raise HarnessError("test-only predictive inputs require the isolated Core build",
                           "lab_mode_required")
    if protocol != "v6" and (predictive_method != "none" or predictive_side != "both"):
        raise HarnessError("predictive arguments apply only to the laboratory v6 protocol",
                           "predictive_argument_invalid")
    if getattr(args, "coordinator_remove_before_recovery", False) and (
            not args.three_core_relay or not args.coordinator_direct_control or args.wss_relay):
        raise HarnessError("coordinator-free warm Recovery requires the non-Relay direct-control fixture",
                           "coordinator_fixture_invalid")
    warm_recovery = bool(getattr(args, "warm_recovery", False))
    warm_recovery_cycles = int(getattr(args, "warm_recovery_cycles", 1) or 1)
    warm_generation_change = bool(getattr(args, "warm_generation_change", False))
    session_hold_seconds = int(getattr(args, "session_hold_seconds", 0) or 0)
    warm_fast_path = bool(getattr(args, "warm_fast_path", False))
    warm_fast_path_delay_ms = int(getattr(args, "warm_fast_path_delay_ms", 0) or 0)
    if not 0 <= warm_fast_path_delay_ms <= 5000 or (warm_fast_path_delay_ms and not warm_fast_path):
        raise HarnessError("warm Fast Path diagnostic delay must be 1..5000 ms and requires warm Fast Path",
                           "warm_fast_path_delay_invalid")
    if warm_generation_change and not warm_recovery:
        raise HarnessError("network-generation Recovery requires warm Recovery",
                           "warm_generation_fixture_invalid")
    if not 1 <= warm_recovery_cycles <= 3 or (warm_recovery_cycles > 1 and not warm_recovery):
        raise HarnessError("warm Recovery cycle count is outside the registered bound",
                           "warm_recovery_cycle_bound_invalid")
    if not 0 <= session_hold_seconds <= 1500 or (session_hold_seconds and (
            protocol != "v7" or args.core_mode != "lab" or not args.direction
            or args.three_core_relay or args.wss_relay or warm_recovery or warm_generation_change
            or warm_fast_path or getattr(args, "invite_accept_delay_seconds", 0)
            or not getattr(args, "nat_inspector_record", False))):
        raise HarnessError("bounded long session requires one recorded independent default v7 lab direction",
                           "unsupported_long_session_scenario")
    if warm_recovery and (protocol != "v7" or args.three_core_relay or args.wss_relay
                          or getattr(args, "coordinator_remove_before_recovery", False)
                          or getattr(args, "invite_accept_delay_seconds", 0) or warm_fast_path
                          or session_hold_seconds):
        raise HarnessError("v7 warm Recovery requires an independent two-Core current-default run",
                           "unsupported_v7_lab_scenario")
    if warm_fast_path and (protocol != "v7" or not getattr(args, "direction", "")
                           or args.three_core_relay or args.wss_relay or args.coordinator_direct_control
                           or getattr(args, "coordinator_remove_before_recovery", False)
                           or warm_recovery or warm_generation_change
                           or getattr(args, "invite_accept_delay_ms", 0)
                           or getattr(args, "invite_accept_delay_seconds", 0)
                           or getattr(args, "pcp_gateway_mode", "disabled") != "disabled"):
        raise HarnessError("v7 warm Fast Path requires one isolated two-Core default-transport direction",
                           "unsupported_v7_lab_scenario")
    accept_delay_seconds = getattr(args, "invite_accept_delay_seconds", 0)
    if not 0 <= accept_delay_seconds <= 5280 or (
            accept_delay_seconds and (protocol != "v7" or args.three_core_relay or args.wss_relay
                                      or getattr(args, "invite_accept_delay_ms", 0))):
        raise HarnessError("long Invite delay is limited to no-coordinator Invite v7 runs",
                           "invalid_invite_accept_delay")
    stage = protocol
    owned_root = not args.work_dir
    run_root = Path(args.work_dir).resolve() if args.work_dir else create_task_temp(f"prnl-{stage}-")
    run_root.mkdir(parents=True, exist_ok=True, mode=0o700)
    config_root = run_root / "config"
    binary = Path(args.binary).resolve()
    if args.core_mode == "lab":
        barrier_text = os.environ.get("PRNL_LAB_V5_CHECK_BARRIER_DIR", "")
        verify_core_experiment_binary(
            binary, args.commit,
            lab_only_required=(predictive_method != "none" or bool(barrier_text)),
        )
    h = ResearchHarness(binary, config_root, Path(args.results).resolve(),
                        core_launcher=Path(args.core_launcher) if args.core_launcher else None,
                        core_mode=args.core_mode, run_id=args.run_id)
    h.lab_predictive_method = predictive_method
    h.lab_predictive_side = predictive_side
    h.lab_predictive_seed = predictive_seed
    h.nat_recording_enabled = bool(getattr(args, "nat_inspector_record", False))
    barrier_text = os.environ.get("PRNL_LAB_V5_CHECK_BARRIER_DIR", "")
    if barrier_text:
        expected_barrier = run_root / "v5-check-barrier"
        barrier_dir = Path(barrier_text)
        if (protocol not in {"v5", "v6"} or args.core_mode != "lab" or not barrier_dir.is_absolute()
                or barrier_dir != expected_barrier or barrier_dir.exists() or barrier_dir.is_symlink()):
            raise HarnessError("test-only v5 ICE barrier is outside its isolated work directory",
                               "v5_ice_barrier_path_invalid")
        barrier_dir.mkdir(mode=0o700)
        os.chmod(barrier_dir, 0o700)
        h.lab_v5_check_barrier_dir = barrier_dir
    started = time.monotonic()
    h.emit("environment", "PASS", started, commit=args.commit, source_state=args.source_state,
           binary_sha256=hashlib.sha256(binary.read_bytes()).hexdigest(), architecture=platform.machine(),
           config_isolated=True, max_parallel_cores=3 if args.three_core_relay else 2,
           invite_protocol=("laboratory-v6-synthetic-predictor" if protocol == "v6" and predictive_method != "none"
                            else "v6-standard-core-observation-driven" if protocol == "v6"
                            else "v7-current-default-user-flow" if protocol == "v7"
                            else f"{stage}-unpinned"),
           predictive_method=predictive_method if protocol == "v6" else "not-applicable",
           predictive_side=predictive_side if protocol == "v6" else "not-applicable",
           resources=local_resource_summary(binary.parent))
    outcomes: list[dict[str, Any]] = []
    failed = False
    directions = (args.direction,) if args.direction else ("a-to-b", "b-to-a")
    wss_relay = bool(getattr(args, "wss_relay", False))
    coordinator = f"{stage}-relay-coordinator"
    coordinator_started = False
    coordinator_peer = ""
    bootstrap_address = ""
    try:
        if args.coordinator_direct_control and not args.three_core_relay:
            raise HarnessError("direct coordinator control requires the three-Core fixture",
                               "coordinator_fixture_invalid")
        if args.three_core_relay:
            if args.core_mode != "lab":
                raise HarnessError("three-Core v4 coordination is available only in the isolated lab build",
                                   "lab_mode_required")
            previous = profile_state_summary(config_root, coordinator)
            if previous["profile_directory_present"] or previous["identity_file_present"] or previous["registry_file_valid"]:
                raise HarnessError(f"{stage} coordinator fixture requires fresh temporary profile state",
                                   "cold_genesis_state_not_clean")
            h.start_core(coordinator, mode="lab", trace_profile="coordinator", trace_role="coordinator",
                         extra_options=["-bootstrap", "-relay-mode", "enabled", "-coordination-service"],
                         disable_hole_punch=True, relay_diagnostic=False, wss_relay=wss_relay)
            coordinator_started = True
            coordinator_snapshot = h.wait_ready(coordinator)
            if h.nat_recording_enabled:
                record_start = h.start_nat_recording(coordinator, started)
                record_status = record_start.pop("status", "INCONCLUSIVE")
                h.emit(f"coordinator.{stage}.nat-record-start", record_status, started,
                       **record_start)
            coordinator_peer = peer_id(coordinator_snapshot)
            if not coordinator_peer:
                raise HarnessError(f"temporary {stage} coordinator did not expose its local Peer ID",
                                   "coordinator_identity_missing")
            external_mode = coordinator_external_stun_mode(
                protocol, h.lab_observer(coordinator) is not None)
            verify_startup_config(coordinator_snapshot, external_mode, relay_mode="enabled",
                                  hole_punch_enabled=False,
                                  required_transports=("wss",) if wss_relay else ("tcp", "quic"))
            coordinator_entry_transport = getattr(args, "coordinator_entry_transport", "tcp")
            if coordinator_entry_transport not in {"tcp", "quic"}:
                raise HarnessError("coordinator entry transport is outside the lab allowlist",
                                   "coordinator_entry_transport_invalid")
            bootstrap_address = (bootstrap_wss_address(coordinator_snapshot, coordinator_peer)
                                 if wss_relay else
                                 bootstrap_coordinator_address(coordinator_snapshot, coordinator_peer,
                                                              coordinator_entry_transport))
            h.emit(f"coordinator.{stage}.readiness", "PASS", started, explicit_coordination_opt_in=True,
                   relay_service_enabled=True, bootstrap_role_declared=True, isolated_public_ix=True,
                   listener_transport="WSS_ONLY" if wss_relay else "TCP_AND_QUIC",
                   participant_entry_transport=("WSS" if wss_relay
                                                 else coordinator_entry_transport.upper()),
                   peer_id_and_address_redacted=True)
        for direction in directions:
            try:
                outcomes.append(run_v4_pair(h, stage, direction, args.connect_timeout,
                                            core_start_order=args.core_start_order,
                                            coordinator_peer=coordinator_peer,
                                            coordinator_profile=coordinator,
                                            coordinator_remove_before_recovery=getattr(
                                                args, "coordinator_remove_before_recovery", False),
                                            bootstrap_address=bootstrap_address,
                                            coordinator_direct_control=args.coordinator_direct_control,
                                            wss_relay=wss_relay, protocol=protocol,
                                            require_private_autonat=require_private_autonat,
                                            fixed_quic_listener_ports=getattr(
                                                args, "lab_fixed_quic_listener_ports", False),
                                            warm_recovery=warm_recovery,
                                            warm_recovery_cycles=warm_recovery_cycles,
                                            warm_generation_change=warm_generation_change,
                                            session_hold_seconds=session_hold_seconds,
                                            warm_fast_path=warm_fast_path,
                                            warm_fast_path_delay_ms=warm_fast_path_delay_ms,
                                            invite_accept_delay_ms=getattr(args, "invite_accept_delay_ms", 0),
                                            invite_accept_delay_seconds=accept_delay_seconds,
                                            relay_invite_without_reservation_wait=getattr(
                                                args, "relay_invite_without_reservation_wait", False),
                                            pcp_gateway_mode=getattr(args, "pcp_gateway_mode", "disabled"),
                                            pcp_gateway_side=getattr(args, "pcp_gateway_side", "both"),
                                            pcp_gateway_layer=getattr(args, "pcp_gateway_layer", "edge")))
            except HarnessError as exc:
                failed = True
                status = ("TIMEOUT" if "timeout" in exc.code else
                          "FAIL" if exc.code in {f"{stage}_session_failed", f"{stage}_path_not_direct",
                                                 "cleanup_failed", "cli_output_file_rejected"} else
                          "INCONCLUSIVE")
                h.emit(f"{stage}.{direction}.connectivity", status, started,
                       reason_code=exc.code, failure_facts=exc.diagnostic or safe_error(exc.code, str(exc)),
                       application_status="SKIPPED")
                outcomes.append({"status": status, "direction": direction, "reason_code": exc.code})
    except Exception as exc:
        failed = True
        frames = traceback.extract_tb(exc.__traceback__)[-3:]
        h.emit(f"local-{stage}.failure", "FAIL", started, error_type=type(exc).__name__,
               exception_site=[{"file": Path(frame.filename).name, "function": frame.name,
                                "line": frame.lineno} for frame in frames],
               error=safe_error("harness_internal_error", str(exc)))
    finally:
        if coordinator_started and not getattr(h, "coordinator_stopped", False):
            if h.nat_recording_enabled:
                diagnostic = h.stop_and_summarize_nat_recording(coordinator, started)
                if diagnostic is not None:
                    h.emit(f"coordinator.{stage}.nat-record",
                           str(diagnostic.get("status", "INCONCLUSIVE")), started,
                           diagnostic=diagnostic, profile_name_redacted=True)
            clean = h.stop_core(coordinator)
            h.emit(f"coordinator.{stage}.cleanup", "PASS" if clean else "FAIL", started,
                   temporary_profile_only=True, core_stopped=clean)
            if not clean:
                failed = True
        for log in h.logs:
            log.close()
    live = [name for name, process in h.processes.items() if process.poll() is None]
    if failed or live:
        final = "FAIL" if live or any(item.get("status") == "FAIL" for item in outcomes) else (
            "TIMEOUT" if any(item.get("status") == "TIMEOUT" for item in outcomes) else "INCONCLUSIVE")
    elif outcomes and all(item.get("status") == "PASS" for item in outcomes):
        final = "PASS"
    elif any(item.get("status") == "TIMEOUT" for item in outcomes):
        final = "TIMEOUT"
    elif outcomes and all(item.get("status") == "INCONCLUSIVE" for item in outcomes):
        final = "INCONCLUSIVE"
    else:
        final = "FAIL"
    removed = False
    if not args.keep and owned_root and not live:
        shutil.rmtree(run_root, ignore_errors=True)
        removed = not run_root.exists()
    h.emit(f"local-{stage}", final, started, protocol=f"unpinned-interactive-invite-{stage}",
           scenarios=outcomes, config_root_removed_after_run=removed,
           config_root_owned_by_caller=not owned_root, leftover_process_count=len(live),
           bounded_scenarios=len(outcomes), wss_relay_underlay=wss_relay)
    return 0 if final in {"PASS", "TIMEOUT", "INCONCLUSIVE"} and args.core_mode == "lab" else int(final != "PASS")


def local_v3_suite(args: argparse.Namespace) -> int:
    owned_root = not args.work_dir
    run_root = Path(args.work_dir).resolve() if args.work_dir else create_task_temp("prnl-v05177-v3-")
    run_root.mkdir(parents=True, exist_ok=True, mode=0o700)
    config_root = run_root / "config"
    binary = Path(args.binary).resolve()
    if args.core_mode == "lab":
        verify_core_experiment_binary(binary, args.commit)
    h = ResearchHarness(binary, config_root, Path(args.results).resolve(),
                        core_launcher=Path(args.core_launcher) if args.core_launcher else None,
                        core_mode=args.core_mode, run_id=args.run_id, tcp_only=args.tcp_only)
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
        self.ready_profiles: set[str] = set()
        self.test_worker = False
        self.root_created = False
        self.use_ssh_config_alias = use_ssh_config_alias
        self.persistent_research_root = ""
        self.remote_target = host if use_ssh_config_alias else f"{user}@{host}"
        if use_ssh_config_alias:
            self._base = ["ssh", "-o", "BatchMode=yes", "-o", f"ConnectTimeout={SSH_CONNECT_TIMEOUT_SECONDS}",
                          ]
            self._scp_base = ["scp", "-o", "BatchMode=yes", "-o", f"ConnectTimeout={SSH_CONNECT_TIMEOUT_SECONDS}"]
            if user:
                self._base.extend(["-l", user])
                self._scp_base.extend(["-o", f"User={user}"])
            if key is not None:
                self._base.extend(["-i", str(key), "-o", "IdentitiesOnly=yes"])
                self._scp_base.extend(["-i", str(key), "-o", "IdentitiesOnly=yes"])
            if port != 22:
                self._base.extend(["-p", str(port)])
                self._scp_base.extend(["-P", str(port)])
            self._base.append(self.remote_target)
        else:
            if key is None:
                raise ValueError("an explicit SSH identity file is required without a config alias")
            self._base = ["ssh", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
                          "-o", f"ConnectTimeout={SSH_CONNECT_TIMEOUT_SECONDS}", "-i", str(key), "-p", str(port),
                          self.remote_target]
            self._scp_base = ["scp", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
                              "-o", f"ConnectTimeout={SSH_CONNECT_TIMEOUT_SECONDS}", "-i", str(key), "-P", str(port)]

    def verify_alias_target(self, expected_host: str, expected_user: str, expected_port: int) -> None:
        if not self.use_ssh_config_alias:
            raise HarnessError("SSH config target verification requires an alias", "ssh_alias_required")
        command = ["ssh", "-G"]
        if self.user:
            command.extend(["-l", self.user])
        if self.key is not None:
            command.extend(["-i", str(self.key), "-o", "IdentitiesOnly=yes"])
        if self.port != 22:
            command.extend(["-p", str(self.port)])
        command.append(self.remote_target)
        try:
            result = subprocess.run(command, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                    stderr=subprocess.PIPE, timeout=SSH_CONNECT_TIMEOUT_SECONDS, check=False)
        except subprocess.TimeoutExpired as exc:
            raise HarnessError("SSH alias configuration inspection timed out", "ssh_alias_check_timeout") from exc
        if result.returncode != 0:
            raise HarnessError("SSH alias configuration could not be inspected", "ssh_alias_check_failed")
        values: dict[str, str] = {}
        for line in result.stdout.decode("utf-8", errors="replace").splitlines():
            key, _, value = line.partition(" ")
            if key in {"hostname", "user", "port"}:
                values[key] = value.strip()
        try:
            actual_port = int(values.get("port", "0"))
        except ValueError:
            actual_port = 0
        if (values.get("hostname", "").casefold() != expected_host.casefold()
                or values.get("user") != expected_user or actual_port != expected_port):
            raise HarnessError("SSH alias did not resolve to the explicitly allowed host, user, and port",
                               "ssh_alias_target_mismatch")

    def ensure_udp_port_available(self, port: int) -> None:
        """Read the one task-requested UDP port; never enumerate or probe other ports."""
        if not 1024 <= port <= 65535:
            raise HarnessError("WAN listener port is outside the non-privileged port range", "wan_port_invalid")
        command = (
            "if ! command -v ss >/dev/null 2>&1; then printf 'PRNL_SS_UNAVAILABLE\\n'; exit 0; fi; "
            "if ss -H -lun 'sport = :" + str(port) + "' | grep -q .; "
            "then printf 'PRNL_UDP_PORT_OCCUPIED\\n'; else printf 'PRNL_UDP_PORT_AVAILABLE\\n'; fi"
        )
        raw = self.ssh(command, timeout=8).decode("ascii", errors="strict").strip()
        if raw == "PRNL_SS_UNAVAILABLE":
            raise HarnessError("remote ss is unavailable; cannot safely verify the requested listener port",
                               "wan_listener_check_unavailable")
        if raw != "PRNL_UDP_PORT_AVAILABLE":
            raise HarnessError("the single requested UDP listener port is occupied or could not be verified",
                               "wan_listener_port_occupied")

    def build_from_git(self, origin: str, fetch_ref: str, checkpoint: str, run_id: str) -> dict[str, Any]:
        script = remote_git_build_script(origin, fetch_ref, checkpoint, run_id)
        try:
            result = subprocess.run([*self._base, "sh -s"], input=script.encode("utf-8"),
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                    timeout=300, check=False)
        except subprocess.TimeoutExpired as exc:
            partial = exc.stdout or b""
            values = self._parse_remote_build_output(partial)
            self._adopt_remote_run(values, checkpoint)
            error = HarnessError("remote Git fetch/build exceeded its bounded deadline",
                                 "remote_git_build_timeout",
                                 {"remote_stdout_bytes": len(partial)})
            raise error from exc
        values = self._parse_remote_build_output(result.stdout)
        self._adopt_remote_run(values, checkpoint)
        if result.returncode != 0:
            code = values.get("PRNL_ERROR_CODE", "remote_git_build_failed")
            diagnostic = {"remote_exit_code": result.returncode,
                          "remote_error_code": code,
                          "remote_stdout_bytes": len(result.stdout),
                          "remote_stderr_bytes": len(result.stderr)}
            raise HarnessError("remote Git checkpoint build failed its bounded preflight",
                               code, diagnostic)
        expected_binary = self.root.rsplit("/runs/", 1)[0] + f"/builds/{checkpoint}/pornaul"
        if (values.get("PRNL_CHECKPOINT") != checkpoint or values.get("PRNL_VCS_MODIFIED") != "false"
                or values.get("PRNL_BINARY_PATH") != expected_binary
                or not re.fullmatch(r"[0-9a-f]{64}", values.get("PRNL_BINARY_SHA256", ""))):
            raise HarnessError("remote Git build metadata did not match the requested checkpoint",
                               "remote_build_metadata_mismatch")
        self.binary = expected_binary
        return {
            "build_action": values.get("PRNL_BUILD_ACTION", "unknown"),
            "checkpoint": checkpoint,
            "vcs_modified": False,
            "binary_sha256": values["PRNL_BINARY_SHA256"],
            "go_version": values.get("PRNL_GO_VERSION", "unknown"),
            "memory_available_kib": int(values.get("PRNL_MEM_AVAILABLE_KIB", "0")),
            "build_cache_reused": values.get("PRNL_BUILD_CACHE_REUSED") == "true",
            "module_cache_reused": values.get("PRNL_MODULE_CACHE_REUSED") == "true",
            "cache_reused": (values.get("PRNL_BUILD_CACHE_REUSED") == "true"
                             and values.get("PRNL_MODULE_CACHE_REUSED") == "true"),
            "persistent_research_directory": True,
        }

    @staticmethod
    def _parse_remote_build_output(raw: bytes) -> dict[str, str]:
        values: dict[str, str] = {}
        try:
            lines = raw.decode("utf-8", errors="replace").splitlines()
        except Exception:
            return values
        for line in lines:
            key, sep, value = line.partition("=")
            if sep and key.startswith("PRNL_") and key not in values:
                values[key] = value.strip()
        return values

    def _adopt_remote_run(self, values: dict[str, str], checkpoint: str) -> None:
        research_root = values.get("PRNL_RESEARCH_ROOT", "")
        run_root = values.get("PRNL_RUN_ROOT", "")
        run_prefix = research_root + "/runs/"
        if (research_root.startswith("/home/") and research_root.endswith("/" + WAN_RESEARCH_ROOT_NAME)
                and run_root.startswith(run_prefix)
                and re.fullmatch(r"[A-Za-z0-9_-]{12,64}", run_root[len(run_prefix):])):
            self.persistent_research_root = research_root
            self.root = run_root
            self.config = run_root + "/config"
            self.root_created = True
        binary = values.get("PRNL_BINARY_PATH", "")
        if research_root and binary == research_root + f"/builds/{checkpoint}/pornaul":
            self.binary = binary

    def _ssh_result(self, command: str, timeout: float | None = None) -> tuple[bytes, int, bytes]:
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
        return result.stdout, result.returncode, result.stderr

    def ssh(self, command: str, timeout: float | None = None) -> bytes:
        output, returncode, stderr = self._ssh_result(command, timeout)
        if returncode != 0:
            raise HarnessError("SSH control request failed", "ssh_or_remote_command_failed",
                               {"ssh_client_exit_code": returncode, "stdout_bytes": len(output),
                                "stderr_bytes": len(stderr), "ssh_stderr_category": classify_ssh_stderr(stderr)})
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
        operation = safe_cli_operation(args)
        input_index = args.index("--input") if "--input" in args else -1
        command_shape = {
            "operation": operation,
            "cli_timeout_ms": max(0, int(timeout * 1000)),
            "ipc_readiness_previously_confirmed": profile in self.ready_profiles,
            "input_mode": ("file" if input_index >= 0 and input_index + 1 < len(args)
                           and args[input_index + 1] != "-" else
                           "stdin" if input_index >= 0 else "none"),
            "input_path_shell_quoted": input_index >= 0,
        }
        argv = [self.binary, *args, "--profile", profile, "--json", "--timeout", f"{timeout:g}s"]
        command = "XDG_CONFIG_HOME=" + shlex.quote(self.config) + " " + " ".join(map(shlex.quote, argv))
        # PRNL's own CLI deadline remains unchanged; SSH gets enough room for
        # the measured Windows-to-VM control-channel setup and response.
        raw, ssh_returncode, stderr = self._ssh_result(command, timeout=max(timeout + 3, self.timeout))
        stderr_diagnostic = {"stderr_bytes": len(stderr),
                             "ssh_stderr_category": classify_ssh_stderr(stderr)}
        try:
            response = json.loads(raw.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            if ssh_returncode != 0:
                raise HarnessError("SSH control request failed", "ssh_or_remote_command_failed",
                                   {**command_shape, "ssh_client_exit_code": ssh_returncode,
                                    "remote_cli_exit_code": "unknown", "stdout_bytes": len(raw),
                                    **stderr_diagnostic}, operation) from exc
            raise HarnessError("remote Automation CLI did not return structured JSON", "invalid_json_response",
                               {**command_shape, "stdout_bytes": len(raw), **stderr_diagnostic}, operation) from exc
        if not isinstance(response, dict):
            if ssh_returncode != 0:
                raise HarnessError("SSH control request failed", "ssh_or_remote_command_failed",
                                   {**command_shape, "ssh_client_exit_code": ssh_returncode,
                                    "remote_cli_exit_code": "unknown", "stdout_bytes": len(raw),
                                    **stderr_diagnostic}, operation)
            raise HarnessError("remote Automation CLI response was not an object", "invalid_json_response",
                               {**command_shape, "stdout_bytes": len(raw), **stderr_diagnostic}, operation)
        if not field(response, "ok", False):
            code, message = str(field(response, "code", "unknown")), str(field(response, "error", ""))
            if allow_error:
                response["_safe_error"] = safe_error(code, message)
                return response
            diagnostic = safe_error(code, message)
            diagnostic.update({**command_shape, "stdout_bytes": len(raw), **stderr_diagnostic,
                               "ssh_client_exit_code": ssh_returncode if ssh_returncode == 255 else 0,
                               "remote_cli_exit_code": "unknown" if ssh_returncode == 255 else ssh_returncode})
            raise HarnessError("remote Automation CLI operation failed", code, diagnostic, operation)
        if ssh_returncode == 255:
            raise HarnessError("SSH connection did not complete the remote Automation CLI exchange",
                               "ssh_or_remote_command_failed",
                               {**command_shape, "ssh_client_exit_code": ssh_returncode,
                                "remote_cli_exit_code": "unknown", "stdout_bytes": len(raw),
                                **stderr_diagnostic}, operation)
        if ssh_returncode != 0:
            raise HarnessError("remote Automation CLI exited unsuccessfully", "remote_cli_exit_nonzero",
                               {**safe_error("remote_cli_exit_nonzero", "remote Automation CLI exited unsuccessfully"),
                                **command_shape, "remote_cli_exit_code": ssh_returncode, "stdout_bytes": len(raw),
                                **stderr_diagnostic},
                               operation)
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

    def start_core(self, profile: str, *, quic_port: int | None = None) -> None:
        if quic_port is not None and not 1024 <= quic_port <= 65535:
            raise HarnessError("WAN listener port is outside the non-privileged port range", "wan_port_invalid")
        listen = ([f"/ip4/0.0.0.0/udp/{quic_port}/quic-v1"] if quic_port is not None
                  else ["/ip4/0.0.0.0/tcp/0", "/ip4/0.0.0.0/udp/0/quic-v1"])
        options = ["-port-mapping", "disabled", "-relay-mode", "disabled", "-stun-mode", "disabled",
                   "-external-stun-mode", "disabled", "-no-hole-punch"]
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
                                self.ready_profiles.add(profile)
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
                        self.ready_profiles.add(profile)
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
            if self.persistent_research_root:
                run_prefix = self.persistent_research_root + "/runs/"
                if (not self.root.startswith(run_prefix)
                        or not re.fullmatch(r"[A-Za-z0-9_-]{12,64}", self.root[len(run_prefix):])):
                    return False
                marker = self.persistent_research_root + "/.prnl-research-root"
                command = ("test -f " + shlex.quote(marker) + " && test ! -L " + shlex.quote(self.root)
                           + " && rm -rf -- " + shlex.quote(self.root))
            else:
                command = "rm -rf -- " + shlex.quote(self.root)
            self.ssh(command, timeout=self.timeout)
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
    last_result = str(field(state, "LastResult", "unknown"))
    if last_result not in {"unknown", "running", "cancelled", "failed", "observed-unverified"}:
        last_result = "other"
    last_error = str(field(state, "LastError", ""))
    skip_reason = "not_applicable"
    if last_result == "cancelled":
        skip_reason = {
            "sufficient internal invite candidate became available": "internal_candidate_available",
            "authenticated peer connection or request cancellation": "authenticated_connection_or_request_cancellation",
        }.get(last_error, "unknown")
    return {"requests": int(field(state, "Requests", 0) or 0),
            "result": last_result,
            "skip_reason": skip_reason,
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
    listener_ports = set()
    for address in field(snapshot, "listeningaddresses", []) or []:
        address_match = re.search(r"/udp/([0-9]{1,5})/quic-v1(?:/|$)", str(address))
        if address_match:
            try:
                port = int(address_match.group(1))
            except ValueError:
                continue
            if 1 <= port <= 65535:
                listener_ports.add(port)
    mapped_port_matches_listener = mapped_port in listener_ports
    matched = (observation is not None and mapped_ip == expected_ip and 1 <= mapped_port <= 65535
               and provider_ip == observer_ip and socket_id_present and socket_generation == 1
               and network_generation > 0 and observed_generation == network_generation)
    if not matched:
        stun_state = external_stun_summary(snapshot)
        if (observation is None and stun_state["requests"] == 0
                and stun_state["result"] == "cancelled"
                and stun_state["skip_reason"] == "internal_candidate_available"):
            h.emit(stage, "NOT_NEEDED", started,
                   reason_code="internal_candidate_available",
                   candidate_is_reachability_proof=False,
                   invite_candidate_will_be_checked_separately=True)
            return {"status": "NOT_NEEDED", "reason_code": "internal_candidate_available",
                    "candidate_is_reachability_proof": False}
        raise HarnessError("Core did not retain a fresh mapped endpoint from the configured local observer",
                           "lab_stun_observation_failed",
                           {"observation_count": min(len(observations), 8),
                            "request_count": stun_state["requests"],
                            "last_result": stun_state["result"],
                            "skip_reason": stun_state["skip_reason"],
                            "mapped_endpoint_matches_fixture": mapped_ip == expected_ip,
                            "shared_socket_provenance_present": socket_id_present,
                            "network_generation_matches": observed_generation == network_generation,
                            "mapped_port_matches_shared_quic_listener": mapped_port_matches_listener})
    stable_mapping_required = (os.environ.get("PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION") == "1"
                              or os.environ.get("PRNL_LAB_REQUIRE_STABLE_LISTENER_MAPPING") == "1")
    if stable_mapping_required and not mapped_port_matches_listener:
        raise HarnessError("the mapped UDP source port differs from the live shared QUIC listener",
                           "lab_source_port_preservation_failed",
                           {"listener_port_match": False, "raw_addresses_and_ports_redacted": True})
    observed_mapping_control = None
    deferred_v5_mapping = os.environ.get("PRNL_LAB_V5_DEFER_STABLE_MAPPING") == "1"
    if (os.environ.get("PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION") == "1"
            and not deferred_v5_mapping):
        observed_mapping_control = h.lab_namespace_action(
            profile, "preserve-observed-udp-mapping", mapped_port)
    h._lab_observed_candidate_ports[profile] = mapped_port
    result = {"source": "isolated-local-STUN-observer",
              "provider_is_configured_observer": True,
              "mapped_ip_matches_fixture": True, "mapped_udp_port_observed": True,
              "mapped_udp_port": mapped_port,
              "mapped_port_matches_shared_quic_listener": mapped_port_matches_listener,
              "observation_status": "observed-unverified",
              "shared_socket_provenance_present": True,
              "network_generation_matches": True,
              "candidate_is_not_reachability_proof": True,
              "observed_egress_mapping_installed": bool(observed_mapping_control),
              "fixed_mapping_preinstalled_before_listener_start": (
                  os.environ.get("PRNL_LAB_REQUIRE_STABLE_LISTENER_MAPPING") == "1"),
              "request_count": int(field(state, "Requests", 0) or 0)}
    h.emit(stage, "PASS", started, **result)
    result["status"] = "PASS"
    return result


def install_v5_stable_mapping_after_gather(h: ResearchHarness, profiles: tuple[str, str],
                                           started: float, stage: str) -> bool:
    """Apply verified outbound-only rules after both v5 ICE gathers, before checks."""
    if os.environ.get("PRNL_LAB_V5_DEFER_STABLE_MAPPING") != "1":
        return False
    if (h.core_mode != "lab" or len(set(profiles)) != 2
            or os.environ.get("PRNL_LAB_REQUIRE_SOURCE_PORT_PRESERVATION") != "1"):
        raise HarnessError("deferred v5 mapping is outside the isolated stable-mapping profile",
                           "v5_stable_mapping_policy_rejected")
    local_candidate_ports = {
        profile: h._lab_observed_candidate_ports.get(profile) for profile in profiles
    }
    if any(not isinstance(port, int) or not 1 <= port <= 65535
           for port in local_candidate_ports.values()):
        raise HarnessError("both v5 local shared-socket candidates must be observed before mapping release",
                           "v5_stable_mapping_candidate_missing")
    for profile in profiles:
        result = h.lab_namespace_action(profile, "preserve-observed-udp-mapping",
                                        local_candidate_ports[profile])
        if result.get("status") != "PASS":
            raise HarnessError("stable source-port rules were not verified on both NATs",
                               "v5_stable_mapping_install_failed")
    for profile, peer_profile in ((profiles[0], profiles[1]), (profiles[1], profiles[0])):
        result = h.lab_namespace_action(
            profile, "meter-observed-peer-flow", local_candidate_ports[profile],
            peer_profile=peer_profile, peer_candidate_port=local_candidate_ports[peer_profile])
        if result.get("status") != "PASS":
            raise HarnessError("peer-specific NAT counters were not installed",
                               "v5_peer_flow_counter_install_failed")
    h.emit(stage, "PASS", started,
           both_v5_ice_gathers_complete=True,
           egress_only_rules_verified_on_both_nats=True,
           peer_flow_counters_installed_at_forward_and_pre_snat_hooks=True,
           rules_installed_before_connectivity_checks=True,
           inbound_mapping_or_exception=False,
           candidate_ports_and_addresses_redacted=True)
    return True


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
        local.start_core(local_profile, mode="wan", relay_diagnostic=False)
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
        local_config = verify_startup_config(sa, "disabled")
        remote_config = verify_startup_config(sb, "disabled")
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
                       external_stun_disabled=True)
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
                   external_stun_disabled=True, external_stun_requests_at_connection=[ext_at_connected_local, ext_at_connected_remote],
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


class WANPairCLI:
    """Dispatch supported CLI/IPC calls to the two harness-owned WAN profiles."""

    def __init__(self, profiles: dict[str, tuple[Any, str]]) -> None:
        self.profiles = profiles

    def cli(self, profile: str, args: list[str], timeout: float = 30.0,
            allow_error: bool = False) -> dict[str, Any]:
        target = self.profiles.get(profile)
        if target is None:
            raise HarnessError("WAN CLI profile is outside the task-owned pair", "wan_profile_invalid")
        agent, actual_profile = target
        return agent.cli(actual_profile, args, timeout=timeout, allow_error=allow_error)


def wan_v3_exchange_token(local: ResearchHarness, remote: SSHProfileAgent, *, source_remote: bool,
                          destination_remote: bool, local_path: Path, remote_path: str,
                          transfer_dir: Path, prefix: str) -> dict[str, Any]:
    if source_remote == destination_remote:
        raise HarnessError("WAN v3 token transfer must cross the two authorized endpoints",
                           "wan_token_route_invalid")
    if source_remote:
        remote.copy_from(remote_path, local_path)
    if not local_path.is_file():
        raise HarnessError("WAN v3 token was not written to the task-owned transfer path",
                           "wan_token_missing")
    os.chmod(local_path, 0o600)
    metadata = validate_token_file(local_path, prefix)
    if destination_remote:
        remote.copy_to(local_path, remote_path)
        verified = transfer_dir / (local_path.name + ".verified")
        remote.copy_from(remote_path, verified)
        try:
            if local_path.read_bytes() != verified.read_bytes():
                raise HarnessError("WAN v3 token bytes changed during transfer", "invite_hash_mismatch")
        finally:
            verified.unlink(missing_ok=True)
    return metadata


def wan_v3_chat_one(pair: WANPairCLI, sender: str, receiver: str, sender_id: str,
                    receiver_id: str, attempt: int, direction: str) -> dict[str, Any]:
    marker = f"PRNL-WAN-v3-{attempt}-{direction}"
    sent = pair.cli(sender, ["chat", "send", receiver_id, "--message", marker], timeout=20,
                    allow_error=True)
    if not field(sent, "ok", False) or field(field(sent, "data", {}), "delivery_ack", False) is not True:
        diagnostic = field(sent, "_safe_error", {})
        return {"status": "FAIL", "failure_category": str(field(diagnostic, "category", "unknown"))}
    history = pair.cli(receiver, ["chat", "history", sender_id], timeout=10)
    messages = field(history, "data", []) or []
    received = [field(item, "payload", "") for item in messages if field(item, "direction", "") == "incoming"]
    if marker not in received:
        return {"status": "FAIL", "failure_category": "chat-payload-missing"}
    return {"status": "PASS", "delivery_ack": True, "payload_bytes": len(marker.encode("ascii"))}


def wan_v3_ping(pair: WANPairCLI, profile: str, target: str) -> dict[str, Any]:
    response = pair.cli(profile, ["ping", target], timeout=20, allow_error=True)
    if not field(response, "ok", False):
        diagnostic = field(response, "_safe_error", {})
        return {"status": "FAIL", "failure_category": str(field(diagnostic, "category", "unknown"))}
    data = field(response, "data", {}) or {}
    return {"status": "PASS", "rtt_ms": field(data, "rtt_ms", None)}


def wan_v3_recovery(pair: WANPairCLI, local_profile: str, remote_profile: str,
                    local_id: str, remote_id: str, timeout: float) -> dict[str, Any]:
    started = time.monotonic()
    pair.cli(local_profile, ["disconnect", remote_id], timeout=15)
    deadline = time.monotonic() + timeout
    local_status: dict[str, Any] = {}
    remote_status: dict[str, Any] = {}
    while time.monotonic() < deadline:
        local_status = field(pair.cli(local_profile, ["status"], timeout=8), "data", {}) or {}
        remote_status = field(pair.cli(remote_profile, ["status"], timeout=8), "data", {}) or {}
        if is_connected(local_status, remote_id) and is_connected(remote_status, local_id):
            path_a, path_b = active_path(local_status, remote_id), active_path(remote_status, local_id)
            ping_a = wan_v3_ping(pair, local_profile, remote_id)
            ping_b = wan_v3_ping(pair, remote_profile, local_id)
            passed = (path_a["connection_type"].casefold() == "direct"
                      and path_b["connection_type"].casefold() == "direct"
                      and ping_a["status"] == "PASS" and ping_b["status"] == "PASS")
            return {"status": "PASS" if passed else "FAIL",
                    "elapsed_ms": round((time.monotonic() - started) * 1000),
                    "path_a": path_a, "path_b": path_b, "ping_a": ping_a, "ping_b": ping_b,
                    "profiles_reused": True}
        time.sleep(0.5)
    return {"status": "TIMEOUT", "elapsed_ms": round((time.monotonic() - started) * 1000),
            "authenticated_connection_observed": False}


def wan_v3_attempt(args: argparse.Namespace, local: ResearchHarness, remote: SSHProfileAgent,
                   scratch: Path, attempt: int, inviter_remote: bool) -> dict[str, Any]:
    local_profile = f"wan-v3-{attempt:02d}-arch"
    remote_profile = f"wan-v3-{attempt:02d}-vm"
    initiator_agent = remote if inviter_remote else local
    responder_agent = local if inviter_remote else remote
    initiator_profile = remote_profile if inviter_remote else local_profile
    responder_profile = local_profile if inviter_remote else remote_profile
    started = time.monotonic()
    clean_local = clean_remote = True
    try:
        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="remote_core_start")
        previous_local = profile_state_summary(local.config_root, local_profile)
        if (previous_local["profile_directory_present"] or previous_local["identity_file_present"]
                or previous_local["registry_file_valid"]):
            raise HarnessError("WAN v3 Cold profile already contains identity or registry state",
                               "cold_genesis_state_not_clean")
        remote.ensure_udp_port_available(args.remote_listener_port)
        remote.start_core(remote_profile, quic_port=args.remote_listener_port)
        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="remote_core_readiness")
        remote_status = remote.wait_ready(remote_profile, timeout=2 * remote.timeout + 2)
        remote_config = verify_startup_config(
            remote_status, "disabled", relay_mode="disabled", hole_punch_enabled=False,
            expected_quic_port=args.remote_listener_port, required_transports=("quic",),
        )
        remote_id = peer_id(remote_status)
        if not remote_id:
            raise HarnessError("WAN v3 remote Core did not expose its temporary Peer ID", "identity_check_failed")

        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="local_core_start")
        local.start_core(local_profile, mode="wan", disable_hole_punch=True, relay_diagnostic=False,
                         extra_options=[])
        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="local_core_readiness")
        local_status = local.wait_ready(local_profile, timeout=45)
        local_config = verify_startup_config(local_status, "disabled", relay_mode="disabled",
                                             hole_punch_enabled=False)
        local_id = peer_id(local_status)
        if not local_id or local_id == remote_id:
            raise HarnessError("WAN v3 profiles did not create independent identities", "identity_check_failed")

        local.emit(f"wan-v3.attempt-{attempt}.readiness", "PASS", started,
                   local_config=local_config, remote_config=remote_config,
                   temporary_profiles=True, invite_direction="vm-to-arch" if inviter_remote else "arch-to-vm",
                   expected_remote_host_verified=True, remote_listener_transport="quic-v1",
                   external_stun="disabled", port_mapping="disabled", relay="disabled",
                   coordinator="none", full_peer_ids_redacted=True)
        pair = WANPairCLI({local_profile: (local, local_profile), remote_profile: (remote, remote_profile)})

        responder_id = local_id if inviter_remote else remote_id
        invite_local = scratch / f"wan-v3-{attempt:02d}.invite"
        accept_local = scratch / f"wan-v3-{attempt:02d}.accept"
        invite_remote = remote.root + f"/wan-v3-{attempt:02d}.invite"
        accept_remote = remote.root + f"/wan-v3-{attempt:02d}.accept"
        invite_path = invite_remote if inviter_remote else str(invite_local)
        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="invite_create")
        created = initiator_agent.cli(initiator_profile,
                                      ["invite", "create", "v3", responder_id, "--output", invite_path],
                                      timeout=30)
        invite_session = field(field(created, "data", {}), "session", {}) or {}
        session_id = str(field(invite_session, "id", ""))
        if not session_id:
            raise HarnessError("WAN v3 Invite creation returned no session identifier", "v3_session_missing")
        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="invite_transfer")
        invite_meta = wan_v3_exchange_token(local, remote, source_remote=inviter_remote,
                                            destination_remote=not inviter_remote, local_path=invite_local,
                                            remote_path=invite_remote, transfer_dir=scratch,
                                            prefix="prnlconnect://session/v3/invite/")
        invite_candidates = token_candidate_summary(invite_local)
        invite_input = str(invite_local) if not inviter_remote else invite_remote
        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="invite_import",
                   operation="invite.import", ipc_readiness_confirmed=responder_profile in responder_agent.ready_profiles,
                   cli_timeout_ms=20_000, input_mode="file", input_path_shell_quoted=True,
                   invite_bytes=invite_meta["bytes"], invite_size_limit_bytes=MAX_INVITE_BYTES,
                   invite_size_within_limit=invite_meta["bytes"] <= MAX_INVITE_BYTES,
                   invite_sha256=invite_meta["sha256"], invite_uri_and_content_redacted=True)
        imported = responder_agent.cli(responder_profile, ["invite", "import", "v3", "--input", invite_input],
                                       timeout=20)
        responder_view = v3_session(pair, responder_profile, session_id)
        if field(responder_view, "action_required", "") != "explicitly_accept_or_cancel":
            raise HarnessError("WAN v3 Invite import did not require explicit responder consent",
                               "v3_import_state_invalid")
        if args.diagnostic_stage == "invite-import":
            responder_session = field(responder_view, "session", {}) or {}
            imported_session = field(field(imported, "data", {}), "session", {}) or {}
            imported_id_matches = not field(imported_session, "id", "") or field(imported_session, "id", "") == session_id
            if not imported_id_matches:
                raise HarnessError("remote Invite import returned a different local session ID",
                                   "v3_session_mismatch")
            local.emit(f"wan-v3.attempt-{attempt}.invite-import-diagnostic", "PASS", started,
                       operation="invite.import", structured_cli_response=True,
                       imported_session_matches=True,
                       explicit_responder_consent_required=True,
                       responder_candidate_count=max(0, min(32, int(field(responder_session, "candidate_count", 0) or 0))),
                       invite_bytes=invite_meta["bytes"], invite_sha256=invite_meta["sha256"],
                       invite_candidate_count=invite_candidates["candidate_count"],
                       external_stun="disabled", relay="disabled", coordinator="none",
                       connection_created_by_diagnostic=False,
                       invite_uri_and_peer_ids_redacted=True)
            return {"status": "PASS", "application": "SKIPPED", "diagnostic_stage": "invite-import"}
        accept_path = accept_remote if not inviter_remote else str(accept_local)
        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="accept_create")
        accepted = responder_agent.cli(responder_profile,
                                       ["invite", "accept", "v3", session_id, "--output", accept_path],
                                       timeout=30)
        accepted_view = field(field(accepted, "data", {}), "session", {}) or {}
        if field(accepted_view, "id", "") != session_id:
            raise HarnessError("WAN v3 Accept was not bound to the accepted session", "v3_session_mismatch")
        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="accept_transfer")
        accept_meta = wan_v3_exchange_token(local, remote, source_remote=not inviter_remote,
                                            destination_remote=inviter_remote, local_path=accept_local,
                                            remote_path=accept_remote, transfer_dir=scratch,
                                            prefix="prnlconnect://session/v3/accept/")
        accept_input = str(accept_local) if inviter_remote else accept_remote
        connectivity_started = time.monotonic()
        local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="accept_import_and_connectivity")
        initiator_agent.cli(initiator_profile, ["invite", "import-accept", "v3", "--input", accept_input],
                            timeout=30)
        session_profile = initiator_profile
        local_status, remote_status, session = wait_v3_connectivity(
            pair, local_profile, remote_profile, local_id, remote_id, session_profile, session_id,
            timeout=args.connect_timeout)
        responder_view = v3_session(pair, responder_profile, session_id)
        path_a, path_b = active_path(local_status, remote_id), active_path(remote_status, local_id)
        actual_dialer = infer_connection_dialer(path_a, path_b)
        proof_complete = (field(session, "proof_state", "") == "completed"
                          and field(session, "session_outcome", "") == "authenticated")
        control_ok = (has_control_record(local_status, remote_id)
                      and has_control_record(remote_status, local_id))
        ping_a = wan_v3_ping(pair, local_profile, remote_id)
        ping_b = wan_v3_ping(pair, remote_profile, local_id)
        chat_a = wan_v3_chat_one(pair, local_profile, remote_profile, local_id, remote_id, attempt, "arch-to-vm")
        chat_b = wan_v3_chat_one(pair, remote_profile, local_profile, remote_id, local_id, attempt, "vm-to-arch")
        recovery = None
        if args.recovery and attempt == 1:
            local.emit(f"wan-v3.attempt-{attempt}.progress", "STARTED", time.monotonic(), phase="recovery")
            recovery = wan_v3_recovery(pair, local_profile, remote_profile, local_id, remote_id,
                                       min(args.connect_timeout, 75))

        direct_both = (path_a["connection_type"].casefold() == "direct"
                       and path_b["connection_type"].casefold() == "direct")
        passed = (proof_complete and control_ok and direct_both
                  and ping_a["status"] == "PASS" and ping_b["status"] == "PASS"
                  and chat_a["status"] == "PASS" and chat_b["status"] == "PASS"
                  and (recovery is None or recovery["status"] == "PASS"))
        elapsed = round((time.monotonic() - connectivity_started) * 1000)
        local.emit(f"wan-v3.attempt-{attempt}.result", "PASS" if passed else "FAIL", started,
                   authenticated_expected_peers=True, full_peer_ids_compared=True,
                   transport_authenticated=bool(field(session, "transport_authenticated", False)),
                   proof_state=str(field(session, "proof_state", "unknown")),
                   session_outcome=str(field(session, "session_outcome", "unknown")),
                   responder_state=str(field(responder_view, "session_state", "unknown")),
                   responder_proof_state=str(field(responder_view, "proof_state", "unknown")),
                   responder_candidate_count=max(0, min(32, int(field(responder_view, "candidate_count", 0) or 0))),
                   direct_path_a=path_a, direct_path_b=path_b,
                   initial_network_dialer=actual_dialer, invite_initiator="vm" if inviter_remote else "arch",
                   invite_candidate_count=invite_candidates["candidate_count"],
                   invite_candidate_sources=invite_candidates["candidate_sources"],
                   invite_candidate_transports=invite_candidates["candidate_transports"],
                   invite_candidate_families=invite_candidates["candidate_families"],
                   invite_bytes=invite_meta["bytes"], invite_sha256=invite_meta["sha256"],
                   accept_bytes=accept_meta["bytes"], accept_sha256=accept_meta["sha256"],
                   direct_both=direct_both, control_both_directions=control_ok, ping_a=ping_a, ping_b=ping_b,
                   chat_a=chat_a, chat_b=chat_b, recovery=recovery,
                   connectivity_duration_ms=elapsed, external_stun="disabled",
                   coordinator="none", relay="disabled", host_address_redacted=True)
        result = {"status": "PASS" if passed else "FAIL", "application": "PASS" if passed else "FAIL",
                  "transport_a": path_a["transport"], "transport_b": path_b["transport"],
                  "proof_complete": proof_complete, "actual_dialer": actual_dialer, "recovery": recovery}
        return result
    finally:
        clean_local = local.stop_core(local_profile)
        clean_remote = remote.stop_core(remote_profile)
        local.emit(f"wan-v3.attempt-{attempt}.cleanup", "PASS" if clean_local and clean_remote else "FAIL",
                   started, arch_core_stopped=clean_local, pornaul_vm_core_stopped=clean_remote,
                   temporary_profiles_only=True)
        if not (clean_local and clean_remote):
            raise HarnessError("one or more WAN v3 test Cores did not stop cleanly", "cleanup_failed")


def wan_v3_mode(args: argparse.Namespace) -> int:
    if args.attempts < 1 or args.attempts > MAX_WAN_V3_ATTEMPTS:
        raise HarnessError(f"WAN v3 attempts must be between 1 and {MAX_WAN_V3_ATTEMPTS}", "attempt_limit")
    try:
        remote_address = ipaddress.ip_address(args.remote_host)
    except ValueError as exc:
        raise HarnessError("WAN v3 remote host must be the explicitly authorized IPv4 address",
                           "remote_host_invalid") from exc
    if remote_address.version != 4 or not remote_address.is_global:
        raise HarnessError("WAN v3 target must be a public IPv4 address supplied for the authorized VM",
                           "remote_host_invalid")
    if not 1024 <= args.remote_listener_port <= 65535:
        raise HarnessError("WAN v3 QUIC listener port must be non-privileged", "wan_port_invalid")
    if args.diagnostic_stage == "invite-import" and (args.attempts != 1 or args.direction != "arch-to-vm"):
        raise HarnessError("isolated invite-import diagnostic requires one Arch-to-VM attempt",
                           "diagnostic_run_shape_invalid")
    local_binary = Path(args.binary).resolve()
    if not local_binary.is_file():
        raise HarnessError("local WAN v3 binary is unavailable", "binary_missing")
    local_metadata = verify_standard_binary_revision(local_binary, args.commit)
    origin = local_git_origin(REPOSITORY_ROOT)
    scratch = create_task_temp("prnl-wan-v3-incident-")
    local = ResearchHarness(local_binary, scratch / "config", Path(args.results).resolve())
    run_id = secrets.token_hex(12)
    remote = SSHProfileAgent(args.ssh_alias, args.ssh_user, args.ssh_port, Path(args.ssh_key), "",
                             local_binary, use_ssh_config_alias=True)
    outcomes: list[dict[str, Any]] = []
    started = time.monotonic()
    try:
        remote.verify_alias_target(args.remote_host, "prnl-research", args.ssh_port)
        preflight = remote.build_from_git(origin, args.remote_ref, args.remote_checkpoint, run_id)
        local.emit("wan-v3.environment", "PASS", started,
                   experiment_stage=args.diagnostic_stage,
                   local_binary_sha256=hashlib.sha256(local_binary.read_bytes()).hexdigest(),
                   local_revision=local_metadata["revision"], local_vcs_modified=False,
                   remote_binary_sha256=preflight["binary_sha256"],
                   remote_revision=preflight["checkpoint"], remote_vcs_modified=preflight["vcs_modified"],
                   remote_build_action=preflight["build_action"], remote_go_version=preflight["go_version"],
                   remote_cache_reused=preflight["cache_reused"],
                   source_commit=args.commit, source_state=args.source_state,
                   remote_ref_kind="branch-or-tag", remote_target_verified=True,
                   remote_account_verified=True,
                   external_stun="disabled", port_mapping="disabled", relay="disabled", coordinator="none",
                   max_attempts=args.attempts, fixed_remote_listener_port=args.remote_listener_port,
                   peer_ids_and_addresses_redacted=True, windows_runtime="NOT_RUN")
        if args.direction == "both":
            directions = [False, True]
        else:
            directions = [args.direction == "vm-to-arch"] * args.attempts
        stop_after_setup_failure = False
        setup_failure_codes = {"remote_user_mismatch", "remote_architecture", "remote_disk_low", "remote_memory_low",
                               "binary_transfer_failed", "binary_hash_mismatch", "wan_listener_port_occupied",
                               "peer_connectivity_timeout", "wan_v3_path_not_confirmed", "transport_start_incomplete",
                               "ssh_or_remote_command_failed"}
        for index in range(1, args.attempts + 1):
            if stop_after_setup_failure:
                local.emit(f"wan-v3.attempt-{index}.result", "NOT_RUN", time.monotonic(),
                           reason="previous attempt failed before an authenticated peer path was established")
                outcomes.append({"status": "NOT_RUN", "application": "SKIPPED"})
                continue
            try:
                result = wan_v3_attempt(args, local, remote, scratch, index, directions[index - 1])
                outcomes.append(result)
            except HarnessError as exc:
                status = "INCONCLUSIVE" if exc.code in setup_failure_codes else (
                    "TIMEOUT" if "timeout" in exc.code else "FAIL")
                local.emit(f"wan-v3.attempt-{index}.result", status, time.monotonic(),
                           reason_code=exc.code, failure_facts=exc.diagnostic or safe_error(exc.code, str(exc)),
                           failed_operation=exc.operation or "unknown",
                           application_status="SKIPPED")
                outcomes.append({"status": status, "application": "SKIPPED", "reason_code": exc.code})
                stop_after_setup_failure = exc.code in setup_failure_codes
        all_pass = bool(outcomes) and all(item.get("status") == "PASS" for item in outcomes)
        summary_stage = "wan-v3-cli-import.summary" if args.diagnostic_stage == "invite-import" else "wan-v3.summary"
        local.emit(summary_stage, "PASS" if all_pass else "INCONCLUSIVE", time.monotonic(),
                   experiment_stage=args.diagnostic_stage,
                   planned_attempts=args.attempts, executed_attempts=sum(item.get("status") != "NOT_RUN" for item in outcomes),
                   passed=sum(item.get("status") == "PASS" for item in outcomes),
                   failed=sum(item.get("status") == "FAIL" for item in outcomes),
                   inconclusive=sum(item.get("status") == "INCONCLUSIVE" for item in outcomes),
                   timed_out=sum(item.get("status") == "TIMEOUT" for item in outcomes),
                   not_run=sum(item.get("status") == "NOT_RUN" for item in outcomes))
        return 0 if all_pass else 1
    finally:
        clean_remote = remote.cleanup_root()
        local.emit("wan-v3.cleanup", "PASS" if clean_remote else "FAIL", time.monotonic(),
                   remote_temporary_run_directory_removed=clean_remote,
                   persistent_remote_repository_preserved=True,
                   persistent_remote_builds_and_caches_preserved=True,
                   local_task_directory_owned=True)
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
    local_v3.add_argument("--tcp-only", action="store_true",
                          help="isolated lab only: start participants with TCP listeners and no UDP listener")
    local_v3.add_argument("--core-launcher", help="optional argv-safe launcher used only for harness-owned Core processes")
    local_v3.add_argument("--run-id", help="caller-supplied sanitized run identifier for reproducible result grouping")
    local_v3.add_argument("--keep", action="store_true")
    local_v3.set_defaults(func=local_v3_suite)
    local_v4 = subs.add_parser("local-v4", help="run bounded unpinned current Invite v4-v7 CLI/IPC scenarios")
    local_v4.add_argument("--invite-protocol", choices=("v4", "v5", "v6", "v7"), default="v4")
    local_v4.add_argument("--predictive-method", choices=("none", "n_plus_1", "evm", "psm"), default="none")
    local_v4.add_argument("--predictive-side", choices=("a", "b", "both"), default="both")
    local_v4.add_argument("--predictive-seed", type=int, default=0)
    local_v4.add_argument("--binary", required=True)
    local_v4.add_argument("--results", required=True)
    local_v4.add_argument("--work-dir")
    local_v4.add_argument("--commit", default="unknown")
    local_v4.add_argument("--source-state", default="working-tree-with-local-changes")
    local_v4.add_argument("--connect-timeout", type=float, default=45.0)
    local_v4.add_argument("--invite-accept-delay-ms", type=int, default=0,
                          help="test-only delay after writing Invite v5 and before responder Accept")
    local_v4.add_argument("--invite-accept-delay-seconds", type=int, default=0,
                          help="bounded test delay after default Invite v7 creation; maximum 5280 seconds")
    local_v4.add_argument("--nat-inspector-record", action="store_true",
                          help="record and analyze bounded per-Core NAT Inspector bundles")
    local_v4.add_argument("--require-private-autonat", action="store_true",
                          help="wait for a fresh production AutoNAT-v1 private observation before v7 Relay signing")
    local_v4.add_argument("--relay-invite-without-reservation-wait", action="store_true",
                          help="diagnostic only: skip the harness pre-wait and call ordinary v7 Invite after helper role is observed")
    local_v4.add_argument("--pcp-gateway-mode", choices=("disabled", "supported", "unsupported"),
                          default="disabled",
                          help="enable port mapping against an isolated test-only PCP gateway")
    local_v4.add_argument("--pcp-gateway-side", choices=("a", "b", "both"), default="both",
                          help="restrict the isolated PCP gateway to the participant behind a lab NAT")
    local_v4.add_argument("--pcp-gateway-layer", choices=("edge", "inner"), default="edge",
                          help="select the task-owned PCP mapping layer; inner is limited to two-layer NAT")
    local_v4.add_argument("--direction", choices=("a-to-b", "b-to-a"),
                          help="run one cold Invite initiator direction; default runs both independently")
    local_v4.add_argument("--core-start-order", choices=("a-first", "b-first"), default="a-first")
    local_v4.add_argument("--lab-fixed-quic-listener-ports", action="store_true",
                          help="NAT.6.2 control: bind isolated participants to fixed UDP 41101/41102 without forwarding")
    local_v4.add_argument("--three-core-relay", action="store_true",
                          help="use an opted-in coordinator with Relay service in an isolated fixture")
    local_v4.add_argument("--coordinator-entry-transport", choices=("tcp", "quic"), default="tcp",
                          help="select the coordinator's existing direct listener for this isolated fixture")
    local_v4.add_argument("--wss-relay", action="store_true",
                          help="use only task-owned WSS on the coordinator in the isolated v4 fixture")
    local_v4.add_argument("--coordinator-direct-control", action="store_true",
                          help="require a Direct target path while a coordinator is present; participant Relay reservations are not required")
    local_v4.add_argument("--coordinator-remove-before-recovery", action="store_true",
                          help="after target authentication, stop the coordinator and verify warm Direct reconnect")
    local_v4.add_argument("--warm-recovery", action="store_true",
                          help="after default v7 Direct, block task-namespace UDP and verify bounded TCP Recovery")
    local_v4.add_argument("--warm-recovery-cycles", type=int, default=1,
                          help="repeat controlled disconnect/Recovery up to three times in the same session")
    local_v4.add_argument("--session-hold-seconds", type=int, default=0,
                          help="hold one authenticated default-v7 path for at most 1500 seconds")
    local_v4.add_argument("--warm-fast-path", action="store_true",
                          help="after v7 Direct Genesis, start a second session over the authenticated channel")
    local_v4.add_argument("--warm-fast-path-delay-ms", type=int, default=0,
                          help="bounded diagnostic interval after Direct Genesis before the warm Fast Path session")
    local_v4.add_argument("--warm-generation-change", action="store_true",
                          help="combine v7 warm Recovery with a task-owned network generation change")
    local_v4.add_argument("--core-mode", choices=("local", "lab"), default="local")
    local_v4.add_argument("--core-launcher", help="argv-safe launcher used only for harness-owned Core processes")
    local_v4.add_argument("--run-id", help="caller-supplied sanitized result grouping identifier")
    local_v4.add_argument("--keep", action="store_true")
    local_v4.set_defaults(func=local_v4_suite)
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
    wan_v3 = subs.add_parser("wan-v3", help="bounded authenticated Interactive Invite v3 incident validation")
    wan_v3.add_argument("--binary", required=True, help="local Linux pornaul binary for the Arch test profile")
    wan_v3.add_argument("--results", required=True)
    wan_v3.add_argument("--commit", required=True)
    wan_v3.add_argument("--source-state", default="working-tree-with-local-changes")
    wan_v3.add_argument("--remote-checkpoint", required=True, help="full commit SHA to build natively on the VM")
    wan_v3.add_argument("--remote-ref", required=True, help="origin branch or tag containing the checkpoint")
    wan_v3.add_argument("--ssh-alias", required=True)
    wan_v3.add_argument("--ssh-user", required=True)
    wan_v3.add_argument("--ssh-port", required=True, type=int)
    wan_v3.add_argument("--ssh-key", required=True, help="the explicitly authorized restricted-account key")
    wan_v3.add_argument("--remote-host", required=True, help="the authorized VM address, checked against ssh -G")
    wan_v3.add_argument("--remote-listener-port", type=int, default=WAN_V3_QUIC_PORT)
    wan_v3.add_argument("--attempts", type=int, default=2)
    wan_v3.add_argument("--direction", choices=("both", "arch-to-vm", "vm-to-arch"), default="both")
    wan_v3.add_argument("--diagnostic-stage", choices=("full", "invite-import"), default="full")
    wan_v3.add_argument("--connect-timeout", type=float, default=90.0)
    wan_v3.add_argument("--recovery", action="store_true", help="run one bounded task-owned Recovery check")
    wan_v3.add_argument("--keep", action="store_true")
    wan_v3.set_defaults(func=wan_v3_mode)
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
    if args.mode == "local-v4" and (args.connect_timeout < 5 or args.connect_timeout > 120):
        parser.error("connect-timeout must be 5..120 seconds")
    if args.mode == "local-v4" and (args.invite_accept_delay_ms < 0 or args.invite_accept_delay_ms > 10000
                                     or (args.invite_accept_delay_ms and args.invite_protocol != "v5")):
        parser.error("invite-accept-delay-ms must be 0..10000 and is available only for Invite v5")
    if args.mode == "local-v4" and (
            args.invite_accept_delay_seconds < 0 or args.invite_accept_delay_seconds > 5280
            or (args.invite_accept_delay_seconds and (args.invite_protocol != "v7"
                                                       or args.invite_accept_delay_ms
                                                       or args.three_core_relay or args.wss_relay))):
        parser.error("invite-accept-delay-seconds must be 0..5280 and is available only for no-coordinator Invite v7")
    if args.mode == "local-v4" and args.warm_generation_change and not args.warm_recovery:
        parser.error("warm-generation-change requires warm-recovery")
    if args.mode == "local-v4" and args.warm_recovery and (
            args.invite_protocol != "v7" or args.three_core_relay or args.wss_relay
            or args.coordinator_remove_before_recovery or args.invite_accept_delay_seconds):
        parser.error("warm-recovery is limited to an independent two-Core default Invite v7 run")
    if args.mode == "local-v4" and args.warm_fast_path and (
            args.invite_protocol != "v7" or not args.direction or args.three_core_relay or args.wss_relay
            or args.coordinator_direct_control or args.coordinator_remove_before_recovery
            or args.warm_recovery or args.warm_generation_change or args.invite_accept_delay_ms
            or args.invite_accept_delay_seconds or args.pcp_gateway_mode != "disabled"):
        parser.error("warm-fast-path requires one isolated two-Core default-transport Invite v7 direction")
    if args.mode == "local-v4" and (not 0 <= args.warm_fast_path_delay_ms <= 5000
                                      or (args.warm_fast_path_delay_ms and not args.warm_fast_path)):
        parser.error("warm-fast-path-delay-ms must be 0..5000 and requires --warm-fast-path")
    if args.mode == "local-v4" and args.pcp_gateway_mode != "disabled" and (
            args.core_mode != "lab" or args.invite_protocol not in {"v5", "v7"}
            or args.three_core_relay or args.wss_relay):
        parser.error("PCP gateway mode requires two isolated lab Cores using Invite v5 or v7")
    if args.mode == "local-v3" and args.core_mode == "lab" and not args.core_launcher:
        parser.error("--core-mode lab requires --core-launcher")
    if args.mode == "local-v3" and args.tcp_only and (args.core_mode != "lab" or args.three_core_relay
                                                       or args.lab_fixed_quic_listener_side):
        parser.error("--tcp-only requires a two-Core lab run without Relay or UDP port mapping")
    if args.mode == "local-v4" and args.core_mode == "lab" and not args.core_launcher:
        parser.error("--core-mode lab requires --core-launcher")
    if args.mode == "local-v4" and args.wss_relay and (
            args.core_mode != "lab" or not args.three_core_relay):
        parser.error("--wss-relay requires the isolated three-Core lab fixture")
    if (args.mode == "local-v4" and args.lab_fixed_quic_listener_ports
            and fixed_quic_control_requires_lab(args)):
        parser.error("fixed QUIC listener control requires two isolated Core participants and no Relay or WSS")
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
    if args.mode == "local-v4" and args.run_id and not re.fullmatch(r"[A-Za-z0-9_-]{8,64}", args.run_id):
        parser.error("run-id must contain 8..64 ASCII letters, digits, '_' or '-'")
    if args.mode == "windows-gateway-profile" and (args.connect_timeout < 5 or args.connect_timeout > 90):
        parser.error("connect-timeout must be 5..90 seconds")
    if args.mode == "wan-v3" and (args.connect_timeout < 10 or args.connect_timeout > 120):
        parser.error("connect-timeout must be 10..120 seconds")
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
