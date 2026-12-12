# Graphify Integration — Local Checkpoint

## Status and scope

Graphify is installed as an isolated local development tool and is not a PRNL runtime or Go dependency. The project workflow is pinned to Graphify 0.9.53 and is implemented by `scripts/graphify_project.py` plus the project-local Codex skill at `.agents/skills/graphify/SKILL.md`.

The builder uses Graphify's local Go/Python AST extraction and Markdown structure extraction, deterministic graph assembly, local clustering, and native JSON/report/HTML exporters. It does not use semantic/LLM extraction, hosted services, telemetry, external graph storage, or repository upload. No watcher, MCP service, global Codex configuration, or hook is part of the workflow.

The reviewed corpus currently contains 244 regular files (160 Go, 81 Markdown, 3 Python), totalling 3,608,078 bytes. It includes tracked files and only eligible untracked source/documentation in an explicit allowlist. It rejects symlinks, paths outside the repository, oversized inputs, and high-confidence secret patterns. The allowlist and safety checks in the builder are authoritative; `.graphifyignore` is an additional manual-use safeguard.

Excluded data includes user profiles and identities, credentials and access files, registry/runtime state, logs, local configuration, archives including `docs.zip`, generated binaries, build outputs, caches, virtual environments, temporary files, `docs/artifacts/`, ignored files, and this report. The pre-existing `docs.zip` was not opened or modified. The report is excluded from graph inputs to avoid a self-referential freshness loop.

## Generated artifacts

All generated Graphify files are local under the ignored `graphify-out/` directory. The native exporter builds from the complete current graph. When the graph exceeds Graphify's 5,000-node visualization limit, its HTML uses the community overview aggregation; the JSON graph retains the node-level data.

### Mechanism status navigation

The generated `graph.html` adds a local searchable mechanism panel on top of Graphify's native graph. It is populated from [`research-to-production-index.json`](reports/research-to-production-index.json), a compact navigation projection of the canonical [mechanism inventory](reports/research-to-production-inventory.md). Search covers mechanism, stage, component and blocker text; status filtering and an unresolved-blockers-only toggle support the upcoming Research-to-Production Integration Gate. The panel links back to the canonical inventory and labels its statuses as implementation maturity, not universal reachability.

The supported status vocabulary is `Production`, `Lab-only`, `PoC`, `Research-only`, and `Deferred`. Use the narrowest evidence-backed status. The current inventory has no separate mechanism whose disposition is solely Research-only; that enum is available for future inventory entries and is not used to relabel research evidence as an implementation. Keep the JSON compact and update it only when the canonical inventory's mechanism disposition or gate changes. The local builder validates the schema/statuses, indexes the JSON hash for freshness, and injects the panel into ignored generated HTML; it does not add the JSON as a semantic graph node. The canonical Markdown inventory and linked reports remain authoritative.

For this navigation update, `python3 -B scripts/graphify_project.py --check`, the focused index/panel validation, and the final build/freshness check passed. The build indexed 384 files (225 Go, 136 Markdown, 22 Python, and one auxiliary JSON index) and emitted 6,002 nodes, 16,154 edges, and 270 communities. `graphify-out/graph.html` is 337,415 bytes and contains the mechanism panel; `graphify-out/graph.json` is 8,370,564 bytes. The Graphify input manifest returned `CURRENT`. The 14 inventory entries currently classify as 11 Production, one Lab-only, one PoC, and one Deferred; Research-only remains an available category with no current matching mechanism. Browser/visual rendering of this newly added panel was not separately run.

| Artifact | Result |
| --- | ---: |
| Nodes | 3,653 |
| Edges | 10,133 |
| Communities | 186 |
| Indexed source files | 244 |
| `graph.json` | 5,090,504 bytes |
| `GRAPH_REPORT.md` | 52,882 bytes |
| `graph.html` | 4,143,864 bytes |
| `graph.html` generated | 2026-12-04 13:36:15 -0600 |
| Whole `graphify-out/` directory | 19 MiB |
| Build time | 4.976 s |
| Builder peak RSS | 201,276 KiB |
| Free project filesystem after build | 23,127,138,304 bytes |

The requested earlier graph count was 3,629. After adding the Graphify project skill/builder and updating indexed documentation, the final refresh emitted 3,653 nodes. The earlier generated graph snapshot was not retained separately, so this checkpoint cannot claim a node-by-node diff proving the exact 3,629-node snapshot was preserved or attribute each of the 24 additional nodes. It does verify that the final graph has source coverage for every one of the 244 current allowlisted files, has no absolute source paths, and was not truncated or aggregated.

## Interactive HTML and Firefox check

The deliverable is:

`/home/sly/PRNL Connect/graphify-out/graph.html`

