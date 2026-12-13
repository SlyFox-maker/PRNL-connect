# NAT.6.4.1 — Predictive and Probabilistic NAT Traversal

**Disposition at NAT.6.4.1 closure:** **CLOSED — IMPLEMENTED / PARTIALLY VALIDATED; not a full pass.** A Linux-only test build exercised signed, untrusted prediction envelopes through the then test-only v5/ICE/Genesis lifecycle. N+1/EVM passed selected authenticated Core Direct cases; the original PSM Core attempt used an incorrect formula and is invalidated. A tested two-APDM case did not nominate. Predictors were not in standard runtime at that checkpoint. WAN, public probes, and physical Windows runtime were **NOT RUN**.

> **Historical-stage note:** the disposition above reflects NAT.6.4.1 at its closure checkpoint. A later Research-to-Production Integration Gate introduced bounded N+1/EVM and a signed Invite v6 envelope in the standard build; see [`research-to-production-integration.md`](research-to-production-integration.md). The PSM packet/Core results in the original report were produced by a test-only formula that omitted the equation's base step and are superseded by the correction below.

## Scope and evidence boundary

- Base checkpoint: `6721982c387905c904c1546e59e20a51d4fbe4fe` on `feature/nat-6-4-1-predictive-probabilistic`.
- This continuation evaluated methods beyond N+1, including the published EVM/PSM equations, using offline simulations, bounded real-UDP packets, and task-owned Core processes in isolated namespaces.
- No candidate was labeled as observed. All predictions used only synthetic mappings and an independent observer inside the task-owned lab. No public endpoint, port scan, manual mapping, Relay, TURN, or standard production Core process was used.
- Packet-vector rates below are fixed-seed allocator/marker outcomes. Core rows below are individual isolated experiments, not general NAT success rates.
- Historical NAT.6.2/6.3/6.4 Core results are reused only as prior context and are not new predictor validation.

## Architecture audit and implementation

`NATBehaviorProfile` already separates mapping behavior, freshness, socket/network generations, and peer-specific authenticated path evidence. This change adds the local socket port to the bounded mapping sample and exposes a low-confidence local-port versus mapped-port comparison. It does **not** infer endpoint-independent mapping from port preservation, and it never marks a prediction eligible.

Allocator sequence now remains `unknown` in production profile output. Passive STUN and Identify observations do not prove that each observation created a new NAT mapping, do not reveal mappings created by unrelated applications, and cannot distinguish a reused mapping from a new allocation. Sorting such observations by time and calling the result sequential would overstate the evidence. A complete allocation-event source would be required before classifying sequential or variable-increment allocation.

Filtering remains `unknown`; absence of an unsolicited response is not used to classify filtering. The profile stays bounded by its existing sample count, TTL, and generation rules and remains local in-memory diagnostics. No candidate ranking, dial order, attempt budget, or production policy changed.

The pinned Invite v5 path is unchanged: ICE candidates remain bound to the signed v4 candidate set. Under the explicitly authorized test-only extension, `pornaul_lab && linux` builds wrap signed v5 Invite/Accept messages in a separate signed v6 research envelope carrying one `predicted-unverified` candidate. The ordinary build has no v6 command or parser; the standard-build isolation regression passes. The wrapper binds the prediction to the v5 session, signed shared-socket tuple, network/socket generations, bounded lifetime and candidate policy. It installs the hypothesis before starting the existing ICE worker; default v5 entry points still start that worker immediately.

Two setup/instrumentation defects were corrected during this continuation: predictions can bind through the signed srflx candidate's related local tuple when private host candidates are excluded; and the v6 CLI normalizer exists only in the lab build, because the standard normalizer correctly rejects unknown v6. A separate lab evidence parser had rejected `predicted-n_plus_1` because its source-name allowlist omitted `_`; it now accepts the bounded model name and tests both signed Invite and Accept envelopes. CLI `--output FILE` intentionally removes diagnostic fields, so model/provenance/counts are now taken from the signed envelope rather than false default offset/status values. None of these changes alters the standard v5 wire format, policy, or dial order.

## Method coverage matrix

Status labels are scoped to the method and evidence layer in each row. `INTEGRATED` means passive evidence support only where stated, not active prediction policy.

