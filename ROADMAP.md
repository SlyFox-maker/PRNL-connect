# Roadmap

**v0.5 feature work is complete; the line remains a research candidate, not a public production release.** WAN bulk throughput remains unmeasured, and the public-release blockers in [Known Issues](docs/known-issues.md) remain open.

## Current local checkpoint — AUD-01 Bounded Discovery Metadata Lifecycle

The accepted audit baseline `80919c7a099471698eeeacb913e6b7b34ba465a4` is being remediated on `feature/connectivity-core-remediation`. AUD-01 now has a local implementation: DHT-only metadata is capped at 256 peers and 10 minutes of process-monotonic age, with up to 8 supported addresses per peer; DHT discovery no longer creates Registry state, while Recovery and manual Connect retain fresh hints through existing policy paths. Targeted tests, Race, full `internal/node` package tests and package vet passed. The evidence is in [`docs/audit/remediation-aud-01-discovery-metadata.md`](docs/audit/remediation-aud-01-discovery-metadata.md). This checkpoint awaits review and has not been merged or pushed.

AUD-02 and KI-19 remain open. WAN, Windows runtime, DCUtR, clock and broader Connectivity Core validation gates remain open. Do not begin further remediation, manual WAN validation or v0.6 without separate authorization.

## Previous accepted base — v0.5.17 Clock Resilience

The local branch `feature/v0.5.17-clock-resilience` contains the v0.5.17.1–.7 work: clock dependency audit and injectable diagnostics; local monotonic handling for validated TTLs and revision continuity; optional untrusted peer-relative time observations; Interactive Invite v3 Core and existing TUI/Automation CLI/profile-local IPC integration; TLS/Genesis research and stock Noise-first TCP negotiation while preserving strict TLS and QUIC behavior; and final integration validation.

The production Automation CLI/IPC harness completed bounded local pinned and unpinned v3 workflows, including Direct QUIC/TLS and Direct TCP/Noise, proof, Control, Ping, Chat, Candidate Update approval, and cancellation. This is not WAN or wrong-OS-clock validation. Active sessions/replay state remains process-local. See the [v0.5.17.7 final integration report](docs/clock-resilience-final-integration-v0.5.17.7.md), [time audit](docs/time-dependency-audit-v0.5.17.md), and [Known Issues](docs/known-issues.md).

The branch is local and awaits joint architecture acceptance. It is not merged, pushed, tagged, or released. Merge readiness is **READY FOR REVIEW WITH KNOWN LIMITATIONS**; this is not approval to merge. The historical `bad_certificate` cause remains unknown, TLS/QUIC certificate validation remains OS-clock-dependent, and no OS-clock offset or physical Windows test was run.

## Planned stages — not implemented

These are separate future gates. None is included in the current checkpoint, and the ordering does not authorize work to begin without a separate task.

1. **Graphify Integration — Accepted and integrated locally at `cf2be0f`.** Project-local workflow and scoped generated graph are development infrastructure, not a runtime dependency.
2. **Full Connectivity Core Architecture Audit — Accepted baseline.** AUD-01 bounded metadata remediation is local and awaiting architecture acceptance; see the current checkpoint above.
3. **Remaining Connectivity Core remediation and freeze — Planned, gated.** AUD-02 and KI-19 remain untouched. Core Freeze validation and manual WAN/Windows gates require separate task authorization.
4. **v0.6 Multi-Transport & Xray — Planned.** Begin design only after the preceding review gates and separate scope approval. No Xray, Multi-Transport, Multi-Hop Data Plane, or VPN implementation is present.

## Later roadmap

- **v0.7 — Multi-Hop Routing & Exit Nodes:** explicit opt-in Transit and Exit services, admission control, and bounded multi-hop data path.
- **v0.7.1 — Traffic Aggregation & Multiplexing:** research shared channels only after per-session authorization and fairness are defined.
- **v0.8 — Resource Accessibility Cache:** local, expiring resource reachability evidence and its integration contract.
- **v0.9 — Distributed Load Balancing:** quality-informed route cost, admission and fair resource sharing.
- **v0.10 — System VPN:** operating-system integration after Data Plane stability and platform-specific consent review.
- **v0.11 — Desktop GUI.**
- **v0.12 — Android.**
- **v1.0 — Production Release:** only after release blockers and platform/network validation are closed.

The current Connectivity Core has no user Data Plane. Every later milestone remains unstarted unless a separate task authorizes it.
