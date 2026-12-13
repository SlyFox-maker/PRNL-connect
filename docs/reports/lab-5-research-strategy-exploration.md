# LAB.5 — Research Reproduction & Strategy Exploration

**Disposition:** **COMPLETE — IMPLEMENTED / PARTIALLY VALIDATED.** The corrected PSM path completed six test-only authenticated Core runs across N+1, EVM, and PSM on one matched one-sided synthetic mapping profile, including both Invite orientations. All six established Direct QUIC, matched ICE nomination to the QUIC path, authenticated the expected peer, completed Invite proof, Control, bidirectional Ping/Chat, and cleanup. PSM showed no additional success over N+1/EVM in this profile. A real-UDP variable-increment packet control passed only while the observed cycle phase remained current; one hidden allocation shifted the mapping and prevented delivery. Emulator self-hairpin on/off behavior was packet-confirmed. The temporary-peer WebRTC signaling fixture now uses the production Invite v6/Accept v6 envelopes: signed session-bound offer/answer messages passed through an authenticated libp2p peer, replay was rejected, and the loopback DataChannel continued after that peer disconnected. This remains a test-only signaling/DataChannel POC, not authenticated PRNL Core connectivity or physical-NAT evidence.

## Scope and evidence boundary

- Feature branch/worktree: `feature/lab-5-research-strategy-exploration`, `/home/sly/PRNL Connect-lab5`.
- Base `main`: `e66c4e94359a4193fa1ff8df10df6ec7594523f6`. LAB.4 is integrated at this base; older documentation that called it unmerged was stale and is corrected in this change.
- The test-only Core binary used for the six predictor comparisons was built with `-tags=pornaul_lab`; SHA-256: `c1d3cf0e2146cecd544885d17c80f5f1dbfaeea6024dcb7b3e7e14cb765658bf`. It is not a standard production binary. Production code and the standard predictor eligibility policy were not changed.
- Core comparisons used two task-owned Core peers, a fresh isolated transparent UDP-reference state per run, A APDM/APDF and B EIM/EIF, one independent local observer, seed `641411`, Invite v6 laboratory envelope, no coordinator/Relay/TURN/manual mapping, paired ICE barrier, and packet capture. This is one synthetic mapping placement and seed, not an efficacy rate.
- Offline simulation, emulator packet delivery, ICE nomination, authenticated Core Direct, Invite proof, applications, and production availability are reported as separate evidence layers. No public endpoint or external probe was used. No WAN or full Grand Challenge was run.

## Corrected PSM Core validation

Two setup faults that had blocked the previously authorized corrected PSM Core experiment were reproduced and fixed before connectivity was measured:

1. The lab namespace map named test profiles `v6-*`, while the predictive harness launches `v6-lab-*`. The child exited with code `66` before Core/IPC startup. The readiness summary now records a sanitized child exit code, and a focused regression verifies the profile map matches the harness names.
2. The lab-only Invite v6 URI parser removed `/v6/` although the test-only wire path is `/v6-lab/`. After Core startup, Accept was rejected before dialing. The parser now removes the correct lab prefix; its Invite parser regression passes.

These were laboratory setup defects, not network outcomes or production connectivity regressions. The corrected launch completed in both orientations. The final per-method results were:

| Test-only predictor | Invite orientation | Runs | ICE nomination / QUIC path match | Expected Peer ID authentication | Invite proof | Control / Ping / Chat | Cleanup |
|---|---|---:|---|---|---|---|---|
| PSM | A→B | 1 | PASS / PASS | PASS | PASS | PASS both ways | PASS |
| PSM | B→A | 1 | PASS / PASS | PASS | PASS | PASS both ways | PASS |
| N+1 matched control | A→B, B→A | 2 | PASS / PASS | PASS | PASS | PASS both ways | PASS |
| EVM matched control | A→B, B→A | 2 | PASS / PASS | PASS | PASS | PASS both ways | PASS |

Connectivity took about 2.13 seconds per run in this local fixture. Each method was tried as an independent fresh run, not as an ordered portfolio after an earlier method failed. All three methods completed on the selected profile; therefore PSM has no demonstrated conditional or marginal contribution here. This does not disprove value under a different allocator or traffic model. The earlier corrected PSM packet result remains 1/20; the invalid 8/20 result stays withdrawn.

## Variable-increment prediction

The existing isolated real-UDP emulator gained a bounded test-only `(1,3,2)` increment cycle. Seven distinct observer mappings supplied six exact increments, enough to observe two complete cycles. The packet control independently read the peer-specific mapping and exercised delivery:

