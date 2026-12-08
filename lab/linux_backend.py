"""Rootless Linux network-namespace backend for bounded local experiments."""

from __future__ import annotations

import json
import os
import platform
import selectors
import shutil
import signal
import subprocess
import sys
import time
from pathlib import Path
from typing import Any

from lab.models import APPROXIMATED, SUPPORTED, TOPOLOGIES, UNSUPPORTED


TASK_TEMP_ROOT = Path("/var/tmp")
MIN_FREE_BYTES = 5 * 1024**3
MAX_NAMESPACES = 10
MAX_DELAY_MS = 2000
MAX_LOSS_PERCENT = 50.0


class LabError(RuntimeError):
    def __init__(self, message: str, code: str = "lab_error") -> None:
        super().__init__(message)
        self.code = code


def resource_summary(path: Path = TASK_TEMP_ROOT) -> dict[str, Any]:
    disk = shutil.disk_usage(path)
    available_bytes = None
    try:
        for line in Path("/proc/meminfo").read_text(encoding="ascii").splitlines():
            key, _, value = line.partition(":")
            if key == "MemAvailable":
                available_bytes = int(value.split()[0]) * 1024
                break
    except (OSError, ValueError, IndexError):
        pass
    try:
        load = [round(value, 2) for value in os.getloadavg()]
    except OSError:
        load = []
    return {
        "task_temp_free_bytes": disk.free,
        "memory_available_bytes": available_bytes,
        "logical_cpu_count": os.cpu_count() or 1,
        "load_average": load,
        "max_parallel_cores": 3,
        "max_namespaces": MAX_NAMESPACES,
    }


def _capture(args: list[str], *, input_text: str | None = None, timeout: float = 5.0,
             check: bool = True) -> subprocess.CompletedProcess[str]:
    try:
        result = subprocess.run(args, input=input_text, text=True, stdout=subprocess.PIPE,
                                stderr=subprocess.PIPE, timeout=timeout, check=False)
    except (OSError, subprocess.TimeoutExpired) as exc:
        raise LabError(f"isolated command could not complete: {Path(args[0]).name}", "tool_execution_failed") from exc
    if check and result.returncode != 0:
        raise LabError(f"isolated command failed: {Path(args[0]).name}", "isolated_network_setup_failed")
    return result


def preflight() -> dict[str, Any]:
    tools = {name: shutil.which(name) for name in ("unshare", "nsenter", "ip", "nft", "tc", "sysctl")}
    missing = sorted(name for name, path in tools.items() if not path)
    resources = resource_summary()
    result: dict[str, Any] = {
        "platform": platform.system(),
        "tools": {name: path is not None for name, path in tools.items()},
        "resources": resources,
        "external_network_access": False,
        "host_network_namespace_modified": False,
        "root_required_for_controller": False,
    }
    if platform.system() != "Linux":
        result.update(status=UNSUPPORTED, reason="The namespace backend is Linux-only; portable scenario definitions remain available.")
        return result
    if missing:
        result.update(status=UNSUPPORTED, reason="Required local tools are missing: " + ", ".join(missing))
        return result
    if resources["task_temp_free_bytes"] < MIN_FREE_BYTES:
        result.update(status=UNSUPPORTED, reason="Task temporary filesystem has less than 5 GiB free.")
        return result
    probe = (
        "set -eu; ip link set lo up; ip link add lab-check-a type veth peer name lab-check-b; "
        "nft add table inet prnl_lab_check; tc qdisc add dev lo root netem delay 1ms; "
        "ip link show lab-check-a >/dev/null; nft list table inet prnl_lab_check >/dev/null; "
        "tc qdisc show dev lo >/dev/null"
    )
    command = [tools["unshare"], "--user", "--map-root-user", "--net", "--", "sh", "-c", probe]
    checked = _capture(command, timeout=12, check=False)
    if checked.returncode != 0:
        result.update(status=UNSUPPORTED,
                      reason="Rootless user/network namespace or isolated veth/nft/tc capability is unavailable.",
                      required_permission="Enable unprivileged user namespaces and allow network administration inside that user namespace; no host sysctl change is performed by the lab.")
        return result
    result.update(status=SUPPORTED, rootless_user_netns=True, veth=True, nft=True, tc_netem=True,
                  required_permission="none on this host")
    return result


