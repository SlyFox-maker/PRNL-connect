# Roadmap

**Current stage — v0.5.15 Connectivity Core Feature Freeze.** The accepted v0.5.14.3 checkpoint is on `main` at `f500190835717fe27818b90d6a213c72f6151e7e`; freeze work is local on `feature/connectivity-core-freeze`. This is an audit, documentation and validation stage, not a production release. See the [freeze report](docs/connectivity-core-freeze-v0.5.15.md), [architecture map](docs/architecture/connectivity-core.md), and [known issues](docs/known-issues.md).

## Planned stages

- **v0.5.16 — Data Throughput & Stress Validation:** development-only measurement of throughput, large streams, concurrency, bounded resource behavior and recovery under load. No user-facing features.
- **v0.6 — Multi-Transport & Xray:** separately authorized transport manager, per-hop negotiation and Xray integration; requires explicit authorization, lifecycle, credential and resource design.
- **v0.7 — Multi-Hop Routing & Exit Nodes:** explicit opt-in Transit and Exit services, admission control, and bounded multi-hop data path.
- **v0.7.1 — Traffic Aggregation & Multiplexing:** research shared channels only after per-session authorization and fairness are defined.
- **v0.8 — Resource Accessibility Cache:** local, expiring resource reachability evidence and its integration contract.
- **v0.9 — Distributed Load Balancing:** quality-informed route cost, admission and fair resource sharing.
- **v0.10 — System VPN:** operating-system integration after Data Plane stability and platform-specific consent review.
- **v0.11 — Desktop GUI.**
- **v0.12 — Android.**
- **v1.0 — Production Release:** only after release blockers and platform/network validation are closed.

The v0.5.15 candidate remains research-stage. Known public-release blockers are listed in [`docs/known-issues.md`](docs/known-issues.md). No future stage is started or authorized by this roadmap.
