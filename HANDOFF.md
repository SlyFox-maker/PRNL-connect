# PRNL Connect Handoff

## Working state — 2026-12-10

- Task: Development Workflow Optimization; documentation only.
- Branch/worktree: `feature/development-workflow-optimization`, `PRNL Connect-workflow`.
- Base: integrated main `f0490fe3cbfc562a80ea8449560a5ed1e661b50f`; final checkpoint is the commit containing this state (see `git log -1`).
- Completed: consolidated risk-based rules; removed routine mixed-version gates; standardized short paths, detached process lifetime and direct CLI diagnostics; assigned document ownership and this file as compact resume state.
- Validation: production/test/script contents unchanged from base. Only document consistency, diff check and one final Graphify rebuild are required. Exact results are in the workflow report.
- Task-owned processes: none. WAN/build/test processes: none started.
- Current hypothesis: no product investigation active. Known infrastructure pitfalls are indexed in the regression knowledge base.
- Next action: review this single documentation checkpoint for merge; do not start NAT.4.
- Blockers: none for documentation completion. Legacy harness remote builder retains a fixed RAM gate; ordinary WAN uses direct CLI and adaptive checks; see the workflow report before selecting bulk runs.

## Stable project and evidence

NAT.3 is completed and integrated on main. Canonical architecture, decision history and preserved Data Plane refs are in [PROJECT_CONTEXT](PROJECT_CONTEXT.md); stages and Grand Challenge obligations are in [ROADMAP](ROADMAP.md) and [detailed roadmap](docs/roadmap.md).

NAT.3 current-code v4 WAN Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair with authentication, target proof, Direct QUIC IPv4, Control and bidirectional Ping/Chat. Full Go suite, vet, targeted Race and platform builds passed on code `7fe1cf599dde251e7a7750be43190b9bd0415a0e`. Physical Windows runtime is NOT RUN. See the [canonical evidence](docs/reports/nat-3-final-integration-wan-validation.md).

NAT.2 mixed-version 3/4 is historical and remains an explicit NAT.8.2 item; do not reinterpret it as full PASS or rerun it during ordinary stages. Independent WAN coordinator/Relay, alternate-coordinator Recovery and in-flight grant cancellation remain Grand Challenge obligations. Freeze refs, Data Plane branches, profiles and caches are preserved.
