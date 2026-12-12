# PRNL Connect Handoff

## Current work — NAT.6.4 closure and roadmap amendment

**Objective:** Close accepted NAT.6.4 as `IMPLEMENTED / PARTIALLY VALIDATED`, align ROADMAP, PROJECT_CONTEXT, this handoff, and NAT Problem Knowledge Base, record NAT.6.4.1 as future research only, refresh Graphify, then fast-forward merge and push the feature branch. Do not start NAT.6.4.1 or NAT.6.5.

**Branch/worktree:** `feature/nat-6-4-adaptive-mapping`, `/home/sly/PRNL Connect-nat64`. Accepted code/lab checkpoint: `daed4a3d66ea81c0e9a8c45949b72b6f087a7156`. Production Connectivity Core source baseline remains `87be51a4cff8d8012d87912fc21c854a6dbedf41`; no production Go code, connectivity policy, or dependency changed.

**Established result:** selected Invite v5 Direct controls passed on calibrated lab profiles; peer-IP observer placement supported ADM Direct, while independent observer attempts timed out. PCP Core Direct passed with lease-bound candidates, but packet evidence was inconclusive and the NAT model approximate. Observer-free runs had zero candidates and zero attempts, not a tested traversal failure. Short-lifetime peer-flow attribution is inconclusive. WAN, physical Windows runtime, and real-router applicability are NOT RUN/unverified. Full evidence is in [`docs/reports/nat-6-4-adaptive-mapping.md`](docs/reports/nat-6-4-adaptive-mapping.md); problem records are in [`docs/NAT_PROBLEM_KNOWLEDGE_BASE.md`](docs/NAT_PROBLEM_KNOWLEDGE_BASE.md).

**Required roadmap amendment:** Add NAT.6.4.1 — Predictive & Probabilistic NAT Traversal as research-only between NAT.6.4 and conditional NAT.6.5, expand LAB.5 and Grand Challenge coverage, define NAT.8.1 NAT Inspector, and retain the release sequence and optional post-release telemetry limits from the accepted task.

**Validation plan:** Documentation-only. Run `git diff --check`, Graphify check/build/freshness once after edits. Do not rerun Go tests, builds, WAN, or experiments; the accepted checkpoint already records 106 lab tests and existing production checks remain applicable to unchanged Go source.

**Integration plan:** Root main worktree `/home/sly/PRNL Connect` was clean at `87be51a4cff8d8012d87912fc21c854a6dbedf41`; feature branch descends from main. Before integration, fetch and confirm `origin/main` has not moved. If still fast-forwardable, create one documentation/closure checkpoint on this branch, fast-forward main, push, and verify local/remote SHA and clean worktrees. Do not touch Freeze tags, Data Plane refs, other worktrees, releases, or unrelated artifacts.