| Method | Status | Preconditions and evidence | Disposition / limits |
|---|---|---|---|
| Sequential N+1 | **RESEARCHED, SIMULATED, LAB VALIDATED, CORE VALIDATED (test-only)** | Requires sequential, non-preserving allocation and no intervening mapping that consumes the predicted port. One authenticated Direct Core run passed for A APDM/APDF ↔ B EIM/EIF; same topology/seed v5 timed out. A separate one-sided packet control independently matched the source tuple. | One Core seed/direction only. Two-sided APDM was attempted and timed out; do not generalize. Not production-integrated. |
| Variable increment allocation | **RESEARCHED, SIMULATED, NOT RUN** | A repeating increment cycle needs at least two exact cycles and stable phase. The bounded model shows one hidden concurrent allocation breaks phase alignment. | No packet-validated variable-increment Core fixture or attributable production allocation source. No production classifier added. |
| Port preservation | **RESEARCHED, LAB VALIDATED, INTEGRATED (passive observation)** | Existing packet calibration verifies the emulator's preserve-allocation mode. Core now records observed equality/mismatch between local and mapped ports with low confidence. | Port preservation is independent of mapping/filtering class; one match is not an allocator classification. It authorizes no candidate prediction. |
| Original EVM equation | **RESEARCHED, SIMULATED, LAB VALIDATED (packet model), CORE VALIDATED (test-only)** | Huang et al. Eq. 3 uses explicit nearest-integer quantization. It delivered the packet marker in 1/20 synthetic runs. Test-only Invite v6 produced authenticated Direct in three independent seeds across both Invite orientations, always with one APDM/APDF side and one EIM/EIF side. | Small fixed lab series only; no advantage over N+1 is established in the sequential profile. Not production-integrated and not real-NAT evidence. |
| Original PSM equation | **RESEARCHED, SIMULATED, LAB VALIDATED (corrected packet model), CORE NOT RUN** | The old `8/20` packet result and Core timeout are invalid: the test-only formula omitted the equation's base `+s` port step. The corrected implementation delivered the marker in **1/20** fixed synthetic seeds. A corrected Core attempt failed before IPC readiness and produced no network evidence. | The corrected packet result does not show incremental utility over N+1/EVM. The Core outcome is setup `NOT RUN`, not connectivity `TIMEOUT`. Formula and source pseudocode ambiguity remain documented; no production PSM activation is justified. |
| Birthday/set-intersection models | **RESEARCHED, SIMULATED, REJECTED for active traversal** | Exact finite-domain set-intersection math; a single endpoint-dependent mapping is one-dimensional in the model, two independent mappings require a tuple-space intersection. | Useful as an upper-bound explanation only. Candidate sets needed for high two-NAT probability exceed bounded connectivity checks and become scan-like. No active probing performed. |
| Adaptive statistical prediction | **RESEARCHED, SIMULATED, NOT RUN** | MLE rate, recent-window sensitivity, and over-dispersion moments were evaluated under stationary and shifted Poisson streams. | Recent windows did not robustly improve the fixed synthetic rate-shift case. The real Core cannot observe unrelated NAT allocations, so no reliable target allocation rate is available. |
| Asymmetric NAT traversal | **RESEARCHED, SIMULATED, LAB VALIDATED, CORE VALIDATED (one-sided); two-sided CORE: TIMEOUT** | One APDM/APDF side and one EIM/EIF side passed in both Invite orientations with EVM; N+1 passed one direction. The tested two-APDM/APDF N+1 run carried signed predictions on both sides but failed ICE nomination. Offline packet inspection found 0/16 exact outbound tuple matches per side and no exact inbound target tuple. | Results apply to this transparent sequential reference and selected seeds. They do not establish universal failure/success for ADM/APDM or physical NATs. Two-sided prediction remains unresolved. |
| Peer-reflexive discovery / triggered checks | **RESEARCHED, NOT RUN as a predictive strategy** | RFC 8445 and pinned Pion ICE define reactive peer-reflexive learning from an arriving authenticated check. | It cannot predict a mapping before a check arrives. No new production candidate or revision mechanism added. |
| Adaptive candidate refresh / revisions | **RESEARCHED, SIMULATED, NOT RUN** | Mapping-age sensitivity was modeled; freshness and network/socket generation binding were audited and exercised by existing Core lifecycle tests. | Refreshing an observer mapping does not reveal a destination-specific peer mapping. A live signed revision/readiness protocol remains NAT.7.2 work. |
| Combined model portfolio | **RESEARCHED, SIMULATED, NOT RUN at packet/Core level** | Offline union of N+1, EVM, PSM and a recent EVM under a fixed four-distinct-candidate budget. | Synthetic match improves at higher modeled rates, but active attempts alter APDM allocation state; ordering and candidate-pair feedback must be validated before any packet/Core claim. No attempt budget was raised. |
| Double-delay EVM/PSM and randomized-NAT heuristics | **RESEARCHED, NOT RUN** | 2022 paper includes provider-specific delay adjustments and a random-allocation heuristic that opens many ports in chunks. | Their operator assumptions and attempt costs do not establish a safe PRNL strategy. Broad probing is out of scope. |
| PCP / automatic mapping | **CORE VALIDATED historically; not a predictor** | NAT.6.4 reported one Core Direct result through a lease-bound port-mapping candidate and ordinary Genesis fallback. | Kept distinct from prediction and not repeated. Gateway support is conditional. |