| Condition | Predicted next offset | Actual peer mapping offset | Packet to predicted endpoint | Result |
|---|---:|---:|---|---|
| No hidden allocations after observation | 1 | 1 | Delivered | **PASS control** |
| One hidden/interleaved allocation after observation | 1 | 4 | Not delivered | **Expected phase-loss control** |

The receiver and packet outcome agreed in each case. This proves only the configured synthetic allocator behavior. Sparse production STUN/Identify observations do not expose unrelated allocations or the live cycle phase; a model that assumes the phase remains intact must be skipped when those events are not attributable. There is no variable-increment Core evidence and no production selection.

## NAT self-discovery and hairpin boundary

The existing inter-peer hairpin calibration remains intact. A new self-hairpin vector first observes an endpoint mapping for a task-owned socket, then sends one packet from that socket to its own observed external tuple. Under the emulator's EIM/APDF profile the packet returned to the same socket when hairpin was enabled and was dropped when disabled. The vector reads emulator counters and verifies the actual UDP payload.

This supports a future bounded self-discovery result only for the tested socket, path, observation age, and generation. A successful self-hairpin probe says that the tested mapping looped back at that moment; it does not prove that an external peer can reach it. A missing response remains `UNKNOWN`: hairpin may be unsupported, the mapping may have changed or expired, or filtering/path conditions may have prevented the return. Production `NATBehaviorProfile` remains passive and does not claim hairpin support, filtering class, complete allocator sequence, or physical reachability. NAT.8.1 owns a production self-discovery interface and classification policy.

## Predictive-method coverage and disposition

| Method | Evidence from this stage | Additional practical value | Decision / NAT.7 readiness |
|---|---|---|---|
| N+1 | Prior standard-binary Core Direct evidence is credited. Two new matched test-only Core controls passed, one per orientation. | No new gain over its own prior evidence; remains a supported, narrow production strategy. | **Production integrated / partially validated.** Preserve; do not reimplement. Evaluate sequentially under a shared budget in NAT.7. |
| EVM | Prior standard-binary Core Direct evidence is credited. Two new matched test-only Core controls passed, one per orientation. | No superiority over N+1 established by this seed/profile. | **Production integrated / partially validated.** Preserve current guarded predicates; do not treat it as generally applicable. |
| Corrected PSM | Original published Eq. 4 correction and 1/20 packet outcome retained; new test-only Core PASS in both orientations on one profile. | No additional success over matched N+1/EVM; no Core marginal contribution measured. | **Lab-only; deferred from production selection.** The current production observation source cannot establish a complete attributable allocation stream. Reconsider only with a matched cohort where an earlier applicable method fails and PSM adds authenticated Direct within the same budget. |
| Variable increment | Offline model tests plus real-UDP exact-cycle packet PASS and hidden-phase packet non-delivery. | Predictive value disappears after one unobserved allocation in the tested cycle. | **Lab-only; deferred.** Requires a trustworthy phase and event source; do not derive phase from sparse endpoint samples. No Core or production eligibility. |
| Adaptive statistical | Existing bounded offline rate/dispersion and rate-shift simulations remain the evidence. They model synthetic arrivals only. | No attributable per-allocation production rate exists; recent-window estimates did not establish robust benefit. | **Research-only / deferred.** Keep unknown rate as unavailable; no Core attempt or production activation is justified. |
| Combined model portfolio | Existing offline bounded union remains an optimistic tuple-match model. This stage did not run models sequentially after a measured prior failure. | Conditional/marginal gain, common-budget cumulative success, candidate cost, and mapping mutation remain unmeasured. | **Production one-hypothesis N+1/EVM selector retained; multi-candidate union deferred.** LAB.6/7 and NAT.7 own same-cohort cascade evidence; never combine independent rates. |
| Birthday/set-intersection | Prior finite-domain analysis is reused. | High coverage requires candidate sets/attempt counts incompatible with the bounded safe candidate budget and can become scan-like. | **Rejected for active probing with current constraints.** No scanning or public ports were tried. |

The production selector in `internal/natprediction/portfolio.go` remains N+1/EVM only, bounded by existing observation count, freshness, endpoint provenance, socket and network generations, and candidate limits. `internal/node/nat_profile.go` records only a bounded view of mapping observations; passive STUN/Identify samples cannot reveal every mapping allocation made by the NAT or unrelated applications. Production sequence/rate/filtering evidence must remain unknown when not directly supported. No synthetic allocator event, guessed rate, or new predictor was fed to standard Core.

## Combined strategy and NAT.7 implementation plan

Keep the existing stage boundaries and implement one shared Genesis/Recovery planner in NAT.7, with predictive additions completed in NAT.7.1 only when this evidence bar is met:

1. Build a dynamic queue from the existing Direct, QUIC, TCP, WSS, ICE, mapping, coordinator, optional WebRTC, and Relay capabilities/evidence. Do not make one transport or predictor a global exclusive choice, and do not reimplement established paths.
2. Ask each predictor for applicability using source-attributed, fresh, same-socket/network-generation observations. Preserve `UNKNOWN`; an inapplicable method consumes no candidate attempt.
3. Use one candidate/attempt/deadline/resource budget for each Genesis or Recovery session. Apply predictors as an additive, bounded direct strategy after applicable conventional paths or according to measured evidence; never fan out all models by default.
4. Advance after a named strategy fails only while the same session remains consented, unexpired and cancellable. Stop redundant work after authenticated target connection and valid Invite proof. Preserve a working Relay and existing Recovery behavior.
5. Before activating PSM, variable increment, adaptive statistics, or a combined portfolio, require a reproducible standard-binary authenticated Core increment over a matched baseline, including packet mapping match, ICE nomination, QUIC path match, Peer ID, proof, applications, candidate cost and cleanup. Do not calculate marginal success from unrelated runs.
6. NAT.7.2 owns any signed capability/readiness/revision exchange; do not expose raw local allocation history. NAT.8.1 owns confidence-bearing Self-Discovery. LAB.6/7 owns fixed-composition cumulative and fallthrough regression evidence.

## WebRTC temporary-peer signaling PoC

The pinned `go-libp2p v0.50.0` WebRTC Direct transport is an authenticated libp2p transport when used with its expected certificate/Noise lifecycle, but it requires an exclusive, reachable UDP listener and does not implement private-peer SDP signaling. The existing Pion DataChannel POC remains separate from the libp2p Host and uses a dedicated UDP socket.

To test the temporary signaling-peer assumption without adding production code, `TestLabWebRTCSignalThroughTemporaryPeerAndSurvivesPeerLoss` starts three task-owned libp2p hosts. The participants create a production-format signed Invite v6/Accept v6 pair using the existing v6 envelope constructors around the normal signed v5 transcript. The responder helper requires explicit confirmation of the full Invite signer Peer ID before creating its signed Accept; a wrong identity is rejected, and the signed inner v4 Accept is checked for `consent=true` and the expected responder. Both v6 envelopes are parsed and verified, and the coordinator permit and every signed offer/answer bind the exact outer Invite digest, exact Accept digest, session ID, and participant identities. The fixture forwards bounded (64 KiB frame; at most 48 KiB SDP) messages over authenticated libp2p streams to one temporary third peer. It accepts one offer and one answer within a 12-second monotonic in-memory session window, enforces per-stream deadlines and the test context, binds each stream sender to its Peer ID, rejects replay, and allows only loopback UDP host candidates. The Pion DataChannel carries markers in both directions before and after the temporary host and its connections close. The target peers have no direct libp2p Host connection; no STUN, TURN, Relay, external endpoint, or public listener is used.

This uses the current v6 session-binding format rather than introducing another WebRTC protocol lifecycle. The signed v6 Invite/Accept digests are opaque session bindings to the signaling layer, so N+1/EVM candidate content is not rewritten or selected by the WebRTC fixture; the optional third peer remains independent of the predictive strategy portfolio and can later be scheduled by the Adaptive Connectivity Cascade. The test does not carry predicted candidates, so candidate freshness/refresh and predictor activation are not exercised; it relies on the short, monotonic, single-use signaling permit and bounded context/deadlines. The explicit full-Peer-ID check and verified signed consent bit model the current accept gate, but the test does not invoke TUI/Automation IPC consent UX or instantiate a production Core session. It does **not** demonstrate NAT traversal, real private-to-private additional reachability, libp2p WebRTC Direct, Noise-authenticated PRNL Core Direct, live Core session proof over the DataChannel, Control/Ping/Chat, production Coordination grant behavior, Genesis/Recovery integration, or standard-binary availability. WebRTC remains test-only. NAT.7.1/LAB.6/LAB.7 must continue the required blocker resolution through Freeze R3, with authenticated incremental benefit before any production integration; no public listener, TURN, Relay or third peer may become mandatory.

## NAT.7.1 and inventory readiness

- Reuse standard N+1/EVM and the current production Invite v6 lifecycle. Do not reimplement them.
- Corrected PSM is now test-only Core-validated on one selected profile, but not shown to add value. Preserve it in the research registry, not production automatic selection.
- Variable-increment and adaptive-statistical methods need attributable observations unavailable in the current Core. Do not synthesize the missing event history.
- Keep combined portfolios offline/experimental until same-cohort conditional gain and per-candidate mapping mutation are measured under the shared budget.
- WebRTC's signaling peer hypothesis is now practically exercised at the stream/DataChannel lifecycle boundary, but the remaining blocker is authenticated Core/NAT traversal benefit and transport/Host integration, not a missing basic message-forwarding prototype.
- Keep the NAT.2 mixed-version 3/4 compatibility exception and Freeze R2 legacy responder-state race assigned to NAT.8.2.