Graphify's native HTML exporter provides node search, wheel zoom, drag/pan, node selection and details, community filtering, neighbor links, and edge inspection through the selected node's neighbors. The complete graph data is embedded in the local HTML file. Graphify's exporter references `vis-network@9.1.6` from `unpkg.com` with a Subresource Integrity hash. The graph is not uploaded, but interactive rendering needs that static JavaScript asset unless the browser already has it cached. Therefore the HTML is local and private, but not fully self-contained or offline.

Firefox 159.0.1 was checked in a separate headless process with a task-owned temporary profile, leaving the user's existing Firefox process untouched. Firefox opened the local `file://` URI, reported the page title and `3653 nodes`, initialized `vis-network`, created a canvas, and rendered non-transparent canvas pixels after the layout interval. The temporary profile and screenshot were removed. This validates a local Firefox render path; it is not a test of every desktop/GPU configuration.

## Build and freshness workflow

Use the existing isolated Graphify installation (`uv tool install graphifyy==0.9.53` if it is not present):

```sh
python -B scripts/graphify_project.py --check
python -B scripts/graphify_project.py build
python -B scripts/graphify_project.py --freshness
```

Run the build once after a logically complete change set that touches indexed files. It incrementally reuses per-file AST cache entries, refreshes Markdown structure, and produces JSON, report, and interactive HTML from the same graph and community set. The report itself is excluded from the corpus. Generated outputs remain ignored by Git.

At completion, the freshness check returned `CURRENT`: all 244 input hashes matched current working-tree contents and the graph's source paths covered the complete allowlist. Query logging was disabled for architecture queries with `GRAPHIFY_QUERY_LOG_DISABLE=1`.

## Architecture navigation validation

Ten architecture questions were checked with focused Graphify queries, then verified against source/tests. Graphify results are navigation hints only; source and accepted architecture rules remain authoritative.

| Topic | Useful Graphify result | Source verification |
| --- | --- | --- |
| libp2p Host construction | `internal/node/node.go` | `libp2p.New` and host options in `internal/node/node.go` |
| Recovery worker lifecycle | `internal/node/recovery.go`, `internal/node/node.go` | Worker start and loop in those files |
| Interactive Invite v3 candidate collection | `internal/node/advanced_invite.go`, `internal/coordination/candidates.go`, `internal/node/interactive_v3.go` | Invite creation, Identify and peer-assisted candidate paths |
| TUI-to-Core boundary | `internal/tui/model.go` | TUI invokes the injected Core interface/API |
| Automation CLI-to-IPC path | `cmd/pornaul/local_control.go`, `internal/localapi/protocol.go` | CLI uses the profile-local API and routes commands to the running Core |
| Network clock abstraction | `internal/networkclock/clock.go` | `NetworkClock` interface and system source |
| Noise-first transport security | Query ranking was weak | `internal/node/node.go` and `internal/node/security_negotiation_test.go` |
| Shared QUIC socket | `internal/node/quic_shared.go`, `internal/node/node.go` | Shared packet connection and `libp2p.QUICReuse` setup |
| Interactive session cancellation | Invite and recovery source paths | Session cancellation code; Recovery lifecycle is separately cancellable |
| Observation-ID capacity limit | Query did not find the symbol | Targeted source check found the 256-entry limit and its map update path in `internal/node/interactive_v3.go` and `internal/node/node.go` |

The first eight queries surfaced relevant implementation areas; one result was partial and one did not locate its target. Direct source checks resolved all ten questions. This is a navigation QA sample, not the Full Connectivity Core Architecture Audit.

## Small navigation timing sample

Five fixed questions were run sequentially through fresh Graphify CLI processes and five corresponding targeted `rg` searches in the same working tree. The measurements include CLI startup and graph loading. They are local wall time/output volume, not token counts or a statistically controlled benchmark.

| Method | Elapsed | Captured output | Distinct source paths/files |
| --- | ---: | ---: | ---: |
| Targeted `rg` | 0.038 s | 707 bytes | 19 |
| Graphify queries | 3.129 s | 10,278 bytes / 113 lines | 30 |

In this small sample, Graphify was slower and returned more text than direct search. Its intended value here is relationship-oriented navigation and scoped follow-up, not replacing `rg` or proving facts. The required workflow should remain focused and avoid broad queries.

## Git and dependency status

- `graphify-out/` and `.graphify-source/` are ignored; generated graph and HTML are not committed.
- `.gitignore`, `.graphifyignore`, `AGENTS.md`, `README.md`, `ROADMAP.md`, `HANDOFF.md`, the builder, and the local skill define the local workflow.
- No Go dependency, production source, protocol, or application behavior changed.
- No Go test, build, Race Detector, vet, cross-compilation, WAN test, SSH operation, or clock experiment was run for this tooling-only task.
- No PRNL project license was selected or changed. The separately installed Graphify tool is not copied into the repository or distributed with the application.
- The feature branch is local and awaits acceptance; this checkpoint is not merged, pushed, tagged, or released.
