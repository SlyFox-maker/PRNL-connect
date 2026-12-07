# Roadmap

## Current local checkpoint — v0.6.2 Modular Data Plane Core & Xray Runtime PoC

The owner-reviewed v0.6.1 checkpoint `5b0a219971d4719c217e8dcc8800c9dac8b7a875` is the base, and the Connectivity Core freeze `dd15c464bc5693af804ea28807507bbe30efd2a8` remains unchanged. The v0.6.2 work is on `feature/v0.6.2-modular-dataplane-xray-poc`. See the [v0.6.2 implementation and validation report](docs/data-plane-core-xray-runtime-poc-v0.6.2.md).

This checkpoint adds the standalone transport-neutral Data Plane `Adapter` contract, lifecycle serialization, and a managed Xray adapter. The actual Xray v26.11.9 loopback PoC passed HTTP request/response, configuration validation, unexpected process exit handling, cancellation, cleanup, and Connectivity Core isolation. Linux package tests, targeted Race Detector, scoped vet, Linux build, and Windows amd64 cross-build passed. Physical Windows runtime is `NOT RUN`.

The accepted decisions treat Xray as a replaceable adapter and leave stream-backed and independent transport connections available. The module is not yet integrated into Node or user traffic. It does not implement TUN, route/DNS/firewall changes, service consent, per-peer authorization or credential lifecycle, public Exit, or WAN negotiation. Full Linux and Windows TUN remains required for v0.6.

Possible next gate, only after separate owner authorization: integrate the Data Plane under the existing Core lifecycle and implement the cross-platform TUN lifecycle, explicit consent/peer authorization, traffic separation, loop prevention, native platform cleanup, and recovery. Do not begin that work from this roadmap entry alone. The v0.6.1 architecture report remains as a historical record; its initial carrier recommendation is superseded by the accepted v0.6.2 decision to keep both carrier shapes open.

Multi-hop, traffic aggregation, resource accessibility cache, distributed balancing, Android, GUI, and generalized VPN policy remain outside v0.6.

**Connectivity Core Final Validation & Freeze is complete in a local checkpoint on `main`, based on synchronized checkpoint `e3c8040f7e008ffed8c80600baa4428c6bf5906e`.** The freeze is an architecture-stability checkpoint, not a public production release. User-reported physical WAN and Chat outcomes are documented separately from automated and source-review evidence. DCUtR stability, broad NAT/CGNAT coverage, exact-binary Windows lifecycle validation and other items in [Known Issues](docs/known-issues.md) remain release gates.

## Current checkpoint — Connectivity Core Final Validation & Freeze

The accepted `80919c7a` architecture audit and its AUD-01, AUD-02 and KI-19 remediations are present in the current source history. DHT discovery metadata, authenticated live Control state and persistent Registry state have separate bounded lifecycles. The current checkpoint also includes clock resilience, Interactive Invite v3, invitation UX unification and Windows compatibility fixes. The final evidence matrix, source boundaries, test results and remaining uncertainty are in [`docs/connectivity-core-final-validation-freeze.md`](docs/connectivity-core-final-validation-freeze.md).

The user reports successful physical WAN connectivity in both directions for Arch↔PRNL Ubuntu and Windows↔PRNL Ubuntu, plus successful mobile-network and Totalplay-home-network connections and real-network Chat. Exact builds, transports, NAT types, paths and RTTs were not recorded. The report preserves that boundary. Local final validation does not independently reproduce those runs or establish universal connectivity.

No new P0/P1 source defect was identified in the bounded final audit. A test-only long Unix socket path was corrected and regression-tested. Full local Go tests, vet, targeted Race Detector checks, Python harness tests, Linux/Windows cross-builds, artifact inspection and Graphify freshness are recorded in the final report. The Connectivity Core freeze verdict does not imply Windows-native validation or public-release readiness. No push or release was performed.

## Previous accepted base — v0.5.17 Clock Resilience

The local branch `feature/v0.5.17-clock-resilience` contains the v0.5.17.1–.7 work: clock dependency audit and injectable diagnostics; local monotonic handling for validated TTLs and revision continuity; optional untrusted peer-relative time observations; Interactive Invite v3 Core and existing TUI/Automation CLI/profile-local IPC integration; TLS/Genesis research and stock Noise-first TCP negotiation while preserving strict TLS and QUIC behavior; and final integration validation.

The production Automation CLI/IPC harness completed bounded local pinned and unpinned v3 workflows, including Direct QUIC/TLS and Direct TCP/Noise, proof, Control, Ping, Chat, Candidate Update approval, and cancellation. This is not WAN or wrong-OS-clock validation. Active sessions/replay state remains process-local. See the [v0.5.17.7 final integration report](docs/clock-resilience-final-integration-v0.5.17.7.md), [time audit](docs/time-dependency-audit-v0.5.17.md), and [Known Issues](docs/known-issues.md).

That v0.5.17 checkpoint was subsequently accepted and integrated into the current `main` history. It remains engineering work rather than a public release. The historical `bad_certificate` cause remains unknown, TLS/QUIC certificate validation remains OS-clock-dependent, and no OS-clock offset test was run.

## Planned stages — not implemented

These are separate future gates. None is included in the current checkpoint, and the ordering does not authorize work to begin without a separate task.

1. **Graphify Integration — Accepted and integrated locally at `cf2be0f`.** Project-local workflow and scoped generated graph are development infrastructure, not a runtime dependency.
2. **Full Connectivity Core Architecture Audit — Completed baseline.** AUD-01, AUD-02, and KI-19 bounded lifecycle remediations are accepted and included; see the final report and linked remediation records.
3. **Connectivity Core Freeze — Current checkpoint.** This stabilizes architecture boundaries and records validation evidence. It does not close the listed public-release gates or certify arbitrary WAN paths.
4. **v0.6 Autonomous Data Plane — v0.6.1 research checkpoint in progress on a local branch.** The research report proposes an implementation order, but does not approve it. Begin v0.6.2 only after owner review and separate stage authorization. No Xray, Data Plane, Multi-Hop, TUN, or VPN implementation is present.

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
