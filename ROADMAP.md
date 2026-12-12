# PRNL Connect Roadmap

## Current baseline

Connectivity Core baseline `87be51a4cff8d8012d87912fc21c854a6dbedf41` integrates NAT.6.3. NAT.4 and NAT.5 remain **IMPLEMENTED / PARTIALLY VALIDATED**; authenticated Direct TCP DCUtR and WAN WSS Relay remain unconfirmed. NAT.6.3 is complete within its stable EIM/APDF scope; WAN, physical Windows runtime, and broader NAT generality remain unverified. NAT.6.4's bounded lab investigation is complete with no production connectivity change justified; see the stage report and knowledge base. NAT.6.5–NAT.6.6 and NAT.7 have not started.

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
| NAT.3 — Distributed Coordination & Peer-Assisted Genesis | Integrated in `main` at `147f161` | v4 Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair. The v3 responder proof-state rewind is fixed and regression-tested; full Go suite, vet, and Windows cross-build passed on the code checkpoint. Mixed-version results remain partial; WAN coordinator failover, alternate-coordinator Recovery, and in-flight grant cancellation remain open for Grand Challenge. |
| NAT.4 — TCP Hole Punching | **Integrated in `main`; implemented / partially validated** | Dual-transport v4, authentication/proof, bidirectional Control/Ping/Chat, Recovery, and QUIC passed; TCP-only v4 had zero candidates/attempts. Isolated v4 TCP Relay passed both directions, but DCUtR failed and Relay remained. Two bounded packet/log runs localize early failures before target LAN/TCP security, consistent with (but not proving) a timing-sensitive Linux conntrack mapping race; a separate post-handshake reset remains unexplained. NAT.7 must implement TCP candidate discovery and TCP Unified Genesis integration. Grand Challenge must validate TCP Hole Punching across NAT models and WAN, investigate both failure phases separately, and correlate per-flow conntrack with LAN/WAN socket tuples. See [`docs/reports/nat-4-tcp-hole-punching.md`](docs/reports/nat-4-tcp-hole-punching.md). Do not count earlier v3 TCP-only Direct or loopback DCUtR as NAT traversal. Custom Coordination candidate planning remains QUIC-only. |
| NAT.5 — HTTPS/WSS Relay | **Integrated in `main`; implemented / partially validated** | NAT.5.1 adds automatic Peer-ID-bound WSS certificates using the pinned libp2p TLS identity extension, bounded rotation, and optional WebPKI without DNS, external CA, manual provisioning, or new dependencies. Isolated Invite v4 WSS Relay passed both NAT↔NAT orientations. Forward WSS transport WAN passed; reverse WSS WAN was inconclusive; WAN WSS Relay and native Windows runtime remain open. WSS does not create reachability or endpoint discovery; it needs a reachable candidate from existing PRNL mechanisms. See the stage reports. |
| NAT.6.0 — Cold Genesis Root Cause Investigation | Research complete | In the approximate Level 2 Linux NAPT model, PRNL and raw UDP did not pass peer packets through to the LAN socket when one same-socket peer-destination mapping differed from the STUN-observer mapping. The bounded Pion ICE follow-up closed the capture gap: 2/3 fully evidenced runs selected a nominated srflx pair and exchanged payload both ways; 1/3 timed out. This is timing-sensitive lab evidence, not a performance rate or a real-NAT claim. No production defect was confirmed. See [`docs/reports/nat-6-0-cold-genesis-root-cause.md`](docs/reports/nat-6-0-cold-genesis-root-cause.md). |
| NAT.6.1 — Shared Socket Dispatcher | Integrated in `main` | One dispatcher owns reads from the shared UDP socket; PRNL STUN and ICE are logically demultiplexed without competing readers. Socket/network generation, cancellation, and bounded queues are preserved. |
| NAT.6.2 — ICE Connectivity Engine | Integrated in `main` | Pinned Pion ICE runs over the dispatcher with bounded checks and short-lived credentials. ICE checks remain path evidence, not PRNL identity authentication. Verified stable-mapping NAT↔NAT passed; approximate NAPT and deliberate mapping mismatch failed in documented lab cells. |
| NAT.6.3 — ICE-assisted QUIC Genesis | **Completed and integrated in `main` (`fe788f4`); stable EIM/APDF scope validated** | Independent ordinary-UDP checks validated the transparent test-only reference. Integrated ICE nominated with both controlling roles; four cold Invite v5 runs passed authenticated Direct QUIC on fixed/dynamic listeners in both directions, including path match, Invite proof, Control, Ping/Chat, and cleanup. NAT-PROB-009 remains specific to forced one-port Linux SNAT and is not generalized to EIM or real NATs. WAN and physical Windows runtime are **NOT RUN**; other NAT models remain unverified. See the stable-reference report.
| NAT.6.4 — Adaptive Mapping, Candidate Discovery & Coordinator-Assisted Direct | **Research complete; lab tooling implemented; Core validation partial; no production change** | Packet-validated transparent mapping/filtering profiles now cover EIM/ADM/APDM × EIF/ADF/APDF. Stable EIM/APDF v4/v5 Direct controls pass both directions. Heterogeneous EIM/EIF ↔ APDM/APDF timed out both directions with and without an authenticated coordinator; with coordinator, grant authorization/receipt and bounded checks were confirmed, but peer mapping changed and APDF filtered the candidate path. Stable Direct survived coordinator removal; warm Recovery without it passed at ~10.0s. Coordinator grants do not exchange candidates or repair mappings. Relay remained a separate fallback. See [`reports/nat-6-4-adaptive-mapping.md`](docs/reports/nat-6-4-adaptive-mapping.md) and [`NAT_PROBLEM_KNOWLEDGE_BASE.md`](NAT_PROBLEM_KNOWLEDGE_BASE.md#nat-prob-010--coordinator-grant-does-not-repair-a-heterogeneous-peer-mapping-mismatch). No production defect confirmed; no WAN or Windows runtime claim. |
| NAT.6.5 — Independent WebRTC Transport | Conditional; requires research evidence | Consider only if prior NAT.6 evidence establishes a distinct need and a secure, cross-platform integration path. Do not make TURN, Relay, VPS, or external centralized services mandatory. |
| NAT.6.6 — Integration, NAT↔NAT and WAN Validation | Planned; not started | Validate against matched lab baselines and separately approved current↔current WAN scenarios; verify authentication, Invite proof, Direct/Relay classification, deadlines, resource limits, and preserved connectivity. |
| NAT.7 — Unified Genesis | Planned, not started | Unify candidate discovery/checking across existing and future transports, including NAT.4 TCP candidate discovery, without replacing established Direct/Relay/Recovery paths. Include consented, capability-detected PCP only if separately scoped. |
| NAT.7.2 — Unified Invite: Protocol Redesign & Compaction | Planned, not started | Research and later design a compact Unified Invite without losing information. Cover symmetric Genesis lifecycle, candidate freshness, readiness agreement, delayed signaling, distributed/peer-assisted introduction, and interaction across existing/future transports. NAT.6.4 found that a coordinator grant authorizes bounded checks but does not convey fresh peer-specific mappings; address this signaling/lifecycle boundary without treating candidates as proof of reachability. No redesign is authorized here. |
| NAT.8.1 — Connectivity Diagnostics & Metrics Export | Planned, not started | Bounded, privacy-reviewed local diagnostic export. |
| NAT.8.2 — Grand Challenge | Mandatory future gate | Include the NAT.2 Ubuntu → R2 Arch failed Direct-only cell, legacy R2 responder-state race, failed NAT.3 v3 directions, an independent WAN coordinator/Relay point for v4, alternate-coordinator Recovery, in-flight grant cancellation, matched topology/version comparisons, and real NAT↔NAT TCP DCUtR through Relay with UDP unavailable between target peers. Do not alter Freeze R2 to manufacture a pass. |
| NAT.8.3 — Limited fixes and final WAN validation | Planned, gated | Requires separate authorization and finite consented tests. |
| NAT.8.4 — Connectivity Core Freeze R3 | Planned, gated | Requires local, platform, compatibility, and separately approved field gates. |

LAB.4–LAB.7 remain future laboratory work. Follow the detailed [LAB roadmap](docs/roadmap.md); no unsupported model should be reported as verified. Field trials involving other people remain after Freeze R3 and require separate approval.

NAT.6 design constraints: one controlled dispatcher owns reads from the shared UDP socket; PRNL STUN and ICE must not use competing readers. Preserve libp2p authentication, Invite proof, consent, freshness, deadlines, and security policy. Measure stable and changing mappings as separate conditions; do not claim ICE universally fixes mapping mismatch. Do not require TURN, Relay, a VPS, or an external centralized service for ordinary peer connectivity.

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

Roadmap entries are not implementation authorization. NAT.3–NAT.6.3 are integrated. NAT.4 TCP DCUtR Direct upgrade and NAT.5 WAN WSS Relay remain unconfirmed. NAT.6.3 stable EIM/APDF scope is complete. NAT-PROB-009 remains specific to forced one-port source-preserving Linux SNAT; its exact kernel confirm/drop event is unknown and it does not characterize real NATs. NAT.6.4 lab investigation is complete with no production strategy change; its transparent mappings are not physical-NAT evidence. WAN and physical Windows runtime for NAT.6.4 are **NOT RUN**. NAT.6.5–NAT.6.6 and NAT.7 remain unstarted. Data Plane branches and Freeze tags remain separate and preserved.