## Offline comparisons

The reproducible JSON is [`nat-6-4-1-method-coverage.json`](nat-6-4-1-method-coverage.json). Command: `python3 -B -m lab.predictive_nat_models --trials 20000 --seed 641401`. The simulation uses a unit-step allocator plus independently interleaved homogeneous Poisson allocations, 20 training intervals, and an 80 ms signaling delay. It is a stated synthetic model, not evidence that a particular NAT follows it.

| Assumed background allocation rate | N+1 exact offset | EVM exact offset | Corrected PSM exact offset | Four-candidate union | Two-hard-NAT union under independence |
|---:|---:|---:|---:|---:|---:|
| 0/s | 100.00% | 100.00% | 100.00% | 100.00% | 100.00% |
| 1/s | 91.31% | 89.73% | 88.46% | 91.55% | 84.03% |
| 10/s | 40.29% | 34.94% | 32.20% | 65.80% | 43.29% |
| 50/s | 1.21% | 15.34% | 13.99% | 34.95% | 12.21% |

The corrected PSM columns replace, rather than add to, the prior values. The union is not a free improvement: it uses up to four distinct guesses, depends on a stationary-rate assumption, and ignores the fact that attempts themselves may allocate new APDM mappings. Under rate shift, recent-window estimates were not consistently closer to the next mapping. For two hard NATs, the final column is the simulated joint union match fraction under the stated independent allocator assumption.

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
- Original recorded bidirectional UDP marker delivery was **N+1 2/20; EVM 1/20; PSM 8/20**. The PSM result is superseded because that implementation omitted `+s`; corrected PSM is **1/20** on the same fixed seed set. N+1/EVM counts are unchanged.
- These are deterministic outcomes for 20 selected synthetic seeds. They are not a statistical result, an authenticated connection, or a two-hard-NAT result. Corrected PSM did not show additional practical utility over the other bounded methods.

The pre-existing observer-facing APDM/APDF control still failed while a single exact-next candidate passed in its seeded sequential packet vector (NAT-PROB-015). The new batch varies controlled background allocation and one-sided mapping behavior; it does not replace the previous baseline.

## Asymmetry, lifecycle, and candidate signaling

### Authenticated Core experiments

The authorized test-only Invite v6 wrapper resolved the v5 signed-candidate boundary without changing v5 wire semantics. Every row used two fresh task-owned Cores in isolated namespaces, an independent local observer, no coordinator, Relay, TURN, static mapping, or manual forwarding. The v6 predictions were signed, session-bound, explicitly `predicted-unverified` hypotheses. A successful prediction did not itself establish connectivity: success required ICE nomination, a QUIC path matching the nominated shared-socket endpoint, expected Peer ID authentication, session proof, application checks, and cleanup.

