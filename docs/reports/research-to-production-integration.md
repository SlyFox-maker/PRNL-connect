# Research-to-Production Integration Gate

**Status:** production integration is implemented and locally validated in part; the gate remains open for final major-checkpoint checks and current-checkpoint WAN validation. No merge, push, release, Freeze tag, or Data Plane ref is part of this checkpoint.

**Base:** `dacb3877476fdba1d6c59db4e2742021d87acb7b` (`main`).
**Production change:** `b2beedfdc8bd2f73ee7a24bf705938a5f62ff2f7`.
**Local source checkpoint used for the standard-binary lab runs:** `b2d2369eb990de3b415e71cb5b5bb20b9195ab4e`; subsequent PSM correction changes test-only/offline files, not standard production source.

## Result

The evidence-backed N+1 and EVM methods are now available in the standard Core through signed Interactive Invite v6. The strategy portfolio selects at most one bounded, low-priority `predicted-unverified` candidate from fresh actual STUN observations tied to the same socket and current network/socket generations. Both Invite roles gather evidence through the existing on-demand, rate-limited External STUN path only after the ordinary candidate set is insufficient. The responder-side omission found in the first standard-binary test was fixed: gathering now occurs after signed Invite, replay, and explicitly confirmed initiator checks, and before the Accept snapshots candidates. Failure to gather evidence preserves the ordinary v5 path; cancellation is propagated.

The candidate remains a hypothesis. It does not establish ownership, reachability, authentication, or session completion. Existing ICE nomination, exact shared-socket QUIC path, expected Peer ID authentication, target session proof, consent, deadlines, attempt budgets, cancellation, and fallback remain authoritative. Invite v3/v4/v5 wire behavior and support are preserved; v6 wraps the signed v5 transcript rather than changing it. No synthetic allocator sequence, rate, or NAT label enters the standard Core.

The standard-binary lab validates a narrow additional Direct result, not general NAT success. PSM, variable-increment, adaptive-rate, and multi-candidate guess portfolios are not promoted: corrected PSM did not show extra packet utility; the remaining models rely on hidden allocation history that production cannot attribute, or spend additional candidate/attempt budget without authenticated Core evidence. The bounded production portfolio therefore selects between N+1 and EVM and emits no more than one prediction.

Existing native transport, STUN, shared-socket ICE, mapping, Coordination, Relay, DCUtR, candidate scheduling, and Recovery paths are already in the standard runtime. Their stage evidence is reused where the source is unchanged. WSS remains conditional on a reachable endpoint. TCP DCUtR Direct upgrade and TCP-only cold candidate discovery remain partially validated. The WebRTC DataChannel PoC is not an authenticated PRNL Core transport and remains deferred pending incremental private-to-private Core evidence and a safe Host/signaling integration path.

## Production behavior change

| Area | Before this gate | After this gate | Availability and boundary |
|---|---|---|---|
| N+1 prediction | Test-only Invite v6; one selected synthetic Core pass | Standard Invite v6 portfolio may select N+1 from four fresh, strict unit-step mapped observations | Automatic in the ordinary v6 Invite lifecycle; one signed, low-priority unverified hint, maximum offset one |
| EVM prediction | Test-only Invite v6; three selected synthetic Core passes | Standard portfolio may select EVM when bounded, fresh mapped observations meet the unit-step/interleaved-gap checks | Automatic; at least six observations, maximum eight, 15-second freshness, bounded offset and one candidate |
| Invite v6 signed candidate lifecycle | Lab-only envelope | Standard parser, signer/verifier, Create/Accept/Connect lifecycle and CLI/TUI route through the existing v5/ICE/Genesis core | No manual model selection; v5 transcript is preserved; prediction never replaces consent, Peer ID authentication, or proof |
| Responder observation gathering | Responder could snapshot Accept candidates before v6 evidence was collected | Responder uses the same bounded evidence preparation as initiator after validating the signed Invite and confirmed Peer ID | Regression `PRNL-REG-V6-PREDICTIVE-001` fixed; normal v5 fallback retained |
| NAT behavior evidence | Passive profile was disconnected from a production prediction lifecycle | Fresh same-socket mapped observations feed only the bounded N+1/EVM strategy; unknown allocator class/rate remains unknown | No claim of general NAT classification; no hidden allocation history reconstruction |
| Production strategy portfolio | No active predictor in standard runtime | Deterministic N+1 then EVM applicability selection; at most one hypothesis | No multi-address spraying, extra attempt budget, or production PSM |

