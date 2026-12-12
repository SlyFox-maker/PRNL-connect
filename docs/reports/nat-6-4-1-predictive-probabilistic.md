# NAT.6.4.1 — Predictive & Probabilistic NAT Traversal

**Disposition:** Research checkpoint complete; **RESEARCH-ONLY / PARTIALLY VALIDATED**. A bounded packet-level N+1 prediction succeeded in the deterministic test NAT, but no predicted candidate was carried through signed Invite v5 and no authenticated Core Direct result was obtained. No production code, default, dependency, or security policy changed. Recommend closing the research checkpoint without integrating a predictor; revisit candidate signaling only as part of a separately authorized protocol design.

## Scope and evidence boundaries

- Base checkpoint: `6be7b39cab86b3caf346b936e3620804c748d8a0`.
- Branch/worktree: `feature/nat-6-4-1-predictive-probabilistic`, `/home/sly/PRNL Connect-nat641`.
- Primary protocol: Invite v5. The new tests use two task-owned UDP endpoints and the existing isolated test NAT only; no third PRNL peer, coordinator, Relay, TURN, public probe, WAN, or SSH was used.
- Historical Core results below are reused from the unchanged NAT.6.4 report and are not new runs. Packet-match probability, model simulation, UDP delivery, ICE nomination, and authenticated Direct are kept distinct.
- The only implementation additions are an offline research model and packet-level lab test. Production Go code, dependencies, Freeze refs, Data Plane refs, and runtime defaults are unchanged.

## Existing PRNL mechanisms and limits

| Existing mechanism | What it already provides | Remaining gap for prediction |
|---|---|---|
| `NATBehaviorProfile` in `internal/node/nat_profile.go` | Bounded, local, generation-scoped mapping samples; compares observed mapped endpoints across destinations and classifies EIM/ADM/APDM at limited confidence. Filtering remains UNKNOWN. Peer-path evidence and expiry are bounded. | It does not record a verified NAT allocation sequence or whether unrelated mappings consumed ports. Samples lack the local source endpoint/port needed to establish which mapping allocation event a response represents. A few observed mapped ports therefore cannot safely justify a future-port prediction. |
| STUN observations and shared UDP dispatcher | Existing STUN observations retain provider/target, mapped endpoint, socket and network generations, freshness, and status. PRNL STUN and ICE share the controlled socket receive path. | A mapped endpoint is specific to the observed destination and time. It is not proof of the peer-destination mapping or its future port. No additional observer is required or introduced here. |
| Invite v5 candidate contract | v5 ICE parameters are identity-signed and bound to the exact wrapped v4 Invite/Accept. Candidate addresses must match the signed v4 candidate set; `gatherInteractiveV5ICE` also filters gathered host/srflx candidates through that set. Candidate counts, credentials, TTL, generations, and authentication remain bounded. | A predicted address is not an observation. The existing source/claim vocabulary has no signed `predicted-unverified` meaning. Mislabeling a guess as STUN/observed would falsify provenance; adding guessed addresses only to the v5 extension is rejected by the existing binding validator. Safe Core integration therefore needs explicit signed candidate semantics and lifecycle/signaling design, not a local ranking tweak. |
| Pion ICE v4.0.10 on the dispatcher | Existing ICE checks, triggered checks, peer-reflexive learning and nomination are available over the shared socket. | Peer-reflexive candidates are learned from an actual authenticated inbound check; they do not predict an unseen NAT mapping. NAT.6.4's successful ICE-only role runs reported zero peer-reflexive candidates, and APDM-containing rows did not nominate in that matrix. |
| PCP/NAT-PMP/UPnP support | Existing optional, bounded gateway mapping support can produce lease-bound candidates when a compatible gateway allows it. | This is a separate gateway-assisted mechanism, not probabilistic traversal. It cannot be presumed available through an unmanaged upstream NAT/CGNAT. Existing NAT.6.4 results are reused; no PCP experiment was repeated. |

