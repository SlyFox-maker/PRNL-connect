# LAB.4 — Connectivity Metrics & NAT Problem Knowledge Base

**Disposition:** **COMPLETED — evidence and metric framework consolidated; no new connectivity experiment performed.** This report is a navigation and comparison layer over the existing stage reports. The stage reports remain authoritative.

**Base:** `e66c4e94359a4193fa1ff8df10df6ec7594523f6` on `feature/lab-4-connectivity-metrics`.

## Deliverables

- [`connectivity-evidence.json`](connectivity-evidence.json) — 27 source-linked, privacy-safe evidence records with explicit evidence layers, outcomes, comparison keys, and `NOT_MEASURED`/`UNKNOWN` defaults.
- [`research-to-production-inventory.md`](research-to-production-inventory.md) and [`research-to-production-index.json`](research-to-production-index.json) — canonical mechanism inventory and compact navigation metadata, now linked bidirectionally to evidence record IDs. These remain summaries, not replacements for stage reports.
- [`NAT_PROBLEM_KNOWLEDGE_BASE.md`](../NAT_PROBLEM_KNOWLEDGE_BASE.md#lab4-cross-stage-evidence-synthesis) — verified cross-stage findings and scoped open questions.
- `ROADMAP.md`, [`roadmap.md`](../roadmap.md), [`PROJECT_CONTEXT.md`](../../PROJECT_CONTEXT.md), and `HANDOFF.md` — LAB.4 disposition, evidence boundaries, and next-stage ownership.

The ledger includes one record per meaningful source-backed result group, not one fabricated row per packet or process. Some records intentionally summarize multiple source table cells; source links identify the exact tables. It omits Peer IDs, full endpoints, Invite/Accept values, credentials, identities, profiles, and payloads. Old or invalidated claims remain discoverable only with their invalidity status and are excluded from valid metric denominators.

## Evidence vocabulary and metric contract

The evidence layers are distinct and are not promoted into one another:

| Layer | What it establishes | What it does not establish by itself |
|---|---|---|
| User-reported field | A reported connection or application success | Exact version, route, transport, NAT, authentication, or reproducibility |
| Lab setup / packet model | Fixture behavior, mapping tuple, or packet delivery when independently captured | PRNL connectivity or physical-router equivalence |
| ICE connectivity | Candidate checks and nominated pair | libp2p/PRNL identity, Invite proof, or application success |
| Transport | A transport path/handshake | Expected target identity or completed Invite session |
| Authenticated Core Direct | Expected Peer ID on a Direct path | Generality beyond the recorded topology and conditions |
| Authenticated Relay | Expected Peer ID over a relayed path | Direct connectivity |
| Session proof and applications | The corresponding protocol/application checks | Unreported layers or unmeasured performance |
| Production availability | Standard binary and ordinary lifecycle can reach a mechanism | That the mechanism activated in a specific run or works for every NAT |

The JSON records each outcome independently: packet delivery, candidate-prediction match, ICE nomination, transport establishment, authenticated Direct, authenticated Relay, session proof, Control, Ping, Chat, and cleanup. A firewall/SNAT rule counter is not packet-delivery evidence. A candidate, prediction, or coordinator connection is not proof of a target path.

Missing metrics use `UNKNOWN` when the underlying property is not known and `NOT_MEASURED` when an execution could have produced a number but did not record one. `NOT_RUN`, `NOT_REACHED`, `NOT_APPLICABLE`, `UNSUPPORTED`, and `INVALIDATED` are separate states. In particular, zero candidates/zero dials are a setup/candidate-availability outcome, not a failed transport dial.

## Coverage of requested mechanisms

| Mechanism | Evidence in this index | Current maturity | Metric boundary / open issue |
|---|---|---|---|
| QUIC | LAB.3.2, NAT.2–NAT.6, Integration Gate | Production; validated in documented cases | Successful paths are case-specific. Current WAN was NAT↔Public and did not activate ICE or prediction. |
| TCP | NAT.2.5, NAT.4, NAT.6.6 | Production; partially validated | One NAT.6.6 Relay→Direct TCP/DCUtR orientation passed; inverse safely retained Relay. TCP-only cold discovery still has candidate limits. |
| WSS | NAT.5 / NAT.5.1 | Production transport and peer-bound trust; partially validated | Isolated WSS Relay passed. WAN transport passed one direction; WSS does not create reachability or automatic target fallback. |
| ICE | NAT.6.0–NAT.6.4, NAT.6.6 | Production engine; partially validated | ICE-only nomination is separate from authenticated Core. Stable EIM reference passed end-to-end; APDM-containing cells timed out in the recorded profile. |
| STUN | NAT.1, NAT.2, NAT.6.4, Integration Gate | Production, bounded/on-demand | Observations are peer/socket/generation scoped and unverified; observer-facing mapping is not automatically peer-facing mapping. |
| Automatic port mapping | NAT.6.4 PCP result and controls | Production, conditional on gateway | One approximate PCP end-to-end Direct case passed and cleaned its lease; unsupported gateway gave no candidate/dial. No universal gateway support claim. |
| Coordination | NAT.3, NAT.5, NAT.6.4 | Production, opt-in and bounded | Grants authorize/wake bounded checks; they do not repair a destination-dependent mapping or prove target connectivity. |
| Relay / DCUtR | NAT.2.5, NAT.3–NAT.6.6 | Production, partially validated | Relay remains an authenticated fallback; direct upgrade is an independent outcome and may fail safely. |
| Recovery | NAT.2.5, NAT.3, NAT.5, Integration Gate | Production, partially validated | Several warm recoveries passed; only isolated samples have measured elapsed time. No reliability rate inferred. |
| N+1 | NAT.6.4.1 and Integration Gate | Production selector, partially validated | Packet-vector 2/20 in one synthetic set; selected standard-Core lab runs passed; WAN eligibility was false. |
| EVM | NAT.6.4.1 and Integration Gate | Production selector, partially validated | Packet-vector 1/20 in the same synthetic set; selected standard-Core lab runs passed. No general advantage over N+1 established. |
| Corrected PSM | NAT.6.4.1 | Research/test-only; inactive in standard selection | Corrected packet result 1/20. The old 8/20 is invalid because Eq. 4 omitted its base step. Corrected Core run was not completed. |
| Variable Increment | NAT.6.4.1 | Research-only | Simulation/research only; production lacks attributable allocation events and there is no packet/Core confirmation. |
| Adaptive Statistical Prediction | NAT.6.4.1 | Research-only | Offline rate-shift study did not show robust improvement; target-specific allocation history is unavailable. |
| Combined Model Portfolio | Integration Gate and NAT.6.4.1 | Bounded N+1/EVM eligibility selector is production; multi-candidate union is not | The offline union has no authenticated Core validation; do not equate synthetic tuple match with connectivity. |
| WebRTC | NAT.6.5 | Test-only POC / partially validated | DataChannel passed selected controlled fixtures; it is not authenticated PRNL Core Direct. Production signaling/Host lifecycle and incremental authenticated benefit remain open. |

This covers all 16 requested mechanism families. NAT.6.6 and Integration Gate evidence are included because they were complete at the LAB.4 base. The evidence index additionally tracks NAT self-discovery and packet-model calibration as cross-cutting categories. The current stage does not add, activate, or change any transport or prediction policy.

## Comparative baseline and measured values

Only rows with equivalent conditions are treated as matched comparisons. A similar label such as “NAT↔NAT” is insufficient without matching protocol, candidate source, observer/Relay/coordinator policy, topology, seed, lifecycle, and success definition.

| Comparison | Conditions and outcome | Measured values | Interpretation |
|---|---|---|---|
| Freeze R2 ↔ NAT.1 | Same Public↔Public isolated IX, seed `20261208`, delay/loss `0/0`, Interactive Invite v3, three runs per checkpoint; all reported pinned/unpinned sessions authenticated Direct QUIC and passed proof, Control, Ping, Chat, cleanup | R2 pinned `40–53 ms`, unpinned `59–76 ms`; NAT.1 pinned `38–48 ms`, unpinned `55–58 ms`, Accept confirmation to proof | A small local matched baseline only. It does not establish NAT traversal or a statistically supported speed change. Attempt counts were unavailable. |
| NAT.2 ↔ Freeze R2 mixed-version Direct-only WAN | Four unique version-placement/direction cells; three authenticated Direct QUIC with proof and bidirectional applications; one had no authenticated path. Relay was disabled. | Ping RTT samples are recorded per successful cell in the evidence JSON; they are not connection-establishment latency. Six bounded Direct attempts per side in the failed cell. | Accepted **3/4**, not full compatibility PASS. The failed cell observed route-unavailable/timeout; this does not prove wire incompatibility. The legacy R2 responder-state race and failed cell remain NAT.8.2 work. |
| NAT.2.1 baseline ↔ candidate ranking | Same seed/topology per row, one run per topology; outcomes preserved across public, NAT/public, NAT/NAT and static-forward cases | Per-direction values are retained in the JSON; reported paired differences vary in both directions | No ranking performance conclusion. NAT model is approximate on NAT rows. |
| NAT.2.2–2.4 paired checkpoints | Same conditions per source report; previously working public/NAT-public and controlled forward paths stayed available; NAT↔NAT timeouts remained | Single-pair examples vary up or down; no repeated distribution | Preservation evidence, not a speedup benchmark. 100 ms delay/loss case was unsupported by the Core harness, not a network failure. |
| NAT.5 Level 2 peer-only ↔ coordinator | Fresh NAT↔NAT runs, same stage setup and Invite v4; peer-only and coordinator-linked cells timed out in both directions. Target Relay was excluded | Original matrix: three target attempts/direction without coordinator and five with coordinator. Separate follow-up: both grant authorization and receipt observed in both Invite directions, but Direct still timed out. | No marginal authenticated Direct success in these samples. Level 7 grant activation remains unobserved. Do not count a coordinator link or grant receipt as target success. |
| NAT.6.2/6.3 stable EIM reference | Independent ordinary-UDP fixture validation, then integrated ICE and full Invite v5; fresh state and both Invite directions | Four v5 authenticated Direct QUIC runs; connection times `2157, 2161, 2165, 2166 ms` | Strongest matched stable-mapping end-to-end evidence in the record, but still a narrow test-only reference, not a physical-NAT claim. |
| NAT.6.4 mapping matrix | Invite v5, two peers, fresh profiles, packet-validated approximate profiles, independent STUN observer; 19 Core runs including one exploratory repeat | 13 PASS / 6 TIMEOUT; successful connection range `2119–2182 ms`; Core attempt count unavailable | Selected EIM↔ADM and ADM↔ADM cells passed. APDM-containing cells did not nominate. This is STUN-assisted and profile-specific. |
| NAT.6.4.1 packet predictors | Same 20 fixed synthetic seeds per predictor; one candidate/method/run | N+1 `2/20`; EVM `1/20`; corrected PSM `1/20` | Packet tuple/delivery evidence only. Old PSM `8/20` is invalidated and excluded. |
| Integration Gate standard Core lab | Matched Invite v5 baseline and production v6 on a selected one-sided synthetic profile; both Invite directions | Four v6 authenticated Direct runs passed, with ICE nomination/path match/proof/app checks; matched v5 controls timed out | Evidence of benefit in this selected cohort, not a cumulative strategy cascade or broad model efficacy estimate. |
| Integration Gate WAN | Exact standard binaries on Arch↔Ubuntu, both cold Invite orientations; endpoints classified public; predictors/ICE ineligible | Direct QUIC, proof, Control, bidirectional Ping/Chat passed both ways; one delayed Accept and one controlled Recovery passed. RTT samples exist; establishment/recovery duration not measured. | Current WAN control only (NAT↔Public); it does not validate predictive NAT↔NAT traversal. |
| NAT.6.6 UDP-blocked TCP/Relay pair | Standard binary, same approximate isolated model, both Invite orientations | A→B authenticated Relay→Direct TCP/DCUtR passed; B→A DCUtR failed and authenticated Relay remained; proof and apps passed on both | One matched pair: one Direct upgrade plus one safe Relay fallback, not generalized TCP traversal. |

### Freeze and NAT.2 historical boundaries

- Freeze R1/R2 physical field entries in the freeze report are user-reported without exact build, path, transport, NAT, candidate, proof, or latency metadata. Keep them as successful examples, not measured baselines.
- Freeze R2 and NAT.1 have a usable local matched Public↔Public baseline. This does not represent the incomplete WAN report or prove behavior behind NAT.
- NAT.2.1–2.5 reports include paired baseline evidence for ranking/scheduling/recovery/Relay behavior. Their source tables preserve exact topology-specific outcomes. Do not summarize them as a single NAT success rate.
- The accepted NAT.2 mixed-version result is 3/4, with the remaining compatibility cell and legacy responder race assigned to NAT.8.2. It is not a full backward-compatibility pass and is not recomputed here.
- The current exact-source Integration Gate WAN evidence is a separate NAT↔Public cohort. It must not be combined with Freeze/NAT.2 synthetic lab denominators.

## Adaptive Connectivity Cascade metrics

The ledger defines a future comparison contract but reports **no cumulative cascade rate**: there is not yet a single production planner executing a fixed, ordered portfolio across a common cohort and shared budget.

For a later cascade experiment, hold scenario composition, weights, seeds, budget, deadline, candidate limit, and resource limits fixed. Record for each strategy its applicability, whether it was actually attempted, result, and residual shared budget. Compute:

1. **Individual success:** authenticated Direct (and authenticated Relay separately) when the strategy is the selected first applicable attempt.
2. **Conditional success:** authenticated Direct among runs that reached this strategy after a named prior strategy failed.
3. **Marginal contribution:** difference in authenticated Direct counts between matched portfolio-enabled and baseline cohorts, with identical denominators and scenario weights.
4. **Cumulative success:** final authenticated Direct across staged attempts in the same cohort; count each run once.
5. **Latency and cost:** time to authenticated proof, attempts/candidates, packets/bytes if safely measured, CPU/memory, and deadline/budget consumption.
6. **Fallback and Recovery:** authenticated Relay availability after Direct failure; warm Recovery after a controlled disconnect, separately reported from cold Genesis.

An offline tuple probability, a packet match, a nominated ICE pair, a public-listener control, or independent per-stage PASS values cannot be substituted for these cascade metrics. A low first-strategy rate may still have conditional value, but this index contains no conditional or marginal estimate without a staged matched trial.

## Verified findings and unresolved questions

### Confirmed within the stated model

- A narrow stable EIM/APDF reference can carry ICE-assisted Invite v5 to authenticated Direct QUIC in all four recorded cold runs, both directions and both local-listener modes.
- LAB.3.1's nine independent UDP emulator vectors verified the declared EIM/ADM/APDM, EIF/ADF/APDF, allocation, 120 ms lifetime, hairpin, and resource/lifecycle assertions. These are emulator packet-vector checks, not transparent Core, RFC-conformance, or physical-NAT evidence.
- Selected EIM↔ADM and ADM↔ADM NAT.6.4 v5 profiles passed; APDM-containing profiles in that matrix timed out after the peer-destination flow differed from the observer-facing candidate. This is profile-scoped evidence, not a universal NAT classification.
- ICE-only nomination is distinct from authenticated Core success. NAT.6.0 had two fully evidenced standalone Pion passes and one timeout; NAT.6.2 exercised the production shared-socket engine; only NAT.6.3/6.4 completed authenticated Core over selected NAT profiles.
- A coordinator grant can authorize and wake bounded checks but cannot turn a coordinator-observed endpoint into a target-facing mapping. Coordinator path, target Direct and final Relay remain separate outcomes.
- PCP can produce an authenticated Direct path on one approximate supported-gateway fixture with a bounded lease and cleanup. No support or reachability is inferred when the gateway is unsupported.
- Relay remained available after failed DCUtR in NAT.4/NAT.6.6. A Direct upgrade is an additional result and must not replace the authenticated Relay fallback.
- Production N+1/EVM activation is conditional on bounded fresh observations. In the exact e3 WAN tests, mapping/allocator evidence was unknown and these strategies did not activate.
- WebRTC DataChannel evidence is a test-only POC result. It is not authenticated PRNL Core Direct, and mediator signaling/Recovery/production transport remain unvalidated.

### Open questions carried by existing roadmap stages

- **LAB.5:** corrected PSM under interleaved allocations; variable-increment prediction; adaptive statistics; combined portfolio and marginal value; two destination-dependent NATs; valid observation sources and allocation concurrency.
- **LAB.5 / NAT.8.1:** bounded local NAT behavior discovery, mapping/filtering confidence and freshness, hairpin observations, and keeping `UNKNOWN` when evidence is insufficient.
- **NAT.7 / LAB.6 / LAB.7:** one adaptive Genesis/Recovery cascade, actual conditional and cumulative strategy measurements, fallback preservation, shared budgets and deterministic regressions.
- **NAT.7.1:** complete the production Adaptive Prediction Engine only for methods with attributable inputs, incremental authenticated-Core benefit and acceptable resource/security cost; resolve the mandatory WebRTC integration blocker if feasible and beneficial.
- **NAT.7.2:** signed candidate revisions/readiness and unified Invite lifecycle; preserve consent, provenance, generation, privacy and replay bounds.
- **Grand Challenge / NAT.8.2–8.4:** fixed representative matrix and Freeze R3 gates; physical NAT/CGNAT applicability, unsupported models and field validation remain distinct.

No new roadmap stage or Connectivity Core behavior was added in LAB.4.

## Validation and limits

- Evidence records: **27** curated, source-linked groups.
- Mechanism coverage: **16** requested strategy/transport families, plus NAT self-discovery and packet-profile calibration cross-cutting categories (**18** index entries total).
- Source truth: the existing LAB/NAT stage reports and the canonical mechanism inventory. This task did not repeat experiments or recalculate source denominators.
- Validation: Python standard-library ledger validation; `git diff --check`; one Graphify check/build/freshness cycle after all documentation changes.
- Go tests, builds, WAN, and NAT experiments: **NOT RUN** — this is a documentation/metrics consolidation checkpoint and no production source changed.
- Known limits: many historical reports do not expose attempt counts, resource usage, exact candidate values, or per-dial timing. Those remain `NOT_MEASURED`/`UNKNOWN`; they are not reconstructed.