class NamespaceLab:
    def __init__(self, *, seed: int = 1, delay_ms: int = 0, loss_percent: float = 0.0) -> None:
        if delay_ms < 0 or delay_ms > MAX_DELAY_MS:
            raise LabError(f"delay must be 0..{MAX_DELAY_MS} ms", "invalid_condition")
        if loss_percent < 0 or loss_percent > MAX_LOSS_PERCENT:
            raise LabError(f"loss must be 0..{MAX_LOSS_PERCENT:g} percent", "invalid_condition")
        if platform.system() != "Linux":
            raise LabError("network namespaces are supported only on Linux", "unsupported_platform")
        if not os.environ.get("PRNL_LAB_INNER"):
            raise LabError("controller must run in its task-owned rootless user/network namespace", "isolation_not_active")
        parent_inode = os.environ.get("PRNL_LAB_PARENT_NETNS_INO", "")
        if parent_inode and str(os.stat("/proc/self/ns/net").st_ino) == parent_inode:
            raise LabError("controller is still in the caller's network namespace", "isolation_not_active")
        self.delay_ms = delay_ms
        self.loss_percent = loss_percent
        self.seed = seed
        self.holders: dict[str, subprocess.Popen[bytes]] = {}
        self.workers: dict[str, subprocess.Popen[bytes]] = {}
        self.observer_bindings: set[tuple[str, int]] = set()
        self.endpoint_ips: dict[str, str] = {}
        self.endpoint_public_ips: dict[str, str] = {}
        self.host_ifaces: set[str] = {"lo"}
        self.root_netns_inode = os.stat("/proc/self/ns/net").st_ino
        self._run(["ip", "link", "set", "lo", "up"])
        self._run(["ip", "link", "add", "lab-ix", "type", "bridge"])
        self._run(["ip", "addr", "add", "8.8.8.1/24", "dev", "lab-ix"])
        self._run(["ip", "link", "set", "lab-ix", "up"])
        self.host_ifaces.add("lab-ix")
        self.assert_isolated_fabric()

    def _run(self, args: list[str], *, input_text: str | None = None, timeout: float = 5.0) -> str:
        return _capture(args, input_text=input_text, timeout=timeout).stdout

    def _ns(self, name: str, args: list[str], *, input_text: str | None = None, timeout: float = 5.0) -> str:
        holder = self.holders.get(name)
        if holder is None or holder.poll() is not None:
            raise LabError("requested isolated namespace is not alive", "namespace_not_alive")
        command = ["nsenter", f"--net=/proc/{holder.pid}/ns/net", "--", *args]
        return self._run(command, input_text=input_text, timeout=timeout)

    def add_namespace(self, name: str) -> int:
        if name in self.holders or len(self.holders) >= MAX_NAMESPACES:
            raise LabError("namespace count or name violates the lab limit", "namespace_limit")
        process = subprocess.Popen(["unshare", "--net", "--", "sleep", "3600"],
                                   stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                   stderr=subprocess.DEVNULL, start_new_session=True)
        self.holders[name] = process
        deadline = time.monotonic() + 3
        while time.monotonic() < deadline:
            if process.poll() is not None:
                raise LabError("namespace holder exited during setup", "namespace_start_failed")
            try:
                inode = os.stat(f"/proc/{process.pid}/ns/net").st_ino
                if inode != self.root_netns_inode:
                    break
            except OSError:
                pass
            time.sleep(0.02)
        else:
            raise LabError("namespace holder did not acquire a private network namespace", "namespace_start_failed")
        self._ns(name, ["ip", "link", "set", "lo", "up"])
        return process.pid

    def _veth(self, host_name: str, peer_name: str, namespace: str, device_name: str,
              address: str, *, bridge: bool = False) -> None:
        self._run(["ip", "link", "add", host_name, "type", "veth", "peer", "name", peer_name])
        self._run(["ip", "link", "set", peer_name, "netns", str(self.holders[namespace].pid)])
        self.host_ifaces.add(host_name)
        self._ns(namespace, ["ip", "link", "set", peer_name, "name", device_name])
        self._ns(namespace, ["ip", "addr", "add", address, "dev", device_name])
        self._ns(namespace, ["ip", "link", "set", device_name, "up"])
        if bridge:
            self._run(["ip", "link", "set", host_name, "master", "lab-ix"])
        self._run(["ip", "link", "set", host_name, "up"])

    def add_public_device(self, endpoint: str, address: str) -> int:
        pid = self.add_namespace(endpoint)
        suffix = "a" if endpoint.endswith("a") else "b"
        self._veth(f"ix-{suffix}", f"tmp-{suffix}", endpoint, "eth0", address, bridge=True)
        self.endpoint_ips[endpoint] = address.partition("/")[0]
        self.endpoint_public_ips[endpoint] = address.partition("/")[0]
        return pid

    def apply_link_conditions(self) -> None:
        if not (self.delay_ms or self.loss_percent):
            return
        for endpoint in ("peer-a", "peer-b"):
            condition = ["tc", "qdisc", "add", "dev", "eth0", "root", "netem"]
            if self.delay_ms:
                condition.extend(["delay", f"{self.delay_ms}ms"])
            if self.loss_percent:
                condition.extend(["loss", f"{self.loss_percent:g}%"])
                condition.extend(["seed", str(self.seed & 0xFFFFFFFF)])
            self._ns(endpoint, condition)
            qdisc = self._ns(endpoint, ["tc", "qdisc", "show", "dev", "eth0"]).casefold()
            if "netem" not in qdisc:
                raise LabError("tc netem condition was not present after configuration", "link_condition_not_applied")
            if self.loss_percent and f"seed {self.seed & 0xFFFFFFFF}" not in qdisc:
                raise LabError("tc netem did not retain the deterministic loss seed", "link_seed_not_applied")

    def add_nat_side(self, endpoint: str, *, side_index: int, layers: int = 1) -> int:
        if layers not in (1, 2):
            raise LabError("only one or two Linux NAPT layers are supported", "unsupported_nat_depth")
        device = self.add_namespace(endpoint)
        routers = [f"r{side_index}{index}" for index in range(layers)]
        for router in routers:
            self.add_namespace(router)
        first_net = 10 + self.seed % 100 + side_index
        host = f"e{side_index}h"
        peer = f"e{side_index}p"
        self._run(["ip", "link", "add", host, "type", "veth", "peer", "name", peer])
        self._run(["ip", "link", "set", host, "netns", str(device)])
        self._run(["ip", "link", "set", peer, "netns", str(self.holders[routers[0]].pid)])
        self._ns(endpoint, ["ip", "link", "set", host, "name", "eth0"])
        self._ns(routers[0], ["ip", "link", "set", peer, "name", "lan0"])
        self._ns(endpoint, ["ip", "addr", "add", f"10.64.{first_net}.2/24", "dev", "eth0"])
        self.endpoint_ips[endpoint] = f"10.64.{first_net}.2"
        self._ns(endpoint, ["ip", "link", "set", "eth0", "up"])
        self._ns(routers[0], ["ip", "addr", "add", f"10.64.{first_net}.1/24", "dev", "lan0"])
        self._ns(routers[0], ["ip", "link", "set", "lan0", "up"])
        self._ns(endpoint, ["ip", "route", "add", "default", "via", f"10.64.{first_net}.1"])

        for index, router in enumerate(routers):
            if index == layers - 1:
                wan_addr = f"8.8.8.{20 + side_index}/24"
                self.endpoint_public_ips[endpoint] = wan_addr.partition("/")[0]
                self._veth(f"w{side_index}x", f"wan{side_index}", router, "wan0", wan_addr, bridge=True)
                self._ns(router, ["ip", "route", "add", "default", "via", "8.8.8.1"])
            else:
                net = first_net + index + 1
                outer = routers[index + 1]
                # Inner router WAN to outer router LAN. These names are unique
                # within the task-owned outer namespace and both endpoints are moved.
                host = f"x{side_index}{index}h"
                peer = f"x{side_index}{index}p"
                self._run(["ip", "link", "add", host, "type", "veth", "peer", "name", peer])
                self._run(["ip", "link", "set", host, "netns", str(self.holders[router].pid)])
                self._run(["ip", "link", "set", peer, "netns", str(self.holders[outer].pid)])
                self._ns(router, ["ip", "link", "set", host, "name", "wan0"])
                self._ns(outer, ["ip", "link", "set", peer, "name", "lan0"])
                self._ns(router, ["ip", "addr", "add", f"10.64.{net}.2/24", "dev", "wan0"])
                self._ns(outer, ["ip", "addr", "add", f"10.64.{net}.1/24", "dev", "lan0"])
                self._ns(router, ["ip", "link", "set", "wan0", "up"])
                self._ns(outer, ["ip", "link", "set", "lan0", "up"])
                self._ns(router, ["ip", "route", "add", "default", "via", f"10.64.{net}.1"])
            self._ns(router, ["sysctl", "-q", "-w", "net.ipv4.ip_forward=1"])
            rules = '''
table ip prnl_lab_nat {
 chain postrouting {
  type nat hook postrouting priority srcnat;
  oifname "wan0" masquerade
 }
}
table inet prnl_lab_filter {
 chain forward {
  type filter hook forward priority filter; policy drop;
  ct state established,related accept
  iifname "lan0" oifname "wan0" accept
 }
}
'''
            self._ns(router, ["nft", "-f", "-"], input_text=rules)
            if index == layers - 1:
                self._start_local_stun_observer(router, self.endpoint_public_ips[endpoint], 3478)
        return device

    def _start_local_stun_observer(self, namespace: str, bind_ip: str, port: int = 3478) -> str:
        worker_name = f"{namespace}:{port}"
        if worker_name in self.workers or (bind_ip, port) in self.observer_bindings:
            raise LabError("duplicate local observer worker", "worker_name_conflict")
        script = Path(__file__).with_name("local_stun_observer.py")
        process = subprocess.Popen(
            ["nsenter", f"--net=/proc/{self.holders[namespace].pid}/ns/net", "--",
             sys.executable, "-B", str(script), "--bind-ip", bind_ip, "--port", str(port)],
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
            start_new_session=True,
        )
        self.workers[worker_name] = process
        try:
            if process.stdout is None:
                raise LabError("local observer readiness pipe is unavailable", "observer_start_failed")
            selector = selectors.DefaultSelector()
            selector.register(process.stdout, selectors.EVENT_READ)
            ready = bool(selector.select(timeout=3.0))
            selector.close()
            line = process.stdout.readline(32) if ready else b""
            if line.strip() != b"READY" or process.poll() is not None:
                raise LabError("local observer did not bind its task-owned UDP endpoint", "observer_start_failed")
        except BaseException:
            if process.poll() is None:
                process.send_signal(signal.SIGTERM)
                try:
                    process.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=2)
            if process.stdout is not None:
                process.stdout.close()
            self.workers.pop(worker_name, None)
            raise
        self.observer_bindings.add((bind_ip, port))
        return worker_name

    def _stop_local_stun_observer(self, worker_name: str, bind_ip: str, port: int) -> bool:
        process = self.workers.pop(worker_name, None)
        if process is None:
            return False
        clean = True
        if process.poll() is None:
            process.send_signal(signal.SIGTERM)
            try:
                process.wait(timeout=2)
            except subprocess.TimeoutExpired:
                process.kill()
                try:
                    process.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    clean = False
        if process.stdout is not None:
            process.stdout.close()
        self.observer_bindings.discard((bind_ip, port))
        return clean

    def probe_endpoint_mapping(self, source_endpoint: str, target_endpoint: str, *, seed: int) -> dict[str, Any]:
        source_ip = self.endpoint_ips[source_endpoint]
        target_public_ip = self.endpoint_public_ips[target_endpoint]
        expected_mapped_ip = self.endpoint_public_ips[source_endpoint]
        temporary_observer = None
        if (target_public_ip, 3478) not in self.observer_bindings:
            temporary_observer = self._start_local_stun_observer(target_endpoint, target_public_ip, 3478)
        script = Path(__file__).with_name("local_stun_probe.py")
        command = ["nsenter", f"--net=/proc/{self.holders[source_endpoint].pid}/ns/net", "--",
                   sys.executable, "-B", str(script), "--source-ip", source_ip,
                   "--target-ip", target_public_ip, "--expected-mapped-ip", expected_mapped_ip,
                   "--seed", str(seed)]
        try:
            try:
                result = subprocess.run(command, stdin=subprocess.DEVNULL, text=True,
                                         stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                         timeout=7, check=False)
            except (OSError, subprocess.SubprocessError) as exc:
                raise LabError("isolated local STUN packet probe could not complete", "local_observer_packet_failed") from exc
            if len(result.stdout.encode("utf-8")) > 4096:
                raise LabError("local STUN probe result exceeded its bound", "local_observer_result_invalid")
            try:
                response = json.loads(result.stdout)
            except json.JSONDecodeError as exc:
                raise LabError("local STUN probe returned invalid structured output", "local_observer_result_invalid") from exc
            if result.returncode != 0 and response.get("status") not in {"FAIL", "PASS"}:
                raise LabError("local STUN packet mapping vector returned an invalid status", "local_observer_result_invalid")
            return response
        finally:
            if temporary_observer is not None:
                if not self._stop_local_stun_observer(temporary_observer, target_public_ip, 3478):
                    raise LabError("temporary local STUN observer did not stop cleanly", "observer_cleanup_failed")

    def build_topology(self, topology_name: str) -> dict[str, Any]:
        try:
            topology = TOPOLOGIES[topology_name]
        except KeyError as exc:
            raise LabError("unknown topology", "unknown_topology") from exc
        if topology.cgnat:
            raise LabError("CGNAT is catalogued but its shared subscriber allocator is not implemented",
                           "unsupported_topology")
        if topology_name in {"asymmetric", "udp-unavailable", "hairpin-enabled", "hairpin-disabled"}:
            raise LabError("topology is catalogued but has no verified packet-policy backend",
                           "unsupported_topology")
        if topology_name == "public-public":
            self.add_public_device("peer-a", "8.8.8.8/24")
            self.add_public_device("peer-b", "8.8.8.9/24")
            nat_layers = [0, 0]
        else:
            if topology.nat_layers_a:
                self.add_nat_side("peer-a", side_index=1, layers=topology.nat_layers_a)
            else:
                self.add_public_device("peer-a", "8.8.8.8/24")
            if topology.nat_layers_b:
                self.add_nat_side("peer-b", side_index=2, layers=topology.nat_layers_b)
            else:
                self.add_public_device("peer-b", "8.8.8.9/24")
            nat_layers = [topology.nat_layers_a, topology.nat_layers_b]
        if topology_name == "ipv6-unavailable":
            for endpoint in ("peer-a", "peer-b"):
                for setting in ("all", "default", "lo", "eth0"):
                    self._ns(endpoint, ["sysctl", "-q", "-w",
                                        f"net.ipv6.conf.{setting}.disable_ipv6=1"])
        self.ensure_peer_observers()
        self.apply_link_conditions()
        self.assert_isolated_fabric()
        return {
            "topology": topology_name,
            "device_count": 2,
            "router_count": sum(nat_layers),
            "nat_layers": nat_layers,
            "mapping_model": APPROXIMATED if sum(nat_layers) else "NOT_APPLICABLE",
            "filtering_model": APPROXIMATED if sum(nat_layers) else "NOT_APPLICABLE",
            "link_condition": {"delay_ms": self.delay_ms, "loss_percent": self.loss_percent,
                               "seed": self.seed,
                               "status": SUPPORTED},
            "external_network_access": False,
            "host_network_namespace_modified": False,
        }

    def ensure_peer_observers(self) -> None:
        for endpoint in ("peer-a", "peer-b"):
            bind_ip = self.endpoint_public_ips[endpoint]
            if (bind_ip, 3478) in self.observer_bindings:
                continue
            self._start_local_stun_observer(endpoint, bind_ip, 3478)

    def namespace_map(self, path: Path, profiles: list[tuple[str, str]], *, enable_stun: bool = True,
                      stun_endpoints: set[str] | None = None) -> None:
        if len(profiles) > 6:
            raise LabError("profile-to-namespace map exceeds the lab limit", "profile_limit")
        mapping = {}
        for profile, endpoint in profiles:
            if endpoint not in self.holders:
                raise LabError("profile map refers to an unknown namespace", "namespace_map_invalid")
            item: dict[str, Any] = {
                "pid": self.holders[endpoint].pid,
                "listen_ip": self.endpoint_ips[endpoint],
            }
            if enable_stun and (stun_endpoints is None or endpoint in stun_endpoints):
                target = "peer-b" if endpoint == "peer-a" else "peer-a"
                item["observer_ip"] = self.endpoint_public_ips[target]
                item["expected_mapped_ip"] = self.endpoint_public_ips[endpoint]
            mapping[profile] = item
        path.write_text(json.dumps(mapping, sort_keys=True, separators=(",", ":")) + "\n", encoding="ascii")
        os.chmod(path, 0o600)

    def assert_isolated_fabric(self) -> None:
        links = json.loads(self._run(["ip", "-j", "link", "show"]))
        names = {str(item.get("ifname", "")) for item in links}
        if not names.issubset(self.host_ifaces) or "lo" not in names:
            raise LabError("unexpected interface found in the isolated lab fabric", "isolation_check_failed")
        routes = json.loads(self._run(["ip", "-j", "route", "show", "default"]))
        if routes:
            raise LabError("isolated lab fabric unexpectedly has a default route", "isolation_check_failed")

    def cleanup(self) -> bool:
        clean = True
        for name, process in reversed(list(self.workers.items())):
            if process.poll() is None:
                try:
                    process.send_signal(signal.SIGTERM)
                    process.wait(timeout=3)
                except (OSError, subprocess.TimeoutExpired):
                    clean = False
                    try:
                        process.kill()
                        process.wait(timeout=2)
                    except (OSError, subprocess.TimeoutExpired):
                        pass
            if process.poll() is None:
                clean = False
            if process.stdout is not None:
                process.stdout.close()
            self.workers.pop(name, None)
        for name, process in reversed(list(self.holders.items())):
            if process.poll() is None:
                try:
                    process.send_signal(signal.SIGTERM)
                    process.wait(timeout=3)
                except (OSError, subprocess.TimeoutExpired):
                    clean = False
                    try:
                        process.kill()
                        process.wait(timeout=2)
                    except (OSError, subprocess.TimeoutExpired):
                        pass
            if process.poll() is None:
                clean = False
            self.holders.pop(name, None)
        return clean


def verify_task_temp() -> None:
    if shutil.disk_usage(TASK_TEMP_ROOT).free < MIN_FREE_BYTES:
        raise LabError("task temporary filesystem has less than 5 GiB free", "disk_space_low")
