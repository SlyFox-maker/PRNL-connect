"""Portable experiment and capability models; Linux details stay in the backend."""

from __future__ import annotations

import hashlib
import json
from dataclasses import dataclass


VERIFIED = "VERIFIED"
APPROXIMATED = "APPROXIMATED"
UNSUPPORTED = "UNSUPPORTED"
NOT_RUN = "NOT_RUN"
# Compatibility alias for older lab callers. New capability output uses VERIFIED.
SUPPORTED = VERIFIED

CORE_NAT_SCOPE = (
    "The pornaul-lab build selects only the configured isolated observer for an explicit manual request. "
    "Linux nftables/conntrack is a stateful NAPT approximation; exact mapping/filtering tuple combinations "
    "remain verified only by the independent UDP emulator."
)
LAB_STATIC_QUIC_FORWARD_PORT = 42000
LAB_ICE_FIXED_QUIC_PORTS = {"a": 41101, "b": 41102}


@dataclass(frozen=True)
class Topology:
    name: str
    description: str
    nat_layers_a: int = 0
    nat_layers_b: int = 0
    static_port_forward_side: str = ""
    cgnat: bool = False
    core_experiment: str = NOT_RUN
    core_attempt: str = NOT_RUN
    topology_setup: str = UNSUPPORTED
    packet_model: str = NOT_RUN
    reason: str = ""


