# LAB.7 — Independent Held-Out Validation

**Status:** **COMPLETE — MEASURED / PARTIALLY ATTRIBUTED WITH KNOWN LIMITATIONS.** The frozen validation set was executed using the standard production binary. No connectivity policy, predictor eligibility, ranking, timeout, budget, or transport order changed. No confirmed production defect was established.

## Scope and tested artifact

- Branch/worktree: `feature/lab-7-independent-heldout-validation`, `/home/sly/PRNL Connect-lab7`.
- Base main: `c6533f1e2f728718ab7d3312debbe60e3abce9c9`.
- Diagnostic production-source checkpoint: `49de6d7d15b252b69e95e232d6baf75bfa25c11d`.
- Held-out manifest: [`lab-7-heldout-manifest.json`](lab-7-heldout-manifest.json), frozen and committed before the first Core row at `5c24284ca127818e54e034182521fb50461f772e`; SHA-256 `04b842acb170ce81317ee342312f7bac167f287ce50ff02cb09dd1e8a3121c81`. It was not changed after outcomes were observed.
- Tested standard Linux binary: `/var/tmp/prnl-lab7-build-49de6d7/pornaul`, SHA-256 `7b0990fadfd238530e7360fe2b5115329299af39ff03af3bb36cbd6a0fdc6c7d`; Go `go1.27.3-X:nodwarf5`; exact embedded revision `49de6d7d15b252b69e95e232d6baf75bfa25c11d`; `vcs.modified=false`; no lab build tags.
- Production diagnostic changes are bounded and sanitized. Existing Core candidate selection and network behavior were not altered. Raw Invite values, candidates, addresses, ports, Peer IDs, credentials, and packet payloads are not retained in the committed outcome matrix.
- Topologies used fresh task-owned Core identities and NAT state per direction in rootless network namespaces. External network access was disabled. No third Core was used except the predeclared coordinator rows. No TURN, manual/static inbound mapping, user profile, user process, system firewall, or system route was changed.

## Execution and denominator

The immutable manifest contains 14 rows, two fresh Invite orientations each, one run per orientation and a fixed 20-second connectivity bound. Thirteen rows produced valid Core executions (26 orientation runs). H13 failed CLI validation before topology or Core startup and is retained as a setup failure; it contributes no connectivity run to the denominator. H03 was run before H02 due to an operator ordering error. Its frozen seed and conditions were retained, and it was neither repeated nor replaced.

Among the 26 valid Core orientation runs, 8 were authenticated Direct, 2 were authenticated Relay, and 16 timed out. These totals are accounting only: the rows have different mapping, filtering, transport, delay, and NAT-depth conditions, so no pooled probability or general NAT success rate is claimed.

## Held-out outcome matrix

