# NAT.6.4.1 — Predictive and Probabilistic NAT Traversal

**Disposition:** Extended method-coverage block completed; stage remains **IMPLEMENTED / PARTIALLY VALIDATED**. Passive NAT-profile evidence and isolated offline/UDP research were added. No prediction strategy was enabled in production. Authenticated Core Direct using a predicted candidate, Invite proof, ICE nomination, WAN, public probes, and physical Windows runtime are **NOT RUN**.

## Scope and evidence boundary

- Base checkpoint: `6721982c387905c904c1546e59e20a51d4fbe4fe` on `feature/nat-6-4-1-predictive-probabilistic`.
- This extension evaluated methods beyond N+1, including the published EVM/PSM equations, under an offline model and a bounded real-UDP lab packet experiment.
- No candidate was fabricated as an observed endpoint. All prediction experiments used only synthetic mappings inside the task-owned isolated laboratory. No public endpoint, port scan, manual mapping, Relay, TURN, or production Core process was used.
- The measured quantities below are allocator-offset matches or delivered lab UDP markers. They are not ICE nominations, authenticated PRNL connections, or general NAT success rates.
- Historical NAT.6.2/6.3/6.4 Core results are reused only as prior context and are not new predictor validation.

## Architecture audit and implementation

`NATBehaviorProfile` already separates mapping behavior, freshness, socket/network generations, and peer-specific authenticated path evidence. This change adds the local socket port to the bounded mapping sample and exposes a low-confidence local-port versus mapped-port comparison. It does **not** infer endpoint-independent mapping from port preservation, and it never marks a prediction eligible.

Allocator sequence now remains `unknown` in production profile output. Passive STUN and Identify observations do not prove that each observation created a new NAT mapping, do not reveal mappings created by unrelated applications, and cannot distinguish a reused mapping from a new allocation. Sorting such observations by time and calling the result sequential would overstate the evidence. A complete allocation-event source would be required before classifying sequential or variable-increment allocation.

Filtering remains `unknown`; absence of an unsolicited response is not used to classify filtering. The profile stays bounded by its existing sample count, TTL, and generation rules and remains local in-memory diagnostics. No candidate ranking, dial order, attempt budget, or production policy changed.

The pinned Invite v5 path was rechecked. Its ICE candidates are bound to the signed v4 candidate set. That v5 rule is unchanged. A separate signed v6 prediction envelope could carry explicit `predicted-unverified` provenance, but it was not implemented: the packet experiment validates only a synthetic allocator profile, while PRNL has no target-scoped allocation trace or validated rate estimator that can safely generate a real Core prediction. A v6 message by itself would not solve that evidence gap. Core Direct remains unvalidated for predicted candidates; this is not reported as a v5 regression.

## Method coverage matrix

Status labels are scoped to the method and evidence layer in each row. `INTEGRATED` means passive evidence support only where stated, not active prediction policy.