## Validation

| Check | Result |
|---|---|
| `python3 -B -m lab.cli calibrate` | **PASS**, 19 packet vectors including prior mapping/filtering/lifetime/hairpin controls, variable-increment exact-phase delivery and hidden-phase non-delivery, and self-hairpin on/off. External network disabled; host namespace unchanged; OOM counter 0; cleanup PASS. |
| `python3 -B -m unittest lab.test_predictive_nat_models -v` | **PASS**, 9 offline/model bounds and repeatability tests. |
| `GOMAXPROCS=1 GOMEMLIMIT=1100MiB go test -p 1 -tags=pornaul_lab ./internal/invite -run '^TestLaboratoryInviteV6BindsPredictionToSignedV5AndExactSession$' -count=1` | **PASS**, exact regression for the lab v6 URI parsing defect. |
| `python3 -B -m unittest lab.test_lab.ExperimentModelTests.test_predictive_v6_namespace_map_matches_lab_core_profile_names -v` | **PASS**, exact regression for predictive profile namespace mapping. |
| `python3 -B -m unittest scripts.test_research_harness.HarnessHelpersTest.test_readiness_summary_reports_early_process_exit_code -v` | **PASS**, preserves exit code in sanitized readiness failure evidence. |
| `GOMAXPROCS=1 GOMEMLIMIT=1100MiB go test -p 1 -tags=pornaul_lab ./internal/node -run '^(TestLabWebRTCSignalBindsExpectedIdentityAndCandidatePolicy|TestLabWebRTCSignalThroughTemporaryPeerAndSurvivesPeerLoss)$' -count=1` | **PASS**, including actual signed Invite v6/Accept v6, full-peer confirmation, signed `consent=true`, exact-session signaling binding, replay rejection, and DataChannel persistence after coordinator loss. |
| Same targeted node command with `-race` | **PASS** after the consent assertion; covers signaling handlers, single-use state and DataChannel lifecycle. |
| Six isolated lab Core predictor runs | **PASS**, 6/6 as detailed above. Earlier launcher/parser setup attempts were setup failures and are not counted. |
| Standard production Go suite, WAN, cross-builds, full Grand Challenge | **NOT RUN** — production behavior did not change; WAN/public probes and full Grand Challenge were outside this task. |
| `python3 -B -m json.tool docs/reports/connectivity-evidence.json` and `python3 -B -m json.tool docs/reports/research-to-production-index.json` | **PASS**, both machine-readable evidence files parse. |
| `git diff --check` | **PASS** after report, knowledge-base, inventory, roadmap/context, and HANDOFF updates. |
| `python3 -B scripts/graphify_project.py --check` / `build` / `--freshness` | **PASS / CURRENT** after final source and documentation updates; Graphify scope includes 395 inputs, and the aggregated `graph.html` was regenerated. Detailed counts are emitted by the builder and reported in the final closure message. |

The first targeted v6 fixture attempt supplied the inner v4 URI where the production v6 constructor requires the signed v5 transcript. It failed before any network activity; the fixture was corrected and the focused regular and Race checks then passed. Stage elapsed time and total historical build/test count are **NOT MEASURED**. No task-owned Core, signaling host, or test process remains.

The isolation preflight reported about 1.5 GiB `MemAvailable`, 5.6 GiB free swap, 9.7 GiB filesystem free, zero memory PSI and zero OOM kills; runs were sequential. No task-owned Core or namespace remained after the calibration. Sanitized per-run JSONL evidence remains under `/var/tmp/prnl-lab5-results/`; the generated ignored lab binary and Python bytecode cache were removed after their results were recorded.

## Roadmap disposition

LAB.5 is complete at this local feature checkpoint. No new stage is added. Continue only in already approved order: NAT.7 Unified Genesis, LAB.6 cumulative matched standard-Core utility, LAB.7 deterministic fallthrough/security regressions, NAT.7.1 validated Adaptive Prediction Engine plus mandatory WebRTC blocker resolution, NAT.7.2 signed candidate readiness/revisions and compaction, and NAT.8.1 NAT Inspector. The fixed Grand Challenge scenario composition and weights remain unchanged. No merge, push, WAN, NAT.7 implementation, or production predictor activation is performed by this report.