| Protocol/model | Seed and direction | Prediction/packet evidence | ICE / authenticated Core | Result |
|---|---|---|---|---|
| v5 baseline, A APDM/APDF ↔ B EIM/EIF | 641410, A→B | Existing signed candidates only; peer-specific check did not nominate. | No nomination or authenticated path. | **TIMEOUT**; matched baseline for the v6 N+1 run. |
| v6 N+1, same topology | 641410, A→B | Signed prediction present. Independent capture showed exact A predicted source tuple on 61/61 outbound packets and the expected inbound destination tuple on 59/67; B exact outbound 46/46 and inbound 47/47. These counts are packet tuples, not candidate-delivery rates. | ICE nominated; nominated endpoint matched QUIC socket path. Authenticated Direct QUIC, expected Peer ID, session proof, Control, bidirectional Ping/Chat, and cleanup passed (about 2.143 s). | **PASS** in this one-sided model/seed. |
| v6 EVM, A APDM/APDF ↔ B EIM/EIF | 641412, A→B | Signed EVM prediction correlated with the peer mapping in capture. | ICE/path match and authenticated Direct QUIC, proof, Control, bidirectional Ping/Chat, cleanup passed (about 2.162 s). | **PASS**. |
| v6 EVM, same mapping placement, independent seed | 641415, A→B | Prediction mapping match confirmed. | Same authentication, proof, ICE, application, and cleanup checks passed. | **PASS**. |
| v6 EVM, inverse placement and Invite orientation | 641414, A EIM/EIF ↔ B APDM/APDF | B-side prediction mapping match confirmed. | B→A authenticated Direct QUIC, ICE/path match, proof, Control, bidirectional Ping/Chat, cleanup passed (about 2.169 s). | **PASS**. |
| v6 PSM (historical invalid formula), A APDM/APDF ↔ B EIM/EIF | 641411, A→B | Candidate used a formula without Eq. 4's base `+s` term. | No valid PSM conclusion can be drawn. | **INVALIDATED**; do not count as a PSM Core timeout. |
| v6 N+1, APDM/APDF on both sides | 641413, A→B | Both signed predictions were confirmed in the retained envelopes. Each side had exact predicted outbound source tuple 0/16 and no exact inbound destination tuple (A 0/106, B 0/44). | No nomination or authenticated path. | **TIMEOUT**. One same-seed evidence-retention replay was used to resolve envelope attribution; it is not an independent run. |

The EVM passes show that a predicted-candidate path can reach authenticated Core Direct for selected one-sided APDM/APDF↔EIM/EIF cases. They do not establish that EVM outperforms N+1. The two-APDM result is a measured timeout for the tested profile, not a universal impossibility claim. PSM results in the original report are superseded: after restoring `+s`, its packet outcome was 1/20; a corrected Core run did not start a usable daemon or reach IPC, so there is no corrected PSM Core outcome.

One endpoint-dependent mapping can make prediction a one-sided problem if the other side's mapping and filtering are permissive. With two independent endpoint-dependent allocators, both predictions must match peer-specific mappings at the same time. The offline product estimate is only a model assumption; the Core run confirms that this tested two-APDM candidate pair did not nominate.

Peer-reflexive discovery is reactive: an authenticated ICE check must first arrive. Candidate refresh can renew evidence freshness, but cannot turn an observer-facing APDM mapping into a target-facing mapping. A candidate revision requires a signed update/readiness lifecycle. NAT.7.2 remains the place to design that lifecycle; no wire schema was changed here.


### NAT behavior discovery and Inspector implications

The Core can safely retain a fresh mapped endpoint only with its observer/destination, transport, socket and network generation provenance. Packet captures in this isolated lab additionally expose peer-specific flow tuples. Those observations do not disclose all unrelated mappings created by a NAT. An observer can report its own tested path; it cannot establish an unseen peer-destination mapping, allocation sequence/rate, hidden concurrent allocations, or general filtering class. Unsupported or unobserved properties must remain `UNKNOWN`.

For a future NAT Inspector, report the exact observation and confidence/freshness boundary, and keep controlled packet-model calibration distinct from user-device classification. Do not reconstruct allocation history from sparse endpoint changes or feed unknown allocator rates into prediction. No observer expansion, NAT classifier, or Inspector UI/API was added here.

## Security, cost, and integration disposition

- No blind port spraying, arbitrary endpoint claims, public probes, external STUN, Relay/TURN, or static mappings were used.
- Offline portfolio size is capped at four unique candidates; UDP packet trials used one candidate per method per run. No production attempt budget changed.
- Predictions remain untrusted hints. Signature origin does not prove endpoint ownership or reachability; only ICE delivery plus subsequent expected-Peer-ID authentication and valid Invite proof can establish PRNL success.
- At NAT.6.4.1 closure, no predictor was integrated; the subsequent Integration Gate added only N+1/EVM to the standard lifecycle. PSM, random/Birthday probing, and multi-candidate union remain inactive.
- At this historical checkpoint, Invite v6 existed only under `pornaul_lab && linux`; the later standard-build lifecycle is described in the Integration Gate report. Invite v5 behavior, consent, authentication, session proof, deadlines, cancellation, Relay fallback, and dependency set remained unchanged.

