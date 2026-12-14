# PRNL Connect — Project Context

**Context checkpoint date:** 2026-12-13 (America/Mexico_City)
**Canonical branch:** `main`
**Connectivity Core implementation baseline:** `87be51a4cff8d8012d87912fc21c854a6dbedf41`
**State:** NAT.2 through NAT.6.6 and the Research-to-Production Integration Gate are integrated in `main` at the LAB.4 base `e66c4e94359a4193fa1ff8df10df6ec7594523f6`. Tested production source in main remains `e3cbc1d5d723318a967b40157a30b9564da086a4`; e3 standard-binary WAN passed Invite v6 in both Arch↔Ubuntu directions with authenticated Direct QUIC, proof, Control, bidirectional Ping/Chat, delayed Accept, and one Recovery check. This was NAT↔Public; ICE and predictors did not activate. NAT.6.6's targeted standard-binary isolated pair confirmed A→B Relay→Direct TCP/DCUtR and B→A Relay fallback after DCUtR failure on an approximate Linux conntrack model. Details and limits are in the NAT.6.6 report. NAT.4 TCP upgrade is partially confirmed only for that lab direction; no universal NAT claim. NAT.5 WSS Relay, NAT.6.5 WebRTC and physical Windows limitations remain as documented. LAB.4 is integrated in `main` at this baseline; LAB.5 is complete with detailed evidence in its stage report. The separate unmerged NAT.7 feature branch at source checkpoint `56984d9b4d5e29c2434bc84f7f87bd3b570d87b7` is **IMPLEMENTED / PARTIALLY VALIDATED WITH KNOWN LIMITATIONS**, and its full Go suite, vet, targeted Race, Linux production build, Windows amd64 cross-build, and Graphify freshness have passed without production-source changes. Native WebRTC Direct WAN passed Arch→Pornaul in one orientation; an active hairpin probe remained `UNKNOWN`; authenticated Core attribution of the N+1→EVM transition was not run because the available fixture cannot supply deterministic production-shaped observations without an out-of-scope injection path. Its kernel-NAPT timeout is unattributed evidence for LAB.6/LAB.7. See the NAT.7 report and evidence ledger for exact boundaries. This branch remains unmerged.

This file is the canonical architecture and decision context. [`HANDOFF.md`](HANDOFF.md) contains only the current working state. Detailed test evidence remains in the linked stage reports; where a summary and a report differ in scope or certainty, the report's explicit evidence boundary governs.

Before opening a new Connectivity, NAT, or Data Plane stage, also review the permanent [Regression Knowledge Base](docs/REGRESSION_KNOWLEDGE_BASE.md). It records established failure causes and preservation invariants that HANDOFF does not attempt to retain.

## 1. Product and architecture

PRNL Connect is a cross-platform peer connectivity application built around a single libp2p Host and persistent identity per profile. `internal/node` owns network lifecycle and policy; CLI/Automation, profile-local IPC, and TUI share that Core. Linux and Windows are equal targets. The Connectivity Core currently supplies authenticated peer connectivity, Control, Ping, Chat, discovery, candidate coordination, Recovery, Circuit Relay v2, DCUtR, and signed Interactive Invite flows. It does not include an integrated user Data Plane.

Keep these state domains distinct:

- Persistent Peer Registry hints and history.
- Current authenticated libp2p connections / live Neighbor state.
- Unverified route and endpoint candidates.
- Local reachability, mapping, and external STUN observations.
- Future resource reachability and service authorization.

An observation, route claim, Invite candidate, role, or advertised capability does not prove reachability, authenticate a peer, grant consent, or authorize transit. A successful authenticated connection to the expected full Peer ID establishes a live path. Preserve bounded TTLs, provenance, freshness, cancellation, network/socket generations, monotonic deadlines, authentication, explicit consent, and resource admission.

### Zero-configuration decentralized P2P invariant

The primary connectivity target is two ordinary peers behind NAT, potentially CGNAT, with no required public IP/listener, domain, purchased TLS certificate, VPS, manual firewall/router change, centralized signaling server, or TURN/Relay service. Signed Invite/Accept, approved on-demand STUN, and temporary automatic port mapping are allowed; a temporary third PRNL peer is optional assistance, never a mandatory service. Evaluate peer-only Direct, coordinator-assisted signaling followed by Direct, persistence after coordinator disconnect, and final Relay as separate outcomes. Public-listener tests are controls only and do not prove private-to-private traversal. WebRTC and other transports must be additive and must not redefine these product requirements. NAT.6.5 test-only evidence is recorded in [`docs/reports/nat-6-5-independent-webrtc.md`](docs/reports/nat-6-5-independent-webrtc.md).

Reuse the existing Host, DHT, Recovery worker, Control protocol, libp2p address/transport scheduler, Coordination, Relay, and DCUtR tracer. Do not create a parallel Host or worker. Preserve existing Direct, Relay, Recovery, and entry-point paths when adding behavior. Lab-only APIs remain compile-time isolated in `pornaul-lab`; standard `pornaul` must not activate them through flags, environment, or configuration.

## 2. Key decision history

### Connectivity Core Freeze R2

