# NAT.7.1 — Targeted Connectivity Improvements

**Status:** **TARGETED DIAGNOSTICS COMPLETE / PARTIALLY ATTRIBUTED WITH KNOWN LIMITATIONS.** No production defect confirmed and no production policy changed. The authorized questions close at the evidence boundaries below; this does not claim universal connectivity.

## Scope and artifacts

- Branch: `feature/nat-7-1-connectivity-improvements`; base `a97e5b01f0a21c9c3c803deab442304b4c01a419`.
- Production binary: standard Linux binary from source `49de6d7d15b252b69e95e232d6baf75bfa25c11d`, SHA-256 `7b0990fadfd238530e7360fe2b5115329299af39ff03af3bb36cbd6a0fdc6c7d`.
- Immutable LAB.7 evidence remains in the original report, manifest and outcome JSON. No row was modified or replaced.
- Lab preflight was VERIFIED before NAT.7.1 runs: external network disabled, task namespaces available, OOM=0, MemAvailable about 1.03 GiB, free swap 4.84 GiB, PSI near 0, task filesystem free about 6.3 GiB. Runs were sequential and task-owned cleanup passed.

## Targeted diagnostic results

| Question | Execution | Result | Interpretation |
|---|---|---|---|
| Correct coordinator-assisted H13-like check | New standard-binary v6 run, seed 770712, A=ADM/APDF, B=EIM/APDF, third task-owned coordinator, Direct target required, no independent-observer override, both Invite directions | **TIMEOUT before Invite/Accept.** Environment, coordinator and participant readiness passed. The expected `coordinator-links` stage did not pass; both directions stopped while waiting for authenticated participant→coordinator connectivity. No Invite, Accept, grant, target authentication or proof was observed. Cleanup passed. | Separate from immutable LAB.7 H13. The failure is localized to the first-hop coordinator-link boundary, before session/grant lifecycle. Sanitized artifacts do not expose a lower-level dial cause; no coordinator or target-path defect is established. No identical retry. Run `7fb3fd9250983bed63cc`; JSONL task-local at `/var/tmp/prnl-nat71-results/h13-corrected.jsonl`. |
| H11 with full 120-second active window | Same H11 UDP QUIC-blocked profile, standard binary, both fresh orientations, `--connect-timeout 120`; production budget unchanged | **TIMEOUT, valid full-window result.** A→B completed at 122.3 s and B→A at 244.3 s cumulative. Both ICE sessions nominated but QUIC remained blocked; each consumed 5 shared attempts. Trace: ICE failed (~5.6 s) → Direct failed (5.0 s) → Direct retry failed (~24.2/24.7 s), then waited to the 120 s active bound. Cleanup and packet/guard evidence passed. | Runner now allows full Core window and emits structured results. TCP fallback is not established: fixture blocks peer QUIC UDP but does not independently define peer TCP NAT policy. Relay was disabled; no authenticated connection or application check occurred. Run `2624f0d19107435b42f1`; JSONL task-local at `/var/tmp/prnl-nat71-results/h11-full-window-fixed.jsonl`. |

## Laboratory deadline correction

The mismatch was across the harness lifecycle: `lab.cli` and nested `local-v4` capped runs at 90 s, the `connect` IPC action had a fixed 30 s parent timeout, and the outer subprocess had a fixed 180 s timeout for two sequential orientations. At 120 s these could terminate before the child wrote the structured result and cleaned its task namespaces. The minimal test-only correction accepts at most 120 s, gives each `connect` action the active window plus 15 s for the IPC response, sizes the supervisor to one/two windows plus 60 s setup/teardown, and allows a bounded 45 s interrupt cleanup grace. Existing 8 MiB total and 64 KiB record limits remain unchanged. Targeted regression tests cover the CLI limit, timeout derivation, SIGINT cleanup and result recovery. No production deadlines or budgets changed.

## Evidence review

- LAB.7 H03–H06 remain packet-verified TIMEOUTs with no ICE nomination. The available outcomes show EIM observer mapping differs from ADM peer-specific mappings where applicable. This is consistent with the declared model and does not by itself identify a production defect. Candidate eligibility and packet delivery remain distinct; no predictor policy or budgets were changed.
- H08 still shows matching N+1 mappings without nomination. No authenticated causal failure boundary was exposed; ICE role/check synchronization and candidate-pair eligibility remain unresolved rather than attributed to production.
- H11 nominated ICE, but the fixture blocks only peer QUIC datagrams and does not independently control peer TCP NAT policy. The valid 120-second run shows nomination but no authenticated transport; it cannot separate missing TCP path/candidate from a planner fallback defect because the fixture does not control peer TCP policy.
- H14's authenticated Relay fallback remains preserved evidence. This NAT.7.1 execution did not invalidate it.
- No Regression Knowledge Base defect entry is warranted: neither targeted run established a production regression. No production source, predictor portfolio, strategy order, weights, deadlines or budgets changed.

## Disposition

The coordinator check localized the stop to first-hop participant→coordinator connectivity before Invite/grant. H11 completed at the full active window with nomination but no transport authentication. H03–H06 remain consistent with packet-verified observer-versus-peer-specific mappings; H08 remains bounded by unavailable ICE pair/check-order evidence after prediction mapping matched. No production defect was confirmed. The bounded diagnostic questions close at these explicit evidence boundaries; do not repeat identical cells. No WAN, push, merge, Invite redesign, NAT.7.2, or Grand Challenge work was performed.


## Validation

- `python3 -B -m unittest lab.test_lab`: **PASS**, 119 tests before adding the final timeout-lifecycle regression.
- `python3 -B -m unittest lab.test_lab.ExperimentModelTests.test_production_active_window_timeout_is_preserved_end_to_end lab.test_lab.ExperimentModelTests.test_full_window_subprocess_timeout_allows_owned_cleanup_before_reading_result lab.test_lab.ExperimentModelTests.test_local_v4_runner_accepts_production_120_second_window`: **PASS**, 3 focused tests on final harness code.
- `python3 -B scripts/test_research_harness.py`: **PASS**, 70 tests, one existing skip.
- `git diff --check`: **PASS**. No Go production source, module/dependency, candidate policy, or production deadline changed. Full Go suite, vet, Race, platform builds, WAN and full LAB.7 matrix were not repeated.
- Graphify was refreshed in the feature worktree after the final report update: 6,443 nodes, 17,568 edges, 274 communities; generated output remains ignored and uncommitted.


## Integration closure

Feature checkpoint `4fb5bd1cf9a4f94b890976b3e7f6d44c0f206327` was pushed and fast-forward merged into `main`. Production Core remained unchanged relative to verified LAB.7 source `49de6d7d15b252b69e95e232d6baf75bfa25c11d`; no Go, Race, vet, cross-build, WAN, or network experiment was repeated for closure. Freeze tags and Data Plane refs were not modified.
