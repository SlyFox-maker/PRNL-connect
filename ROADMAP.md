# Roadmap

**v0.5 stages complete.** The published v0.5.16.1 work adds the reusable sanitized Automation CLI/IPC harness and a narrowly scoped production readiness fix for the initial network-monitor baseline; the Core version remains `0.5.15`. Five isolated local cycles and an `existing` mode check passed. Two bounded Arch↔Pornaul VM CLI Invite v2 runs passed Direct QUIC, Control, Ping and bidirectional Chat. The separate test-only WAN throughput agent stopped at an undiagnosed remote Invite parse failure, so WAN bulk throughput remains unmeasured. See the [stage report](docs/automated-test-infrastructure-v0.5.16.1.md), [local results](docs/automated-test-infrastructure-v0.5.16.1.jsonl), [existing mode results](docs/automated-test-infrastructure-v0.5.16.1-existing.jsonl), [WAN CLI results](docs/automated-test-infrastructure-v0.5.16.1-wan.jsonl), [WAN stream-agent results](docs/automated-test-infrastructure-v0.5.16.1-wan-throughput.jsonl), and [known issues](docs/known-issues.md). The v0.5 work is complete, but this is not a public production release.

## Local stages awaiting architecture review — v0.5.17 Clock Resilience & Time Independence

Sub-stages .1–.5.3 are implemented locally on `feature/v0.5.17-clock-resilience`: time dependency audit and injectable clock, bounded monotonic handling for local TTLs/revision sequencing, local clock-jump diagnostics, optional peer-relative observations over authenticated Control connections, monotonic Interactive session/candidate deadlines, the separate v3 Core protocol, and its TUI/Automation CLI/profile-local IPC workflows. Existing Invite absolute-time checks and wire formats remain strict; v1/v2 defaults remain unchanged. The .4 observations are ephemeral and untrusted as UTC. See the [v0.5.17 audit](docs/time-dependency-audit-v0.5.17.md), [v3 Core report](docs/interactive-invite-v3-core-v0.5.17.5.2.md), and [v3 interface report](docs/interactive-invite-v3-integration-v0.5.17.5.3.md).

The v0.5.17.6 **TLS & Genesis Clock Research** is complete as a source/documentation review only; it adds no implementation. In go-libp2p v0.50.0, TCP defaults to TLS-before-Noise and does not retry Noise after a TLS handshake failure. QUIC remains bound to strict TLS certificate validity. Stock TCP + Noise is a potential authenticated path without X.509 calendar checks when a TCP route exists, but the current default does not guarantee its selection and no altered-clock runtime test was performed. The prior `bad_certificate` cause remains `unknown`; the retained material has no paired raw logs or verifier details. The proposed Noise-first TCP ordering is for joint review only and is not implemented. See the [TLS & Genesis Clock research report](docs/tls-genesis-clock-research-v0.5.17.6.md).

Active session/replay state does not survive restart. The current local checkpoint is not merged, pushed, tagged, or released. Stop for joint architecture review; do not start integration work until the proposed security policy is accepted.

The v0.5.17.5.1 design research was implemented as a local Core checkpoint in v0.5.17.5.2 and exposed through the TUI and Automation CLI/profile-local IPC in v0.5.17.5.3. The interface delegates every validation, consent, dial, and session transition to the existing Core APIs. Interactive Invite v1/v2 and Advanced Invite remain unchanged. The detailed contract and test results are in the [v3 Core report](docs/interactive-invite-v3-core-v0.5.17.5.2.md) and [v3 integration report](docs/interactive-invite-v3-integration-v0.5.17.5.3.md). v3 removes calendar timestamps from its signed session messages, but does not make TLS or QUIC independent of OS time.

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
