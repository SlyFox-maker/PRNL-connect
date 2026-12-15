# HANDOFF

**Updated:** 2026-12-14 (America/Mexico_City)

## Active task

NAT.8.1 — NAT Inspector & Connectivity Observability. Base `main` checkpoint `2fd155b194b8494c97d0e5d982d2f303c90eca3c`; worktree `/home/sly/PRNL Connect-nat81`; branch `feature/nat-8-1-nat-inspector`. User authorizes bounded WAN checks only between existing Arch and Ubuntu Pornaul endpoints, and ordinary pushes only to this feature branch. No merge, release, Freeze tag, Data Plane, NAT.8.2+, or production policy changes.

### Objective and acceptance

Implement opt-in, local, bounded NAT inspection and sanitized connectivity event/export/analyzer surfaces integrated with existing Core, CLI/TUI/IPC. Preserve ordinary Invite v7 behavior and existing planner, budgets, consent, authentication, freshness, generation, recovery, transports and port-mapping policy. No separate network core, remote telemetry, arbitrary probes or automatic export. Report unknown/inconclusive when evidence is insufficient. Include attribution and proof/session-state diagnostics without claiming remote receipt absent evidence.

### Scope/components

Inspect and modify only necessary existing `internal/node`, `internal/stunservice`, `internal/localapi`, `cmd/pornaul`, `internal/tui`, docs and bounded analyzer/test code. Existing partial NAT profile and self-hairpin lifecycle are baseline; avoid duplicating them. Use Graphify for initial navigation and verify in authoritative source. Keep diagnostic schema versioned and records redacted before persistence.

### Invariants

- Parent Invite v7 lifetime 90 minutes; active connection window 120 seconds; short-lived observations remain independently fresh.
- The diagnostic collector is off by default, explicitly started/stopped/canceled, bounded by count/bytes/retention and reports drops.
- Diagnostics observe real planner/transport lifecycle; no invented attempt or root-cause events.
- Redact secrets, full Peer IDs/endpoints and local paths before disk writes; bundle-local pseudonyms only.
- No policy changes, new traversal strategy, persistent mapping, firewall/routing edits, external mandatory service, or user profile access.
- Maintain Linux/Windows behavior and IPC security. Preserve untracked user `.vscode/` in the main worktree; do not alter it.

### Minimum validation and exclusions

Targeted schema, collector concurrency/bounds, redaction/export/analyzer hostile-input, lifecycle/IPC, and relevant Core regression tests; Race for new shared state; representative isolated lab cases (Direct, traversal, failure/fallback, Relay, Recovery, cancellation, diagnostics off/on); limited authorized current WAN checks only after a buildable standard binary; final full Go suite, vet, Race selection, Linux amd64 and Windows amd64 cross-build, JSON/schema, Graphify freshness. Reuse evidence only for unchanged code/conditions. No full Grand Challenge, NAT.8.2, new transport/strategy, mixed-version matrix or physical Windows claim.

### Progress and next action

- Task branch/worktree starts at base `2fd155b194b8494c97d0e5d982d2f303c90eca3c`; implementation checkpoint `97fe91ae564b5b3e171380ade08d8f281f32bf82` is committed. The main worktree and its user `.vscode/` remain untouched.
- Implemented bounded quick/full report surfaces, opt-in recorder, typed sanitized ZIP export, offline analyzer, CLI/IPC/TUI integration, proof/session and direction events, and v7 signed-profile capability events. No raw candidate endpoints are recorded.
- Predictor trace now reports six model evaluation outcomes and shared candidate dedup/source indices only while recording is enabled. Normal selection retains the original non-tracing path. ICE nomination and QUIC nominated-path attempt have explicit separate observations.
- The prior focused run exposed an incorrect test expectation: this authenticated-path scenario reuses an already-established transport, so observed inbound/outbound direction is known but a session dial initiator is not. The test now expects `dial_initiator=unknown`; actual locally started dials are covered separately. Exact regression rerun `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./internal/node -run '^TestInteractiveV7FastPathUsesAuthenticatedBootstrapAndExplicitPeerReview$' -count=1` — PASS (0.555 s).
- Focused Go group `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./internal/natprediction ./internal/natinspector ./internal/node ./internal/tui ./cmd/pornaul -run 'Test(Portfolio|Combined|NATInspector|NATDiagnostic|NATBundle|Analyzer|Recorder|Bundle|AutomationCommand|InteractiveV5|InteractiveV7FastPathUsesAuthenticatedBootstrapAndExplicitPeerReview|InteractiveV7FastPathFailureFallsBackToFreshRevisionWithinSameBudget|DaemonIPCStartsOneProfileAndStopsCleanlyWithoutPTY)' -count=1` — PASS after correcting the unsupported planner skip-reason default to `unknown`.
- `python3 -B -m unittest lab.test_lab scripts.test_research_harness` — PASS, 194 tests, one existing skip. Added tests for the ordinary default-v7 lab flow, unknown compact candidate metadata, v7 output summary and no legacy sidecar parser.
- Full Go suite attempt 1 was RESOURCE-ABORTED under memory pressure (MemAvailable below 1 GiB, full PSI avg10 above 15%). Attempt 2 failed only `TestICEChecksShareLibp2pQUICSocketWhileQUICAndPRNLSTUNContinue`; targeted original test reproduced the timing failure 2/25 times. The test lacked a barrier ensuring its Ping goroutine had started before fast ICE completion. A test-only start barrier was added; targeted test passed 25/25. Final `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 ./... -count=1` — PASS, `internal/node` 334.619 s. No production networking code changed for this correction.
- Targeted Race — PASS: `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 ./internal/natinspector ./internal/node ./cmd/pornaul ./internal/tui -run '^Test(Recorder|Bundle|Analyzer|NATInspector|NATProfileIsAvailableThroughLocalControlAndDiagnostics)' -count=1`.
- Go vet — PASS: `GOMAXPROCS=1 GOMEMLIMIT=600MiB go vet -p 1 ./...`.
- `python3 -B -m lab.cli preflight` — VERIFIED rootless namespace and required tools, task-temp 6.3 GB free, host network namespace unchanged, OOM counter 0. Current disk free is about 6.0 GB, just above the 5 GB guard.
- Authorized SSH access verified read-only using alias `pornaulxtreme`, explicit `prnl-research`, port 3648 and the key from the primary worktree's local-only instruction, with `IdentitiesOnly=yes` and `BatchMode=yes`. No remote state changed.
- Evidence JSON parses and `git diff --check` passed before the latest status edits. Graphify remains pending and its managed output is absent in this task worktree.
- Graphify freshness is currently `UNAVAILABLE` because the managed `graphify-out` is absent in this task worktree. Per the Graphify skill, no graph edges are being trusted; source inspection continues and a single project build/freshness check is reserved for the final docs/source checkpoint.
- No Core lab or WAN run has started. The supported two-Core v7 lab flow uses the production default `invite`; compact candidate metadata is deliberately not parsed. The three-Core coordinator/Relay fixture remains unsupported for v7 and must not be represented as v7 evidence.
- Next: commit the test-only synchronization correction and current implementation/docs state as a clean source checkpoint. Run standard Linux amd64 and Windows amd64 builds sequentially. Then run representative supported current-v7 isolated Direct/NAT/failure scenarios and separate existing Relay/Recovery preservation controls. Perform the authorized bounded Arch↔Ubuntu current-v7 diagnostics/export/analyzer and controlled Recovery, then finalize evidence/docs, run Graphify once and publish only to the NAT.8.1 feature branch.
- No task-owned processes are currently running.