The signed v4/v5 binding and exact candidate allowlist were verified in `internal/invite/interactive_v5.go` (`validateInteractiveICEBindingV5`) and `internal/node/interactive_v5_node.go` (`gatherInteractiveV5ICE`). The Invite v4 candidate source/claim validation is in `internal/invite/advanced_invite.go`. These are security boundaries, not incidental test constraints.

## Research review

| Method | Evidence and applicability | Disposition |
|---|---|---|
| Sequential N+1 port prediction | [RFC 5128 §3.5](https://datatracker.ietf.org/doc/html/rfc5128#section-3.5) describes prediction when allocation is sequential and warns that intervening allocations can consume the expected port. This is a conditional allocator property, not a consequence of ADM/APDM alone. | Tested once as a tightly bounded packet-level model. Potentially useful only when a sequential allocator is independently evidenced, mapping state remains current, and both peers exchange signed candidate intent. Not safe to infer from one STUN result. |
| EVM / PSM | Huang et al. propose expected-value and Poisson-sampling approaches in a Mininet traffic-generator study ([2019 paper](https://doi.org/10.2991/iccia-19.2019.49)). The result depends on the assumed allocation process and traffic rate. The offline code here uses rounded-mean and Poisson-draw sensitivity heuristics, not a line-for-line reproduction of their algorithms. | No production integration. PRNL has no independently validated rate sample for unrelated NAT allocations, and a short training window can become stale before the peer checks. The model only exposes sensitivity to assumptions. |
| Birthday/set-intersection search | The [APNIC/Tailscale explanation](https://blog.apnic.net/2022/04/26/how-nat-traversal-works-nat-notes-for-nerds/) and its [calculator model](https://github.com/danderson/nat-birthday-paradox) illustrate the difference between one destination-dependent NAT and two: one-hard search has a one-dimensional port space, while two-hard search must match a source-port/destination-port tuple space. These are model probabilities, not delivered packets. | Reproduced as exact finite-domain set-intersection arithmetic. Large search sets needed for high modeled two-hard probability are incompatible with the PRNL bounded candidate/check budgets and would create scan-like traffic; rejected for production. |
| Randomized allocation | [RFC 6056](https://datatracker.ietf.org/doc/html/rfc6056) recommends source-port randomization as a security measure for transports to which it applies. Random allocation defeats reliable N+1 inference; a blind guess has only the modeled finite-domain chance. | No port-guess experiment was run against random public endpoints. The offline model does not assume a real device follows a particular random distribution. |
| NAT behavior and observers | [RFC 5780](https://www.rfc-editor.org/rfc/rfc5780) defines controlled behavior discovery and notes that NAT behavior may vary with time/load; it observes current behavior and requires suitable test-server placement/capabilities. It cannot certify a future destination-specific mapping. | Existing local/approved observation paths are reused. No new external or mandatory centralized observer was introduced. |
| Field evidence | Keller et al.'s controlled 4G study reports allocator differences across the tested operators and method-specific outcomes ([2022 paper](https://downloads.hci.informatik.uni-wuerzburg.de/2022-icce-keller.pdf)); its packet counts and success figures belong to those particular configurations. | Supports treating allocator behavior as heterogeneous and measuring load/overhead. It does not establish PRNL effectiveness. |
| Maintained implementation lead | The current [Saorsa transport predictor source](https://docs.rs/saorsa-transport/latest/src/saorsa_transport/connection/port_prediction.rs.html) uses a bounded sample history and delta-based guesses. It is not PRNL's pinned dependency, and the inspected source is not an authenticated PRNL end-to-end validation. | No dependency or copied implementation. The assumption that sample order predicts future allocation still requires evidence and a matching candidate-signaling contract. |

The source distinction remains important: RFC 4787 and RFC 7857 separate mapping behavior from port assignment/preservation; RFC 8445 peer-reflexive behavior is reactive to received connectivity checks. Neither stable mappings nor a sequential port allocator should be inferred from the other.

## Offline probability and sensitivity model

`lab/predictive_nat_models.py` runs without sockets or external access. The finite port domain is 1025–65535 (64,511 values). The Birthday calculation is exact for independently selected distinct tuple sets under this model; for two destination-dependent NATs the tuple domain is the square of the port domain. It does not model NAT filters, successful delivery, nomination, consent, or authentication.

| Modeled search sets | One destination-dependent NAT | Two destination-dependent NATs |
|---|---:|---:|
| 256 × 174 | 49.982% | — |
| 256 × 256 | 63.938% | 0.001575% |
| 256 × 1,024 | 98.350% | 0.012597% |
| 256 × 2,048 | 99.975% | — |
| 2,048 × 2,048 | — | 0.100733% |
| 65,536 × 65,536 | — | 64.372% |
| 170,000 × 170,000 | — | 99.904% |

The last two two-NAT rows require enormous tuple sets; they are theoretical comparisons only and explicitly not an implementation recommendation. The code also records a 16×16 tuple-set control (`0.3961%` for one hard NAT; `0.00000615%` for two). This is a math control, not the number of PRNL dial attempts.

The progressive-allocation Monte Carlo used 20,000 trials per assumed rate, a 5 s training window, an 80 ms exchange delay, and seeds `641401`–`641404`. Under the deliberately simplified stationary Poisson interleaving model:

| Assumed unrelated allocations/s | N+1 exact-next heuristic | Rounded-mean heuristic | Poisson-draw heuristic |
|---:|---:|---:|---:|
| 0 | 100.000% | 100.000% | 100.000% |
| 1 | 92.020% | 92.020% | 85.545% |
| 10 | 44.730% | 36.075% | 34.985% |
| 50 | 1.890% | 18.880% | 14.440% |

These are simulated matches to an assumed allocator offset, not network-measured prediction accuracy. At low/moderate rates the heuristics can underperform simple N+1; the high-rate result only demonstrates that an accurate traffic-rate model could matter. The training estimate, stationarity and Poisson assumptions are not evidenced for user NATs. There is no claim that EVM/PSM as published would produce these exact values.

## Isolated packet-level PoC

The existing transparent UDP NAT emulator was used with two independently seeded `address-port-dependent` mapping plus `address-port-dependent` filtering profiles and `seeded-sequential` allocation. Observer endpoints used different local IPs from both targets. Each condition used fresh emulator state; no static inbound mapping, Relay, firewall exception, or production process was involved.

| Condition | Candidate used | Result | What it establishes |
|---|---|---|---|
| Baseline | Observer-facing mapped endpoint `p` | Packets were filtered; no bidirectional marker payload reached the endpoint sockets. | A third-destination observation did not match the peer-specific mapping in this synthetic APDM/APDF setup. |
| Bounded prediction | Exactly one next-port candidate `p+1`; after both peer-specific mappings had been created, one retransmission each | Both marker payloads were delivered; the expected peer mappings were present. | A single N+1 candidate can match this seeded sequential emulator's next peer mapping. It does not validate any Core candidate exchange or real NAT allocator. |

This is a deterministic mechanism PoC, not an estimate of success probability. It exercised one baseline and one predicted condition at fixed seeds. It did not test Invite v5 signatures, ICE nomination, a real PRNL Core Host, authentication, session proof, or application protocols.

## NAT profile matrix and attribution

The stage did not repeat NAT.6.4's 90 ICE-only role runs, 19 Core v5 runs, independent-observer rows, or PCP tests. They remain historical controls at the exact checkpoint/results documented in [`nat-6-4-adaptive-mapping.md`](nat-6-4-adaptive-mapping.md). Their composition was:

- In the 90-run ICE-only factorial, selected EIM↔ADM and ADM↔ADM combinations nominated; all 54 trials containing APDM timed out in that matrix. Successful nominated results reported no peer-reflexive candidates.
- The selected full Core v5 screen had 13 PASS and 6 timeout outcomes; this was not a balanced prediction comparison. Eight calibrated independent-observer Core runs timed out. Observer-free runs produced zero candidates and zero attempts, so traversal was not exercised.
- Existing validated PCP support had one Core Direct PASS in an approximate single-layer gateway fixture, attributed to ordinary Genesis direct dial rather than ICE; packet correlation was incomplete. This is gateway-assisted, not probabilistic traversal.

| Mapping pair | Existing NAT.6.4 baseline | New prediction result | Stage conclusion |
|---|---|---|---|
| EIM↔ADM | Selected Core v5 rows passed with peer-IP observer placement; independent-observer rows timed out in both orientations. | Not run as a new predicted Core/packet pairing. | No predictive benefit shown; EIM does not require a destination-specific port guess on its side. |
| ADM↔ADM | Selected Core rows passed with peer-IP observer; independent-observer rows timed out. | Not run as a new predictor comparison. | Mapping reuse depends on destination IP; N+1 source-port prediction does not repair a different mapping IP if the IP also changes. |
| EIM↔APDM | Included in prior factorial; APDM-containing ICE-only cells did not nominate. | Not tested with a new N+1 packet/Core comparison. | Unresolved. Existing evidence does not show that a port prediction alone can satisfy APDM filtering and the target tuple. |
| ADM↔APDM | Included in prior factorial and selected Core rows; no new matched predictor comparison. | Not tested. | Unresolved; would require the observed destination IP and target port semantics to align. |
| APDM↔APDM | APDM/APDF Core and ICE controls timed out in prior model. | One synthetic seeded-sequential APDM/APDF UDP N+1 pair delivered payload. | The packet model can be helped by exact N+1; Core benefit is NOT RUN because signed candidate semantics block honest injection. |

This matrix is intentionally explicit about `NOT RUN`; the single APDM packet PoC does not overturn the earlier authenticated Core outcomes.

### Coverage of the requested variables

| Direction | Evidence in this checkpoint | Result |
|---|---|---|
| EIM↔ADM, independent observer | Reused four NAT.6.4 Core v5 runs (two filter profiles × two Invite directions); no new run. | **TIMEOUT** in those historical cells; not a predictor comparison. |
| ADM↔ADM, independent observer | Reused four NAT.6.4 Core v5 runs; no new run. | **TIMEOUT** in those historical cells; not a predictor comparison. |
| EIM↔APDM; ADM↔APDM | Reused the NAT.6.4 ICE-only factorial and selected Core results. | APDM-containing ICE-only profiles timed out; no new predictive PoC. |
| APDM↔APDM | Reused the APDM Core/ICE failure baseline; added one packet-level baseline/prediction pair. | Baseline observer port filtered; exact N+1 packet condition delivered. Core v5 prediction **NOT RUN**. |
| EIF/ADF/APDF variation | Historical v5 factorial varied both sides independently; new packet vector uses APDF/APDF only. | No new predictor conclusion for EIF/ADF. |
| Observer-free | Reused two prior v5 rows. | Zero signed candidates and zero dials; traversal was **NOT RUN**. |
| Mapping lifetime / adaptive keepalive / delayed Invite | Reused two prior 500 ms mapping / 1,500 ms delay rows. | **TIMEOUT**, peer-flow attribution **INCONCLUSIVE**; no new keepalive effect tested. |
| PCP / automatic port mapping | Reused prior supported and unsupported PCP controls. | Existing approximate fixture had a Core Direct PASS through normal Genesis fallback; no predictive-method attribution and no new PCP run. |
| Concurrent allocation, random allocator, nested NAT/CGNAT | Addressed only as offline assumptions/cost boundaries; no predictive packet/Core run. | **NOT RUN**; no verified source to estimate a real network's allocator rate or distribution. |

This closes the bounded research question without claiming the full requested traversal matrix passed. Further Core experiments would require an explicit signed prediction/update contract and a controlled allocator-observation path; the current v5 candidate binding rejects such guesses by design.

## Integration, security, and cost assessment

No production change is justified at this checkpoint:

1. **No reliable local classifier for prediction.** Mapping classification is not port allocation classification. Current samples cannot prove which allocation event produced an observed port or whether background mappings intervened; stale/contradictory evidence must stay UNKNOWN.
2. **No honest signed candidate representation.** A predicted endpoint must be signed as a prediction with provenance, expiry, peer/session binding and confidence, rather than mislabeled as STUN-observed. Current Invite v5 verifies ICE addresses against the exact signed v4 endpoint set. Weakening that equality or using a false source label would violate current policy.
3. **No candidate-update exchange.** EVM/PSM and revisions need coordinated candidate exchange/readiness and bounded consented checks. Invite v5 carries signed Invite/Accept candidate snapshots, not an authenticated live prediction-update stream. That design belongs with Unified Invite/protocol redesign, not an unsafe local exception.
4. **Unacceptable search scaling.** Birthday success for two hard NATs rises only with very large tuple sets. Those costs conflict with bounded attempts, anti-abuse controls, and the ban on scan-like port spraying. The math is not a reason to raise current budgets.
5. **Freshness and concurrency.** Mapping lifetime, unrelated traffic, socket reuse and network generation can invalidate a prediction. No keepalive is sent before authentication and no historical guess can establish current availability.

If future protocol work revisits the idea, the smallest safe design would require explicit signed `predicted-unverified` semantics, strict candidate-count/check limits, exact participant/session/socket/network-generation binding, a short monotonic expiry, consent, cancellation/cleanup, no delay to working Relay, and retention of all existing ICE/Direct/Relay paths. It must first obtain calibrated evidence from an allocator model that represents the intended claim. This is a design constraint, not authorization to implement that protocol here.

## Validation record

| Check | Result |
|---|---|
| `python3 -B -m lab.cli preflight` | **PASS** before packet work: isolated namespace allowed; external access disabled; host namespace unchanged; OOM count 0. At that preflight `MemAvailable` was about 2.04 GB, free swap about 8.69 GB, `/var/tmp` about 14.2 GB free; work was run sequentially. |
| `python3 -B -m lab.cli calibrate` | **PASS**, 15 real-UDP packet vectors including mapping/filtering, allocation, expiry, hairpin, and the new bounded N+1 control; external network disabled, production runtime false, host namespace unchanged, cleanup passed. |
| `python3 -B -m unittest lab.test_predictive_nat_models -v` | **PASS**, 6 tests: exact finite-domain cases, squared two-NAT space, monotonic set-size behavior, deterministic seeded simulation, and set/trial/Poisson work bounds. |
| `python3 -B -m lab.predictive_nat_models --trials 20000 --seed 641401` | **PASS**, emitted the tables above. Model output explicitly marks itself model-only and the EVM/PSM-inspired variants as heuristics. |
| `git diff --check` | **PASS** before documentation finalization; rerun at checkpoint. |
| Go suite, Race, vet, Linux/Windows builds | **NOT RUN**: production Go source and dependencies did not change. |
| Full Core v5 predicted-candidate run, WAN, public probes | **NOT RUN**: Core cannot truthfully bind a guessed endpoint under the current signed v4/v5 candidate contract, and no protocol change is justified by the synthetic PoC. WAN/public probes are outside task scope. |

No setup failures, external probes, or user processes were involved. Repeated builds/tests and elapsed wall time were not measured; no Go build was started.

## Recommendation

Close NAT.6.4.1 as **RESEARCH COMPLETE / PARTIALLY VALIDATED, no production integration** if the owner accepts the explicit Core/signaling limitation. Keep N+1 as a narrowly conditional research lead for allocators independently observed to be sequential; do not enable it by default. Do not integrate EVM/PSM or Birthday search into Core. Preserve the prior Core baseline and this packet-level control for any future protocol design. No conclusion here applies to physical routers, ISP CGNAT, WAN, or a generalized authenticated-Direct rate.
