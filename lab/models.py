"""Portable experiment and capability models; Linux details stay in the backend."""

from __future__ import annotations

import hashlib
import json
from dataclasses import dataclass


SUPPORTED = "SUPPORTED"
APPROXIMATED = "APPROXIMATED"
UNSUPPORTED = "UNSUPPORTED"
NOT_RUN = "NOT_RUN"


@dataclass(frozen=True)
class Topology:
    name: str
    description: str
    nat_layers_a: int = 0
    nat_layers_b: int = 0
    cgnat: bool = False
    core_experiment: str = UNSUPPORTED
    reason: str = ""


TOPOLOGIES = {
    item.name: item
    for item in (
        Topology("public-public", "Two public-style devices on an isolated virtual IX.",
                 core_experiment=SUPPORTED),
        Topology("nat-public", "One device behind a stateful Linux NAPT router.",
                 nat_layers_a=1,
                 reason="PRNL has no isolated public mapping-observer adapter; Core outcome is not attributable to NAT behavior."),
        Topology("nat-nat", "Two devices behind independent stateful Linux NAPT routers.",
                 nat_layers_a=1, nat_layers_b=1,
                 reason="Exact peer-reflexive mapping candidates are not supplied to Core; external STUN and gateway probes are disabled."),
        Topology("double-nat", "One device behind two stateful Linux NAPT router layers.",
                 nat_layers_a=2,
                 reason="The topology can be built, but PRNL candidate discovery cannot yet be measured faithfully through this model."),
        Topology("cgnat", "Shared provider-side translation with multiple subscribers.",
                 nat_layers_a=2, nat_layers_b=2, cgnat=True,
                 reason="Shared-address allocation, port contention, and provider filtering are not modeled."),
        Topology("asymmetric", "Different inbound and outbound reachability by endpoint.",
                 reason="Directional packet policy and independently verified return-path vectors are not implemented."),
        Topology("udp-unavailable", "UDP blocked while TCP remains available.",
                 reason="Per-protocol forwarding controls are not yet in the verified model set."),
        Topology("hairpin-enabled", "Two subscribers reach each other through one NAT public address.",
                 reason="A two-device same-LAN hairpin packet fixture is not implemented."),
        Topology("hairpin-disabled", "Same-LAN public-address hairpin traffic is dropped.",
                 reason="A two-device same-LAN hairpin packet fixture is not implemented."),
    )
}


NAT_BEHAVIORS = {
    "kernel-stateful-napt": {
        "status": APPROXIMATED,
        "mapping": APPROXIMATED,
        "filtering": APPROXIMATED,
        "reason": "Linux nftables masquerade plus conntrack; not a configurable RFC mapping/filtering emulator.",
    },
    "endpoint-independent-mapping": {
        "status": UNSUPPORTED,
        "mapping": UNSUPPORTED,
        "filtering": NOT_RUN,
        "reason": "No verified mapping-reuse vector or controllable endpoint-independent allocator.",
    },
    "address-dependent-mapping": {
        "status": UNSUPPORTED,
        "mapping": UNSUPPORTED,
        "filtering": NOT_RUN,
        "reason": "No verified address-keyed mapping allocator.",
    },
    "address-port-dependent-mapping": {
        "status": UNSUPPORTED,
        "mapping": UNSUPPORTED,
        "filtering": NOT_RUN,
        "reason": "No verified address-and-port-keyed mapping allocator.",
    },
    "endpoint-independent-filtering": {
        "status": UNSUPPORTED,
        "mapping": NOT_RUN,
        "filtering": UNSUPPORTED,
        "reason": "No full-cone inbound mapping/filtering rule with a controlled unsolicited-source vector.",
    },
    "address-dependent-filtering": {
        "status": UNSUPPORTED,
        "mapping": NOT_RUN,
        "filtering": UNSUPPORTED,
        "reason": "No verified source-address allow-set behavior for mapped inbound packets.",
    },
    "address-port-dependent-filtering": {
        "status": APPROXIMATED,
        "mapping": NOT_RUN,
        "filtering": APPROXIMATED,
        "reason": "Conntrack's stateful reply path is a conservative approximation; not yet verified against the complete source tuple matrix.",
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
        "topologies": [
            {
                "name": item.name,
                "topology_setup": (SUPPORTED if item.name in {"public-public", "nat-public", "nat-nat", "double-nat"}
                                   else UNSUPPORTED),
                "core_experiment": item.core_experiment,
                "nat_layers": [item.nat_layers_a, item.nat_layers_b],
                "reason": item.reason,
            }
            for item in TOPOLOGIES.values()
        ],
        "nat_behaviors": NAT_BEHAVIORS,
        "link_conditions": {"delay_ms": SUPPORTED, "loss_percent": SUPPORTED},
        "prnl_experiments": [
            {"name": "cold-genesis-no-coordinator-no-relay", "status": SUPPORTED},
            {"name": "cold-genesis-with-coordinator", "status": UNSUPPORTED,
             "reason": "No Automation CLI/IPC orchestration for the coordinator flow; NAT candidate exchange is not modeled."},
            {"name": "cold-genesis-with-relay", "status": UNSUPPORTED,
             "reason": "No bounded third-Core Relay v2 fixture in the current two-Core harness."},
        ],
        "exact_mapping_filtering_verification": UNSUPPORTED,
        "packet_mapping_filtering_verification": NOT_RUN,
    }
