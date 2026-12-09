# Roadmap

## Current step — NAT.2 WAN incident investigation

The review confirmed and minimally fixed a legacy Interactive Invite v3 responder-state defect: an accepted responder with no usable Invite candidates became terminal before a later authenticated initiator connection could deliver session proof. The same branch exists in Freeze R2 and pre-NAT.2, so this is not a demonstrated NAT.2 regression. Two CLI defects were also corrected: documented options-before-command syntax now dispatches to Automation CLI, and a responder waiting for its initiator is no longer reported as awaiting local acceptance after it accepted. Their real CLI/IPC regression tests pass. The direct WAN run on code checkpoint `fd0560530ec5cad554f30fa346954e6ded0fd167` passed Invite/Accept CLI operations but exposed zero global candidates on both test Cores; no authenticated connection, session proof, Chat, or Recovery could be validated, and Ping returned no approved route in both directions. The final status-only correction is published at `14f0e553647d25630c26337f9e7afe07f5fdcf74` and natively built on both Linux devices. This is a setup limitation, not a measured NAT.2 connectivity regression. Ping/Peer Registry observations from the original user incident remain unconfirmed without full incident Peer IDs. Evidence and limits are in [`docs/nat-2-wan-incident.md`](docs/nat-2-wan-incident.md). NAT.3, merge, and release have not started; only this corrective branch may be updated.

## Current local implementation checkpoint — NAT.2.5

NAT.2.5 integration validation is complete locally on `feature/nat-2-5-integration`, based on NAT.2.4 `273f10cb57c7f50f87a0172a830444c26bc5db3c`. It adds bounded lab-only per-Core dial tracing, a controlled warm-Recovery fixture, and validation of accumulated NAT.2 behavior. Review reproduced a NAT.2.2 Relay regression caused by canceling `Host.Connect` on the first low-level connection notification, before Identify completed. The fix keeps early cancellation only for direct Interactive Invite attempts and leaves Recovery, Coordination, and Relay connections to libp2p's scheduler. Full Go tests, targeted Race tests, Python harness tests, and vet passed after the fix. The matched warm Public↔Public run selected the same fallback Direct TCP endpoint; NAT.2.5 recorded fresh peer-specific path rank, but one run per build does not establish faster recovery. Detailed evidence and outstanding lab limits are in [`docs/nat-2-5-integration-validation.md`](docs/nat-2-5-integration-validation.md). NAT.3, WAN/SSH, merge, push, and release have not started.

## Permanent Connectivity validation policy

Connectivity Core, NAT traversal, transport-selection, Recovery, and Genesis changes follow the [Laboratory-First Connectivity Validation workflow](docs/laboratory-first-validation-workflow.md). Small implementation checkpoints receive focused tests and relevant isolated-lab coverage; major NAT checkpoints receive an expanded matrix and platform gates. When a specific task authorizes WAN work and supplies restricted access instructions, Codex may run the approved harness scenarios autonomously after validating the exact target and account. This policy does not itself authorize a new experiment.

## Previous research checkpoint: Alternative Connectivity and Transport Research

The documentation-only study is recorded in [Alternative Connectivity and Transport Research](docs/alternative-connectivity-transport-research.md) on branch `research/advanced-adaptive-nat-traversal-r2`, based on Connectivity Core R2 `8780d59f8cd737da7152307c0e711894f0b6b827` and prior adaptive NAT research `14109fe4afa9d63b010c49689547f66dfa63157c`. It compares TCP simultaneous open, ICE/WebRTC, HTTP relays, PCP Proxy, MASQUE, TURN, alternative transports, IPv6, Tor onion services, and peer-assisted relaying.

The report recommends bounded TCP/DCUtR validation first, local-only ICE and TCP-relay experiments, and a single Core-owned transport attempt arbiter. It rejects transport substitution as a NAT bypass and keeps relaying optional, authenticated, consented, and resource-bounded.

That research checkpoint changed no production code or dependencies and was documentation only. NAT.2.1 through NAT.2.5 are local implementation checkpoints on their feature branches; later work remains separately scoped and authorized.

## Previous checkpoint: Advanced Adaptive NAT Traversal Research

The documentation-only research is recorded in [Advanced Adaptive NAT Traversal Research](docs/advanced-adaptive-nat-traversal-research.md) on branch `research/advanced-adaptive-nat-traversal-r2`, based on `8780d59f8cd737da7152307c0e711894f0b6b827`. It compares the current Connectivity Core and accepted Genesis/Endpoint Reuse fixes with current standards and public implementations, then outlines a bounded per-peer selector that preserves existing Host, Recovery, Control, DCUtR, Relay, and resource ownership.

No production code, dependency, protocol, router setting, or Data Plane checkpoint was changed. No Go tests or application builds, WAN tests, SSH, or external probes were run. This is research only. Any adaptive policy implementation, ICE/QUIC extension, additional probes, or relay infrastructure requires separate scope and review. Stop here; do not continue Data Plane or start another stage automatically.

## Integrated foundation: Connectivity Core Freeze r2

The Genesis and Endpoint Reuse changes were reviewed across the full range from
`dd15c464bc5693af804ea28807507bbe30efd2a8` through
`13b8e23e1f84d23ce5007c780c58ea2ab6654fb4`, then fast-forwarded to `main` and
published with the annotated tag `connectivity-core-freeze-r2`. The previous
`connectivity-core-freeze` tag remains unchanged. Review and publication details
are in [Connectivity Core Freeze r2 integration](docs/connectivity-core-integration-r2.md).

Arch Linux Race, Graphify, full Direct-budget-to-Relay, Interactive v3,
peer-assisted Genesis, endpoint reuse, cancellation/deadline/resource-bound,
worker-lifecycle, full suite, vet and Linux/Windows amd64 cross-build checks
passed at the tagged code checkpoint. Physical Windows runtime is NOT RUN;
Peer-Assisted Genesis field trials remain open and WAN validation was not
performed. This is not a public production release.

The v0.6.1, v0.6.2 and v0.6.3 Data Plane checkpoints are published on their
existing feature branches at the original SHAs. They remain separate from
`main` and were not rebased. The NAT Traversal work above is a separate
documentation-only research branch; it does not alter those checkpoints.

No subsequent roadmap stage is authorized by this integration.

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
4. **v0.6 Multi-Transport & Xray — Planned, not started.** Begin only after joint architecture review and separate scope approval. No Xray, Multi-Transport, Multi-Hop Data Plane, or VPN implementation is present.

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
