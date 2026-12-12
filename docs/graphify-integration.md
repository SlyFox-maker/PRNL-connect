# Graphify — Semantic Navigation & Usability

## Scope and safety

Graphify is an optional local development aid, not a PRNL runtime or Go dependency. The project workflow pins Graphify 0.9.53 and uses `scripts/graphify_project.py` with `.agents/skills/graphify/SKILL.md`. Local Go/Python AST and Markdown structure extraction, deterministic graph assembly, clustering, and native export are used; no semantic/LLM extraction, repository upload, telemetry, hosted service, global graph, watcher, MCP service, or hook is part of this workflow.

The builder enforces a reviewed allowlist; it rejects symlinks, out-of-root paths, oversized files, and high-confidence secret patterns. It excludes local profiles/identities, credentials/access files, runtime state, logs, local configuration, archives, generated binaries, build outputs, caches, virtual environments, temporary files, `docs/artifacts/`, ignored files, and this report. `.graphifyignore` is supplementary; the builder is authoritative. The existing `docs.zip` was not opened or modified. The user's `.vscode/` directory was not read, changed, or staged.

Generated outputs are local under ignored `graphify-out/`. They are never committed. `graph.json` is the full source graph; `navigation.json` is a derived bounded-navigation projection.

## Semantic labels and hierarchy

The initial `graph.html` view is an architecture explorer with source-path levels:

`Project → Subsystem → Package → File → Symbol`

Only subsystem cards appear initially; users expand packages, files, and symbols. Root-level project files are grouped under the project-files subsystem. Nodes without an indexed source are placed in a separate `Nodes without indexed source` subsystem and do not receive a misleading source-file link. Labels are derived from indexed paths, not inferred architectural ownership. A toggle preserves access to Graphify's original community view.

Community display names use the dominant member package and source filenames, with the existing `C<ID>` retained. They do not change community IDs, node IDs, edges, or assert new semantics. The current implementation creates labels from the clustered graph membership rather than an external/LLM naming pass.

Search covers function/type/symbol labels, files, packages, paths, and IDs; exact names and paths rank above substring matches. Category facets are Production, Lab, Experimental, Tests, Documentation, Developer tools, and Unlocated. The selected node view supports incoming and outgoing relationships, relation-type filtering, one/two-hop neighborhoods, and bounded reverse potential-impact traversal. Results are capped in the interface to avoid dumping the whole graph.

Graphify's relation type and confidence remain visible. `EXTRACTED` and `INFERRED` are distinguished, and inferred links are explicitly not represented as confirmed function calls. All graph relationships are static navigation leads, not runtime traces; users must verify important conclusions in source/tests.

## Compact integration navigation

`navigation.json` is generated from the same graph and communities as `graph.json`. It preserves source node IDs, labels, source locations, node kind/origin, categories, community IDs, and original edge endpoints/relation/confidence. It adds the hierarchy without rewriting the source graph. The file carries a SHA-256 of `graph.json` and a canonical content digest; the project freshness command verifies both and checks that the HTML embeds the same navigation digest. This supports bounded lookups without loading the full graph JSON into model context.

The existing mechanism inventory panel remains integrated into the explorer. Its machine-readable source is [`research-to-production-index.json`](reports/research-to-production-index.json), a compact view of the canonical [mechanism inventory](reports/research-to-production-inventory.md). It supports text search, status filters, and unresolved-blocker filtering. Statuses distinguish Production, Lab-only, PoC, Research-only, and Deferred; status describes implementation maturity, not universal connectivity. The inventory and linked evidence remain authoritative. At this checkpoint the inventory has 14 entries: 11 Production, one Lab-only, one PoC, one Deferred, and none solely Research-only.

## Five-task navigation benchmark

Five fixed architecture tasks were checked: Invite v5 lifecycle, shared UDP dispatcher ownership, ICE-assisted Genesis dependencies, the standard versus lab-only Invite v6 boundary, and related regression tests. Each method received five searches. A fixed expected set contained 24 relevant source/test anchors. The benchmark measures output and paths surfaced, not actual files opened or exact token consumption.

| Method | Operations | Result bytes surfaced | Candidate paths (sum per task) | Expected anchors found |
| --- | ---: | ---: | ---: | ---: |
| Graphify CLI natural-language queries | 5 | 33,392 B | 70 | 10/24 |
| Architecture Explorer search over `navigation.json` | 5 | 21,185 B | 19 | 11/24 |
| Scoped `rg -l` baseline | 5 | 13,698 B | 391 | 17/24 |

