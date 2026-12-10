# Connectivity and Product Roadmap

## Current baseline

Connectivity Core `main` includes Freeze R2, accepted connectivity research, NAT.1, LAB.1–LAB.3.3, NAT.2.1–NAT.2.5, and NAT.2 corrective changes. NAT.2 code checkpoint: `235e48ae091736a77d6748156c6f17803ef088c6`. At NAT.2 finalization the full local Go suite and full `go vet` passed on this unchanged code checkpoint, with no additional WAN/SSH/Relay validation in that finalization. NAT.3 has since completed its separately authorized, limited WAN matrix; see [`reports/nat-3-final-integration-wan-validation.md`](reports/nat-3-final-integration-wan-validation.md). Physical Windows runtime is `NOT RUN`. These engineering checkpoints are not public production releases.

The mixed-version Direct-only WAN matrix is **3/4**. Three cells passed expected Peer ID authentication, session proof, Direct QUIC, bidirectional Ping, and acknowledged Chat. NAT.2 Ubuntu Invite → Freeze R2 Arch did not establish an authenticated path after bounded direct attempts; IPv6 route unavailability and timeout were observed. Relay was disabled for that matched matrix, so this result is neither a complete connectivity-compatibility PASS nor proof of wire incompatibility. A separate repeated case exposed a legacy Freeze R2 responder status overwrite after a late retry despite successful signed proof. Both findings are mandatory NAT.8.2 inputs. Freeze R2 source, binary, and tags remain unchanged. Evidence and exact scope are in [`nat-2-wan-incident.md`](nat-2-wan-incident.md).

## Connectivity Core / NAT stages

| Stage | State | Accepted scope / remaining gate |
|---|---|---|
| Connectivity Core Freeze R2 | Integrated baseline | Architecture checkpoint, not a public release. Its tag and implementation remain frozen. |
| Advanced Adaptive NAT Traversal research (`14109fe`) | Complete research | No production implementation authorization by itself. |
| Alternative Connectivity research (`832bcc6`) | Complete research | No transport or relay implementation authorization by itself. |
| NAT.1 — Connectivity Evidence & Peer Intelligence | Integrated | Bounded peer/path evidence; no unverified candidate is treated as reachable. See [`nat-1-connectivity-evidence.md`](nat-1-connectivity-evidence.md). |
| LAB.1–LAB.3.3 | Integrated lab and evidence | Isolated virtual-network harness and Core experiments. LAB.3.3 did not reproduce the target asymmetric cold-genesis failure/success pair. Approximate and unsupported NAT models remain explicitly labeled. See [`lab-3-3-asymmetric-cold-genesis.md`](lab-3-3-asymmetric-cold-genesis.md). |
| NAT.2.1 — Adaptive Candidate Evaluation & Ranking | Integrated | Uses bounded authenticated peer-specific history. Warm Recovery coverage was subsequently addressed in the NAT.2.5 matrix. |
| NAT.2.2 — Adaptive Connection Scheduling | Integrated | Bounded cancellation/scheduling improvement, preserving libp2p scheduling and Relay fallback. A cancellation regression found during integration was fixed. |
| NAT.2.3 — Adaptive Connection Timing | Integrated | Monotonic deadline-bounded waits preserve time for Direct attempts and available Relay fallback. |
| NAT.2.4 — Adaptive Network & Transport Selection | Integrated | Invalidates stale interface-prefix information on network-generation changes; keeps native transport/address scheduling. |
| NAT.2.5 — Integration & Extended Laboratory Validation | Integrated | Matched warm Recovery and Relay fixture work; no timing gain is inferred from the small sample. Per-address dial order and several topology models remain unavailable. |
| NAT.2 WAN corrective checkpoint | Integrated | Fixed accepted v3 responder proof lifecycle, responder status mapping, and options-first CLI dispatch; established External STUN defaults and recorded mixed-version results. No auth, consent, freshness, or candidate validation bypass was added. |
| NAT.3 — Distributed Coordination & Peer-Assisted Genesis | Corrective checkpoint `7fe1cf5` published on feature branch; not merged | Current v4 Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair with authenticated target proof, Direct QUIC, Control, bidirectional Ping/Chat. No independent WAN coordinator/Relay endpoint was available, so coordinator failover WAN is NOT RUN. The confirmed v3 responder proof-state rewind is fixed and regression-tested; full Go suite, vet, and Windows cross-build passed. Mixed-version checks stopped per user instruction; prior partial results remain historical and are not a full compatibility pass. H in-flight grant cancellation, D stale-target v4, F mid-session coordinator loss, alternate-coordinator Recovery, and an independent WAN coordinator remain open. Approximate lab NAT is not physical-network evidence. Preserve v1/v2/v3 without downgrade, the three-attempt cap, existing Relay paths, and target proof. See [`nat-3-distributed-coordination-plan.md`](nat-3-distributed-coordination-plan.md) and [`reports/nat-3-final-integration-wan-validation.md`](reports/nat-3-final-integration-wan-validation.md). Adaptive resource checks use MemAvailable, swap and memory PSI without a fixed 1 GiB threshold. |
| NAT.4–NAT.7 | Planned; not started | Full ICE/local experiments, optional TCP relay proof, peer-assisted relay choice, and deployment-specific proxy/mapping ideas remain separately gated. No new transport is implied by this roadmap. |
| NAT.8.1 — Connectivity Diagnostics & Metrics Export | Planned; not started | Bounded, privacy-reviewed diagnostics. |
| NAT.8.2 — Grand Challenge | Mandatory future gate; not started | Include the NAT.2 Ubuntu → R2 Arch Direct-only failure, legacy R2 responder-state race, unsuccessful NAT.3 v3 directions, an independent WAN coordinator/Relay point for v4, alternate-coordinator Recovery, in-flight grant cancellation, and matched generation/version/topology analysis. Explain path failures without altering Freeze R2 or claiming the virtual model represents user hardware. |
| NAT.8.3 — Limited fixes and final WAN validation | Planned; separately authorized | Finite consented validation with standard user binaries. |
| NAT.8.4 — Connectivity Core Freeze R3 | Planned; separately gated | Requires local, platform, compatibility, and approved field gates. |