- Connectivity Core R2 code checkpoint: `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4`; integrated baseline recorded in `main` as `8780d59f8cd737da7152307c0e711894f0b6b827`.
- Genesis and Endpoint Reuse fixes: asymmetric Genesis checkpoint `dd60308f0035a68c5185ffcb468b6b026e66a644`; peer-assisted Genesis / Endpoint Reuse checkpoint `85877904a878b437c2fe49211125e32981b7c21`.
- `connectivity-core-freeze-r2` identifies the accepted code checkpoint. The earlier `connectivity-core-freeze` tag is historical. Both tag refs must remain unchanged unless separately authorized.
- Freeze R2 is a stable comparison target, not a public release. Physical Windows validation and broad WAN/NAT generality remain separate questions.

### Adaptive NAT research

- Advanced Adaptive NAT Traversal research: `14109fe4afa9d63b010c49689547f66dfa63157c`.
- Alternative Connectivity and Transport research: `832bcc6` (full revision remains available on its preserved research ref).
- These were research checkpoints, not production implementation authorization. Their reports compare candidate mechanisms and preserve existing Core ownership/security boundaries.

### NAT.1 — Connectivity Evidence & Peer Intelligence

- Checkpoint `c05db9ef01b61d85aad0687b2f5cc3bf8e66a279` introduced bounded peer-specific path evidence by target Peer ID, transport/family, endpoint provenance, network/socket generation, authenticated success/failure, and freshness.
- Existing Registry, Recovery, and candidate state were reused. Third-party observations remain different from target-observed facts and authenticated connections. No global NAT class is inferred from one result.
- TCP/WebSocket adapters are only architectural extension points; these transports were not added by NAT.1.

### LAB.1–LAB.3.3

- LAB.1–LAB.3 base checkpoint `a7f495c430cf66602fa6f1975564bfbe3d652532`; LAB.3.1 `da3de67b57dc86025495cb2ac6c3e7462cb62659`; LAB.3.2 `238c880bce3b58ba4b2a579754141090f7dea567`; LAB.3.3 `c3c5b68d335b49dd0d72475b28366f6ac948bc03`.
- The lab uses isolated namespaces and a compile-isolated `pornaul-lab`; packet emulator checks are not automatically Core connectivity evidence. Exact/verified/approximate/unsupported model labels must be retained.
- LAB.3.3 searched heterogeneous NAT depth and one-sided static forwarding for a natural A→B failure / authenticated Direct B→A success. It did not reproduce the target asymmetry. The virtual results do not identify the NAT behavior of real users' devices.
- LAB.3.2 coordinator/Relay fixture was previously successful but later fixture behavior was variable. Do not label unrelated fixture variation as a NAT regression without evidence.

### NAT.2.1–NAT.2.5

- NAT.2.1 candidate ranking: `5a7b9c12e7b7decc753920e3ed123267cca8425d`. It reuses fresh authenticated peer-specific history; cold-state tests alone do not prove warm Recovery ranking.
- NAT.2.2 scheduling: `c5d82088a57ec6cb32c21400ace2e8720addc486`. It avoids redundant work while preserving native libp2p scheduling and bounded attempts. A later integration review found cancellation could happen on a low-level connection notification before Identify; the fix restricts early cancellation to direct Interactive Invite attempts and preserves Relay/Recovery scheduling.
- NAT.2.3 timing: `088723a3f56708a3aad3e4987ff3c8f1cebe56f9`. Waits are monotonic and bounded by remaining session time; no general timing gain was established.
- NAT.2.4 path selection: `273f10cb57c7f50f87a0172a830444c26bc5db3c`. It invalidates stale interface-prefix state at network-generation changes and retains libp2p transport ranking. No new transports or per-interface source binding were added.
- NAT.2.5 integration: `af998a3ae746a52455383b0145fa5f21176b4b2f`; WAN preparation child `ea903f5c788b52912702a579841cb510c3ba1bca`. It added compile-isolated lab tracing and validated warm Recovery/Relay preservation within the available fixtures. A one-run timing difference is not a performance result; unsupported topologies remain so.
- Corrective code `235e48ae091736a77d6748156c6f17803ef088c6` includes minimal fixes for accepted v3 responder proof lifecycle, accepted-state reporting, and CLI options-first dispatch. Regression tests cover reproduced defects. No authentication, consent, candidate-validation, freshness, or resource limit was relaxed.
- External STUN policy: internal PRNL STUN stays Auto; standard user builds enable bounded, demand-triggered External STUN Auto fallback. Probing stops when sufficient internal observations exist. Users can disable it. Russian providers require explicit opt-in. External STUN exposes the requesting public IP/UDP endpoint and timing to the provider; Binding requests do not contain Peer ID or PRNL payload. A mapped address remains an unverified observation.

## 3. NAT.2 WAN evidence and compatibility disposition

The WAN matrix used authorized Arch Mexico and Pornaul Ubuntu test instances and matched Direct-only conditions. The result is **3/4**, not a full PASS:

| Software placement / Invite direction | Outcome |
|---|---|
| NAT.2 Arch → Freeze R2 Ubuntu | Authenticated Direct QUIC, proof, bidirectional Ping and acknowledged Chat passed. A late Freeze R2 retry overwrote the responder status after valid proof. |
| Freeze R2 Ubuntu → NAT.2 Arch | Authenticated Direct QUIC, proof, bidirectional Ping and acknowledged Chat passed. |
| Freeze R2 Arch → NAT.2 Ubuntu | Authenticated Direct QUIC, proof, bidirectional Ping and acknowledged Chat passed; a repeat also passed. |
| NAT.2 Ubuntu → Freeze R2 Arch | Direct attempts ended without authenticated connection or proof; Ubuntu reported unavailable IPv6 route and R2 timed out. Ping/Chat were skipped. |