TOPOLOGIES = {
    item.name: item
    for item in (
        Topology("public-public", "Two public-style devices on an isolated virtual IX.",
                 core_experiment="PASS", core_attempt="PASS", topology_setup=VERIFIED,
                 reason="Two-Core pinned and unpinned Interactive Invite v3 completed locally; Direct QUIC, proof, Control, Ping, Chat and cleanup passed."),
        Topology("nat-public", "One device behind a stateful Linux nftables/conntrack NAPT router.",
                 nat_layers_a=1, core_experiment="PASS", core_attempt="PASS",
                 topology_setup=VERIFIED, packet_model=APPROXIMATED,
                 reason="One seeded two-Core run passed Direct QUIC, proof, Control, bidirectional Ping/Chat and cleanup after a real local STUN mapping observation; kernel mapping/filtering remains approximate."),
        Topology("public-nat", "NAT↔Public with the NAT endpoint assigned to the second peer.",
                 nat_layers_b=1, core_experiment="PASS", core_attempt="PASS",
                 topology_setup=VERIFIED, packet_model=APPROXIMATED,
                 reason="One seeded two-Core run passed Direct QUIC, proof, Control, bidirectional Ping/Chat and cleanup after a real local STUN mapping observation; kernel mapping/filtering remains approximate."),
        Topology("nat-nat", "Two devices behind independent stateful Linux NAPT routers.",
                 nat_layers_a=1, nat_layers_b=1, core_experiment="PASS", core_attempt="TIMEOUT",
                 topology_setup=VERIFIED, packet_model=APPROXIMATED,
                 reason="Direct-only cold-genesis without Relay/DCUtR timed out. A separate three-Core fixture authenticated both NAT participants to an isolated coordinator, established Relay v2 reservations and completed Interactive v3 over QUIC Relay; exact NAT model remains approximate."),
        Topology("nat-nat-single-double", "Peer A is behind one NAPT layer and peer B behind two independent NAPT layers.",
                 nat_layers_a=1, nat_layers_b=2, topology_setup=VERIFIED,
                 packet_model=APPROXIMATED, core_experiment="NOT_RUN", core_attempt="NOT_RUN",
                 reason="Heterogeneous NAT depth only. Mapping/filtering policy remains the same Linux conntrack approximation at every layer; no port mapping is configured."),
        Topology("nat-nat-double-single", "Peer A is behind two NAPT layers and peer B behind one independent NAPT layer.",
                 nat_layers_a=2, nat_layers_b=1, topology_setup=VERIFIED,
                 packet_model=APPROXIMATED, core_experiment="NOT_RUN", core_attempt="NOT_RUN",
                 reason="Heterogeneous NAT depth only. Mapping/filtering policy remains the same Linux conntrack approximation at every layer; no port mapping is configured."),
        Topology("nat-nat-double-double", "Both peers are behind two independent chained NAPT layers.",
                 nat_layers_a=2, nat_layers_b=2, topology_setup=VERIFIED,
                 packet_model=APPROXIMATED, core_experiment="NOT_RUN", core_attempt="NOT_RUN",
                 reason="Four independent Linux conntrack NAPT layers approximate nested NAT. This does not model shared CGNAT allocation or provider policy."),
        Topology("nat-nat-single-double-portmap-a", "Peer A has a static lab UDP port forward; A has one NAT layer and B has two.",
                 nat_layers_a=1, nat_layers_b=2, static_port_forward_side="A",
                 topology_setup=VERIFIED, packet_model=APPROXIMATED,
                 reason="A task-local UDP/QUIC port forward is installed through every NAT layer on A only; it is not UPnP/PCP and the Core automatic mapping policy remains disabled."),
        Topology("nat-nat-single-double-portmap-b", "Peer B has a static lab UDP port forward; A has one NAT layer and B has two.",
                 nat_layers_a=1, nat_layers_b=2, static_port_forward_side="B",
                 topology_setup=VERIFIED, packet_model=APPROXIMATED,
                 reason="A task-local UDP/QUIC port forward is installed through every NAT layer on B only; it is not UPnP/PCP and the Core automatic mapping policy remains disabled."),
        Topology("double-nat", "One device behind two stateful Linux NAPT router layers.",
                 nat_layers_a=2, core_experiment="PASS", core_attempt="PASS",
                 topology_setup=VERIFIED, packet_model=APPROXIMATED,
                 reason="One seeded two-Core run passed Direct QUIC, proof, Control, bidirectional Ping/Chat and cleanup after a real local STUN mapping observation; kernel mapping/filtering remains approximate."),
        Topology("cascaded-nat", "Two Linux NAPT routers chained for a one-device cascade.",
                 nat_layers_a=2, core_experiment="PASS", core_attempt="PASS",
                 topology_setup=VERIFIED, packet_model=APPROXIMATED,
                 reason="One seeded two-Core cascaded-path run passed Direct QUIC, proof, Control, bidirectional Ping/Chat and cleanup after a real local STUN mapping observation; this is not CGNAT."),
        Topology("endpoint-dependent-vs-independent", "APDM/APDF versus EIM/EIF packet emulator vectors.",
                 topology_setup=APPROXIMATED, packet_model=VERIFIED,
                 reason="Verified by standalone real-UDP emulator vectors; not transparent Core routing."),
        Topology("endpoint-dependent-vs-endpoint-dependent", "Two APDM/APDF packet-emulator fixtures.",
                 topology_setup=APPROXIMATED, packet_model=VERIFIED,
                 reason="Verified by standalone real-UDP emulator vectors; not transparent Core routing."),
        Topology("short-mapping-lifetime", "A bounded real-UDP emulator mapping with a 120 ms test lifetime.",
                 topology_setup=APPROXIMATED, packet_model=VERIFIED,
                 reason="Expiry and reallocation are verified in the emulator only, not in kernel NAPT."),
        Topology("hairpin-enabled", "Two clients try to address each other through a synthetic mapped endpoint.",
                 topology_setup=APPROXIMATED, packet_model=VERIFIED,
                 reason="The isolated emulator verifies delivery when enabled; nftables/Core hairpin is not configured."),
        Topology("hairpin-disabled", "Hairpin packets are dropped by the synthetic emulator.",
                 topology_setup=APPROXIMATED, packet_model=VERIFIED,
                 reason="The isolated emulator verifies drop when disabled; nftables/Core hairpin is not configured."),
        Topology("cgnat", "Shared provider-side translation with multiple subscribers.",
                 nat_layers_a=2, nat_layers_b=2, cgnat=True, topology_setup=UNSUPPORTED,
                 reason="Shared public-address allocation, subscriber contention, and provider filtering are not modeled."),
        Topology("asymmetric", "Different inbound and outbound reachability by endpoint.",
                 topology_setup=UNSUPPORTED,
                 reason="Directional packet-policy vectors are not implemented."),
        Topology("udp-unavailable", "UDP blocked while TCP remains available.",
                 nat_layers_a=1, nat_layers_b=1, topology_setup=VERIFIED,
                 packet_model=APPROXIMATED, core_experiment="PASS", core_attempt="FAIL",
                 reason="A v4 target session passed over TCP Relay with proof and applications; DCUtR TCP upgrade failed and Relay remained. Target-pair UDP guard/canaries and packet capture passed; kernel conntrack NAT remains approximate."),
        Topology("latency-loss", "Virtual endpoint links use bounded tc netem latency and loss.",
                 topology_setup=VERIFIED,
                 reason="tc qdisc installation is checked; no PRNL performance inference is made."),
        Topology("ipv6-unavailable", "IPv4-only isolated IX with IPv6 listeners/candidates absent.",
                 topology_setup=VERIFIED,
                 reason="Endpoints have no non-loopback IPv6 address or route; IPv6 Core behavior was not measured."),
        Topology("port-mapping-disabled", "PRNL Core starts with automatic port mapping disabled.",
                 core_experiment=VERIFIED, core_attempt=VERIFIED, topology_setup=VERIFIED,
                 reason="This checks experiment startup policy, not router port-mapping capability."),
        Topology("no-route", "A negative control removes the isolated endpoint route to the IX.",
                 topology_setup=VERIFIED, packet_model=VERIFIED, core_attempt="TIMEOUT",
                 reason="The isolated route lookup verified NO_ROUTE. The bounded Core workflow timed out without a typed Core NO_ROUTE result; no application connection was established."),
    )
}


