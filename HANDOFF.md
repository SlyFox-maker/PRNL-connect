# HANDOFF

**Updated:** 2026-12-14 (America/Mexico_City)

## Current state

LAB.7 — Independent Held-Out Validation is complete locally on `feature/lab-7-independent-heldout-validation`, worktree `/home/sly/PRNL Connect-lab7`. Base main: `c6533f1e2f728718ab7d3312debbe60e3abce9c9`. Telemetry source: `49de6d7d15b252b69e95e232d6baf75bfa25c11d`. Held-out manifest: `5c24284ca127818e54e034182521fb50461f772e`, SHA-256 `04b842acb170ce81317ee342312f7bac167f287ce50ff02cb09dd1e8a3121c81`; frozen before the first Core run and unchanged.

## Results

The fixed set has 14 scenarios: 13 valid network rows (26 orientation runs), plus H13 rejected before topology/Core startup due to an unmanifested CLI option. Results: 8 authenticated Direct QUIC, 2 authenticated Relay over TCP, 16 TIMEOUT, and 1 SETUP_FAILURE scenario. These heterogeneous outcomes are not a pooled NAT success rate. H03 ran before H02 due to operator ordering error and was retained without replacement. Full matrix, sanitized evidence, caveats and recommendations are in [the LAB.7 report](docs/reports/lab-7-independent-heldout-validation.md) and [outcomes JSON](docs/reports/lab-7-outcomes.json).

The exact clean standard Linux binary used for runs came from `49de6d7`, SHA-256 `7b0990fadfd238530e7360fe2b5115329299af39ff03af3bb36cbd6a0fdc6c7d`, with exact `vcs.revision`, `vcs.modified=false`, no lab build tags. N+1 was automatically selected in H07 successful sessions, but ordinary EIM candidates were also viable; causal/marginal attribution remains UNKNOWN. H08 mapping matches did not nominate. Relay in H14 is not Direct. No production defect was confirmed and no production policy changed.

## Validation

- Focused Go regressions, shared-socket ICE test, Race, research harness tests (70, one existing skip), and lab unit tests (117) passed.
- Full `go test -p 1 ./... -count=1`: PASS, 17 package results; `internal/node` 329.895s.
- `go vet -p 1 ./...`: PASS.
- Linux and Windows amd64 production cross-builds: PASS. Physical Windows runtime: NOT RUN. Final worktree builds include documentation-dirty VCS metadata, but Go/module/embed production sources are unchanged from the tested binary source checkpoint `49de6d7`.
- WAN: NOT RUN. No public probes, push, merge, release, or LAB.7.1 work.

## Closure disposition

The frozen run set and all required risk-based checks are complete. Graphify is CURRENT; final diff/JSON checks passed. Create one local report/evidence closure commit from this worktree. No held-out row or completed test should be rerun. Do not push, merge, release, start LAB.7.1, or touch `.vscode/`, Freeze tags, Data Plane refs, user files, or other worktrees.