| Row | Fixed condition | A→B | B→A | Candidate / path evidence | Interpretation |
|---|---|---|---|---|---|
| H01 | Public↔Public control | Direct QUIC PASS, 106 ms | Direct QUIC PASS, 102 ms | Ordinary candidate; no predictor | Authentication, ICE/QUIC path, proof, Control, Ping/Chat, cleanup passed. Control only; not NAT evidence. |
| H02 | EIM/EIF↔EIM/EIF | Direct QUIC PASS, 2,139 ms | Direct QUIC PASS, 2,149 ms | Ordinary candidates selected; no predictions | Packet-verified independent-observer model. Proof and applications passed. Session attempt field: initiator 2, responder 1 each direction. |
| H03 | EIM/EIF↔ADM/EIF | TIMEOUT | TIMEOUT | One ICE candidate per side; ICE remained checking | Packet-verified topology; no nomination or authentication. ADM peer mapping differed from observer mapping. Does not identify a production fault. |
| H04 | EIM/APDF↔ADM/APDF | TIMEOUT | TIMEOUT | ICE remained checking | Packet-verified per-side model and APDF filtering; no nominated path. |
| H05 | ADM/EIF↔ADM/EIF | TIMEOUT | TIMEOUT | ICE remained checking | Packet-verified model; result is limited to this seed/profile. |
| H06 | ADM/APDF↔ADM/APDF | TIMEOUT | TIMEOUT | ICE remained checking | Packet-verified model; result is limited to this seed/profile. |
| H07 | APDM/APDF↔EIM/APDF | Direct QUIC PASS, 2,152 ms | Direct QUIC PASS, 2,151 ms | Production emitted signed N+1 on the APDM side; the Core snapshot selected that predicted candidate in the APDM-side session for each orientation. Packet/reference correlation matched N+1 to the APDM peer mapping. | Authentication, ICE nomination and QUIC path match, proof, Control, bidirectional Ping/Chat, and cleanup passed. The EIM ordinary candidate also matched, so N+1's causal or marginal contribution is not established. Attempt field: initiator 2, responder 1 each direction. |
| H08 | APDM/APDF↔APDM/APDF | TIMEOUT | TIMEOUT | N+1 emitted and matched each configured peer mapping; no ICE nomination | Shows mapping match alone is insufficient for authenticated Direct. No single causal failure reason was exposed. |
| H09 | APDM/EIM with 250 ms mapping lifetime | TIMEOUT | TIMEOUT | Mapping expired before peer-flow confirmation; model consistency INCONCLUSIVE | Core timeout is recorded. This was not a delayed-Invite or production candidate-TTL test and is not evidence of a production freshness defect. |
| H10 | EIM/APDF↔EIM/APDF, 50 ms delay, 1% loss | Direct QUIC PASS, 2,543 ms | Direct QUIC PASS, 2,549 ms | Ordinary candidates selected; no predictions | Authentication, ICE/QUIC path, proof, Control, Ping/Chat, and cleanup passed. Jitter is unsupported. This is not a matched performance comparison with H02 because filtering differs. Attempt field: initiator 2, responder 1 each direction. |
| H11 | Peer QUIC fixed-bit traffic blocked | TIMEOUT | TIMEOUT | Guard verified drops. ICE nominated, but QUIC remained pending; trace: ICE failed → Direct failed → Direct retry still running at bound. One side's selected candidate was N+1. | No authenticated path. The fixture cannot independently control peer-TCP NAT policy, so this is not evidence of TCP fallback or WebRTC activation. Session attempt field was 3 on each side. |
| H12 | One NAT layer↔two NAT layers, Linux conntrack model | TIMEOUT | TIMEOUT | No nomination; packet capture/cleanup passed | This is an approximate kernel NAPT model, not a precise router or CGNAT result. Cause remains unattributed. |
| H13 | Coordinator-assisted Direct-only | SETUP_FAILURE | SETUP_FAILURE | No topology or Core process started | The command included an unmanifested independent-observer flag, which the CLI rejects with the three-Core coordinator scenario. Under the frozen no-repeat rule the cell was not rerun or replaced. No connectivity result is claimed. |
| H14 | UDP unavailable, coordinator Relay fallback | Authenticated Relay over TCP PASS, 10,422 ms | Authenticated Relay over TCP PASS, 10,408 ms | Direct failed → Coordination completed → Direct retry failed → Relay connected | Expected-peer authentication, proof, Control, bidirectional Ping/Chat, and cleanup passed. Final path is Relay, not Direct. Session attempt field: initiator 6, responder 5 per orientation. DCUtR Direct upgrade was not confirmed. |

The row-level machine-readable results are in [`lab-7-outcomes.json`](lab-7-outcomes.json). Exact seeds, NAT modes, common runner parameters, and the fixed unsupported list are in the manifest. Task-local detailed sanitized summaries/JSONL were written to `/var/tmp/prnl-lab7-results/`; they are not committed because the outcome matrix contains the required evidence without retaining runtime artifacts.

### Commands and run control

Common runner and exact artifact:

```sh
python3 -B -m lab.cli run --binary /var/tmp/prnl-lab7-build-49de6d7/pornaul \
  --commit 49de6d7d15b252b69e95e232d6baf75bfa25c11d --source-state checkpoint \
  --invite-protocol v6 --connect-timeout 20 --capture-packets \
  --seed <manifest-seed> --results /var/tmp/prnl-lab7-results/<row>.jsonl \
  <the row's exact topology/mapping/filtering/observer flags from the frozen manifest>
```