NAT_BEHAVIORS = {
    "kernel-stateful-napt": {
        "status": APPROXIMATED,
        "mapping": APPROXIMATED,
        "filtering": APPROXIMATED,
        "reason": "Linux nftables masquerade plus conntrack. This fixture confirms observed egress mapping but does not expose independent mapping/filter tuple controls.",
    },
    "endpoint-independent-mapping": {
        "status": VERIFIED,
        "mapping": VERIFIED,
        "filtering": NOT_RUN,
        "scope": "standalone-emulator",
        "reason": "Same internal UDP endpoint reuses its external port across tested remote IP and port changes.",
    },
    "address-dependent-mapping": {
        "status": VERIFIED,
        "mapping": VERIFIED,
        "filtering": NOT_RUN,
        "scope": "standalone-emulator",
        "reason": "Mapping is reused for a remote-port change at one IP and changes for another remote IP.",
    },
    "address-port-dependent-mapping": {
        "status": VERIFIED,
        "mapping": VERIFIED,
        "filtering": NOT_RUN,
        "scope": "standalone-emulator",
        "reason": "Mapping changes across tested remote IP:port tuples.",
    },
    "endpoint-independent-filtering": {
        "status": VERIFIED,
        "mapping": NOT_RUN,
        "filtering": VERIFIED,
        "scope": "standalone-emulator",
        "reason": "Inbound packets from exact, same-IP/different-port, and different-IP sources are accepted after mapping creation.",
    },
    "address-dependent-filtering": {
        "status": VERIFIED,
        "mapping": NOT_RUN,
        "filtering": VERIFIED,
        "scope": "standalone-emulator",
        "reason": "Inbound packets from the contacted IP are accepted across ports; a different IP is filtered.",
    },
    "address-port-dependent-filtering": {
        "status": VERIFIED,
        "mapping": NOT_RUN,
        "filtering": VERIFIED,
        "scope": "standalone-emulator",
        "reason": "Only the contacted remote IP:port tuple is accepted in the tested vector.",
    },
    "port-allocation": {
        "status": VERIFIED,
        "scope": "standalone-emulator",
        "modes": ["preserve", "sequential", "seeded-random"],
        "reason": "Port preservation, sequential order, uniqueness, and repeatability for the same seed are asserted with UDP packets.",
    },
    "mapping-lifetime": {
        "status": VERIFIED,
        "scope": "standalone-emulator",
        "reason": "A mapping expires after a bounded monotonic lifetime and a later packet allocates another mapped port.",
    },
    "hairpinning": {
        "status": VERIFIED,
        "scope": "standalone-emulator",
        "reason": "Two client sockets use a mapped endpoint; enabled delivers and disabled drops the packet.",
    },
}


