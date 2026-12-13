# NAT.6.6 — Integration & WAN Validation

**Disposition:** **IMPLEMENTED / VALIDATED WITH KNOWN LIMITATIONS** for the scoped integration audit and targeted validation. This checkpoint does not implement the future Unified Genesis cascade, close the broader NAT traversal Grand Challenge, or claim universal NAT traversal.

**Base / tested production source:** `d06990dd87dedeb5e81527bc4a9fd475b0b3bcb6`. The standard Linux binary used for the new laboratory runs was built from a clean detached worktree at that exact SHA, with `vcs.revision=d06990dd87dedeb5e81527bc4a9fd475b0b3bcb6` and `vcs.modified=false`; SHA-256 `b1d4de3fb62316d4d3833f0166c81e5c1ec833c401abbf7fbe87c04078606922`.

## Acceptance matrix

| Acceptance criterion | Previously validated | New validation | Final status | Remaining limitation |
|---|---|---|---|---|
| Production Invite v6 default, signed candidate lifecycle, identity confirmation, proof | Integration Gate standard-binary lab and e3 current↔current WAN in both orientations | Standard Core lifecycle/fallback, delayed-Accept transcript binding, candidate freshness and generation tests rerun below | **PASS for tested lifecycle** | WAN was NAT↔Public. No signed live candidate revisions; those remain NAT.7.2. |
| QUIC and shared-socket ICE | NAT.6.1–6.3 dispatcher/ICE tests and stable EIM/APDF Invite v5 lab; e3 WAN Direct QUIC | v5 ICE-unavailable → authenticated Genesis fallback; v5 network-generation change clears ICE state | **PASS for fallback/lifecycle** | New run did not nominate ICE. No claim of NAT↔NAT ICE Direct from this checkpoint. |
| TCP, Relay and DCUtR interaction | NAT.4 v4 Relay tests passed but DCUtR Direct was previously unconfirmed; TCP failure retained Relay | Standard-binary `udp-unavailable`, Invite v5, isolated coordinator/Relay, exact SHA: A→B **Relay→authenticated Direct TCP via tracer-confirmed DCUtR**; inverse B→A DCUtR failed and authenticated Relayed TCP remained active | **PARTIAL: one direction Direct upgrade, reverse safe Relay fallback** | Kernel conntrack NAT/filtering is approximate. Two orientations are one bounded matched pair, not a repeatability rate or physical NAT result. Do not generalize TCP DCUtR success. |
| Candidate freshness, shared budgets, cancellation, worker cleanup | NAT.2/NAT.3 regressions and component lifecycle tests | Six node tests plus three bounded-budget/cancellation node tests and shared ICE dispatcher cancellation test all passed | **PASS for covered invariants** | This does not prove every multi-strategy concurrency interleaving or common planner; that planner is NAT.7. |
| External and distributed STUN | Approved on-demand STUN policy, signed observations and responder gathering already covered by Integration Gate tests; e3 WAN recorded bounded requests | No new provider/provider-network test; lab run used only the isolated local observer and correctly marked it `NOT_NEEDED` when an internal candidate existed | **PARTIALLY VALIDATED** | Final WAN did not establish which STUN observation caused connectivity; external-provider behavior was not a differentiating question here. |
| N+1/EVM predictive candidates | Four standard-binary authenticated Direct lab runs on selected synthetic one-sided profile; e3 WAN correctly did not activate either predictor without eligible evidence | Standard v6 no-prediction fallback and freshness behavior rechecked; no synthetic allocator input introduced | **PARTIALLY VALIDATED** | No predictor activated in the new lab relay scenario. Predictive NAT↔NAT generality remains unproven. Other models remain inactive per inventory. |
| Automatic port mapping | NAT.6.4 PCP lab lease/cleanup and unsupported-gateway controls; e3 WAN reported mappings active | No new mapping experiment; not required for UDP-blocked TCP/Relay discrimination | **PARTIALLY VALIDATED** | Gateway support and contribution to a particular Direct path remain conditional; active mapping alone is not proof. |
| Coordination and Relay | NAT.3 grant/security controls; NAT.6.3 three-Core Relay fallback; prior coordinator and Relay tests | New lab coordinator links passed both orientations; grant was `NOT_RUN` when A→B Direct upgrade won, and `PASS` in B→A; target proof and applications passed in both final paths | **PASS for these scoped paths** | Coordinator grant is not needed/claimed for A→B success. This does not validate multiple-coordinator failover or coordinator-assisted NAT remapping. |
| WSS | NAT.5 Peer-ID-bound WSS lab and limited transport checks | No WSS run: no WSS endpoint was needed by the selected TCP/Relay path | **PARTIALLY VALIDATED** | WSS remains conditional on a reachable candidate; automatic WSS Genesis/fallback and WAN WSS Relay remain unproven. |
| Recovery | Prior warm-Recovery lab regressions and e3 WAN controlled Direct QUIC disconnect/recovery | Reused unchanged evidence; no new WAN Recovery attempt | **PASS in stated prior cases** | e3 evidence is one NAT↔Public path; no new recovery-after-TCP-upgrade or WSS recovery claim. |
| WebRTC | NAT.6.5 test-only DataChannel POC and matched Core controls | No new attempt; standard Core transport/signaling integration remains absent | **DEFERRED / TEST-ONLY POC** | Incremental authenticated private-to-private Core utility and safe mediator lifecycle remain unresolved under existing NAT.7.1/LAB.6/LAB.7 ownership through Freeze R3. |
| Cross-mechanism adaptive planner | Existing independent libp2p transport scheduler plus current PRNL bounded Genesis, ICE, Coordination, Relay and Recovery paths | Source/evidence audit only; targeted regressions confirm preserving current fallback | **NOT A NAT.6.6 implementation objective** | No single adaptive multi-transport Genesis/Recovery planner. Remains NAT.7; do not infer one from independent transport registrations. |