Per-row deltas used: H01 `--topology public-public`; H02 EIM/EIF on both sides; H03 A EIM/EIF and B ADM/EIF; H04 A EIM/APDF and B ADM/APDF; H05 ADM/EIF both sides; H06 ADM/APDF both sides; H07 A APDM/APDF and B EIM/APDF; H08 APDM/APDF both sides; H09 H07's mapping with `--mapping-lifetime-ms 250`; H10 EIM/APDF both sides with `--delay-ms 50 --loss-percent 1`; H11 H07's mapping with `--block-peer-quic`; H12 `--topology nat-nat-single-double --mapping-profile kernel-napt-approx`; H14 `--topology udp-unavailable --mapping-profile kernel-napt-approx --coordinator-relay`. H02-H11 used `--stun-observer-placement independent-ip` where declared. H13's attempted extra flag and resulting setup failure are stated above. The complete per-row options/seeds are immutable in the manifest.

Before every executable row, `python3 -B -m lab.cli preflight` returned `VERIFIED`; the runner repeated its own adaptive resource gate. Experiments ran sequentially. OOM remained 0. Observed host MemAvailable ranged approximately 0.66–1.30 GiB during this series, free swap approximately 4.2–5.0 GiB, and task temporary filesystem free space remained above 5.7 GiB. These are host snapshots, not per-Core peak RSS/CPU. No user process was inspected or stopped. H13 was rejected before namespace creation.

## Predictor and cascade attribution

- **N+1:** Automatically emitted in H07, H08, H09, and H11 on the relevant APDM side. H07 provides two authenticated Core PASS orientations where the Core snapshot selected the predicted N+1 candidate on the APDM-side session and independent reference evidence matched that candidate to the APDM peer mapping. H08 emitted N+1 on both sides and both mappings matched, but neither orientation nominated. H09 observed expiry before confirming a valid mapping match. H11 nominated but QUIC was blocked, so no authenticated contribution occurred.
- **EVM, corrected PSM, variable increment, adaptive statistical, combined:** No authenticated Core outcome in this held-out set establishes their individual contribution. The current evaluator does not expose per-model rejection reasons; failed rows do not provide complete final candidate/model attribution. Do not label these methods ineffective based on absent attribution.
- **Conditional fallthrough:** Not demonstrated. Predictors feed one bounded shared ICE candidate checklist; this is not a sequential production loop that waits for each model to fail before invoking the next. H11 is a transport-strategy trace, not predictor-model fallthrough.
- **Marginal/cumulative utility:** UNKNOWN. There is no policy-valid same-topology, same-observation predictor-disabled counterfactual. H02, H07, and H10 have different mapping/filtering profiles and cannot be combined as a matched causal comparison.
- **Selected checks and retries:** Standard Core session attempt fields were available on PASS rows and H11/H14. Per-candidate check order and retransmission counts remain `NOT_AVAILABLE`; pinned Pion ICE v4.0.10 does not expose the failed pair history through the used snapshot APIs. The strategy trace records only executed Genesis stages, not each ICE pair check. Inaccessible counts were not filled with zero.

## Metrics and recommendations

Latency samples are reported per held-out orientation in the matrix. The direct cells have two samples per declared profile, so no P95 or cross-profile performance ranking is appropriate. The Relay cell has two samples, also insufficient for P95. Per-Core CPU/peak memory was not measured because that would require additional monitoring infrastructure. Predictor mapping match, ICE nomination, authenticated Direct, and Relay are recorded as distinct evidence levels.

No tuning is justified by this matrix. Keep current strategy order, predictor portfolio, shared candidate/attempt budgets, and Relay fallback unchanged. Preserve the authenticated N+1 candidate-selection observations as evidence for later matched utility analysis; do not equate them with incremental success. Preserve H08 as a counterexample to “mapping match implies connectivity.” Preserve H14's authenticated Relay result separately from Direct.

Follow-up belongs to existing LAB.7/NAT.7.1 and roadmap work only: safe sanitized candidate/model attribution and valid conditional/marginal controls; actual preferred-transport failure fallback where the fixture can model it; independent held-out validation; and the already documented private-to-private WebRTC/hairpin/NAPT questions. This report opens no new research stage and changes no weights or scenario composition.