## Predictive-method disposition

| Mechanism | Required evidence and result | Gate status | Decision |
|---|---|---|---|
| N+1 | Standard Core lab passed A→B and B→A on selected one-sided APDM/APDF↔EIM/EIF fixtures. Prediction matched the peer-specific packet tuple; ICE nomination matched the QUIC path; expected Peer ID, session proof, Control, bidirectional Ping/Chat, and cleanup passed. Matched v5 control timed out on the same A→B seed/topology. | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | Retain as a bounded additive Direct hint. Four observations must be strictly consecutive unit steps; a one-step hint only. Results are synthetic and do not classify physical NATs. |
| EVM | Standard Core lab passed both Invite directions on selected one-sided fixtures. The EVM result matched the observed peer tuple and completed nomination, QUIC path match, authentication, proof, application checks, and cleanup. Historical test-only Core results also passed three runs across both orientations. | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | Retain as a bounded additive hint when six fresh same-socket samples show the supported mixed-gap pattern. This does not establish advantage over N+1 or general EVM efficacy. |
| PSM | Original test implementation omitted Eq. 4's base `+s`; its 8/20 packet result and Core timeout are invalid. Corrected formula, offline tests, and isolated packet suite pass; corrected result is 1/20 versus N+1 2/20 and EVM 1/20 on the same fixed 20-seed packet set. The corrected Core invocation exited before IPC readiness with empty logs and no packets. | **DEFERRED WITH VERIFIED BLOCKER** | Corrected packet evidence shows no added utility in the tested model; corrected Core is `NOT RUN`, not a network failure. Do not activate until attributable observations and incremental bounded authenticated Core utility exist. |
| Variable-increment prediction | Offline cycle model matches only while the allocation phase is known. One, then three hidden allocations between samples broke the phase and missed the actual target offset. No production source attributes every allocation or excludes concurrent applications. | **DEFERRED WITH VERIFIED BLOCKER** | No packet/Core evidence justifies activation; phase cannot be inferred safely from sparse STUN/Identify observations. |
| Adaptive statistical prediction | Offline recent-window estimates under the tested rate shift were less accurate than the full-history EVM estimate; production has no target-specific NAT allocation event stream. | **DEFERRED WITH VERIFIED BLOCKER** | No reliable estimator input or authenticated Core utility; remain offline research only. |
| Combined portfolio | Production has a small strategy portfolio that chooses the first applicable N+1/EVM method and returns one candidate. Offline union of up to four guesses can raise synthetic tuple match in some scenarios but costs more attempts, affects APDM allocation state, and was not authenticated-Core validated. | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** for one-candidate model selection; **DEFERRED WITH VERIFIED BLOCKER** for multi-candidate union | Keep the one-candidate portfolio. Do not call the offline union a production-combined traversal strategy. |
| Birthday/set intersection and random guesses | Finite-domain simulations show candidate volume grows quickly, especially for two destination-dependent mappings. No bounded authenticated Core benefit. | **REJECTED WITH EVIDENCE** for active probing | Retain as explanatory/offline analysis only; no scans or broad candidate sets. |
| Repeating-cycle and provider-specific delay heuristics | Research/simulation only; allocator phase and operator-specific assumptions are not observed by standard Core. | **DEFERRED WITH VERIFIED BLOCKER** | No production classifier, no active probes. |

### Corrected PSM evidence

