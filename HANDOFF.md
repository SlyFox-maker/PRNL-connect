# PRNL Connect Handoff

## Graphify Semantic Navigation & Usability

**Objective:** improve local Graphify navigation using the existing research-to-production mechanism inventory: show mechanism integration state, make blockers searchable, and provide a compact machine-readable index for the next Integration Gate.

**Worktree:** `/home/sly/PRNL Connect-graphify`, branch `feature/graphify-semantic-navigation`, base `f9b9b3f00c28f9eebe31c0de445465cd5b44d088`. The primary worktree is separate and contains a user `.vscode/`; do not modify or stage it. No production integration, WAN, merge, or push is authorized.

**Scope/invariants:** Graphify/docs/index only. Do not change Connectivity Core, production policy, the canonical mechanism findings, `.vscode/`, Freeze tags, or Data Plane refs. Status vocabulary: Production, Lab-only, PoC, Research-only, Deferred. Any visual/index disposition is navigation metadata linked to the canonical `docs/reports/research-to-production-inventory.md`.

**Completed:** read the Graphify skill and inventory; the starting graph was unavailable in this worktree, so no stale graph query was used. Added a 14-entry JSON navigation projection of the existing inventory and a local Graphify HTML panel with visually distinct maturity labels, mechanism/component/blocker search, status filter, unresolved-only toggle, evidence and next-gate links. The Graphify builder freshness-hashes the JSON but keeps it out of semantic graph extraction, validates the index and requires the panel in generated HTML. Updated the skill and Graphify documentation. The available statuses are Production, Lab-only, PoC, Research-only and Deferred; no current inventory row is classified solely Research-only.

**Validation:** focused Python AST/schema/panel validation PASS. `python3 -B scripts/graphify_project.py --check` PASS; sequential `build` PASS with 384 inputs, 6,002 nodes, 16,154 edges and 270 communities; `--freshness` CURRENT. `git diff --check` PASS. No Go suite/build/WAN. The generated panel was not separately browser-rendered.

**Final action:** after this handoff edit, rerun Graphify check/build/freshness and `git diff --check`, then inspect the scoped diff and commit only `.agents/skills/graphify/SKILL.md`, this handoff, `docs/graphify-integration.md`, `docs/reports/research-to-production-index.json`, and `scripts/graphify_project.py`. Keep all `.vscode/` paths unstaged. No merge/push or production integration; stop for separate authorization.
