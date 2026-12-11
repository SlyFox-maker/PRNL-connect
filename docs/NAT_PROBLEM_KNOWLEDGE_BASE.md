# NAT Problem Knowledge Base

This file tracks reproducible network problems and the evidence needed to distinguish them. It complements [`REGRESSION_KNOWLEDGE_BASE.md`](REGRESSION_KNOWLEDGE_BASE.md): this file records topology and traversal evidence, while the regression database records confirmed implementation defects and invariants. A lab problem is not automatically a product defect or a claim about real routers.

## Research references

- [RFC 8445 — Interactive Connectivity Establishment (ICE)](https://www.rfc-editor.org/rfc/rfc8445): normative ICE roles, candidate pairs, checks, triggered checks, peer-reflexive candidates, and nomination.
- [RFC 8489 — Session Traversal Utilities for NAT (STUN)](https://www.rfc-editor.org/rfc/rfc8489): STUN transaction framing and integrity mechanisms. Basic STUN mapping observations alone do not classify NAT behavior or prove reachability.
- Bryan Ford, Pyda Srisuresh, Dan Kegel, [“Peer-to-Peer Communication Across Network Address Translators”](https://www.usenix.org/conference/2005-usenix-annual-technical-conference/peer-peer-communication-across-network-address), USENIX ATC 2005: hole-punching behavior and limits across NATs.
- [Pion ICE](https://github.com/pion/ice): the project already has Pion ICE v4.0.10 in its resolved dependency graph. NAT.6 work must inspect and use that exact pinned version unless a separately approved dependency change is made; current upstream documentation or releases are not proof of the pinned API's behavior.

## Required evidence record

Each new entry uses a stable ID and records:

- **Status:** `REPRODUCED`, `PARTIALLY REPRODUCED`, `NOT REPRODUCED`, `UNSUPPORTED`, or `OPEN`.
- **Observed problem and scope:** exact scenario, roles/direction, transport, and whether the result is a lab observation, Core outcome, or field evidence.
- **Topology evidence:** mapping/filtering model and independent verification; mark approximations and unsupported behavior.
- **Reproduction:** source checkpoint, scenario/seed, fresh or warm state, attempt budget, and the shortest useful command/report link.
- **Evidence:** candidates, selected/nominated pair where applicable, packet/socket tuples, mapping/conntrack facts, authenticated result, timing, and failure category. Preserve failures and passes.
- **Interpretation boundary:** established facts, unresolved hypotheses, and claims the evidence does not support.
- **Baseline and next discriminator:** comparable prior behavior and the smallest next experiment that separates remaining hypotheses.
- **Related implementation/regressions:** pinned library/version, affected PRNL components, regression entry/report links, if applicable.

Do not convert one NAT outcome into a global NAT classification. Do not call setup failure a network failure. Use `UNSUPPORTED` when the backend cannot produce the required policy or packet evidence.

## Current problem records

### NAT-PROB-001 — Cold UDP candidate mapping mismatch in the Linux NAPT lab

- **Status:** `REPRODUCED` in one approximate isolated topology; not generalized to real NATs.
- **Observed problem:** On one-layer-per-side Level 2 Linux nftables/conntrack NAPT runs, a peer's UDP mapping observed by the local STUN observer differed from its peer-destination mapping. Packets sent to the advertised observer endpoint reached the virtual NAT WAN interface but not the Core LAN socket. PRNL Core and raw UDP controls timed out before endpoint delivery.
- **Reproduction/evidence:** NAT.6.0, seed `20261213`; clean A→B and B→A runs with fresh namespaces/state, no coordinator, Relay, TURN, static forwarding, or external access. Captures covered endpoint sockets and NAT LAN/WAN interfaces. See [`reports/nat-6-0-cold-genesis-root-cause.md`](reports/nat-6-0-cold-genesis-root-cause.md).
- **Interpretation boundary:** Confirms the proximate forwarding/mapping mismatch in this Linux model. It does not prove a specific APDM/APDF hardware NAT class or explain every failed topology.
- **Next discriminator:** Compare stable and destination-dependent mappings with independently packet-verified model controls, then run the same fixed topology with a controlled ICE checklist on the shared PRNL socket.

### NAT-PROB-002 — Standalone Pion ICE was intermittent on the same approximate Level 2 topology

- **Status:** `PARTIALLY REPRODUCED`.
- **Observed problem:** Standalone Pion ICE v4.0.10, using its own UDP sockets and no TURN/Relay, nominated srflx↔srflx pairs and exchanged data bidirectionally in 2 of 3 fully evidenced fresh-state runs; the third timed out before endpoint delivery.
- **Evidence:** Seeds `20261221`, `20261223`, `20261224`; endpoint and NAT LAN/WAN captures, candidate-to-observer comparisons, conntrack tuples, route checks, selected-pair/check statistics, and bidirectional payload. The successful runs retained advertised external ports for observer and peer flows; the failed run changed A's peer-flow mapping and checks did not reach A's LAN socket. No peer-reflexive candidate appeared. See the [NAT.6.0 report](reports/nat-6-0-cold-genesis-root-cause.md).
- **Interpretation boundary:** This is a small sample from an approximate Linux model, not an ICE success rate, not PRNL authentication, and not proof that triggered checks alone caused success. Timing and conntrack state remain entangled.
- **Next discriminator:** Compare the exact pinned Pion implementation on the existing dispatcher against the standalone baseline while capturing both endpoint sockets and both NATs. Preserve the same topology and seeds; separately identify unsupported policy models.

### NAT-PROB-003 — Cold Direct Genesis timed out on tested NAT↔NAT lab cells

- **Status:** `REPRODUCED` in the listed approximate lab cells; coordinator assistance did not establish target Direct.
- **Observed problem:** The NAT.5 preliminary benchmark passed Public↔Public and Public↔NAT, but cold NAT↔NAT Levels 2, 5, 6, and 7 timed out within the bounded budget. At Level 2, both no-coordinator and authenticated-coordinator cases timed out. A later targeted Level 2 run confirmed coordinator grant authorization/receipt, still without target Direct.
- **Reproduction/evidence:** Exact conditions, per-orientation results, candidate counts and model status are in [`reports/nat-5-direct-connectivity-benchmark.md`](reports/nat-5-direct-connectivity-benchmark.md). The Linux NAPT model is approximate; exact restrictive filtering and shared-CGNAT allocator cases are unsupported for Core.
- **Interpretation boundary:** This records tested topology outcomes only. It does not show that authenticated coordination is ineffective generally, and it does not classify actual participant NATs.
- **Next discriminator:** Use a fixed, packet-verified mapping matrix; separately compare cold Genesis, STUN-assisted, coordinator-assisted, Relay-assisted Direct, and final Relayed outcomes.

### NAT-PROB-004 — Requested asymmetric cold Genesis result not reproduced

- **Status:** `NOT REPRODUCED` in LAB.3.3's bounded search.
- **Observed problem:** The field-derived target was A→B failure with B→A authenticated Direct success between two independent NATs. Symmetric retries were not treated as proof of the directional case; no artificial Peer-ID deny was used.
- **Evidence and scope:** Tested combinations, seeds, cold/warm state handling, and backend exclusions are in [`lab-3-3-asymmetric-cold-genesis.md`](lab-3-3-asymmetric-cold-genesis.md). Real user NAT behavior remains unknown.
- **Next discriminator:** Revisit only with a more capable independently verified heterogeneous/stateful NAT model or new field packet evidence.

### NAT-PROB-005 — TCP DCUtR failed before target LAN delivery in an approximate lab

- **Status:** `OPEN`; root cause not established.
- **Observed problem:** Some v4 Relay-assisted TCP DCUtR runs showed target SYNs reset at the receiving Linux NAT WAN boundary before reaching the target LAN. A separate earlier run completed SYN/SYN-ACK/ACK and then reset before authenticated Direct TCP.
- **Evidence:** [`reports/nat-4-tcp-hole-punching.md`](reports/nat-4-tcp-hole-punching.md) and the corresponding NAT.4 root-cause report. Raw simultaneous-open passed only for its synchronized tuple in the approximate fixture.
- **Interpretation boundary:** Do not classify the first result as confirmed NAT filtering or the second as a confirmed production defect. These are separate pre-handshake and post-handshake observations.
- **Next discriminator:** Grand Challenge packet/conntrack capture correlating per-flow LAN/WAN socket tuples; keep the two failure windows separate.

### NAT-PROB-006 — Shared-socket ICE succeeds with preserved mapping and fails with candidate mapping mismatch

- **Status:** `PARTIALLY REPRODUCED` in the isolated Linux lab; not generalized to real NATs.
- **Observed problem / scope:** The integrated Pion ICE v4.0.10 agent passed Public↔NAT with each NAT placement. NAT↔NAT passed with a source-port-preserving fixture, but failed on default approximate kernel NAPT and on a deliberate destination-dependent source-port mismatch. This is ICE path-check evidence, not an authenticated PRNL connection.
- **Topology evidence:** `lab.cli ice-engine-run` starts two real `Node` Hosts inside the existing rootless lab, uses each Host's existing shared QUIC UDP socket and dispatcher, and exchanges ephemeral ICE parameters only through a private 0600 test file. The stable fixture's observer and peer-destination conntrack mappings matched on both sides. The mismatch fixture's observer and peer-destination mappings differed on both sides. Linux conntrack/NAPT and filtering remain approximate; one Public↔NAT WAN-side pcap was empty and is classified as incomplete packet evidence.
- **Reproduction / comparison:** NAT.6.2 feature checkpoint; stable NAT↔NAT seed `20261223` PASS; deliberate destination-dependent mismatch seed `20261221` FAIL; default approximate NAPT seed `20261223` FAIL. Standalone Pion NAT.6.0 reported matching stable seed `20261223` PASS and mismatched seed `20261221` FAIL. Similar outcomes support qualitative agreement, not a paired performance comparison: startup and packet timing were not identical.
- **Interpretation boundary:** The shared-socket integration can run Pion checks without a competing raw reader, and its observed success/failure tracks the tested candidate-to-peer mapping relationship. This does not show that ICE solves endpoint-dependent mapping or filtering, that Pion's algorithm caused the standalone passes, or that the Linux fixture represents a physical router. No peer authentication, Invite proof, QUIC Genesis, or application data was exercised.
- **Next discriminator:** a full-Core stable source-port-preserving profile with independently verified per-flow candidate/conntrack correlation, followed by strict-filtering tests only if the lab can validate that policy independently. NAT.6.3 currently supplies the authentication/Invite stage but did not establish a NAT↔NAT Direct result on default approximate NAPT.
- **Related implementation:** Pinned Pion ICE `v4.0.10`; `internal/iceconnectivity`, NAT.6.1 `internal/stunservice` dispatcher, `lab.cli ice-engine-run`; see [`reports/nat-6-2-ice-connectivity-engine.md`](reports/nat-6-2-ice-connectivity-engine.md). This is not a confirmed production defect and does not add a Regression Knowledge Base defect entry.

### NAT-PROB-007 — ICE-assisted v5 cold NAT↔NAT Genesis did not nominate on approximate default NAPT

- **Status:** `REPRODUCED` for the tested isolated Linux topology; exact packet-level cause for the v5 run remains `INCONCLUSIVE`.
- **Observed problem:** Interactive Invite v5 with one external-STUN candidate per side timed out in both cold NAT↔NAT orientations on the default approximate kernel-NAPT fixture. In the one fresh A→B capture run, the integrated ICE state ended `failed · v4 fallback`; the nominated-pair and QUIC-path-match flags remained false. The existing bounded v4 Direct fallback then made four Host.Connect requests per side and timed out.
- **Controls:** At the same seed, the unchanged v4 baseline also timed out in both directions. v5 authenticated Direct QUIC passed in the bounded Public↔Public, NAT↔Public, and Public↔NAT cells. A separate v5 three-Core coordinator/Relay control completed grant, expected target authentication and proof, Control, bidirectional Ping/Chat, and cleanup over Relayed TCP after ICE fallback.
- **Packet/topology evidence:** Both NAT LAN/WAN captures contain ICE/STUN traffic and topology cleanup passed. The approximate conntrack summary reported multiple source mappings/local sockets/remote tuples but did not correlate a peer-candidate tuple to the advertised endpoint, so it does not prove which mapping/filtering decision caused nomination failure. A later bounded Invite v4 experiment applied a new egress-only stable mapping rule to dynamic Core listeners: listener/STUN ports matched on both sides, peer UDP flows appeared in conntrack and captures, but one aggregate UDP mapping on side A was remapped and the Core session timed out. Candidate-specific peer-flow correlation was added after that run; the exact path mapping remains unverified.
- **Interpretation boundary:** Do not call this a production regression or a confirmed NAT class. Do not claim authenticated Direct NAT↔NAT or that ICE overcomes mapping mismatch. The existing v4 fallback remains operational and was directly demonstrated by the Relay control.
- **Validation closure:** The test-only profile now supports dynamic Core UDP listeners through egress-only SNAT; it retains stateful filtering and adds no inbound mapping or exception. One cold v4 A→B run timed out. Its STUN mapped ports matched the Core shared QUIC listeners and peer UDP flows were captured, but the run predated candidate-port-to-peer-flow correlation; aggregate conntrack showed one remapped UDP flow on side A. The candidate-specific correlator was added afterward and has not yet been exercised by a Core run. Three subsequent starts were refused before topology setup by sustained memory PSI. Therefore stable mapping and the exact timeout cause remain **INCONCLUSIVE**, and the requested v4/NAT.6.2/v5 series (including three valid v5 runs) is incomplete. These are resource/setup limits, not network outcomes.
- **Current follow-up boundary:** A subsequent one-run exact-hook test of the minimal shared-socket controller is recorded in NAT-PROB-008. It does not provide a comparable candidate-flow snapshot for the historical full-Core run and does not establish the cause of this v5 observation.
- **Disposition:** NAT.6.3 remains open; this unresolved finding is not moved to NAT.6.4. The earlier preflight with sustained memory PSI was a setup/resource result, not a network failure. Keep the matched comparison and valid cold v5 runs incomplete; do not infer a v5 production regression from their absence.
- **Related implementation:** NAT.6.3 feature branch; [`reports/nat-6-3-ice-assisted-quic-genesis.md`](reports/nat-6-3-ice-assisted-quic-genesis.md). No production defect was confirmed; no Regression Knowledge Base defect entry is added.

### NAT-PROB-008 — Reciprocal first-check ordering coincided with missing outbound conntrack mapping in the ICE-only lab controller

- **Status:** `PARTIALLY REPRODUCED` in one instrumented A-first run of the approximate isolated Linux lab; kernel mechanism and relation to full-Core v5 remain unconfirmed.
- **Observed problem / scope:** A minimal ICE-only controller using two real PRNL `Node` Hosts, their shared QUIC UDP sockets, fixed local ports `41101/41102`, stable egress-only source-port mapping, no Relay, seed `20261223`, and a 200 ms A-first release timed out at the existing 20 s ICE check bound. No QUIC Genesis, authentication, Invite proof, or application result was involved.
- **Packet and hook evidence:** On B, the first inbound A candidate check arrived at WAN 200.2 ms before B's first candidate check appeared on LAN. Sixteen exact inbound A checks appeared on B WAN and none reached B LAN; they did not produce a B peer-candidate mapping. B's own 16 exact checks appeared on LAN and incremented the exact forward, pre-SNAT, and broad SNAT-rule counters, but zero appeared on B WAN. B WAN transmit rose by 12 packets total and the reported TX drop count remained zero. A had a candidate mapping and source-port match; B did not. The run cleaned namespaces successfully.
- **Topological boundary:** The test used the lab's approximate nftables/conntrack NAPT and stateful filtering model, not a verified commercial NAT model. The external candidate tuples are reciprocal, so B's first inbound tuple is the reverse of B's later intended outbound tuple.
- **Interpretation / hypothesis:** This sequence is consistent with an inbound-created conntrack entry affecting the reciprocal outbound tuple, such as reply-direction classification or tuple/NAT binding interaction. That is a hypothesis only. Existing counter-only hooks do not show the kernel's original/reply tuple state, NAT binding decision, terminal nftables verdict, or exact drop/output reason. Zero WAN pcap packets cannot by itself identify where or why the kernel stopped emitting them.
- **Reproduction limit:** Prior controller trials included both PASS and FAIL under nominally matched conditions; forced-order series failed with the mapping side varying. This single exact-hook A-first run localizes the observed disappearance to after the measured pre-SNAT counter and before WAN capture, but it does not reproduce PASS→FAIL→PASS under one controlled variable and does not establish causation. No further experiment was run after the authorized one-follow-up budget was exhausted.
- **Follow-up:** The separately authorized plain-UDP reproducer now reproduces reciprocal-tuple collision in a forced one-port port-preserving Linux lab profile, including a controlled send-before-inbound PASS → after-inbound FAIL → no-inbound PASS sequence. See NAT-PROB-009. This supports the collision explanation for that lab profile, but does not expose the exact kernel confirmation/drop hook or attribute the full-Core v5 failures.
- **Disposition:** Do not classify this as a production defect, a general NAT behavior, or the complete cause of the separate full-Core v5 failure. NAT.6.3 remains open. The exact runtime conntrack/NAT confirmation decision was not traced. No Regression Knowledge Base entry is added because no production defect is confirmed.
- **Related evidence:** [`reports/nat-6-3-ice-assisted-quic-genesis.md`](reports/nat-6-3-ice-assisted-quic-genesis.md#diagnostic-strategy-reset--exact-packet-hook-follow-up), [`reports/nat-6-3-minimal-kernel-nat-reproducer.md`](reports/nat-6-3-minimal-kernel-nat-reproducer.md), and the local NAT.6.3 feature branch test-only controller/observer changes.

### NAT-PROB-009 — Prior inbound tuple conflicts with forced one-port outbound SNAT

- **Status:** `REPRODUCED` in the exact approximate isolated Linux profile; not generalized to real routers or NATs.
- **Observed problem:** Ordinary UDP packets reproduce the earlier counter/WAN discrepancy without PRNL, ICE payload, QUIC, or Invite. After a peer packet creates an inbound conntrack original/reply tuple, the reciprocal outbound flow's only permitted source-port-preserving SNAT tuple is identical to the existing reply tuple. The later send reaches observed forward, pre-SNAT, and exact SNAT-rule counters, but has no separate outbound mapping in the post-run conntrack snapshot and is absent from WAN capture.
- **Reproduction:** Checkpoint `8cb4380d402bfa4733ace324b4e7174179c9ff38`; two ordinary UDP sockets at fixed local ports `41101/41102`; two independent fresh nftables/conntrack NAT namespaces per cell; seed `20261223`; exact egress-only one-port SNAT, unchanged stateful filtering, no DNAT/inbound exception/static mapping/Relay. A–D timings and cell results are in [`reports/nat-6-3-minimal-kernel-nat-reproducer.md`](reports/nat-6-3-minimal-kernel-nat-reproducer.md).
- **Controlled result:** In A-first, B's first outbound packet before inbound passes, its send after the inbound A packet fails at WAN egress/mapping, and B-only with no prior inbound packet passes. The reverse ordering gives the corresponding result on A. Near-simultaneous sends have one side pass and the other absent. This establishes a prior-inbound-state-dependent result in this constrained profile.
- **Tuple/kernel evidence:** In A-first, the existing B conntrack entry is `original A_WAN:41101 → B_WAN:41102; reply B_WAN:41102 → A_WAN:41101`; B's only allowed outbound SNAT tuple is the same as that reply tuple. The Linux v6.18.60 `nf_nat_core.c` uniqueness check and comments describe this tuple conflict and explain that a duplicate may be rejected during conntrack confirmation. Scoped nft trace showed no nftables `drop`; the failed packet was not present on WAN capture. The exact internal confirm/drop event was not directly observed because tracefs/kernel event access was unavailable.
- **Interpretation boundary:** This is the best-supported cause of the anomaly under the laboratory's forced one-port mapping: conntrack/NAT tuple uniqueness prevents the symmetric second flow from acquiring the same externally visible tuple. It is expected protection under a deliberately constrained mapping pool, not evidence of a kernel bug, ordinary NAT behavior, a PRNL defect, or the complete cause of full-Core v5 failure. The lab profile is approximate, not a validated commercial NAT model.
- **Next discriminator:** No further ICE/full Invite run is justified by this result alone. Any deeper kernel attribution requires a separately authorized trace of the exact conntrack confirmation/output/drop decision. The already completed post-localization ICE and Invite results are recorded in the linked NAT.6.3 stage report.
- **Related evidence:** [`reports/nat-6-3-minimal-kernel-nat-reproducer.md`](reports/nat-6-3-minimal-kernel-nat-reproducer.md), [`reports/nat-6-3-ice-assisted-quic-genesis.md`](reports/nat-6-3-ice-assisted-quic-genesis.md). No production defect is confirmed; no Regression Knowledge Base defect entry is added.

## Frozen Grand Challenge accounting

Before measuring the preliminary 60–80% authenticated-Direct target, publish the eligible scenario matrix, model-confidence labels, denominator, roles/directions, and scoring weights. Keep them unchanged across baseline and comparison checkpoints. Report raw counts and per-scenario evidence; the target is aspirational and unmeasured until that fixed matrix is run.

For each run, retain separate fields for cold/warm Genesis state, STUN assistance, coordinator assistance, Relay assistance, and final path. In particular distinguish Relay-assisted Direct (Relay helped introduction or upgrade, but target connection ended Direct) from final Relayed connectivity. Do not combine either into authenticated Direct without the authenticated target path and valid Invite proof.