| Method | Status | Preconditions and evidence | Disposition / limits |
|---|---|---|---|
| Sequential N+1 | **RESEARCHED, SIMULATED, LAB VALIDATED** | Requires sequential, non-preserving allocation and no intervening mapping that consumes the predicted port. Existing strict APDM/APDF packet control plus the matched asymmetric packet series below. | Conditional test-model result only. It is not inferred from ADM/APDM or a STUN sample. **CORE VALIDATED: NOT RUN.** |
| Variable increment allocation | **RESEARCHED, SIMULATED, NOT RUN** | A repeating increment cycle needs at least two exact cycles and stable phase. The bounded model shows one hidden concurrent allocation breaks phase alignment. | No validated lab allocator fixture or observation source. Extending the production classifier from generic STUN samples would be misleading. |
| Port preservation | **RESEARCHED, LAB VALIDATED, INTEGRATED (passive observation)** | Existing packet calibration verifies the emulator's preserve-allocation mode. Core now records observed equality/mismatch between local and mapped ports with low confidence. | Port preservation is independent of mapping/filtering class; one match is not an allocator classification. It authorizes no candidate prediction. |
| Original EVM equation | **RESEARCHED, SIMULATED, LAB VALIDATED (packet model)** | Huang et al. Eq. 3 is evaluated as printed with explicit nearest-integer quantization. In the 20-seed asymmetric UDP series it delivered the reverse marker in 1/20 runs. | Result depends on a Poisson rate estimated from synthetic allocation gaps; no Core or real-NAT evidence. **CORE VALIDATED: NOT RUN.** |
| Original PSM equation | **RESEARCHED, SIMULATED, LAB VALIDATED (packet model)** | Huang et al. Eq. 4 is evaluated as printed; interval counts use the mathematically equivalent bounded Poisson count sampler. It delivered the reverse marker in 8/20 runs in the same synthetic profile. | The publication's pseudocode resets the elapsed time and omits the negative sign for `log(U)`; Eq. 4 also leaves integer quantization and some indices unclear. The implementation records those ambiguities rather than claiming a line-for-line reproduction. **CORE VALIDATED: NOT RUN.** |
| Birthday/set-intersection models | **RESEARCHED, SIMULATED, REJECTED for active traversal** | Exact finite-domain set-intersection math; a single endpoint-dependent mapping is one-dimensional in the model, two independent mappings require a tuple-space intersection. | Useful as an upper-bound explanation only. Candidate sets needed for high two-NAT probability exceed bounded connectivity checks and become scan-like. No active probing performed. |
| Adaptive statistical prediction | **RESEARCHED, SIMULATED, NOT RUN** | MLE rate, recent-window sensitivity, and over-dispersion moments were evaluated under stationary and shifted Poisson streams. | Recent windows did not robustly improve the fixed synthetic rate-shift case. The real Core cannot observe unrelated NAT allocations, so no reliable target allocation rate is available. |
| Asymmetric NAT traversal | **RESEARCHED, SIMULATED, LAB VALIDATED (one profile)** | Packet series: A APDM/APDF, B EIM/EIF, independent observer IP, fixed synthetic allocation stream. Historical Core matrices are separate. | Demonstrates a one-sided prediction case only. Two endpoint-dependent NATs need both mapping predictions to align; **predictive two-hard-NAT packet/Core validation: NOT RUN**. |
| Peer-reflexive discovery / triggered checks | **RESEARCHED, NOT RUN as a predictive strategy** | RFC 8445 and pinned Pion ICE define reactive peer-reflexive learning from an arriving authenticated check. Historical NAT.6 runs did not report a peer-reflexive candidate in successful cells. | Not a predictor for an unseen mapping. No new candidate or Core experiment was needed for this question. |
| Adaptive candidate refresh / revisions | **RESEARCHED, SIMULATED, NOT RUN** | Mapping-age sensitivity was modeled; existing profile freshness and network/socket generation invalidation were audited. | Refreshing an observer mapping does not reveal an APDM peer mapping. Invite v5 is a signed snapshot and has no predicted-candidate revision exchange. Broader revision/readiness belongs to NAT.7.2. |
| Combined model portfolio | **RESEARCHED, SIMULATED, NOT RUN at packet/Core level** | Offline union of N+1, EVM, PSM and a recent EVM under a fixed four-distinct-candidate budget. | Synthetic match improves at higher modeled rates, but active attempts alter APDM allocation state; ordering and candidate-pair feedback must be validated before any packet/Core claim. No attempt budget was raised. |
| Double-delay EVM/PSM and randomized-NAT heuristics | **RESEARCHED, NOT RUN** | 2022 paper includes provider-specific delay adjustments and a random-allocation heuristic that opens many ports in chunks. | Their operator assumptions and attempt costs do not establish a safe PRNL strategy. Broad probing is out of scope. |
| PCP / automatic mapping | **CORE VALIDATED historically; not a predictor** | NAT.6.4 reported one Core Direct result through a lease-bound port-mapping candidate and ordinary Genesis fallback. | Kept distinct from prediction and not repeated. Gateway support is conditional. |

## Offline comparisons

The reproducible JSON is [`nat-6-4-1-method-coverage.json`](nat-6-4-1-method-coverage.json). Command: `python3 -B -m lab.predictive_nat_models --trials 20000 --seed 641401`. The simulation uses a unit-step allocator plus independently interleaved homogeneous Poisson allocations, 20 training intervals, and an 80 ms signaling delay. It is a stated synthetic model, not evidence that a particular NAT follows it.

| Assumed background allocation rate | N+1 exact offset | EVM exact offset | PSM exact offset | Four-candidate union | Two-hard-NAT union under independence |
|---:|---:|---:|---:|---:|---:|
| 0/s | 100.00% | 100.00% | 0.00% | 100.00% | 100.00% |
| 1/s | 91.31% | 89.72% | 2.67% | 91.63% | 83.96% |
| 10/s | 40.28% | 34.94% | 23.03% | 69.51% | 48.32% |
| 50/s | 1.21% | 15.34% | 13.81% | 37.06% | 13.73% |

