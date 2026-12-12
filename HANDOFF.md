# PRNL Connect Handoff

## Completed local work — NAT.6.4.1 Predictive & Probabilistic NAT Traversal

**Objective:** Evaluate bounded prediction/probabilistic methods for cold Invite v5 Direct across destination-dependent NATs; integrate production behavior only after controlled benefit and security review.

**Disposition:** Research checkpoint complete, **RESEARCH COMPLETE / PARTIALLY VALIDATED**, no production integration. A fixed N+1 candidate delivered UDP payload only in a seeded-sequential APDM/APDF emulator fixture. No signed Invite v5 predicted candidate, authenticated Core Direct, physical NAT, or WAN result exists. Recommendation: retain the work as research-only; do not enable a predictor or expand attempt budgets.

**Branch/worktree/base:** `feature/nat-6-4-1-predictive-probabilistic`, `/home/sly/PRNL Connect-nat641`, base `6be7b39cab86b3caf346b936e3620804c748d8a0`. Main worktree unchanged.

**Changed files:** `lab/predictive_nat_models.py`, `lab/test_predictive_nat_models.py`, `lab/test_nat_emulator.py`, `lab/README.md`, `docs/reports/nat-6-4-1-predictive-probabilistic.md`, `docs/NAT_PROBLEM_KNOWLEDGE_BASE.md`, `docs/roadmap.md`, `PROJECT_CONTEXT.md`, this file.

**Architecture finding:** `NATBehaviorProfile` has bounded, generation/freshness-scoped mapping observations but does not prove port-allocation order/preservation. Invite v5 signs ICE data and binds candidates to exact endpoints in its signed v4 candidate set; candidate gathering also enforces that allowlist. There is no honest predicted-candidate provenance or live v5 candidate-update exchange. Do not relabel a guess as an observed STUN candidate or weaken candidate binding. See the report and NAT-PROB-015.

**Invariants:** Invite v5 only for new research; two target peers; no coordinator, Relay, TURN, public probing, WAN, or port spraying. Keep filtering/authentication/consent, candidate provenance, deadlines, budgets, cancellation and generations unchanged. Do not treat candidate match, UDP delivery, ICE nomination, and authenticated Direct as equivalent. Freeze/Data Plane refs unchanged.

**Validation on this worktree:**

- `python3 -B -m lab.cli calibrate` — PASS, 15 real-UDP packet vectors via isolated launcher; external network disabled, host namespace unchanged, production runtime false, cleanup PASS.
- `python3 -B -m unittest lab.test_predictive_nat_models -v` — PASS, 6 tests.
- `python3 -B -m lab.predictive_nat_models --trials 20000 --seed 641401` — PASS; deterministic-seed finite-domain and simplified Poisson sensitivity model output documented in the report. EVM/PSM variants are explicitly heuristics, not exact algorithm reproductions.
- `git diff --check` — PASS before final documentation update; rerun before commit.
- Go tests/Race/vet/cross-build — NOT RUN because production Go code and dependencies are unchanged.
- Full Core prediction, WAN, and public probes — NOT RUN; signed candidate contract does not carry a guess, and no protocol change is justified by the synthetic packet PoC.

**Resources/setup:** Lab preflight passed with external access disabled, no host namespace change, OOM counter 0; measured `MemAvailable` ~2.04 GB, swap free ~8.69 GB, `/var/tmp` ~14.2 GB. Work was sequential. No task-owned long-running process remains. No setup failures; elapsed duration was not measured.

**Next action:** Verify final diff/worktree, then create one local checkpoint commit. No further experiment or production change is planned. Do not push, merge, run WAN, or start NAT.6.5.
