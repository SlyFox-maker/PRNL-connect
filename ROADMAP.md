# Roadmap

## Current local checkpoint — v0.6.3 Symmetric Xray Runtime

The stage starts from accepted v0.6.2 checkpoint `d0fc766a04cdf4eb2ba347dbc1d3d9dc06719d6a` on `feature/v0.6.3-symmetric-xray-runtime`; the Connectivity Core freeze `dd15c464bc5693af804ea28807507bbe30efd2a8` remains unchanged. See the [v0.6.3 implementation and validation report](docs/data-plane-symmetric-xray-runtime-v0.6.3.md) and the [v0.6.2 Core/adapter report](docs/data-plane-core-xray-runtime-poc-v0.6.2.md).

The modular Data Plane is integrated under the existing Node owner. A profile lazily creates one symmetric Xray process with client and server loopback inbounds. Normal runtime routing defaults to blackhole; the only tested `freedom` route is restricted to a specified loopback test port. Missing executable, version/config/start failures, or unexpected exit do not stop Connectivity Core services. Existing Automation IPC exposes `dataplane status|start|stop`, and TUI views use the same Node snapshot.

The local synthetic request/response, invalid config, unexpected process exit cleanup, no-Xray Core isolation, two-profile process/port isolation, restart/shutdown, affected package suites, targeted Race Detector, scoped vet, Linux build, and Windows cross-build are documented in the report. Physical Windows runtime is `NOT RUN`.

No production credential negotiation, TUN, system routing/DNS/firewall, WAN transport, SNI selection, public Exit, or multi-hop is implemented. Full Linux and Windows TUN remains a v0.6 requirement. Do not begin v0.6.4 or downstream work without separate owner authorization.

Multi-hop, traffic aggregation, resource accessibility cache, distributed balancing, Android, GUI, and generalized VPN policy remain outside this checkpoint.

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
4. **v0.6 Autonomous Data Plane — v0.6.1 research, v0.6.2 modular adapter PoC, and v0.6.3 profile-owned symmetric runtime are local engineering checkpoints.** The current runtime remains loopback-only and does not implement user traffic, TUN, WAN, or public Exit. Any next stage, including v0.6.4, requires separate owner authorization.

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