## New targeted validation

### Standard-binary laboratory pair

Both runs used the same standard production binary and isolated `udp-unavailable` topology, seed `20261213`, Invite v5, task-owned three-Core fixture, manual local STUN observer, packet capture, and peer-to-peer UDP block verified by outbound canaries/drop counters. External network, gateway probes, static inbound maps, and WSS were disabled. Linux conntrack mapping/filtering fidelity is explicitly **APPROXIMATED**. The harness removed each run's temporary profiles and stopped all task-owned Cores.

| Invite orientation | Initial/coordination path | DCUtR/TCP result | Final target path and application | Result |
|---|---|---|---|---|
| A→B | Coordinator links authenticated; target path required Relay before DCUtR; grant flow `NOT_RUN` | Simultaneous-open evidence and libp2p DCUtR tracer confirmed authenticated Direct TCP on both peers | Direct TCP; session proof, Control, bidirectional Ping/Chat; Relay service/path remained available; cleanup PASS | **PASS — Relay-assisted Direct upgrade** |
| B→A | Coordinator links authenticated; authorization and grant receipt passed; target initially Relayed | DCUtR failed; no authenticated Direct TCP path | Authenticated Relayed TCP retained; session proof, Control, bidirectional Ping/Chat; cleanup PASS | **PASS — safe Relay fallback** |

The opposite outcomes are preserved rather than averaged into a single transport PASS. This pair updates the previous “TCP DCUtR unconfirmed” evidence: there is now one confirmed success on this approximate isolated model and one correctly retained Relay fallback. It does not establish a general fix or invalidate earlier failures. Raw addresses, Peer IDs and packet payloads are not included here; sanitized task-owned summaries were under `/var/tmp/prnl-nat66/` during the run.

Exact commands:

```sh
GOMAXPROCS=1 GOMEMLIMIT=1200MiB go build -p 1 -o /var/tmp/prnl-nat66/pornaul ./cmd/pornaul
python3 -B -m lab.cli run --topology udp-unavailable --coordinator-relay --capture-packets --invite-protocol v5 --direction a-to-b --binary /var/tmp/prnl-nat66/pornaul --commit d06990dd87dedeb5e81527bc4a9fd475b0b3bcb6 --seed 20261213 --results /var/tmp/prnl-nat66/relay-fallback.jsonl
python3 -B -m lab.cli run --topology udp-unavailable --coordinator-relay --capture-packets --invite-protocol v5 --direction b-to-a --binary /var/tmp/prnl-nat66/pornaul --commit d06990dd87dedeb5e81527bc4a9fd475b0b3bcb6 --seed 20261213 --results /var/tmp/prnl-nat66/relay-fallback-reverse.jsonl
```

Lab preflight passed: rootless namespace, nftables, packet capture and `tc` available; external network disabled; host namespace unchanged; OOM counter zero. Runs were sequential. No user process or profile was touched.

### Targeted production Core tests

All commands ran against unchanged production source at the base SHA, sequentially with `GOMAXPROCS=1`, `-p 1`, existing Go caches and `GOMEMLIMIT=1200MiB`:

```sh
go test -p 1 ./internal/node -run '^(TestInteractiveV6LifecycleKeepsAuthenticatedV5Fallback|TestInteractiveV6AcceptAfterICEExpiryKeepsTranscriptBinding|TestInteractiveV5UnavailableICEPreservesAuthenticatedV4Fallback|TestInteractiveV5NetworkGenerationChangeClearsICEState|TestInteractiveDirectFailureRetainsExistingRelayConnection|TestInteractiveCandidateFreshnessRequiresResidualAttemptWindow)$' -count=1 -v
go test -p 1 ./internal/node -run '^(TestInteractiveV4ConnectivityAttemptsReserveProofAndRelay|TestInteractiveV4CancellationStopsBoundedWorker|TestInteractiveSessionCancellationIsBounded)$' -count=1 -v
go test -p 1 ./internal/iceconnectivity -run '^TestSharedSocketICECancellationReleasesSession$' -count=1 -v
```

All 10 selected tests **PASS**. The ICE library emits the expected “closed network connection” read message during cancellation cleanup; the cancellation test passes and the session is released. `go vet`, full Go suite, Race, cross-build and WAN were not repeated: no production code changed, and exact-source full-suite/vet/Race/platform and e3 WAN results remain available in the Integration Gate report.

## Architecture/evidence boundary

Production already registers TCP, QUIC, WSS, ICE-through-the-shared-UDP-dispatcher, automatic mapping, Coordination, Relay/DCUtR and Recovery. This is a set of existing capabilities and lifecycle fallbacks, not a single adaptive transport-selection cascade. The current v6 signed prediction remains a bounded additive hint over the existing v5/Genesis path; no predictor is forced when observations are absent or stale. No competing ICE receive worker, new transport, signaling protocol, or new scheduler was introduced.

No confirmed production defect was found; `docs/REGRESSION_KNOWLEDGE_BASE.md` was therefore not changed. Preserved limitations: peer-only cold NAT↔NAT Direct is not universal; TCP-only cold candidate discovery remains constrained; DCUtR outcome is model/direction-sensitive in the approximate fixture; WSS needs a reachable endpoint; WebRTC remains a test-only POC; physical Windows runtime and a new WAN scenario are **NOT RUN**. The e3 WAN covers the accepted current↔current Invite v6/QUIC scope and is reused because production source is unchanged; it is NAT↔Public, not NAT↔NAT.

**Completion boundary:** the inventory audit and the missing standard-binary Relay→DCUtR interaction check are complete. Do not start NAT.7's unified cascade, LAB.4, new research directions, merge, push, or release under this checkpoint.