Relay was disabled in this matched comparison. Therefore the fourth row does not prove wire-protocol incompatibility and the matrix does not prove all-path backward compatibility. The user explicitly accepts deferring this open gate to NAT.8.2 Grand Challenge. NAT.8.2 must also include the observed legacy Freeze R2 responder-state overwrite after late retry. Freeze R2 source/binary/tag were not modified, and the unrelated remote R2 process was not touched. No additional WAN, Relay, or NAT work was run during final integration.

Other incident findings:

- An accepted v3 responder whose Invite had no usable candidates was prematurely set terminal and could reject later signed proof on an authenticated connection. The same legacy behavior was present before NAT.2 and in Freeze R2. The corrective Core now waits on the responder path without relaxing proof validation.
- The responder consent status mapper mislabeled an accepted responder waiting for the initiator; CLI output was corrected without changing consent state.
- The Automation CLI failed to dispatch supported global options placed before the command; options-first dispatch is fixed and regression-tested.
- The original Ping/Registry discrepancy was not confirmed: full Peer IDs and the complete event timeline were unavailable. Do not infer a duplicate full-ID record from abbreviated UI suffixes.
- Terminal v3 sessions use bounded retention; the original session disappearance could not be attributed without timestamps.

Full evidence, exact hashes, limitations, and historic test runs are in [`docs/nat-2-wan-incident.md`](docs/nat-2-wan-incident.md). The separate final code validation is recorded below.

## 4. Final local validation and platform limits

On exact production source checkpoint `235e48ae091736a77d6748156c6f17803ef088c6`:

```text
GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go test -p 1 ./... -count=1  PASS
GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go vet -p 1 ./...       PASS
```

Both commands completed under the repository resource policy using existing persistent Go caches. Windows amd64 cross-build was previously verified for the same code checkpoint; cross-compilation is not physical Windows runtime evidence. Physical Windows runtime: `NOT RUN`. This final integration did not repeat WAN or laboratory runs because the tested Go tree was unchanged; the integration validation scope is documented in the incident and handoff.

## 5. Integrated and preserved refs

The corrective branch was integrated into `main` by fast-forward from `8780d59f8cd737da7152307c0e711894f0b6b827`. Its ancestry includes the checkpoints above, including research refs `14109fe` and `832bcc6`. The exact final `main` tip is the documentation checkpoint containing this file; query it with `git rev-parse main` rather than duplicating a self-referential SHA here. The ordinary push and remote equality are recorded in the completion report.

Data Plane branches remain separate, unrebased, and unintegrated:

| Checkpoint | Preserved branch | SHA |
|---|---|---|
| v0.6.1 | `data-plane-v0.6.1-research` | `5b0a219971d4719c217e8dcc8800c9dac8b7a875` |
| v0.6.2 | `feature/v0.6.2-modular-dataplane-xray-poc` | `d0fc766a04cdf4eb2ba347dbc1d3d9dc06719d6a` |
| v0.6.3 | `feature/v0.6.3-symmetric-xray-runtime` | `79c2159ce614a531a67c606a310d3f7f9db41082` |

The research ref `research/advanced-adaptive-nat-traversal` remains preserved at its existing checkpoint and is not a Data Plane integration. NAT stage branches/commits remain in local history even if their redundant clean worktrees are removed.

## 6. Open questions and next gates

### Mandatory NAT.8.2 Grand Challenge

- Repeat the NAT.2 Ubuntu Invite → Freeze R2 Arch case under the accepted matched conditions, preserving the observed Direct-only result category and separately testing any approved alternative path.
- Reproduce and explain the late-retry legacy Freeze R2 responder-state overwrite. Keep Freeze R2 immutable; compare evidence and current Core behavior without patching the old tag.
- Record exact full Peer IDs, connection direction, transport, proof state, Ping/Chat, attempt reasons, candidate freshness, and endpoint/path evidence with secrets and identifiers sanitized in exported artifacts.
- Compare stable generations under identical topologies and label PASS/FAIL/TIMEOUT/INCONCLUSIVE/UNSUPPORTED/NOT_RUN correctly. Do not treat setup/resource failure as network failure or infer real-hardware NAT behavior from an approximate virtual model.
- Preserve consent, auth, candidate validation, privacy, rate, deadline, and resource limits.

### NAT.3 — Distributed Coordination & Peer-Assisted Genesis

The architecture and Unpinned-only handshake are approved. `invite v4` creates a real v4 Invite; `connect <URL>` auto-detects Invite/Accept and runs the same consent-reviewed lifecycle through TUI or Automation CLI/IPC. Recipient identity comes from the v4 signed Accept and explicit inviter confirmation, then is bound into a coordinator grant signed by C. Invite possession alone only permits a bounded pending request; C does not disclose target candidates or coordinate before A's signed authorization. Grants are volatile, monotonic, single-use, and invalid after coordinator restart. Direct or existing Relay may reach C; target connectivity is classified separately and requires A-B proof. V1/v2/v3 remain unchanged and no automatic downgrade occurs. Pinned Invites are excluded from NAT.3 CLI/TUI/tests. See [`docs/nat-3-distributed-coordination-plan.md`](docs/nat-3-distributed-coordination-plan.md). The NAT.2 mixed-version 3/4 result and legacy Freeze R2 responder race remain assigned to NAT.8.2.

