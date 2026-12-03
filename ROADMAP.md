# Roadmap

**Current stage — v0.5.16 Data Throughput & Stress Validation.** Research is local on `feature/data-throughput-validation`, based on `90423597f3ef2e54545ca05ffd6fe40d71f46cae`. It adds only opt-in, Linux test harnesses and documentation; no production Core feature or version bump. Direct measurements are loopback-only; the bounded Arch↔Pornaul VM setup stopped before invite exchange. See the [stage report](docs/data-throughput-validation-v0.5.16.md), [sanitized results](docs/data-throughput-validation-v0.5.16.jsonl), and [known issues](docs/known-issues.md). This is not a production release.

## Planned stages

- **v0.5.16 — Data Throughput & Stress Validation:** development-only measurements recorded in the current local research checkpoint; no user-facing features. WAN throughput remains unmeasured.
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