COMPLEXITY_LEVELS: dict[str, dict[str, object]] = {
    "Easy": {
        "seed": 20261208,
        "scenarios": [
            {"id": "easy-public-public", "topology": "public-public", "mapping": "none",
             "filtering": "none", "delay_ms": 0, "loss_percent": 0,
             "expected": "authenticated-direct", "status": VERIFIED},
            {"id": "easy-nat-public-observation", "topology": "nat-public", "mapping": "kernel-napt-approx",
             "filtering": "conntrack-approx", "packet_observation": "local-stun-mapping",
             "expected": "mapped-endpoint-observed", "core_status": "PASS"},
        ],
    },
    "Medium": {
        "seed": 20261209,
        "scenarios": [
            {"id": "medium-nat-nat", "topology": "nat-nat", "mapping": "kernel-napt-approx",
             "filtering": "conntrack-approx", "delay_ms": 25, "loss_percent": 0,
             "expected": "authenticated-direct-or-relay-observed", "core_status": NOT_RUN},
            {"id": "medium-ed-vs-ei", "topology": "endpoint-dependent-vs-independent",
             "mapping_a": "APDM", "filtering_a": "APDF", "mapping_b": "EIM",
             "filtering_b": "EIF", "packet_model": VERIFIED, "core_status": UNSUPPORTED},
        ],
    },
    "Hard": {
        "seed": 20261210,
        "scenarios": [
            {"id": "hard-ed-vs-ed", "topology": "endpoint-dependent-vs-endpoint-dependent",
             "mapping_a": "APDM", "filtering_a": "APDF", "mapping_b": "APDM",
             "filtering_b": "APDF", "packet_model": VERIFIED, "core_status": UNSUPPORTED},
            {"id": "hard-double-nat", "topology": "double-nat",
             "kernel_topology": VERIFIED, "mapping_model": "approximate-napt", "core_status": NOT_RUN},
            {"id": "hard-short-lease-emulator", "topology": "short-mapping-lifetime",
             "mapping_lifetime_ms": 120, "emulator_lifetime": VERIFIED, "core_status": UNSUPPORTED},
        ],
    },
    "Extreme": {
        "seed": 20261211,
        "scenarios": [
            {"id": "extreme-cascade-loss", "topology": "cascaded-nat", "nat_layers": 2,
             "delay_ms": 150, "loss_percent": 5, "mapping_filtering": "kernel-approximation",
             "core_status": NOT_RUN},
            {"id": "extreme-asymmetric", "topology": "asymmetric", "status": UNSUPPORTED,
             "reason": "Directional packet policies are not implemented."},
            {"id": "extreme-udp-unavailable", "topology": "udp-unavailable", "status": "INCONCLUSIVE",
             "invite_protocol": "v4", "relay_application_path": "PASS", "dcutr_tcp_upgrade": "FAIL",
             "direct_tcp": "NOT_CONFIRMED", "nat_model": APPROXIMATED,
             "reason": "Authenticated v4 TCP Relay and applications passed; simultaneous-open SYNs were captured at both NAT egresses but the DCUtR tracer failed and no Direct TCP path formed."},
        ],
    },
    "Nightmare": {
        "seed": 20261212,
        "scenarios": [
            {"id": "nightmare-cgnat", "topology": "cgnat", "status": UNSUPPORTED,
             "reason": "Shared CGNAT allocator and port contention are not modeled."},
            {"id": "nightmare-hairpin-on", "topology": "hairpin-enabled", "emulator_packet_model": VERIFIED,
             "kernel_topology": UNSUPPORTED},
            {"id": "nightmare-hairpin-off", "topology": "hairpin-disabled", "emulator_packet_model": VERIFIED,
             "kernel_topology": UNSUPPORTED},
            {"id": "nightmare-ipv6-absent", "topology": "ipv6-unavailable", "status": VERIFIED},
            {"id": "nightmare-negative-control", "topology": "no-route", "expected": "NO_ROUTE",
             "status": VERIFIED, "core_observed": "TIMEOUT"},
        ],
    },
}


def experiment_id(topology: str, seed: int, conditions: dict[str, object] | None = None) -> str:
    """Stable across binary versions so equivalent topology runs can be paired."""
    if topology not in TOPOLOGIES:
        raise ValueError("unknown topology")
    if seed < 0 or seed > 2**63 - 1:
        raise ValueError("seed must be between 0 and 2^63-1")
    payload = json.dumps(
        {"schema": 1, "topology": topology, "seed": seed, "conditions": conditions or {}},
        sort_keys=True, separators=(",", ":"), ensure_ascii=True,
    ).encode("ascii")
    return hashlib.sha256(payload).hexdigest()[:20]