NAT.3 is completed and integrated in main at accepted checkpoint `147f161` followed by integration documentation `f0490fe`. The [canonical WAN/integration report](docs/reports/nat-3-final-integration-wan-validation.md) retains tested SHAs, results and Grand Challenge limitations. New stages use current-version testing by default; old checkpoints are diagnostic baselines, and broad mixed-version gates belong to separately scoped major compatibility validation. Permanent execution rules live in AGENTS; transient work state lives in HANDOFF.

### NAT.4 — TCP Hole Punching

Pinned go-libp2p v0.50.0 provides DCUtR TCP simultaneous-open and default TCP reuseport when supported; the normal PRNL Host uses the existing transport and lifecycle. The exact code checkpoint `431b870dc7481c9d4bcde7831d18db3ee0e4b46d` is published on the feature branch. WAN v4 over Direct QUIC, authentication/proof, Control, bidirectional Ping/Chat, and Recovery passed; reverse v4 passed warm on the same pair. TCP-only v4 in both directions had zero candidates and zero attempts because the cold NAT setup had no UDP/STUN observation, prior authenticated TCP Identify path, port mapping, or Relay reservation. This is an expected candidate-evidence limitation, not a failed TCP dial; TCP candidate discovery and Unified Genesis integration are NAT.7 work. The isolated v4 TCP Relay flow passed both Invite directions with proof, applications, and Relay preservation, but DCUtR did not establish authenticated Direct TCP. Two new v4 diagnostics show an early failure: target SYNs were reset at the receiving Linux NAT's WAN boundary before appearing on target LAN, with no SYN-ACK or security/mux negotiation. This is consistent with a timing-sensitive conntrack mapping race but does not prove the kernel decision. An earlier, distinct PRNL run reached SYN/SYN-ACK/ACK then reset; that later mode remains unexplained. Source inspection found no v4 session-finish `ClosePeer`; libp2p DCUtR contexts are host/service scoped, while the cause of an adjacent disconnect notification remains unavailable. A raw simultaneous-open probe passed in the approximate Linux conntrack NAPT model for its synchronized tuple only. No production defect was confirmed or changed. NAT.4 is **IMPLEMENTED / PARTIALLY VALIDATED**, not full pass. Grand Challenge retains cross-NAT/WAN TCP traversal, separate pre-handshake/post-handshake failure investigation, and per-flow conntrack plus LAN/WAN tuple correlation. PRNL custom direct Coordination planning remains QUIC-only. No parallel puncher or dependency was added. See `docs/reports/nat-4-tcp-hole-punching.md`.

### NAT.5 — HTTPS/WSS Relay

NAT.5 uses the pinned libp2p WebSocket transport, existing Host and Circuit Relay v2. NAT.5.1 adds automatic WSS TLS identity certificates signed through the pinned libp2p Peer-ID extension, synthetic DNS-independent SNI, exact expected-Peer-ID verification, bounded in-memory certificate rotation, and optional WebPKI mode. No new dependency, wire-schema change, CA, DNS, manual certificate, trust-store edit, or TLS fallback was added. Secure WSS listeners are in standard listener defaults; target paths remain Relay v2 rather than Direct. Invite v3 and target candidate validation are unchanged. The autonomous WSS Invite v4 NAT↔NAT lab passed both orientations with authentication, proof, Control, bidirectional Ping/Chat, packet evidence, and cleanup. Targeted tests cover identity rejection, tampering, parallel peers, resumption, rotation, and clock bounds. The public WAN results are **IMPLEMENTED / PARTIALLY VALIDATED**: forward WSS transport succeeded, reverse WSS WAN was inconclusive, and WAN WSS Relay plus physical Windows runtime remain open. WSS trust does not create reachability or discovery: an existing PRNL candidate and network-usable path remain necessary. NAT.5 is integrated at main `36fc4c86a0c72120f24dc3c19c10e31650b524f8`. See [`docs/reports/nat-5-https-wss-relay.md`](docs/reports/nat-5-https-wss-relay.md) and [`docs/reports/nat-5-direct-connectivity-benchmark.md`](docs/reports/nat-5-direct-connectivity-benchmark.md).

### NAT.6.0 — Cold Genesis root-cause findings

The Level 2 cold NAT↔NAT Direct timeout was localized in the approximate Linux nftables/conntrack lab to UDP mapping differences: in each clean Invite direction, one peer's STUN-observer mapping differed from its peer-destination mapping, and packets to the advertised candidate reached the virtual WAN edge but not the Core LAN socket. PRNL had fresh candidates and made bounded native QUIC dials; it failed before authenticated transport or v4 proof. Two raw UDP controls also timed out. Standalone Pion ICE v4.0.10 nominated and exchanged bidirectional payload in 2/3 fully evidenced fresh-state runs; one timed out before endpoint delivery. The successes retained observer ports in peer conntrack mappings, while the failed run mapped A's peer flow to another external port. Timing and conntrack behavior remain entangled; this is not a performance rate or real-NAT classification. See the NAT.6.0 report for full evidence and limits.

### NAT.6.2 — ICE Connectivity Engine