The union is not a free improvement: it uses up to four distinct guesses, depends on a stationary-rate assumption, and ignores the fact that attempts themselves may allocate new APDM mappings. Under rate shift, recent-window estimates were not consistently closer to the next mapping. For two hard NATs, the table squares the one-side match fraction only as an explicit independent/equal-distribution assumption.

The original paper's small Mininet/D-ITG experiments report EVM/PSM outcomes under its own allocation traffic and timing assumptions. Those published results were not treated as transferable PRNL rates. PSM's pseudocode ambiguity is retained in the machine-readable report and below.

## Research sources checked

- Huang et al., [the original EVM/PSM paper](https://doi.org/10.2991/iccia-19.2019.49) ([publisher copy](https://www.atlantis-press.com/article/125913141.pdf)): the offline implementation evaluates the printed EVM Eq. 3 and PSM Eq. 4; it records the PSM pseudocode/index and integer-quantization ambiguities instead of claiming exact reproduction of an underspecified implementation.
- [RFC 4787](https://www.rfc-editor.org/rfc/rfc4787) and [RFC 7857](https://www.rfc-editor.org/rfc/rfc7857): mapping and filtering behavior are separate dimensions. The test model labels are not treated as universal implementation conformance.
- [RFC 5780](https://www.rfc-editor.org/rfc/rfc5780): behavior-discovery observations describe the tested path and do not prove that an endpoint-dependent mapping is reusable toward a different peer.
- [RFC 5128](https://datatracker.ietf.org/doc/html/rfc5128#section-3.5) and Guha et al., [the 2005 USENIX NAT traversal study](https://www.usenix.org/legacy/event/imc05/tech/full_papers/guha/guha_html/index.html): prior NAT traversal work motivates explicit mapping assumptions and distinguishes traversal mechanisms from general reachability guarantees.
- [RFC 8445](https://www.rfc-editor.org/rfc/rfc8445): peer-reflexive candidates and triggered checks are reactive ICE behavior; they cannot predict a mapping before an authenticated connectivity check arrives.
- [RFC 6056](https://www.rfc-editor.org/rfc/rfc6056): transport port randomization is relevant evidence that port sequences may resist prediction, but operating-system ephemeral-port allocation is not a NAT mapping model and was not conflated with one.
- Keller et al., [Edge-Case Integration into Established NAT Traversal Techniques](https://downloads.hci.informatik.uni-wuerzburg.de/2022-icce-keller.pdf), and the [Pion ICE implementation](https://github.com/pion/ice): used as comparative research/implementation references; neither substitutes for validating the particular PRNL Core path and test NAT profile.

## Isolated UDP packet comparison

`PacketVectorTests.test_bounded_predictor_packet_pairs_on_asymmetric_apdm_eim` ran inside the supported isolated lab launcher as part of `python3 -B -m lab.cli calibrate`.

- 20 fixed seeds (`641401`–`641420`) per method; each method used the same synthetic training and delay allocation history for a given seed, with fresh emulator/NAT state between runs.
- A: APDM/APDF, seeded-sequential mapped ports. B: EIM/EIF. The STUN-style observation actor had an IP different from both peers.
- One predicted endpoint was tried per run. The packet outcome was independently checked against the actual peer-specific APDM socket mapping. No spray or multi-candidate retry loop was used.
- Bidirectional UDP marker delivery: **N+1 2/20; EVM 1/20; PSM 8/20**. The mapping check and packet delivery agreed in all runs. A→B on the EIM/EIF side was available; the tested predicted return path depended on matching A's peer-specific mapped port.
- These are deterministic outcomes for 20 selected synthetic seeds. They are not a statistical result, not an authenticated connection, and not a two-hard-NAT result. The PSM count is useful evidence that a non-N+1 method can match a controlled allocator model; it is insufficient to justify production activation or a general efficacy claim.

The pre-existing observer-facing APDM/APDF control still failed while a single exact-next candidate passed in its seeded sequential packet vector (NAT-PROB-015). The new batch varies controlled background allocation and one-sided mapping behavior; it does not replace the previous baseline.

## Asymmetry, lifecycle, and candidate signaling

One endpoint-dependent mapping can make candidate prediction a one-sided problem if the other side's mapping and filtering are permissive. With two independent endpoint-dependent allocators, each side needs a candidate that matches the other's peer-specific mapping at the same time. The offline square is only an upper-bound product model; this stage did not produce a packet-validated or authenticated two-hard-NAT predictor result.

Peer-reflexive discovery is reactive: an authenticated ICE check must first arrive. Candidate refresh can renew evidence freshness, but cannot turn an observer-facing APDM mapping into a target-facing mapping. A candidate revision requires a signed update/readiness lifecycle. NAT.7.2 remains the place to design that lifecycle; no wire schema was changed here.

The EVM/PSM packet result is a lab-only mathematical predictor with synthetic `lambda`. PRNL's current Core sees its own STUN/Identify observations, not every unrelated mapping allocated by the NAT. The new `NATBehaviorProfile` therefore exposes low-confidence preservation observations and keeps allocator sequence UNKNOWN. It does not derive a synthetic rate or emit prediction candidates. This is the concrete blocker to honest Core v6 population at this stage—not merely v5's current allowlist. v5 remains unchanged. A future v6 must carry signed, explicitly unverified prediction provenance, exact participant/session binding, short monotonic freshness, generation, confidence/basis, bounded count, and cancellation without changing authentication or Invite proof.

## Security, cost, and integration disposition

- No blind port spraying, arbitrary endpoint claims, public probes, external STUN, Relay/TURN, or static mappings were used.
- Offline portfolio size is capped at four unique candidates; UDP packet trials used one candidate per method per run. No production attempt budget changed.
- Predictions remain untrusted hints. Signature origin does not prove endpoint ownership or reachability; only ICE delivery plus subsequent expected-Peer-ID authentication and valid Invite proof can establish PRNL success.
- No EVM, PSM, random, Birthday, or combined strategy is integrated into production selection. The bounded profile observation code is diagnostic only.
- No Invite v5 behavior, v5 allowlist, candidate validation, consent, authentication, session proof, deadlines, cancellation, Relay fallback, dependency, Freeze tag, or Data Plane ref was changed.

## Validation

| Check | Result |
|---|---|
| `python3 -B -m lab.cli preflight` | **PASS** — rootless isolated namespace available; external access disabled; host namespace unchanged; OOM counter 0. `MemAvailable` ~1.23 GB, swap free ~7.11 GB, memory PSI avg10 0.29%, task filesystem free ~14.12 GB. |
| `python3 -B -m lab.cli calibrate` | **PASS**, 16 real-UDP packet vectors, including the 60 bounded predictor pair trials (20 seeds × 3 methods); cleanup PASS, external network disabled, production runtime false, host namespace unchanged. Post-run OOM counter 0. |
| `python3 -B -m unittest lab.test_predictive_nat_models -v` | **PASS**, 9 tests for finite-domain bounds, original equation transcription, deterministic PSM, rate estimation/dispersion, sequence/preservation limits, rate shift, mapping freshness, variable-cycle phase, and bounded random guess probability. |
| `python3 -B -m lab.predictive_nat_models --trials 20000 --seed 641401` | **PASS** — emitted reproducible, offline-only JSON at `docs/reports/nat-6-4-1-method-coverage.json`. |
| `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./internal/node -run 'TestNATAllocator|TestNATBehaviorClassification|TestNATBehaviorStability|TestNATBehaviorExpiredSamples|TestNATProfilerBounds' -count=1` | **PASS**, package compiled; focused NAT profile tests passed. |
| Race, full Go suite, vet, Linux/Windows builds | **NOT RUN** — no new goroutines, protocol, transport, lifecycle, dependency, or platform-specific code was added; this is a bounded profile-field change. |
| Invite v6/Core Direct, ICE nomination, proof, Control/Ping/Chat | **NOT RUN** — no candidate prediction source is available in production without inventing allocation/rate evidence. |
| WAN/public predictive probes/physical Windows | **NOT RUN** — excluded by authorization and scope. |

No Go build was run concurrently with the lab calibration. No setup failure or task-owned process remains. Elapsed time and repeated historical build counts were not measured.

## Result and next gate

The experiment demonstrates that PSM can match more peer-specific mappings than N+1 in a constrained, one-sided synthetic profile, while EVM did not in this 20-seed packet batch. The offline comparison also shows that any gain depends strongly on the assumed traffic rate and PSM/EVM interpretation. This is enough to keep the methods in research, not enough to claim Core Direct improvement or safely enable prediction. Variable-increment, active model portfolios, two-hard-NAT prediction, and authenticated predicted-candidate Core runs remain open.

Keep NAT.6.4.1 **PARTIALLY VALIDATED / NO ACTIVE PRODUCTION PREDICTOR**. A future Core experiment needs an isolated signed v6 prototype and a bounded, independently evidenced synthetic allocation trace; it must compare against the same v5/N+1 baseline and verify ICE nomination, exact socket/path match, expected Peer ID, Invite proof, Direct transport, Control, bidirectional Ping/Chat, and cleanup. Do not start NAT.6.5 or claim a generalized prediction success rate from this checkpoint.