## Validation

| Check | Result |
|---|---|
| `python3 -B -m lab.cli preflight` | **PASS** — rootless isolated namespace available; external access disabled; host namespace unchanged; OOM counter 0. `MemAvailable` ~1.23 GB, swap free ~7.11 GB, memory PSI avg10 0.29%, task filesystem free ~14.12 GB. |
| `python3 -B -m lab.cli calibrate` | **PASS**, 16 real-UDP packet vectors, including the 60 bounded predictor pair trials (20 seeds × 3 methods); cleanup PASS, external network disabled, production runtime false, host namespace unchanged. Post-run OOM counter 0. |
| `python3 -B -m unittest lab.test_predictive_nat_models -v` | **PASS**, 9 tests for finite-domain bounds, original equation transcription, deterministic PSM, rate estimation/dispersion, sequence/preservation limits, rate shift, mapping freshness, variable-cycle phase, and bounded random guess probability. |
| `python3 -B -m lab.predictive_nat_models --trials 20000 --seed 641401` | **PASS** — emitted reproducible, offline-only JSON at `docs/reports/nat-6-4-1-method-coverage.json`. |
| `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./internal/node -run 'TestNATAllocator|TestNATBehaviorClassification|TestNATBehaviorStability|TestNATBehaviorExpiredSamples|TestNATProfilerBounds' -count=1` | **PASS**, package compiled; focused NAT profile tests passed. |
| `python3 -B -m unittest lab.test_lab -v` | **PASS**, 107 tests including signed v6 model-sidecar attribution regression. |
| `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOTMPDIR=/var/tmp/prnl-nat641-gotmp go test -p 1 -tags=pornaul_lab ./internal/invite ./internal/node ./cmd/pornaul -run '^(TestLaboratoryInviteV6|TestLaboratoryPrediction|TestLaboratoryInviteV6CommandIsBoundedAndExplicit|TestLaboratoryAutomationNormalizerAcceptsOnlyLabV6EnvelopePath)' -count=1` | **PASS**. |
| `go test -p 1 ./cmd/pornaul -run '^TestStandardBuildDoesNotExposeLaboratoryInviteV6$' -count=1` and the corresponding `-tags=pornaul_lab` `TestLaboratoryInviteV6CommandIsBoundedAndExplicit` | **PASS**, rerun after the final build-tagged response-version guard. |
| `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOTMPDIR=/var/tmp/prnl-nat641-gotmp go test -p 1 ./... -count=1` | **PASS** before the final CLI-only compile-time response-version guard; that final delta was covered by the two targeted build-variant tests above. |
| `go test -race -p 1 ./internal/node -run '^TestInteractiveV5' -count=1`; `go test -race -p 1 -tags=pornaul_lab ./internal/node -run '^TestLaboratoryPrediction' -count=1` | **PASS** before the final CLI-only guard; no concurrent Core/lifecycle code changed afterward. |
| `go vet -p 1 ./...` | **PASS** before the final CLI-only compile-time guard. |
| Standard Linux build; `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOTMPDIR=/var/tmp/prnl-nat641-gotmp CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -o /var/tmp/prnl-nat641-final-build/pornaul-windows.exe ./cmd/pornaul` | **PASS**; Windows build was rerun after the final guard. Physical Windows runtime | **NOT RUN**. |
| Test-only Invite v6/Core Direct, ICE nomination, proof, Control/Ping/Chat | **PASS** for the listed EVM/N+1 one-sided cases; **TIMEOUT** for the listed PSM one-sided and N+1 two-APDM cases. |
| WAN/public predictive probes/physical Windows | **NOT RUN** — excluded by authorization and scope. |

All Go builds and tests ran sequentially with `GOMAXPROCS=1`, `-p 1`, and the existing persistent Go caches. No task-owned Core remains. A lab-only diagnostic sidecar parser defect was fixed and regression-tested; it affected model attribution in reports, not packet transmission or production dialing. Elapsed time and repeated historical build counts were not measured.