NAT.6.2 adapts pinned Pion ICE v4.0.10 to a generation-bound logical endpoint opened by the NAT.6.1 dispatcher on PRNL's existing shared QUIC UDP socket. The dispatcher is the only raw reader; quic-go/libp2p still demultiplex QUIC, while PRNL STUN and ICE use bounded logical queues. The test-only controller exchanged short-lived credentials and candidates between two real `Node` Hosts without production Invite signaling. Public↔NAT passed with both placements and both controlling-role assignments. NAT↔NAT passed with source-port-preserving mappings and failed on approximate default NAPT and the deliberate candidate-to-peer mapping mismatch. Results qualitatively agree with standalone Pion but are not timing-identical. Strict filtering and exact physical NAT behavior are unverified. These are ICE path results only, not authentication, Invite proof, or application results. Full suite, vet, targeted Race, and Linux/Windows cross-builds passed at the integrated checkpoint; physical Windows runtime and WAN were not run. See [`docs/reports/nat-6-2-ice-connectivity-engine.md`](docs/reports/nat-6-2-ice-connectivity-engine.md).

### NAT.6.3 — ICE-assisted QUIC Genesis

Invite v5 is an explicit signed extension that wraps unchanged v4 Invite/Accept messages. It binds ephemeral ICE credentials/candidates to the exact session and signed identities, applies bounded TTL and candidate policy, and preserves the existing identity confirmation and consent flow. The Pion engine uses NAT.6.1's sole dispatcher over the existing shared QUIC socket. A nominated candidate triggers force-Direct QUIC to the exact endpoint; session success still requires expected Peer ID authentication and the existing v4 proof. ICE failure preserves the ordinary v4 Direct/Coordination/Relay worker.

The stable EIM reference-model gate passed and NAT.6.3 is integrated in `main` at `fe788f48dd2dcf11478a136578bef037e8f1d365`. A separate transparent test-only IPv4/UDP user-space reference implements EIM with APDF and non-port-preserving external allocation. Ordinary UDP independently validated mapping reuse across destinations, simultaneous/A-first/B-first sequences, unsolicited filtering, allowed return delivery, and no forced reciprocal single-port collision. The integrated ICE engine nominated in both controlling-role placements. Four cold full-Core Invite v5 NAT↔NAT runs then passed on fixed and dynamic local listeners, both Invite directions: ICE nomination, nominated-to-shared-socket QUIC path match, authenticated Direct QUIC, target session proof, Control, bidirectional Ping/Chat, and cleanup. Exact seeds, source/binary identity, setup corrections, and limits are in [`docs/reports/nat-6-3-stable-eim-reference.md`](docs/reports/nat-6-3-stable-eim-reference.md).

The Linux reciprocal tuple collision reproducer NAT-PROB-009 remains unchanged and separate: it demonstrates prior-inbound dependence only under forced one-port source-preserving SNAT. It is not an EIM property and does not identify behavior of real NAT hardware. NAT.6.3 is complete within its agreed stable EIM/APDF scope; endpoint-dependent/changing mappings, broader filtering policies, WAN, physical Windows runtime, and real-network generality are not validated. No production defect or production Go change was made in the stable-reference correction. Historical default-kernel NAPT failures remain outcomes of those prior approximate fixtures, not failures of the corrected EIM/APDF reference.

### NAT.6.4 — Adaptive Mapping & Coordinator-Assisted Direct

NAT.6.4 is integrated and closed as **IMPLEMENTED / PARTIALLY VALIDATED**. It adds test-only transparent UDP NAT profiles with independently selected EIM/ADM/APDM mappings and EIF/ADF/APDF filtering, bounded port allocation, expiry, and packet-level calibration. Production connectivity policy, Go code, and dependencies did not change. Selected EIM↔ADM and ADM↔ADM Invite v5 cold Direct controls passed both orientations with peer-IP observer placement. Independent-observer attempts timed out despite observer-facing candidates; no-observer sessions had zero candidates and zero attempts. A supported PCP fixture produced authenticated Core Direct using lease-bound candidates, but its NAT model was approximate and one WAN-side capture was empty. A 500 ms mapping lifetime with delayed Accept timed out, but exact peer-flow attribution is inconclusive. Coordination v2 grants authorize/wake bounded checks against signed target candidates; they do not repair destination-dependent mappings or prove target success. On stable EIM/APDF, Direct survived coordinator removal and warm Recovery succeeded without it. WAN, physical Windows runtime, and exact real-router behavior are not validated. See [`docs/reports/nat-6-4-adaptive-mapping.md`](docs/reports/nat-6-4-adaptive-mapping.md) and [`docs/NAT_PROBLEM_KNOWLEDGE_BASE.md`](docs/NAT_PROBLEM_KNOWLEDGE_BASE.md).

### NAT.6.4.1 — Predictive & Probabilistic NAT Traversal (historical stage closure; partially validated)

The original NAT.6.4.1 checkpoint closed **IMPLEMENTED / PARTIALLY VALIDATED**. Its stage evidence remains historical, with two corrections: PSM's old 8/20 and Core timeout used a faulty test formula and are invalidated; subsequent Integration Gate work moved signed v6 with bounded N+1/EVM into standard builds. The corrected PSM packet result is 1/20; corrected PSM Core is setup NOT RUN. The Integration Gate report gives current standard-binary outcomes and method dispositions.

