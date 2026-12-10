# PRNL Connect Roadmap

## Current baseline

Connectivity Core `main` includes Connectivity Core Freeze R2, the accepted NAT traversal research, NAT.1 Connectivity Evidence, LAB.1–LAB.3.3, NAT.2.1–NAT.2.5, and NAT.2 corrective changes. The NAT.2 source checkpoint is `235e48ae091736a77d6748156c6f17803ef088c6`; integration is a fast-forward descendant of the previous `main` baseline. See [`PROJECT_CONTEXT.md`](PROJECT_CONTEXT.md) for the key decision history and exact preserved refs.

NAT.2 is complete with a **3/4 mixed-version Direct-only result**. Three tested version-placement/Invite-direction cells authenticated the expected Peer ID, completed session proof, and passed bidirectional Ping and Chat. The remaining NAT.2 Ubuntu → Freeze R2 Arch direction did not establish an authenticated path. Relay was disabled in this matched Direct-only comparison, so this is not a full connectivity compatibility PASS and not proof of wire incompatibility. The unresolved cell is mandatory in NAT.8.2. The legacy Freeze R2 responder-state overwrite after a late retry is also recorded for NAT.8.2; Freeze R2 is unchanged.

The final local full Go suite and full `go vet` passed on the unchanged NAT.2 code checkpoint. No WAN, SSH, Relay validation, or additional NAT research was performed during final integration. Physical Windows runtime is `NOT RUN`. This checkpoint is engineering work, not a public production release.

## Permanent validation policy

All Connectivity Core, NAT traversal, transport selection, Recovery, and Genesis changes follow the [Laboratory-First Validation Workflow](docs/laboratory-first-validation-workflow.md), with risk-scaled tests and resource gates. Laboratory PASS does not establish public Internet behavior. Backward Connectivity Compatibility remains required at major checkpoints; the current NAT.2 matrix result and its accepted NAT.8.2 deferral must not be relabeled as a complete pass. Approved field validation is separate and uses the standard user binaries.

## Connectivity Core / NAT roadmap

| Stage | State | Scope / gate |
|---|---|---|
| Connectivity Core Freeze R2 | Integrated baseline | Stable architecture checkpoint; not a public release. Existing tag is unchanged. |
| Advanced Adaptive NAT Traversal Research (`14109fe`) | Complete research | No production implementation authorization by itself. |
| Alternative Connectivity Research (`832bcc6`) | Complete research | No transport or relay implementation authorization by itself. |
| NAT.1 — Connectivity Evidence & Peer Intelligence | Integrated | Bounded, peer-specific authenticated path evidence and provenance. |
| LAB.1–LAB.3.3 | Integrated research tooling/evidence | Isolated virtual topology and Core experiments; asymmetric cold-genesis target was not reproduced. Approximate/unsupported models remain labeled as such. |
| NAT.2.1–NAT.2.5 | Integrated | Candidate ranking, scheduling, timing, path selection, and integration validation. Preserve the mixed-version 3/4 outcome. |
| NAT.3 — Distributed Coordination & Peer-Assisted Genesis | Final validation checkpoint on `feature/nat-3-distributed-coordination`; prepared for merge review, not merged | Core/Host integration passes C/G first-coordinator failover and J all-unavailable cleanup. The authorized WAN matrix is partial: NAT.3↔NAT.2 v3 and NAT.3↔Freeze R2 v3 each passed one Invite direction and timed out in the other; both NAT.3 v4 roles ended without target proof and no independent WAN coordinator was available. Freeze R2→NAT.3 passed Direct QUIC, proof, bidirectional Ping/Chat, and Recovery. See [`docs/reports/nat-3-final-integration-wan-validation.md`](docs/reports/nat-3-final-integration-wan-validation.md). H in-flight grant cancellation, D stale-target v4, F mid-session coordinator loss, and v4 alternate-coordinator Recovery remain open or inconclusive; approximate lab NAT is not physical-network evidence. Preserve v1/v2/v3 without downgrade, max three sequential coordinators, existing Relay paths, and mandatory target proof. NAT.4 remains not started. |
| NAT.4–NAT.7 | Planned, not started | Additional traversal/transport strategies require separate scoped decisions and must preserve existing Direct/Relay/Recovery paths. |
| NAT.8.1 — Connectivity Diagnostics & Metrics Export | Planned, not started | Bounded, privacy-reviewed local diagnostic export. |
| NAT.8.2 — Grand Challenge | Mandatory future gate | Include the NAT.2 Ubuntu → R2 Arch failed Direct-only cell, legacy R2 responder-state race, failed NAT.3 v3 directions, an independent WAN coordinator/Relay point for v4, alternate-coordinator Recovery, in-flight grant cancellation, and matched topology/version comparisons. Do not alter Freeze R2 to manufacture a pass. |
| NAT.8.3 — Limited fixes and final WAN validation | Planned, gated | Requires separate authorization and finite consented tests. |
| NAT.8.4 — Connectivity Core Freeze R3 | Planned, gated | Requires local, platform, compatibility, and separately approved field gates. |

LAB.4–LAB.7 remain future laboratory work. Follow the detailed [LAB roadmap](docs/roadmap.md); no unsupported model should be reported as verified. Field trials involving other people remain after Freeze R3 and require separate approval.

## Data Plane checkpoints — preserved, not integrated

| Checkpoint | Preserved ref | Commit |
|---|---|---|
| v0.6.1 | `data-plane-v0.6.1-research` | `5b0a219971d4719c217e8dcc8800c9dac8b7a875` |
| v0.6.2 | `feature/v0.6.2-modular-dataplane-xray-poc` | `d0fc766a04cdf4eb2ba347dbc1d3d9dc06719d6a` |
| v0.6.3 | `feature/v0.6.3-symmetric-xray-runtime` | `79c2159ce614a531a67c606a310d3f7f9db41082` |

These branches remain separate from Connectivity Core `main` and have not been rebased as part of NAT.2 integration.

## Product roadmap through v1.0

- **v0.6 — Multi-Transport & Xray:** preserved research/checkpoints exist, but no Data Plane branch is integrated into `main`; implementation and architecture acceptance remain separately gated.
- **v0.7 — Multi-Hop Routing & Exit Nodes:** voluntary transit/egress, explicit service consent, authorization, and admission control.
- **v0.7.1 — Traffic Aggregation & Multiplexing:** research only after per-session isolation, authorization, and fairness are defined.
- **v0.8 — Resource Accessibility Cache:** local, expiring resource reachability state kept separate from peer and route records.
- **v0.9 — Distributed Load Balancing:** bounded route quality, admission, and fair resource sharing.
- **v0.10 — System VPN:** platform-specific implementation after Data Plane stability and explicit consent review.
- **v0.11 — Desktop GUI.**
- **v0.12 — Android.**
- **v1.0 — Production release:** only after security, compatibility, platform, operational, and approved field gates are defined and passed. No date or release claim is implied.

Roadmap entries are not implementation authorization. NAT.3 is the only active connectivity implementation stage; NAT.4 and Data Plane remain unauthorized.