Exact navigation queries were `interactive_v5`, `dispatcher`, `iceconnectivity`, `interactive_v6_lab`, and `interactive_v5_node_test`. The scoped `rg -l` aliases were, in order: `interactive_v5|InteractiveV5|Invite v5`; `dispatcher|Dispatcher|shared UDP`; `iceconnectivity|ICE|Genesis`; `interactive_v6_lab|InteractiveV6Lab|lab-only`; and `TestInteractiveV5|interactive_v5.*test|REGRESSION_KNOWLEDGE_BASE`. `rg -l` returned matching paths only. The explorer emits bounded symbol/path/community cards. Graphify CLI emits graph nodes/edges and can truncate its candidate set. The browser loaded `graph.html` once (5,111,728 bytes at this build, including the embedded navigation payload); `navigation.json` itself is 4,670,476 bytes. A fresh Graphify CLI query used the 8,960,291-byte full graph, and each `rg` query searched the 6,531,538-byte allowlisted corpus (logical input sizes, not measured physical disk I/O). Exact token usage and elapsed time were not measured. In this small sample, `rg` had the highest anchor recall; the explorer surfaced fewer candidates and slightly more anchors than Graphify CLI, while adding hierarchy/relationship context. None replaces direct source verification. These are proxy metrics, not a controlled usability or productivity study.

## Browser validation

Firefox 159.0.1 was driven headlessly through local Marionette with a task-owned temporary profile, not the user's profile. The browser opened the generated local `file://` page and exercised subsystem→package→file→symbol expansion, exact symbol and root-file search, category filters, selected-node details, incoming/outgoing relationships, relation filtering, bounded impact, mechanism status/blocker filters, and toggling to/from Graphify's original view. The verified sample showed eight subsystem cards, 14 packages under `internal`, 99 files in `internal/node`, and 58 symbols in `recovery.go`. Searching `labPoissonCount` returned one result; excluding its Lab and Experimental facets reduced it to zero. The 188 nodes without indexed source are grouped separately and do not expose a false source-file link. The mechanism panel showed 14 entries; Lab-only returned one and unresolved-blocker filtering returned 12. The browser used a task-owned profile with external HTTP(S) requests blocked. An earlier missing result-count element was fixed and retested.

The explorer itself is local and dependency-free. Graphify's original graph renderer references `vis-network@9.1.6` from `unpkg.com` with SRI, so that view may require the asset to be available or cached. The toggle/return behavior was tested, but the native renderer did not load in the offline browser run and was not made self-contained. Firefox validation covers this browser/runtime, not every desktop/GPU configuration.

## Focused tests and current build evidence

`python3 -B -m unittest scripts.test_graphify_project -v` passes three focused tests for source-derived labels, original node IDs and directed edge metadata, root-file and unlocated-node hierarchy/categories, and navigation digest behavior. A separate structural check confirmed exact equality of all 6,008 node IDs and 16,166 directed `(source,target,relation,confidence)` links in `graph.json` and `navigation.json`. The current Graphify build indexed 384 allowlisted files (225 Go, 136 Markdown, 22 Python, and one JSON index; 6,531,354 input bytes) and emitted 6,008 nodes, 16,166 links, and 285 communities. Artifact sizes: `graph.json` 8,960,291 B; `navigation.json` 4,670,476 B; `graph.html` 5,111,728 B. Freshness was `CURRENT`.

The final Graphify input set, generated artifact sizes, and local checkpoint are recorded here and in `HANDOFF.md`. The expected commands are:

```sh
python3 -B scripts/graphify_project.py --check
python3 -B scripts/graphify_project.py build
python3 -B scripts/graphify_project.py --freshness
git diff --check
```

Run the build once after a coherent set of indexed changes; do not rebuild after each edit. Graphify's per-file AST cache is reused. The report excludes itself to avoid a self-referential freshness loop.

## Historical Graphify baseline

Before the semantic explorer, an earlier local snapshot indexed 244 files and reported 3,653 nodes, 10,133 edges, and 186 communities. That older generated graph was not retained as a node-by-node comparison artifact; it is not the current output. A prior five-question timing sample recorded `rg` at 0.038 s/707 captured bytes and Graphify CLI at 3.129 s/10,278 bytes including CLI startup and graph loading. Those measurements are historical and separate from the five-task output/anchor benchmark above.

## Completion boundary

- **Disposition:** Graphify Semantic Navigation is **IMPLEMENTED / VALIDATED WITH KNOWN LIMITATIONS**. The Firefox 159.0.1 interaction results and benchmark proxy measurements above are retained. They do not establish token or elapsed-time savings.
- Changed only Graphify tooling, its focused test, instructions, handoff, and this documentation; no Connectivity Core or user `.vscode/` changes.
- Graphify outputs and browser profiles/screenshots remain local task artifacts.
- No Go tests/builds, Race, vet, platform cross-build, WAN, SSH, or external connectivity probes were run; these checks are not needed for Graphify-only changes.
- The original community renderer retains its external `vis-network@9.1.6` dependency from `unpkg.com`; the local architecture explorer works independently, while offline validation could only verify the original-view toggle, not render that dependency. Resolving this dependency is outside this closure.
- Fast-forward integration and push are authorized by the closure request. No production integration, Freeze tag, or Data Plane ref change is part of this task.