The source paper's Eq. 4 includes the baseline `s` increment. Both research implementations now add that term. The original report's PSM `8/20` and Core `TIMEOUT` are withdrawn. Corrected PSM remains test-only. Exact commands and the research-method regression record are in [`nat-6-4-1-predictive-probabilistic.md`](nat-6-4-1-predictive-probabilistic.md) and [`REGRESSION_KNOWLEDGE_BASE.md`](../REGRESSION_KNOWLEDGE_BASE.md#prnl-reg-lab-psm-001--test-only-psm-predictor-omitted-the-base-step).

## Standard-binary Invite v6 laboratory evidence

The standard Linux binary used for these runs was built from the production source in checkpoint `b2d2369eb990de3b415e71cb5b5bb20b9195ab4e`: SHA-256 `596f35f3b194d2f3d5625893833c1e7b4b6ab8e14f177f4399cd08a5f086d6e2`; embedded `vcs.revision=b2d2369eb990de3b415e71cb5b5bb20b9195ab4e`, `vcs.modified=false`, no laboratory build tag. Runs were sequential inside the existing rootless isolated lab with fresh task-owned identities and NAT state. The tested profile was one APDM/APDF peer and one EIM/EIF peer, with an independent task-owned STUN observer; no coordinator, Relay, TURN, PCP mapping, static inbound map, or manual forward.

| Run | Candidate and path | Authenticated outcome | Result |
|---|---|---|---|
| v5 matched baseline, A→B, seed 641410 | Ordinary signed candidates; no ICE nomination | No authenticated path; cleanup passed | **TIMEOUT** |
| v6 N+1, A→B, seed 641410 | Automatically selected `predicted_n_plus_1`; packet tuples matched; ICE nominated and nominated endpoint matched QUIC path | Expected Peer ID, session proof, Direct QUIC, Control, bidirectional Ping/Chat, and cleanup passed; ~2.146 s | **PASS** |
| v6 EVM, A→B, seed 641410 | Automatically selected `predicted-evm`; packet tuples matched; ICE/QUIC path matched | Expected Peer ID, proof, Direct QUIC, Control, bidirectional Ping/Chat, and cleanup passed; ~2.160 s | **PASS** |
| v5 matched baseline, B→A, seed 641410 | Ordinary signed candidates; no ICE nomination | No authenticated path; cleanup passed | **TIMEOUT** |
| v6 N+1, B→A, seed 641410 | Automatically selected `predicted_n_plus_1`; packet tuple and nominated QUIC endpoint matched | Expected Peer ID, proof, Direct QUIC, Control, bidirectional Ping/Chat, and cleanup passed; ~2.20 s | **PASS** |
| v6 EVM, B→A, seed 641410 | Automatically selected `predicted-evm`; packet tuple and nominated QUIC endpoint matched | Expected Peer ID, proof, Direct QUIC, Control, bidirectional Ping/Chat, and cleanup passed; ~2.15 s | **PASS** |

The A→B v5 result is the matched same-source path from the run set. The separate historical A→B v5 timeout at `198d50b08cfcee4083b3e4816531a71dc5c2f01b` is reused only because the v5 execution path did not change. The standard v6 runs establish lifecycle activation and selected lab benefit; they do not estimate population success or prove behavior of hardware NATs. Per-address dialer tracing was unavailable (`dialer=unknown`); QUIC transport/path and packet evidence were captured. Sanitized event files are under `/var/tmp/prnl-intgate-b2d2369/` and contain no raw Invite values or private identifiers.

The corrected PSM Core attempt is explicitly separate: the task-owned Core process exited before IPC readiness, its logs were empty, all child PIDs were dead, OOM remained zero, and no packets or dial attempts were captured. It is setup `NOT RUN`; no PSM network result is asserted.

## Remaining mechanism inventory

| Mechanism | Before | After / gate status | Laboratory evidence reused or added | WAN evidence | Automatic user availability | Remaining limit |
|---|---|---|---|---|---|---|
| Peer-specific evidence, candidate ranking, adaptive scheduling/timing, cancellation and Recovery | Production since NAT.1/NAT.2 | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | Prior NAT.1/NAT.2 targeted and lab evidence; no source delta in this gate | Historical stage evidence only; not a current v6 WAN result | Yes, through Genesis/Recovery and libp2p dial scheduler | Do not infer reachability from STUN; preserve budgets/fairness. |
| Internal/external STUN | Production, on-demand provider policy | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | Existing NAT.2 tests and current v6 standard lab runs using permitted test observers | No current-checkpoint WAN run | Yes; External STUN Auto fallback is bounded and on demand | Operator sees source IP/UDP endpoint and timing; endpoint observation is not reachability proof. |
| NAT behavior profile/discovery | Bounded local profile; unknown fields conservative | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | Profile tests, freshness/generation tests; current v6 lab proves usable same-socket mapped samples | No current-checkpoint WAN classification | Passive profile is automatic; full inspector is not | Allocator history/filtering and unseen peer-specific mappings remain `UNKNOWN`; no `nat test/status/export/cancel` lifecycle. |
| Invite v3/v4 and Coordination v2 grants | Production | **PRODUCTION INTEGRATED / VALIDATED** for existing scope | NAT.3 protocol/security tests and A–L lab evidence | Prior accepted NAT.3 WAN evidence, not rerun | Yes; grants are optional and beneath `invite v4`/`connect <URL>` | Not arbitrary SDP signaling; coordinator connectivity does not prove target success. |
| Invite v5 ICE-assisted QUIC Genesis | Production | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | Stable EIM/APDF and other NAT.6 lab evidence; current v5 matched controls retained | Historical NAT↔Public WAN controls, not current feature-branch validation | Yes through `invite v5` and `connect <URL>` | ICE nomination is not authentication; broad destination-dependent NAT behavior is not guaranteed. |
| Invite v6 signed prediction lifecycle | Lab-only before | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | Four standard-binary authenticated Direct runs and responder regression | Current v6 WAN **NOT RUN** | Yes; bounded automatic selection on `invite v6`; `connect <URL>` validates wrapped transcript | Signed hint is still unverified; no signed live candidate revisions or compaction. |
| TCP and DCUtR | Standard transport and libp2p DCUtR | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | NAT.4 v4 Relay lab controls, TCP fallback and QUIC controls | TCP-only current WAN was not run in this gate | Native scheduler dials advertised TCP; DCUtR runs when Relay/candidate prerequisites exist | True TCP DCUtR Direct upgrade remains unconfirmed; TCP-only cold candidate discovery was zero in the documented setup. |
| QUIC | Standard default transport | **PRODUCTION INTEGRATED / VALIDATED** within prior gates; current v6 is QUIC | Current authenticated v6 Direct runs plus prior NAT.6 controls | Existing NAT↔Public WAN evidence; no current v6 remote run | Yes through the standard libp2p transport scheduler | QUIC Direct does not imply all NAT profiles are traversable. |
| Identity-bound WSS and WSS Relay | Standard transport and TLS identity binding | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | NAT.5 WSS lab; listener-sharing regression and Relay fallback evidence | Limited earlier WSS transport evidence; current WSS Relay WAN not run | Automatically available when a valid/reachable WSS candidate exists | WSS is conditional on network reachability; it does not create NAT traversal or public endpoints. |
| Shared UDP dispatcher and ICE engine | Standard dispatcher/Pion ICE | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | NAT.6.1/6.2 focused and NAT.6.3 lab evidence; current nomination/path matches | No current-checkpoint WAN ICE evidence | Yes under Invite v5/v6 lifecycle where candidates permit | One controlled receive owner; mismatched mappings can prevent nomination. |
| PCP/NAT-PMP/UPnP automatic mapping | Standard bounded optional port-mapping path (CLI default enabled) | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | NAT.6.4 lease-bound PCP Core result and cleanup; unsupported gateway control | No current WAN gateway validation | Yes when supported gateway and policy permit | Conditional gateway behavior; no universal CGNAT support. |
| Peer-assisted/coordinator-assisted Genesis | Production Coordination v2 plus optional signed grants | **PRODUCTION INTEGRATED / PARTIALLY VALIDATED** | NAT.3 multi-coordinator and NAT.6.4 coordinator controls | Prior stage WAN evidence; not repeated | Yes when peers advertise/consent to valid grants | Coordinator grants wake checks over signed candidates; cannot repair unknown destination mapping. |
| Relay fallback and Recovery | Standard Core | **PRODUCTION INTEGRATED / VALIDATED** within existing stage gates | Prior Relay, fallback, cancellation and warm-Recovery regressions; no changed code in this gate | Historical Recovery only; no current feature WAN recovery run | Yes under existing policy and bounded Recovery | Relay service/availability is conditional; never equate Relay with Direct. |
| Pion WebRTC DataChannel | Test-only POC | **DEFERRED WITH VERIFIED BLOCKER** for production transport | NAT.6.5 POC passed selected filtered-UDP DataChannel cells; matched Core v5 passed the EIM control and timed out in a UDP-only restricted fixture; APDM did not nominate | WebRTC WAN not run; public Ubuntu listener would not prove private-to-private | No production path | No authenticated PRNL Core Direct or incremental private-to-private result. Bridging Pion into libp2p Host would require a new transport/connection adapter and session lifecycle. |
| WebRTC signaling through temporary PRNL peer | Test-only/local signaling concepts only | **DEFERRED WITH VERIFIED BLOCKER** | No authenticated third-peer SDP/trickle lifecycle was validated | Not run | No production path | Coordination v2 is typed candidate/grant coordination, not general SDP/trickle signaling. A peer connection is not represented by the current libp2p transport lifecycle. |
| NAT Inspector | Partial source evidence only | **DEFERRED WITH VERIFIED BLOCKER** | Existing profile/known-fixture tests, but no complete user diagnostics lifecycle | Not applicable | No complete command/API | Reliable mapping/filtering classification requires independently attributable observations; unknown must remain unknown. NAT.8.1 remains owner. |

## Automatic strategy interaction

The standard runtime already combines native TCP/QUIC/WSS listeners with libp2p's transport and address selection, current PRNL candidate policy, ICE nomination over the shared UDP dispatcher for the Invite v5/v6 path, optional coordinator checks, and the established Direct→Relay/Recovery behavior. The integration change inserts one bounded predictive hint into that existing candidate/ICE/QUIC path; it does not create a second scheduler or worker. If the prediction is absent, stale, rejected, or fails, the normal v5 candidate path remains. Relay, Coordination, and Recovery retain their independent existing triggers and bounds.

No evidence justifies claiming automatic WSS Genesis when no reachable WSS candidate exists, true TCP-only cold traversal without candidates, or WebRTC fallback. Those are limits, not silently successful transport selection. Automatic router mapping remains an independent bounded option and is not evidence that the mapping succeeded unless the gateway reports an active lease and the resulting authenticated path works.

## Validation record

### Completed for this source checkpoint

- `python3 -B -m unittest lab.test_predictive_nat_models -v` — **PASS**, 9 focused offline equation/model tests after PSM correction.
- `GOMAXPROCS=1 GOMEMLIMIT=850MiB go test -p 1 -tags=pornaul_lab ./internal/node -run '^TestLaboratoryPSMUsesPublishedBaseStepAndCandidateBound$' -count=1` — **PASS**.
- `python3 -B -m lab.cli preflight` — **PASS** before the final PSM calibration; task isolation and host namespace controls passed, OOM counter 0.
- `python3 -B -m lab.cli calibrate` — **PASS**, 17 real-UDP packet vectors, no external network, cleanup passed; corrected PSM packet outcome 1/20.
- Standard-binary lab: four v6 PASS runs above and two same-topology v5 TIMEOUT controls. No Relay/WAN/Pion is inferred from these results.
- Production targeted tests, Invite tests, targeted Race, and standard binary build were previously run for production checkpoint `b2beedfdc8bd2f73ee7a24bf705938a5f62ff2f7`; see HANDOFF for exact commands and `PRNL-REG-V6-PREDICTIVE-001`.
- Final local integration gates on the current worktree: `GOMAXPROCS=1 GOMEMLIMIT=900MiB GOTMPDIR=/var/tmp/prnl-intgate-gotmp-final go test -p 1 ./... -count=1` — **PASS**, exit 0; `internal/node` completed in 319.120 s. `go vet -p 1 ./...` — **PASS**, exit 0.
- `GOMAXPROCS=1 GOMEMLIMIT=900MiB GOTMPDIR=/var/tmp/prnl-intgate-gotmp-final go test -race -p 1 ./internal/node -run '^TestInteractiveV6' -count=1` — **PASS**, 8.318 s.
- Standard Linux build `go build -p 1 -o /var/tmp/prnl-intgate-final-build-20261212/pornaul ./cmd/pornaul` — **PASS**; Windows amd64 cross-build with `CGO_ENABLED=0` to `.../pornaul.exe` — **PASS**. These outputs were built from the worktree at source revision `b2d2369eb990de3b415e71cb5b5bb20b9195ab4e`; `vcs.modified=true` because documentation and lab-test changes were uncommitted. They are compile checks, not clean deployable artifacts. The standard-binary lab binary used above was clean at `b2d2369...`, `vcs.modified=false`.
- `git diff --check` and JSON parsing for the mechanism index and predictive-method coverage — **PASS**. Graphify 0.9.53 rebuilt from the 391-file allowlist: **6,146 nodes, 16,674 edges, 278 aggregated communities**; generated `graph.html` is about 5.0 MiB and `graph.json` about 8.8 MiB. `python3 -B scripts/graphify_project.py --freshness` reported **CURRENT**. A focused query located Invite v6, prediction portfolio, responder tests and shared ICE references; conclusions were source-checked. The graph is navigation evidence only, not proof of runtime execution.

### Remaining gate and limits

- One local checkpoint and final Git cleanliness/ref verification are outstanding.
- Authorized current-checkpoint standard WAN validation on Arch↔Pornaul, including both Invite v6 orientations, authenticated identity/proof, Control, Ping/Chat, and Recovery if v6 connects, is **BLOCKED ON SEPARATE FEATURE-BRANCH PUBLICATION AUTHORIZATION**. The feature checkpoint has no published `origin/feature/...` ref and remote deployment must fetch/build from Git; do not transfer binaries or bypass that workflow. This is a publication-permission blocker, not a connectivity failure.

Physical Windows runtime remains **NOT RUN**. The public Pornaul endpoint is a NAT↔Public control, not evidence of private↔private traversal. No mixed-version WAN matrix or full Grand Challenge was run.

## Follow-up ownership

- **LAB.5:** use a new discriminating hypothesis before any interleaved PSM, variable-increment, bounded multi-candidate portfolio, or two-dependent-NAT test; prior invalid PSM outcomes are not baselines.
- **NAT.7.1 / Unified Genesis:** do not reimplement the now-standard N+1/EVM signed lifecycle. Evaluate additional discovery/strategies and preserve transport/Recovery interaction only under their existing gates.
- **NAT.7.2 Unified Invite:** signed live candidate revisions, readiness/symmetry, and message compaction remain open; current v6 is an additive wrapper, not that redesign.
- **NAT.8.1 NAT Inspector:** full mapping/filtering classification and user diagnostics remain open; retain explicit confidence, freshness, provenance, and `UNKNOWN`.
- **Grand Challenge:** compare authenticated Direct benefit to fixed matched baselines; preserve separate peer-only, STUN-assisted, coordinator-assisted, Relay-assisted Direct, and Relayed counts.

## References

- [Canonical mechanism inventory](research-to-production-inventory.md) and [machine-readable mechanism index](research-to-production-index.json).
- [NAT.6.4.1 predictive report and PSM correction](nat-6-4-1-predictive-probabilistic.md).
- [NAT Problem Knowledge Base](../NAT_PROBLEM_KNOWLEDGE_BASE.md) and [Regression Knowledge Base](../REGRESSION_KNOWLEDGE_BASE.md).
- [Original EVM/PSM paper (Huang et al.)](https://doi.org/10.2991/iccia-19.2019.49).