The default connectivity policy preserves existing Direct, Relay, DCUtR, Recovery, and entry-point behavior. Current External STUN defaults and privacy implications are documented in [`external-stun-providers-v0.5.13.4.2.md`](external-stun-providers-v0.5.13.4.2.md) and root [`AGENTS.md`](../AGENTS.md).

## Virtual laboratory roadmap

LAB.1–LAB.3.3 are integrated and complete as research checkpoints; this does not establish public-Internet performance or real-device NAT equivalence.

- **LAB.1:** isolated namespace/network infrastructure and task-owned lifecycle.
- **LAB.2:** kernel topology fixtures; supported packet assertions are distinguished from approximate models.
- **LAB.3:** production Automation CLI/IPC Core baseline; local STUN uses the real shared socket and packet-observed endpoints.
- **LAB.3.1:** independent packet-level mapping/filtering, lifetime, allocation, and hairpin tests.
- **LAB.3.2:** local-only Core/STUN integration, three-Core fixtures, and Relay/DCUtR observations.
- **LAB.3.3:** heterogeneous cold-genesis search. No artificial Peer-ID block was used; the requested directional asymmetry was not reproduced.
- **LAB.4:** consider packet-policy fixtures for asymmetric paths, UDP unavailable, kernel hairpin, and shared CGNAT only where the backend can verify them independently.
- **LAB.5:** isolate peer-assisted-only introduction and DCUtR outcomes.
- **LAB.6:** repeated attributable Core comparisons against identical packet-verified topologies.
- **LAB.7:** deterministic regression corpus and machine-readable scenario explorer; no automatic policy optimizer.

The current lab CLI documents each scenario's support status. Do not call an approximate model exact or reinterpret setup/resource failure as a network failure. All later LAB work requires its own scope.

## Product roadmap through v1.0

Data Plane v0.6.1–v0.6.3 checkpoints remain on separate preserved branches and are not integrated into `main`.

- **v0.6 — Multi-Transport & Xray:** separately review transport negotiation, service consent, credentials, admission, resource bounds, and lifecycle before implementation.
- **v0.7 — Multi-Hop Routing & Exit Nodes:** explicit voluntary transit/egress with per-peer authorization and bounded admission.
- **v0.7.1 — Traffic Aggregation & Multiplexing:** research only after session ownership, isolation, and fairness are defined.
- **v0.8 — Resource Accessibility Cache:** local expiring resource reachability state, separate from peer and route records.
- **v0.9 — Distributed Load Balancing:** bounded path quality, admission, and fair sharing.
- **v0.10 — System VPN:** platform-specific integration after Data Plane stability and consent review.
- **v0.11 — Desktop GUI.**
- **v0.12 — Android.**
- **v1.0 — Production release:** define and pass security, backward-compatibility, platform, operational, and approved field gates first. No release date or production claim is implied.

Roadmap entries do not authorize work. NAT.3 is active under its explicit authorization; NAT.4 and Data Plane remain future work, and NAT.8 gates remain separate, with NAT.8.2 items carried forward.
