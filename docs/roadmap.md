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
| NAT.3 — Distributed Coordination & Peer-Assisted Genesis | Completed and integrated in main (`147f161`, integration docs `f0490fe`) | See the [canonical validation report](reports/nat-3-final-integration-wan-validation.md). Independent coordinator WAN, alternate-coordinator Recovery and in-flight cancellation remain Grand Challenge items. |
| NAT.4 — TCP Hole Punching | **Implemented / partially validated** on feature branch; not a full pass | Dual-transport WAN v4, authentication/proof, bidirectional Control/Ping/Chat, Recovery, and QUIC passed. TCP-only cold NAT v4 has no eligible endpoint evidence and correctly produced zero candidates/attempts. Isolated v4 TCP Relay passed both directions, but DCUtR failed and Relay remained. Two bounded v4 packet/log runs localize the early failure before target LAN/TCP security, consistent with (but not proving) a Linux conntrack mapping race; a separate post-handshake reset remains unexplained. NAT.7 must add TCP candidate discovery and integrate TCP into Unified Genesis. Grand Challenge must validate TCP Hole Punching across NAT models and WAN, investigate pre-handshake rejection separately from post-handshake reset, and capture per-flow conntrack plus LAN/WAN socket tuples. No production defect is confirmed. See [`reports/nat-4-tcp-hole-punching.md`](reports/nat-4-tcp-hole-punching.md).
| NAT.5–NAT.7 | Planned; not started | Further traversal strategies remain separately gated. |
| NAT.8.1 — Connectivity Diagnostics & Metrics Export | Planned; not started | Bounded, privacy-reviewed diagnostics. |
| NAT.8.2 — Grand Challenge | Mandatory future gate; not started | Include the NAT.2 Ubuntu → R2 Arch Direct-only failure, legacy R2 responder-state race, unsuccessful NAT.3 v3 directions, an independent WAN coordinator/Relay point for v4, alternate-coordinator Recovery, in-flight grant cancellation, matched generation/version/topology analysis, and real NAT↔NAT TCP DCUtR through Relay with UDP unavailable between target peers. Explain path failures without altering Freeze R2 or claiming the virtual model represents user hardware. |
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

Roadmap entries do not authorize work. NAT.3 is completed and integrated; NAT.4 is implemented and partially validated on its feature branch, with TCP DCUtR not passing; NAT.5 and Data Plane have not started. NAT.8 gates remain separate, with NAT.8.2 items carried forward.