## Result and next gate

### Evidence maturity and disposition

| Evidence class | Confirmed result | Readiness |
|---|---|---|
| Research-only | Original EVM/PSM equations, variable increments, preservation, Birthday/set-intersection, adaptive statistics, asymmetric profiles, refresh/lifetime, peer-reflexive behavior and bounded model combinations reviewed/simulated. | Research evidence only; assumptions and limits are recorded above. |
| Packet-validated | N+1 2/20, EVM 1/20, corrected PSM 1/20 in one synthetic one-sided APDM/EIM model; old PSM 8/20 is invalid. | Deterministic model outcomes; not a general rate or Core result. |
| Authenticated Core-validated at stage closure | Test-only v6 completed authenticated Direct for N+1 once and EVM three times across one-sided APDM/EIM. The historical PSM timeout used the wrong formula; corrected PSM Core is `NOT RUN`. N+1 two-APDM timed out in the tested fixture. | Narrow lab validation only. Later standard-build evidence is in the Integration Gate report. |
| Production-ready traversal method at stage closure | None at the NAT.6.4.1 checkpoint. | Subsequent Integration Gate enabled bounded N+1/EVM; this row is historical, not current runtime status. |
| Rejected / deferred | Blind random/Birthday probing rejected for active use due candidate/check cost; variable-increment, adaptive prediction, portfolios and candidate revisions remain unvalidated; peer-reflexive learning is reactive, not prediction. | No unjustified production activation. |

**Closure disposition:** NAT.6.4.1 is closed as **IMPLEMENTED / PARTIALLY VALIDATED**, not FULL PASS. Results validate selected synthetic profiles only. The original PSM evidence is superseded as described above; it has no corrected Core result. This report preserves the stage's closure state, while the Integration Gate report is authoritative for later production integration and current outcomes.

### Preserved follow-up scope

- **LAB.5:** compare PSM under interleaved allocations matching the promising packet model; test variable increments, a bounded combined-model portfolio, and two destination-dependent NATs. Add further candidates only with research support and a discriminating hypothesis. Do not repeat completed runs without a new hypothesis.
- **NAT.7 Unified Genesis:** evaluate production-safe N+1/EVM only as an additional bounded Direct strategy after standard mechanisms. A lab-only Core PASS is insufficient for automatic activation; review consent, provenance, confidence, model applicability, attempt/resource budgets, fairness, freshness, and cancellation.
- **NAT.7.2 Unified Invite:** incorporate test v6 predicted-candidate semantics and design the required signed candidate revisions/readiness lifecycle as part of the wider Invite redesign and compaction.
- **NAT.8.1 NAT Inspector:** retain independent mapping/filtering discovery, confidence and freshness, and `UNKNOWN` when observations do not support classification.
- **Grand Challenge:** compare prediction against a matched baseline and report prediction match, packet delivery, ICE nomination, authenticated Direct, proof, and applications separately. A mathematical port-match probability is not authenticated connectivity evidence.

## Integration Gate correction: PSM formula and standard Invite v6

The test-only PSM implementation omitted the base `s` term in Huang et al. Eq. 4 (`natPORT + s + Σnᵢ + s·λ·tₛ`). With the tested unit-step model (`s=1`), the corrected offset is at least one port step even when the estimated hidden allocation rate is zero. The correction is limited to offline/lab research code; no PSM was added to standard runtime selection.

Validation after correction: `python3 -B -m unittest lab.test_predictive_nat_models -v` passed; isolated `python3 -B -m lab.cli calibrate` passed 17 packet vectors and measured corrected PSM at 1/20 versus unchanged N+1 2/20 and EVM 1/20; `GOMAXPROCS=1 GOMEMLIMIT=850MiB go test -p 1 -tags=pornaul_lab ./internal/node -run '^TestLaboratoryPSMUsesPublishedBaseStepAndCandidateBound$' -count=1` passed. A corrected PSM Core invocation exited before IPC readiness with empty logs and no packets; classify that Core result as setup `NOT RUN`, not a network timeout. The old 8/20 and Core timeout claims are invalidated.

The Integration Gate separately added production standard-build Invite v6 and bounded N+1/EVM selection from fresh real socket observations. See [`research-to-production-integration.md`](research-to-production-integration.md) for standard-binary outcomes, signed lifecycle, and limitations.