`NATBehaviorProfile` records bounded local-port/mapped-port comparisons only as low-confidence passive evidence. Allocator class/rate and unseen peer mappings remain `UNKNOWN` unless attributable observations exist. A local observer reports only its tested path; sparse STUN/Identify observations cannot reconstruct hidden allocation history or prove a mapping toward another destination. Preserve candidate provenance, freshness, socket/network-generation binding, bounded attempts, authentication, and Invite proof. Future NAT Inspector output should distinguish measured tuples from unknown behavior. See [`docs/reports/nat-6-4-1-predictive-probabilistic.md`](docs/reports/nat-6-4-1-predictive-probabilistic.md), NAT-PROB-016/017, and the [NAT Problem Knowledge Base](docs/NAT_PROBLEM_KNOWLEDGE_BASE.md).

LAB.5 is complete: corrected PSM comparison, variable-increment phase controls, emulator self-hairpin boundary, and a test-only temporary-peer WebRTC signaling fixture using production-format Invite v6/Accept v6 are recorded in [`docs/reports/lab-5-research-strategy-exploration.md`](docs/reports/lab-5-research-strategy-exploration.md). The WebRTC fixture is not production signaling or Core connectivity; candidate freshness/predictor execution remains untested there. NAT.7.1 must not reimplement the production v6, N+1/EVM portfolio, or existing transport/Recovery paths; it owns additional validated strategies and interactions. NAT.7.2 must account for current signed v6 semantics and still design candidate revisions/readiness and compaction. NAT.8.1 retains independent mapping/filtering discovery with confidence, freshness, and `UNKNOWN` when evidence is insufficient. Grand Challenge comparisons must use matched baselines and keep tuple prediction separate from authenticated Direct. See [`docs/roadmap.md`](docs/roadmap.md).

### Research-to-Production Integration Gate (merged in main; validated production SHA e3)

The Integration Gate is integrated in `main` at documentation/closure checkpoint `d06990dd87dedeb5e81527bc4a9fd475b0b3bcb6`; its tested production source and WAN binary are checkpoint `e3cbc1d5d723318a967b40157a30b9564da086a4`. The standard signed Invite v6 and bounded N+1/EVM portfolio remain the current user lifecycle: bare `invite` / `invite create` create v6, while explicit legacy and protocol-specific commands remain. Four selected standard-binary lab runs passed authenticated Direct in both Invite orientations on one one-sided synthetic APDM/EIM profile; matched v5 controls timed out there. The final exact-SHA WAN run passed both Invite orientations with expected-peer authentication, session proof, Direct QUIC, Control, bidirectional Ping/Chat, and one controlled Recovery. Delayed Accept after ICE credential expiry was imported after 201.7 seconds while the parent Invite remained valid; the previously observed false transcript/replay rejection did not recur. This was NAT↔Public: Core classified endpoints public, automatic port mappings were active, ICE did not nominate, mapping/allocator behavior remained unknown, and `prediction_eligible=false`; no N+1/EVM WAN activation or predictive NAT↔NAT claim is made. The earlier `cf99…` failure remains a historical regression record.

The full Go suite, vet, targeted Race, and standard Linux/Windows cross-build passed on fully validated production-source checkpoint `a66f314…`; Go source, `go.mod`, and `go.sum` are unchanged through tested build SHA `e3cbc1d…`. Exact local and native Ubuntu binary hashes, embedded revision/clean metadata and CLI evidence are in [`docs/reports/research-to-production-integration.md`](docs/reports/research-to-production-integration.md). Physical Windows runtime remains NOT RUN. PSM is corrected to 1/20 packet and Core setup NOT RUN; variable/adaptive models and multi-candidate union remain inactive. WebRTC remains test-only; resolving its integration blocker is mandatory within existing NAT.7.1 and LAB.6/LAB.7 work before Freeze R3, conditional on technical feasibility and authenticated incremental benefit. The Integration Gate is integrated in main; NAT.6.6 is the current separate feature worktree. The new targeted lab pair and exact test selection are recorded in its report. This paragraph records the historical Integration Gate/main baseline at e3; the later unmerged NAT.7 feature delta is summarized below and in [`docs/reports/nat-7-unified-connectivity-cascade.md`](docs/reports/nat-7-unified-connectivity-cascade.md).

### Adaptive Connectivity Cascade and Self-Discovery — completed NAT.7 feature checkpoint

The `main` baseline remains `e66c4e9`; the separate `feature/nat-7-unified-connectivity-cascade` checkpoint `56984d9` has passed its final implementation gates and remains unmerged. It adds the production v6.1 predictive registry and signed profile, the shared Genesis/Recovery planner, native libp2p WebRTC Direct through the existing Host, and active bounded hairpin Self-Discovery. The registry contains N+1, EVM, corrected PSM, variable increment, adaptive statistical, and combined consensus models. Only models with sufficient fresh attributable evidence emit a candidate; at most four unique predicted candidates share the existing session budget. A standard-build shared-socket ICE test confirms a silent N+1 candidate can be followed by EVM nomination in the same checklist and deadline. This is ICE candidate progression evidence, not authenticated NAT traversal or a cumulative success rate. Full Go suite, vet, targeted Race, Linux/Windows amd64 builds, and Graphify freshness passed without production source changes.

The planner orders only currently applicable stages and retains existing Direct, Relay, Recovery, authentication, proof, cancellation, and common budgets. LAB.6/LAB.7 remain measurement and regression-maintenance stages; they are not prerequisites for implementing these NAT.7 mechanisms. NAT.7.1 may add only separately justified improvements without reimplementing this portfolio or planner. NAT.7.2 retains signed revisions/readiness and compaction; NAT.8.1 owns the complete Inspector lifecycle.

