---
name: graphify
description: Use the project's local Graphify knowledge graph for scoped PRNL architecture navigation, then verify every conclusion in source and tests.
---

# PRNL Graphify workflow

This project-local skill is discoverable by a new Codex session from `.agents/skills/graphify/`. Graphify is a local navigation aid only, not a runtime dependency or source of truth.

## Safety boundary

- Use only the reviewed tracked/eligible-untracked allowlist enforced by `scripts/graphify_project.py`.
- Do not invoke full-corpus extraction, semantic/LLM extraction, external providers, repository cloning, Graphify global graphs, hosted services, export/upload commands, MCP, watch mode, or hooks.
- Keep `GRAPHIFY_QUERY_LOG_DISABLE=1` for queries. Queries are local; never include raw credentials or user data in a query.
- Do not read `docs.zip`, user profiles, identities, runtime state, access files, binaries, or caches.
- Generated artifacts stay in ignored `graphify-out/` and are never committed.

## Navigation

For visual architecture navigation, start from the Project→Subsystem→Package→File→Symbol explorer in `graphify-out/graph.html`; use its toggle to return to Graphify's original community view. Source-derived community labels retain original IDs. Search supports code/documentation categories and type, file, package and symbol names. `graphify-out/navigation.json` is the compact derived machine index for bounded local lookup; do not load the full `graph.json` into model context when the index or HTML view answers the question.

For architecture, dependency, impact, cross-component debugging, refactoring, stage preparation, audits, and context recovery, check freshness first and use one focused query before broad search or source reads:

```sh
python -B scripts/graphify_project.py --freshness
GRAPHIFY_QUERY_LOG_DISABLE=1 graphify query "<specific question>" --graph graphify-out/graph.json
```

Use `graphify path "<node A>" "<node B>" --graph graphify-out/graph.json` or `graphify explain "<node>" --graph graphify-out/graph.json` only to answer a concrete follow-up. Then open the specific files and verify the answer. Inferred relationships are leads, not proof. For a simple edit to a known file or symbol, targeted `rg` navigation is sufficient. If freshness is STALE or UNAVAILABLE, do not trust graph edges; use targeted source navigation and record the reason.

## Updating

After a meaningful structural source/document change, check scope and update once:

```sh
python -B scripts/graphify_project.py --check
python -B scripts/graphify_project.py build
python -B scripts/graphify_project.py --freshness
```

The builder compares input hashes against current working-tree files, including eligible untracked files. Go/Python AST output is cached per file content; Markdown structure is refreshed locally on each build. Re-clustering, report, and Graphify-native interactive `graph.html` are regenerated from the same graph. Run once after a logically complete change set and before final report/checkpoint, not after each save. Never run concurrent builds. If the output directory is not marked as managed by this project, stop and inspect it rather than overwriting it.

When navigating mechanism readiness for the Research-to-Production Integration Gate, use the status/search panel in generated `graphify-out/graph.html`. Its compact source is `docs/reports/research-to-production-index.json`; maintain that navigation projection against the canonical `research-to-production-inventory.md`, not instead of it. The index is freshness-hashed but is not treated as a semantic graph node. Status means implementation maturity, not a promise of connectivity success.

The architecture explorer labels relation type and `EXTRACTED`/`INFERRED` confidence, supports incoming/outgoing traversal, a one/two-hop neighborhood and bounded reverse potential-impact view. These are static navigation paths; neither inferred links nor extracted calls prove runtime execution. Verify important conclusions in source and tests.
