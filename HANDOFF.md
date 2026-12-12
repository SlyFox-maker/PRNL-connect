# PRNL Connect Handoff

## NAT.6.4.1 — final local checkpoint

**Task/state:** NAT.6.4.1 predictive connectivity research is implemented and **PARTIALLY VALIDATED**, not a full/general pass. Working branch `feature/nat-6-4-1-predictive-probabilistic`, worktree `/home/sly/PRNL Connect-nat641`, started from `a38875a1350ddcaab0378e150fadad96c5ac1717`. A single local checkpoint is being prepared. No merge, push, WAN, public probes, or NAT.6.5.

**Result:** Preserve historical packet outcomes N+1 2/20, EVM 1/20, PSM 8/20 as synthetic-model-only evidence. Test-only Linux Invite v6 reached authenticated Direct QUIC with ICE nomination/path match, expected Peer ID, Invite proof, Control, bidirectional Ping/Chat, and cleanup for N+1 once and EVM three times in selected one-sided APDM/EIM profiles; the runs covered both Invite orientations. PSM in the smooth sequential Core profile and N+1 with APDM/APDF on both sides timed out without nomination. This validates a narrow experimental path, not algorithm efficacy, physical NAT behavior, or production readiness. No active predictor is enabled in standard builds.

**Implementation/security:** Invite v6 and predictive candidate handling compile only with `pornaul_lab && linux`; the standard build regression confirms no lab v6 interface. Invite v5 wire semantics and default lifecycle remain unchanged. Predictions are signed but explicitly unverified, session/generation bounded, and cannot replace expected Peer ID authentication or Invite proof. Passive local/mapped-port evidence remains low-confidence; unknown mapping class/rate and unseen allocations stay `UNKNOWN`.

**Confirmed lab defect:** `PRNL-REG-LAB-PREDICT-001`: the sidecar correlation regex omitted `_` from model identifiers and mislabeled predicted candidates. Fixed and regression-tested; the defect affected reporting only, not Core dialing. NAT-PROB-017 records the predictive Core outcomes and their boundaries.

**Validation:**
- `python3 -B -m unittest lab.test_lab -v` — PASS, 107 tests.
- Targeted `go test -p 1 -tags=pornaul_lab` for Invite v6/prediction/CLI; standard-build isolation test; targeted v5 regressions — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOTMPDIR=/var/tmp/prnl-nat641-gotmp go test -p 1 ./... -count=1` — PASS before the final CLI-only build-tagged response-version guard; targeted standard/lab CLI tests passed after it.
- Targeted Race tests for v5 lifecycle and lab prediction — PASS before that guard; no shared Core lifecycle code changed afterward.
- `go vet -p 1 ./...` — PASS before that guard.
- Standard Linux package test and Windows amd64 cross-build — PASS after the final guard; physical Windows runtime NOT RUN.
- WAN/public probes NOT RUN by scope. No task-owned Core processes remain.

**Documentation/Graphify:** Stage report, NAT Problem Knowledge Base, Regression Knowledge Base, PROJECT_CONTEXT, roadmap, and this handoff reflect the final outcomes. Graphify build completed and freshness is CURRENT: 5,949 nodes, 16,023 edges, 263 communities across 379 inputs.

**Next action:** Inspect `git diff --check` and the staged file list for only task-owned source/tests/docs, then create one local commit. Graphify artifacts remain ignored and are not committed. Do not push or merge. Detailed evidence and packet counts are in [`docs/reports/nat-6-4-1-predictive-probabilistic.md`](docs/reports/nat-6-4-1-predictive-probabilistic.md).
