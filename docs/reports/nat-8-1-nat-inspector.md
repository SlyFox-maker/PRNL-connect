# NAT.8.1 — NAT Inspector & Connectivity Observability

**Status:** IMPLEMENTED / VALIDATION IN PROGRESS (feature branch; not merged)  
**Base:** `2fd155b194b8494c97d0e5d982d2f303c90eca3c`  
**Implementation checkpoint:** `97fe91ae564b5b3e171380ade08d8f281f32bf82`  
**Branch:** `feature/nat-8-1-nat-inspector`

## Scope and invariants

NAT.8.1 adds bounded local inspection and opt-in connectivity events to the existing Core. It does not add a Host, traversal strategy, worker, remote telemetry, public listener, or connection-policy override. Quick inspection reads the current Core snapshot. Explicit `nat test full` starts one cancellable task, bounded to 30 seconds, and uses only the existing reviewed External STUN policy. It never changes routes/firewall or stops peer connections. Hairpin, mapping, filtering, and external reachability remain separate facts; missing evidence remains `UNKNOWN`/`INCONCLUSIVE`.

Invite v7 remains the default and existing planner, shared attempt budget, consent, Peer ID confirmation, authentication, proof, candidate freshness, generation, Recovery, Relay and legacy Invite behavior remain authoritative. Recorder-disabled selection stays on the original predictor path; trace evaluation runs only during explicit recording and evaluates each model once.

## User surfaces

| Command | Behavior |
|---|---|
| `nat test` | Bounded quick report from the current local snapshot; no new network probe. |
| `nat test full` | Starts or reports the one active full diagnostic; uses current External STUN enable/deny policy. |
| `nat status` | Bounded state, report, and recording counters. |
| `nat cancel` | Cancels the active full diagnostic if one is running. |
| `nat record start\|stop` | Explicitly starts/stops local in-memory sanitized event recording. |
| `nat export <new-path>` | Shows a privacy notice and writes a new local ZIP without overwrite. |
| `pornaul nat analyze <bundle.zip>` | Validates and summarizes an archive offline; it performs no network access. |

The TUI and Automation CLI call the same profile-local IPC/Core implementation. Full diagnostics do not launch another connectivity worker. Recording is off by default and disappears on Core exit unless the user explicitly exports it.

## Data and bounds

`internal/natinspector` owns schema v1 JSONL events, redaction, recording limits, ZIP I/O, and offline analysis. The recorder has a fixed in-memory event slice, no event-forwarding goroutine, at most 1,024 events, 512 KiB serialized events, and 30-minute retention; drops are counted. Session and peer identifiers are randomized HMAC pseudonyms scoped to one recording. Endpoints, credentials, Invite values, raw errors, local paths, and complete Peer IDs are rejected before retention; event fields and attributes use allowlisted enums/scalars.

Exports contain fixed `manifest.json`, `summary.json`, and `events.jsonl` entries. ZIP output is limited to 4 MiB, entry count to four, each read entry to 2 MiB, and total expanded bytes to 4 MiB. Output uses exclusive file creation and mode 0600 on Unix. The analyzer accepts only the supported schema and fixed entry names, rejects malformed/oversized archives, reconstructs per-bundle timelines, and reports the last observed boundary without inferring root cause.

The summary distinguishes local/listener availability from external reachability; mapping observations from filtering; supported/enabled/available capabilities from session eligibility; planner scheduling from actual dial attempts; transport authentication from local authorization and Invite proof; and a successful local proof write from unknown remote receipt. Actual local connection direction and dial initiator are separate fields. No dial initiator is inferred from Invite role or path direction.

## Attribution boundaries

Planner stages and actual local dial starts/completions are recorded at existing execution boundaries. Signed v7 local/remote capability profiles, Fast Path/Interactive Fallback, revisions/readiness, generation, ICE nomination, nominated-path QUIC attempts, proof/authorization transitions, Recovery and connection paths are captured when directly observed. Predictor tracing records each of the six model evaluation outcomes and candidate dedup/source index only when recording is enabled; it does not record predicted endpoints or change candidate order/budget.

Some lower-level libp2p per-address rejection and ICE candidate-pair/model causality is not exposed by pinned callbacks. Those details remain `UNKNOWN` rather than being reconstructed from absent events. Candidate-state summaries report freshness and generation counts, but do not provide an exhaustive reason for every signed candidate rejected by lower-level transport policy. Recovery/session correlation is exact only where a local Invite session is available; otherwise it remains uncorrelated. These are explicit diagnostic limits, not evidence of a connectivity defect.

## Validation record

At implementation checkpoint `97fe91a` plus the test-only shared-socket start barrier:

| Check | Result |
|---|---|
| `python3 -B -m unittest lab.test_lab scripts.test_research_harness` | PASS, 194 tests, 1 existing skip. Includes default v7 harness, no alternate v7 parser/sidecar, v7 result summary, and explicit unsupported v7 coordinator fixture. |
| Isolated lab preflight | VERIFIED: rootless namespace, task-owned IX tools, no host namespace modifications, task-temp space and OOM counter checks passed. |
| Focused Go package/regression tests (`natprediction`, `natinspector`, `node`, `tui`, `cmd/pornaul`) | PASS at implementation checkpoint after correcting the unsupported planner skip-reason default to `unknown`. |
| Full Go suite | First attempt RESOURCE-ABORTED as memory pressure rose. The next attempt had one intermittent failure in the existing shared-socket test. Its pinger had no startup barrier before ICE could finish; a barrier was added to the test only. The targeted test then passed 25/25. Final `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 ./... -count=1` PASS; `internal/node` 334.619 s. No production networking code changed for this correction. |
| Targeted Race | PASS: `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 ./internal/natinspector ./internal/node ./cmd/pornaul ./internal/tui -run '^Test(Recorder|Bundle|Analyzer|NATInspector|NATProfileIsAvailableThroughLocalControlAndDiagnostics)' -count=1`. |
| Go vet | PASS: `GOMAXPROCS=1 GOMEMLIMIT=600MiB go vet -p 1 ./...`. |
| Linux/Windows builds, Core lab scenarios, WAN, Graphify | NOT RUN yet. |

No connectivity-policy or security relaxation was made. The initial candidate-v7 lab integration exposed that the legacy harness sidecar tried to parse compact v7 data; the runner now leaves those fields unknown and uses the production CLI as the only semantic parser. No WAN outcome is claimed yet.

## Remaining stage gate

Build a clean standard Linux amd64 binary and Windows amd64 cross-build at the exact source SHA. Use the supported isolated runner for representative current-v7 Direct and NAT scenarios, plus relevant failure/fallback/Relay/Recovery/cancellation controls where the existing fixture supports them. The existing v7 lab runner does not support a third-Core coordinator/Relay fixture; do not label a v4 Relay result as v7 evidence. Then use the authorized Arch↔Ubuntu research endpoints for ordinary default-v7 Fast Path, diagnostics export/analyzer, controlled disconnect/Recovery and bounded direction attribution. Preserve the NAT-to-public limitation and do not claim private-to-private WAN coverage. Update this report, the evidence ledger, inventory, roadmap, context and HANDOFF with exact tested/build SHAs and outcomes, then run Graphify once and publish only to the NAT.8.1 feature branch.
