# Roadmap

**v0.5 stages complete.** The published v0.5.16.1 work adds the reusable sanitized Automation CLI/IPC harness and a narrowly scoped production readiness fix for the initial network-monitor baseline; the Core version remains `0.5.15`. Five isolated local cycles and an `existing` mode check passed. Two bounded Arch↔Pornaul VM CLI Invite v2 runs passed Direct QUIC, Control, Ping and bidirectional Chat. The separate test-only WAN throughput agent stopped at an undiagnosed remote Invite parse failure, so WAN bulk throughput remains unmeasured. See the [stage report](docs/automated-test-infrastructure-v0.5.16.1.md), [local results](docs/automated-test-infrastructure-v0.5.16.1.jsonl), [existing mode results](docs/automated-test-infrastructure-v0.5.16.1-existing.jsonl), [WAN CLI results](docs/automated-test-infrastructure-v0.5.16.1-wan.jsonl), [WAN stream-agent results](docs/automated-test-infrastructure-v0.5.16.1-wan-throughput.jsonl), and [known issues](docs/known-issues.md). The v0.5 work is complete, but this is not a public production release.

## Active local stage — v0.5.17 Clock Resilience & Time Independence

The first three sub-stages are implemented and validated locally on `feature/v0.5.17-clock-resilience`: time dependency audit and injectable clock, bounded monotonic handling for local TTLs/revision sequencing, and clock-jump diagnostics. Targeted tests, full Go suite, targeted Race Detector, vet, and Linux/Windows amd64 cross-builds passed. No system clock, security check, invite wire format, or libp2p TLS behavior has been changed. The known libp2p TLS dependency on OS wall time remains unresolved and the earlier `bad_certificate` has no confirmed cause. See the [v0.5.17 audit/report](docs/time-dependency-audit-v0.5.17.md). Peer-assisted estimation, Invite/session design, TLS/genesis research, and final integration are proposals only; do not begin them before joint review.

## Planned stages

- **v0.5.16 — Data Throughput & Stress Validation:** completed as development-only measurements; no user-facing features. Local throughput is loopback-only, and WAN bulk throughput remains unmeasured.
- **v0.5.16.1 — Automated Test Infrastructure Stabilization:** completed and published on main; reusable bounded Automation CLI/IPC research harness, sanitized JSONL diagnostics, and initial network-monitor readiness synchronization. WAN Invite parse diagnostics remain an open test-agent issue; do not infer its cause.
- **v0.6 — Multi-Transport & Xray:** ready for joint design, not started. Any implementation requires a separate task for transport manager, per-hop negotiation, Xray integration, lifecycle, credential and resource design.
- **v0.7 — Multi-Hop Routing & Exit Nodes:** explicit opt-in Transit and Exit services, admission control, and bounded multi-hop data path.
- **v0.7.1 — Traffic Aggregation & Multiplexing:** research shared channels only after per-session authorization and fairness are defined.
- **v0.8 — Resource Accessibility Cache:** local, expiring resource reachability evidence and its integration contract.
- **v0.9 — Distributed Load Balancing:** quality-informed route cost, admission and fair resource sharing.
- **v0.10 — System VPN:** operating-system integration after Data Plane stability and platform-specific consent review.
- **v0.11 — Desktop GUI.**
- **v0.12 — Android.**
- **v1.0 — Production Release:** only after release blockers and platform/network validation are closed.

The Connectivity Core remains research-stage. Known public-release blockers are listed in [`docs/known-issues.md`](docs/known-issues.md). v0.6 is ready for joint planning only; implementation has not started. All later stages remain unstarted.