The active hairpin check runs only when a fresh approved External STUN observation identifies the exact same shared UDP socket mapping. It is asynchronous, bounded to two nonce packets, and generation-bound. A returned packet can establish observed hairpin behavior for that path; timeout/loss remains `UNKNOWN`, and hairpin never proves external reachability. No real NAT hairpin result is claimed.

The NAT.7 branch registers pinned native libp2p WebRTC Direct in the standard Host and signs eligible v6.1 endpoint/certificate-hash candidates. An optional temporary PRNL peer supplies the existing bounded one-use Coordination v2 grant/wakeup; target authentication, Invite proof, application checks, and Recovery use the normal Core lifecycle. In loopback tests, the target-to-target WebRTC DataChannel remains live after coordinator shutdown. This adapted lifecycle uses v6.1 signed candidates plus grant/wakeup rather than Pion SDP forwarding: pinned WebRTC Direct infers its ICE-lite handshake from checks. Pion SDP forwarding remains a separate LAB.5 PoC. WebRTC candidates still require a policy-approved reachable listener; private-to-private NAT/WAN traversal and native Windows runtime remain unvalidated. This is an additive optional path, not a promise that every NAT pair connects without reachable candidates.

### NAT.6.5 — Practical WebRTC Validation (test-only POC / partially validated)

Research at base `4de1ba0` found that pinned go-libp2p v0.50.0 registers WebRTC Direct, which uses a separate exclusive UDP listener, an ICE-lite reachable endpoint and `/certhash`, then authenticates the expected Peer ID with Noise. PRNL does not currently advertise/validate WebRTC Direct candidates; Invite v5 ICE is bound to QUIC endpoints. The pinned Go transport does not implement libp2p's private-to-private WebRTC signaling, whose design exchanges SDP/trickle ICE over an authenticated Relay stream. A Linux-only test Pion DataChannel PoC passed selected isolated scenarios using signed PRNL Invite/Accept identity and existing session proof, but does not create a libp2p Host/Noise/Core application path. A protocol-selective lab run passed Pion DataChannel while dropping peer QUIC-like packets; matched standard Core v5 timed out, and TCP is unsupported by that UDP fixture. A valid one-sided APDM Pion rerun reached checks but did not nominate. Two standard Core v5 WAN Invite directions passed against the public Ubuntu research endpoint with Direct QUIC, initiator proof, and bidirectional Ping/Chat; this is NAT↔Public control, not private-to-private or WebRTC evidence. Third-peer signaling, mediator-disconnect persistence, Pion WAN, Recovery, and physical Windows runtime remain NOT RUN. No production code/default or dependency changed; NAT.6.5 remains **TEST-ONLY POC / PARTIALLY VALIDATED, production deferred**. See [`docs/reports/nat-6-5-independent-webrtc.md`](docs/reports/nat-6-5-independent-webrtc.md) and NAT-PROB-018.

### Later Connectivity and Lab work

- NAT.4 and NAT.5 are integrated and **IMPLEMENTED / PARTIALLY VALIDATED**. NAT.6.6 has one standard-binary isolated TCP/DCUtR success after Relay and one inverse failed upgrade with Relay preserved; broader TCP behavior remains model-limited. WAN WSS Relay remains unconfirmed. NAT.6.0–NAT.6.6 are integrated; NAT.6.5 was historically closed as a test-only Pion DataChannel POC. The current unmerged NAT.7 branch adds native libp2p WebRTC Direct through the standard Host, v6.1 signed endpoint/certificate-hash candidates, bounded Coordination v2 grant/wakeup, authenticated Core proof/app lifecycle, and Recovery. Its loopback evidence does not show real NAT/WAN traversal or incremental private-to-private utility. The LAB.5 offer/answer Pion signaling remains test-only; NAT.7 uses the native transport handshake. The Research-to-Production Integration Gate is integrated in `main` at `d06990dd87dedeb5e81527bc4a9fd475b0b3bcb6` (tested source `e3cbc1d5d723318a967b40157a30b9564da086a4`); final current-current WAN passed both Invite v6 orientations, including delayed Accept after ICE expiry, with authenticated Direct QUIC, proof, Control, bidirectional Ping/Chat, and one Recovery check. This was NAT↔Public, not predictive NAT↔NAT evidence, and predictors did not activate. PSM’s corrected packet result is 1/20; the prior 8/20 result is invalid. The local NAT.7 registry includes PSM, variable-increment, adaptive statistical, and combined consensus models with evidence-gated selection; their marginal authenticated-Core benefit is not measured. Physical Windows runtime is NOT RUN. NAT-PROB-009 remains the forced one-port Linux SNAT tuple-collision reproducer; NAT-PROB-010 is test-specific coordinator/mapping evidence, not a product regression. See the linked Integration Gate, NAT.6.x, and LAB.5 reports.
- NAT.8.1 is planned as NAT Inspector (`nat test`, `nat test full`, `nat status`, `nat export`, `nat cancel`) across TUI/Automation CLI/IPC, with bounded local history and sanitized export. NAT.8.2 must measure classification against known lab configurations and keep UNKNOWN/misclassification visible. NAT.8.3 limited fixes/WAN validation and NAT.8.4 Freeze R3 remain separately gated.
- LAB.4 evidence consolidation is integrated in `main` at this context baseline. LAB.5 is complete on the current feature branch; LAB.6–LAB.7 remain future research. LAB.5 evaluated corrected PSM, variable-increment controls, self-hairpin limits, and v6-bound test-only WebRTC signaling; see its report. The expanded Grand Challenge matrix includes hairpinning, external IP pools, expiry/rebinding, port/conntrack exhaustion, nested NAT/CGNAT approximations, MTU/fragmentation, concurrent traffic, network switching, asymmetry, and combined failures; unsupported packet/NAT models require independent backend verification.
- Backward Connectivity Compatibility remains a standing requirement. NAT.2's accepted 3/4 result is an explicitly tracked exception whose closure belongs to NAT.8.2.

