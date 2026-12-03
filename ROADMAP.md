# Roadmap

**Current stage — v0.5.16.1 Automated Test Infrastructure Stabilization.** Development work is local on `feature/automated-test-infrastructure`, based on published checkpoint `d600178`. It adds a reusable sanitized Automation CLI/IPC harness and a narrowly scoped production readiness fix for the initial network-monitor baseline; the Core version remains `0.5.15`. Five isolated local cycles passed, as did an `existing` mode check over an already connected pair without restarting it. Two bounded Arch↔Pornaul VM CLI Invite v2 runs passed Direct QUIC, Control, Ping and bidirectional Chat. The separate test-only WAN throughput agent stopped at an undiagnosed remote Invite parse failure, so WAN bulk throughput remains unmeasured. See the [stage report](docs/automated-test-infrastructure-v0.5.16.1.md), [local results](docs/automated-test-infrastructure-v0.5.16.1.jsonl), [existing mode results](docs/automated-test-infrastructure-v0.5.16.1-existing.jsonl), [WAN CLI results](docs/automated-test-infrastructure-v0.5.16.1-wan.jsonl), [WAN stream-agent results](docs/automated-test-infrastructure-v0.5.16.1-wan-throughput.jsonl), and [known issues](docs/known-issues.md). This is not a release.

## Planned stages

- **v0.5.16 — Data Throughput & Stress Validation:** completed as development-only measurements; no user-facing features. Local throughput is loopback-only, and WAN bulk throughput remains unmeasured.
- **v0.5.16.1 — Automated Test Infrastructure Stabilization:** current local checkpoint; reusable bounded Automation CLI/IPC research harness, sanitized JSONL diagnostics, and initial network-monitor readiness synchronization. WAN Invite parse diagnostics remain an open test-agent issue; do not infer its cause.
- **v0.6 — Multi-Transport & Xray:** separately authorized transport manager, per-hop negotiation and Xray integration; requires explicit authorization, lifecycle, credential and resource design.
- **v0.7 — Multi-Hop Routing & Exit Nodes:** explicit opt-in Transit and Exit services, admission control, and bounded multi-hop data path.
- **v0.7.1 — Traffic Aggregation & Multiplexing:** research shared channels only after per-session authorization and fairness are defined.
- **v0.8 — Resource Accessibility Cache:** local, expiring resource reachability evidence and its integration contract.
- **v0.9 — Distributed Load Balancing:** quality-informed route cost, admission and fair resource sharing.
- **v0.10 — System VPN:** operating-system integration after Data Plane stability and platform-specific consent review.
- **v0.11 — Desktop GUI.**
- **v0.12 — Android.**
- **v1.0 — Production Release:** only after release blockers and platform/network validation are closed.

The Connectivity Core remains research-stage. Known public-release blockers are listed in [`docs/known-issues.md`](docs/known-issues.md). v0.6, Xray, and all later stages are not started or authorized by this roadmap.
