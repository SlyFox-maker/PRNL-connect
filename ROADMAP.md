# Roadmap

**v0.5.0 — NAT Traversal Preview** packages the internal v0.5.1–v0.5.5 stages: reachability observation, Circuit Relay and AutoRelay, DCUtR, bounded Relay admission, and portable automatic startup. Real NAT and CGNAT operation still needs external validation. See [Network Reachability](docs/network-reachability.md), [Circuit Relay and Admission Control](docs/circuit-relay.md), [Hole Punching](docs/hole-punching.md), and [Portable Network Configuration](docs/network-config.md).

The active development branch adds **v0.5.8 — Automatic Connection Coordination**: signed, expiring candidates are exchanged over authenticated libp2p streams through any connected peer that reaches both endpoints, followed by a bounded simultaneous direct QUIC attempt on the existing socket. Recovery does not invoke it automatically yet; that strategy belongs to v0.5.9. See [Connection Coordination](docs/connection-coordination.md). The v0.5.7 [Distributed STUN](docs/distributed-stun.md) service remains candidate gathering only. Real-network verification remains required.

Future stages require separate tasks. The existing detailed roadmap is at [docs/roadmap.md](docs/roadmap.md). Dynamic load balancing, transport negotiation, Exit services, resource reachability checks, Xray, and VPN remain out of scope for v0.5.0.

The v0.5.0 preview is developed incrementally: v0.5.1 observes reachability, v0.5.2 adds libp2p relay connectivity, v0.5.3 adds DCUtR direct upgrades, v0.5.4 adds bounded Relay admission, and v0.5.5 unifies portable startup with Recovery. Ordinary peers should not require manual inbound port forwarding where an outbound, relayed, or punched path can be established. See the [connectivity policy](ARCHITECTURE.md#connectivity-policy-for-v05) and the [real network test plan](docs/real-network-testing.md).

The v0.5.4 Relay policy offers **Auto** (default), **Enabled**, and **Disabled**. Auto uses confirmed local reachability, available resources, current neighbors, and confirmed alternative Relays with hysteresis, cooldown, and jitter. This is a basic local policy. Full adaptive assessment of network demand, CPU/RAM/latency, and dynamic load balancing remains scheduled for v0.9; see [Distributed Load Balancing and Admission Control](docs/load-balancing.md).

Circuit recovery now uses authenticated public relay paths and bounded peer hints, with local-only path synthesis for the explicit diagnostic mode. Manual connection is an escape hatch when no destination or usable path is known, not a required step for switching between known direct and relay paths.