### Product roadmap through v1.0

After the Integration Gate and LAB.5, NAT.7 is in progress on a separate unmerged feature branch with the production portfolio, shared planner, active hairpin check, and native Host WebRTC Direct implemented and targeted-tested. LAB.6 measures cumulative standard-Core utility; LAB.7 maintains deterministic cascade and lifecycle regressions; these are not implementation prerequisites. NAT.7.1 may add research-supported improvements, NAT.7.2 retains signed revisions/readiness and compaction, and NAT.8.1–NAT.8.4 retain Inspector, Grand Challenge, and Freeze R3 gates. Preserve zero-configuration private-to-private connectivity and make no public infrastructure mandatory. After Freeze R3 and separately approved field validation, return to preserved Data Plane/Xray work.

The broader product sequence remains v0.6 Multi-Transport/Xray, v0.7 voluntary Multi-Hop/Exit, v0.7.1 traffic aggregation research, v0.8 resource accessibility cache, v0.9 distributed load balancing, v0.10 system VPN, v0.11 desktop GUI, v0.12 Android, and v1.0 production release. Each stage requires its own design/authorization; v1.0 has no date and requires security, compatibility, platform, operational, and approved field gates.

## 7. Worktree and artifact disposition

The primary checkout is restored to `/home/sly/PRNL Connect` on `main`. The previous primary research checkout was clean in tracked files; its committed Data Plane changes remain reachable through the preserved research/Data Plane refs. Its ignored binaries, profile/data directories, local access notes, and other user-owned files were left in place.

The following redundant, completed worktrees were removed only after confirming that they were clean, their HEADs were ancestors of integrated `main`, and their only ignored contents were regenerable `graphify-out` directories. Their Git branches and commits were not deleted: `PRNL Connect-integration-r2`, `PRNL Connect-nat-research-r2`, `PRNL Connect-nat1`, `PRNL Connect-nat2-wan-fix`, `PRNL Connect-nat22`, `PRNL Connect-nat23`, `PRNL Connect-nat24`, and `PRNL Connect-validation-8587790`.

## LAB.4 evidence and metric state

The local `feature/lab-4-connectivity-metrics` checkpoint consolidates 27 source-linked evidence groups in [`docs/reports/connectivity-evidence.json`](docs/reports/connectivity-evidence.json), summarized in [`docs/reports/lab-4-connectivity-metrics.md`](docs/reports/lab-4-connectivity-metrics.md). The canonical mechanism inventory and compact index link to that projection. Evidence remains separate by packet delivery, prediction match, ICE nomination, transport, authenticated Core Direct, authenticated Relay, proof, applications, and production availability. Missing counts and resource/latency data stay `UNKNOWN` or `NOT_MEASURED`.

Freeze R2↔NAT.1 provides only a small matched Public↔Public local baseline; older physical field observations lack enough metadata for quantitative comparison. Selected stable EIM/APDF and EIM/ADM / ADM/ADM lab profiles have authenticated Core Direct evidence, while APDM-dependent outcomes are specific to their recorded approximate or test-only models. Production e3 WAN is NAT↔Public and did not activate predictors or ICE. There is no measured conditional, marginal, or cumulative Adaptive Connectivity Cascade success rate because no fixed staged production cohort has run under one common budget. LAB.5, LAB.6/LAB.7, NAT.7/NAT.7.1/NAT.7.2, and NAT.8 retain the documented next questions; LAB.4 made no Core or policy changes.

Preserved worktrees: `PRNL Connect-lab123` (ignored `data/` and `lab/artifacts/`), `PRNL Connect-nat25` (ignored standard binaries and `lab/artifacts/`), and `PRNL Connect-nat25-baseline` (detached baseline with existing tracked modifications and untracked lab trace files). These were not cleaned or rewritten. Go caches, user profiles, identities, Data Plane branches, and Freeze tags were preserved.

## 8. Documentation map

- Current instructions and invariants: [`AGENTS.md`](AGENTS.md).
- Concise current checkpoint: [`HANDOFF.md`](HANDOFF.md), [`ROADMAP.md`](ROADMAP.md), and [`docs/roadmap.md`](docs/roadmap.md).
- Core architecture: [`docs/architecture/connectivity-core.md`](docs/architecture/connectivity-core.md).
- NAT.1/NAT.2 and WAN evidence: stage reports in `docs/nat-*.md`, [`docs/nat-2-wan-incident.md`](docs/nat-2-wan-incident.md).
- Lab setup/evidence: [`lab/README.md`](lab/README.md), `docs/lab-*.md`, and [`docs/roadmap.md`](docs/roadmap.md).
- Validation contract: [`docs/laboratory-first-validation-workflow.md`](docs/laboratory-first-validation-workflow.md).
