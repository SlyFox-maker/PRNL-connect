# HANDOFF

**Updated:** 2026-12-13 (America/Mexico_City)

## Active task

Close LAB.6 — Resume Core Optimization from local production-source checkpoint `f8fb2aea1a38313b5aa0c20f771f5f69bc3419cc`. Worktree: `/home/sly/PRNL Connect-lab6`; branch: `feature/lab-6-adaptive-connectivity-optimization`. This is a local feature checkpoint only. Do not push, merge, or start LAB.7/NAT.7.2.

**Expected result:** a bounded, evidence-backed comparison of the frozen NAT.7 baseline and the Invite-lifecycle-corrected f8 source; quantify observable candidate utility, session outcomes, latency and resource proxies; preserve UNKNOWN for causal attribution not emitted by standard Core; document recommendations and limits; create one clean local checkpoint.

## Completed

- Preserved the historical NAT.7 baseline at `43fa97ac116685939929846a13528d91375338d9` separately from f8. Do not pool their lifecycle windows or denominators.
- Ran six fresh standard-binary Invite v6.1 cold lab sessions on f8 with isolated rootless NAT profiles, packet capture, no Relay/coordinator/TURN/manual mapping, external network disabled, and clean task-owned teardown. APDM/EIM passed 4/4 across both Invite directions and full-observer/observer-response-drop evidence conditions. EIM/APDF with no signed predictions passed 2/2 across both directions. All six passed ICE nomination/path match, expected-peer authentication, Invite proof, Control, bidirectional Ping/Chat, and cleanup.
- Candidate-to-mapping correlation: N+1 2/2, `combined` 2/2, PSM 0/1; ordinary EIM candidates also matched all four APDM/EIM sessions. Thus selected model, conditional fallthrough and model-level marginal/cumulative utility are UNKNOWN. The EIM/APDF reference is not an APDM/EIM no-prediction counterfactual. Per-candidate retransmits and numeric attempt values were not retained; do not infer attempts from candidate count.
- No production strategy order, weights, timeouts, candidate budgets, attempt budgets or resource policy changed. LAB.7 held-out data was not accessed. Kernel NAPT TIMEOUT remains unattributed evidence.
- Updated the LAB.6 report, sanitized connectivity evidence ledger, machine-readable mechanism index, canonical mechanism inventory, ROADMAP, PROJECT_CONTEXT and this HANDOFF. Report contains exact runs, hashes, commands, comparisons and limitations.

## Validation evidence

Exact tested source SHA: `f8fb2aea1a38313b5aa0c20f771f5f69bc3419cc`.

- Six standard-binary isolated Core sessions: **PASS 6/6** with the checks listed above.
- Full Go suite: `GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-lab6-go-tmp-f8 go test -p 1 ./... -count=1` — **PASS**, all 17 packages; `internal/node` 329.747s. Ran on a clean detached worktree at exact f8; log `/var/tmp/prnl-lab6/go-test-f8.log`.
- Vet: `GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-lab6-go-tmp-f8 go vet -p 1 ./...` — **PASS**, exit 0; log and exit file under `/var/tmp/prnl-lab6/`.
- Targeted Invite-lifecycle Race passed previously on exact f8; no Go/test sources changed afterward, so it was reused rather than rerun.
- Standard Linux and Windows amd64 builds passed from exact f8 with clean embedded revision. SHA-256: Linux `9fc4ce9fb5c2f7d09a65089650f6dc93fa626797e9737d8a98ec3958c5c75a1e`; Windows `202e28405fe8f566ca5cd973e4e6bb97cf5a120237278439a654f94b0f245bf4`. Physical Windows runtime: **NOT RUN**.
- No WAN/WebRTC repeat; no full Direct benchmark; no LAB.7 held-out use.

## Invariants and exclusions

Keep the 30-minute parent Invite lifetime separate from the 120-second active connect window and short-lived candidate freshness. Do not renew stale observations. Do not interpret NAT/ISP or kernel behavior without packet evidence. Do not claim predictor selection from ICE nomination alone. Preserve authentication, proof, consent, shared bounded candidate/attempt budgets, Relay/fallback, cancellation and cleanup. No new predictors, harness, production edits, WAN, merge, push, or roadmap transition in this task.

## Completion state

- Documentation, evidence ledger, inventory, roadmap and project context are reconciled to the measured f8 cohort. No production source changed in this closure delta. JSON validation and `git diff --check` passed.
- Graphify was refreshed after the documentation set was complete: 404 inputs, 6,408 nodes, 17,512 edges, 273 communities; freshness CURRENT.
- Full suite, vet, applicable Race evidence, Linux/Windows builds and six lab runs are complete at the exact source SHA above. Temporary f8 binaries, build temp directory and the clean detached f8 build worktree were removed; persistent Go caches and sanitized run/log evidence were preserved.
- Remaining epistemic gaps are recorded as UNKNOWN: per-model selected candidate, conditional cascade/fallthrough, marginal and cumulative predictor benefit, per-candidate retransmission/attempt counts, and delayed authenticated connectivity. The different-profile no-prediction reference is not a causal control. LAB.7 held-out data is untouched.
- Create one local documentation checkpoint from the seven intended files. Do not push, merge, begin LAB.7/NAT.7.2, rerun tests, or reopen experiments without a new request.