No confirmed production regression was established, so the Regression Knowledge Base receives no new defect entry. NAT timeout outcomes remain measured observations, not diagnoses. The manifest's unsupported/not-run cases remain explicit: shared-CGNAT allocation contention, directional firewall policies, interleaved allocator history through standard Core, jitter, delayed Invite v6 acceptance/candidate refresh, v6 Recovery/coordinator removal, and isolated WebRTC-only fallback.

## Final validation

The following gates are recorded for the exact diagnostic source checkpoint unless marked otherwise:

| Gate | Command / evidence | Result |
|---|---|---|
| Bounded instrumentation | `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/node -run '^(TestInteractiveV5ICEQUICPathAndProof|TestInteractiveSessionICEObservabilityIsSanitized|TestInteractiveStrategyDiagnosticSnapshotIsImmutable)$' -count=1`; `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/iceconnectivity -run '^TestSharedSocketICEChecksCoexistWithPRNLSTUN$' -count=1` | **PASS** |
| Harness unit suite | `python3 -B scripts/test_research_harness.py` | **PASS**, 70 tests, 1 existing skip |
| Laboratory unit suite | `python3 -B -m unittest lab.test_lab` | **PASS**, 117 tests |
| Targeted Race | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -race -p 1 ./internal/node -run '^(TestInteractiveV5ICEQUICPathAndProof|TestInteractiveStrategyDiagnosticSnapshotIsImmutable)$' -count=1` on unchanged source `49de6d7` | **PASS**; reused, production/test sources unchanged afterward |
| Standard Core held-out runs | Exact Linux standard binary above; 13 valid rows, 26 orientation runs; H13 setup failure excluded | **COMPLETE**, outcomes in matrix |
| Full Go suite | `GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-lab7-go-tmp go test -p 1 ./... -count=1` | **PASS**, all 17 package outputs `ok` or `no test files`; `internal/node` 329.895 s |
| `go vet` | `GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-lab7-go-tmp go vet -p 1 ./...` | **PASS**, exit 0 |
| Linux production build | Clean exact source binary above: SHA-256 `7b0990fadfd238530e7360fe2b5115329299af39ff03af3bb36cbd6a0fdc6c7d`, `vcs.revision=49de6d7`, `vcs.modified=false`. Final build command: `GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-lab7-go-tmp go build -p 1 -o /var/tmp/prnl-lab7-final-build/pornaul-linux-amd64 ./cmd/pornaul` | **PASS**; final binary SHA-256 `12b081b71863ac32e8b6529e45c791578fe5450be4f604a0a778d786a55e31cd`. Final build embeds branch HEAD `5c24284` and `vcs.modified=true` because documentation is being updated; `git diff 49de -- '*.go' go.mod go.sum` is empty and there are no Go embed directives. |
| Windows amd64 production cross-build | `GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-lab7-go-tmp CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -o /var/tmp/prnl-lab7-final-build/pornaul-windows-amd64.exe ./cmd/pornaul` | **PASS**; SHA-256 `77d3c6f4e6583c028f586e265cafe42cf6a1e3bfb18469a556c4b48b8eb544c5`. Same source-tree caveat as Linux build; physical Windows runtime **NOT RUN**. |
| JSON and diff hygiene | `python3 -B -m json.tool` on manifest, outcomes, and connectivity evidence; `git diff --check` | **PASS** |
| Graphify | `python3 -B scripts/graphify_project.py --check`; `python3 -B scripts/graphify_project.py build`; `python3 -B scripts/graphify_project.py --freshness` | **PASS / CURRENT**; 405 input files, 6,426 nodes, 17,549 edges, 289 communities; generated `graph.html` and compact navigation artifacts remain ignored and uncommitted. |
| WAN | Not needed for this isolated held-out task | **NOT RUN** |

All public results and limitations are separate from historic LAB.6 and NAT.7 evidence. No WAN, production policy change, push, merge, release, or LAB.7.1 transition was performed.