def capability_matrix() -> dict[str, object]:
    return {
        "schema_version": 4,
        "status_legend": ["PASS", "FAIL", "TIMEOUT", "INCONCLUSIVE", "NO_ROUTE",
                          VERIFIED, APPROXIMATED, UNSUPPORTED, NOT_RUN],
        "topologies": [
            {
                "name": item.name,
                "topology_setup": item.topology_setup,
                "packet_model": item.packet_model,
                "core_experiment": item.core_experiment,
                "core_attempt": item.core_attempt,
                "nat_layers": [item.nat_layers_a, item.nat_layers_b],
                "reason": item.reason,
            }
            for item in TOPOLOGIES.values()
        ],
        "nat_behaviors": NAT_BEHAVIORS,
        "link_conditions": {"delay_ms": VERIFIED, "loss_percent": VERIFIED,
                            "verified_by_packet_vectors": NOT_RUN},
        "complexity_levels": COMPLEXITY_LEVELS,
        "strategy_explorer": {
            "schema_version": 1,
            "purpose": "reproducible scenario description for future LAB.4-LAB.7 work",
            "seed_replay": "reuse the scenario seed, topology, and condition fields to reproduce the same experiment_id",
            "experiment_id": "SHA-256 prefix over schema, topology, seed, and normalized conditions",
            "optimizer": "NOT_IMPLEMENTED",
            "production_policy_mutation": False,
        },
        "prnl_experiments": [
            {"name": "cold-genesis-public-public-no-coordinator-relay-disabled", "status": "PASS",
             "scope": "two-Core local Interactive Invite v3; pinned and unpinned; Direct QUIC; Relay disabled"},
            {"name": "nat-public", "status": "PASS", "seed": 20261208,
             "scope": "two-Core pinned/unpinned Interactive v3; Direct QUIC; fresh local shared-socket STUN observations; kernel NAPT approximated"},
            {"name": "public-nat", "status": "PASS", "seed": 20261208,
             "scope": "two-Core pinned/unpinned Interactive v3; Direct QUIC; fresh local shared-socket STUN observations; kernel NAPT approximated"},
            {"name": "nat-nat-direct-only-no-relay-no-dcutr", "status": "TIMEOUT", "seed": 20261208,
             "scope": "two fresh mapped observations; no authenticated session; no algorithm defect inferred"},
            {"name": "double-nat", "status": "PASS", "seed": 20261208,
             "scope": "two-Core Interactive v3; Direct QUIC; two serial Linux NAPT layers; approximate mapping/filtering"},
            {"name": "cascaded-nat", "status": "PASS", "seed": 20261208,
             "scope": "two-Core Interactive v3; Direct QUIC; two-router cascade; not shared-address CGNAT"},
            {"name": "no-route-negative-control", "status": "NO_ROUTE", "seed": 20261208,
             "route_state": "NO_ROUTE", "core_outcome": "TIMEOUT",
             "reason": "The isolated route lookup had no route; Core session timed out without a typed Core NO_ROUTE category."},
            {"name": "three-core-nat-nat-coordinator-relay", "status": "PASS", "seed": 20261208,
             "path": "QUIC Relay", "session_proof": "PASS", "control_ping": "PASS", "chat": "PASS",
             "invite_candidate_sources": {"identify": 1, "relay-reservation": 2},
             "peer_assisted_candidate_count": 0, "relay_reservations_after_connect": "PASS",
             "dcutr_outcome": "FAILED", "dcutr_failure_category": "dcutr_failed"},
            {"name": "relay-preserved-after-dcutr-failure", "status": "PASS", "seed": 20261208,
             "active_path_after_failure": "QUIC Relay", "reservation_retained": True},
            {"name": "peer-assisted-candidate-exchange", "status": NOT_RUN,
             "reason": "Candidate metadata from the three-Core Invite contained Identify and Relay reservation sources but zero peer-assisted candidates; no isolated peer-assisted-only run was performed."},
            {"name": "dcutr-direct-upgrade", "status": "FAIL", "seed": 20261208,
             "reason": "The bounded libp2p tracer recorded dcutr_failed and no direct upgrade. Kernel mapping/filtering is approximate, so this is a topology-specific observed failure, not a general NAT conclusion."},
        ],
        "core_nat_scope": CORE_NAT_SCOPE,
        "exact_mapping_filtering_verification": VERIFIED,
        "exact_mapping_filtering_scope": "standalone-emulator; kernel nftables NAT remains approximated",
        "packet_mapping_filtering_verification": VERIFIED,
        "emulator_transparent_to_core": False,
        "negative_control": {"name": "no-route", "expected_result": "NO_ROUTE", "status": VERIFIED},
    }
