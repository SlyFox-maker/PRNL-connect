# NAT.8.1 — NAT Inspector & Connectivity Observability

**Status:** IMPLEMENTED / VALIDATED WITH KNOWN LIMITATIONS; integrated in `main` from feature checkpoint `65cde3e382f6d92cba254bd43297c97e06ea2acf`

**Base:** `2fd155b194b8494c97d0e5d982d2f303c90eca3c`

**Production implementation source:** `97fe91ae564b5b3e171380ade08d8f281f32bf82`

**Standard-binary validation tree:** `5ceb31a0600388b546a6fc37ed11707beb8cbd8e`

**Feature branch tip after lab-harness correction:** `940caed2d0a3620faf807548973beff6241fd208`

**Branch:** `feature/nat-8-1-nat-inspector`

## Scope and invariants

NAT.8.1 adds bounded local inspection and opt-in sanitized connectivity events to the existing Core. It adds no Host, traversal strategy, worker, remote telemetry, public listener, or connection-policy override. Quick inspection reads the current Core snapshot. Explicit `nat test full` starts one cancellable task bounded to 30 seconds and uses only the existing reviewed External STUN policy. It does not change routes or firewall rules, stop peer connections, or delay Invite creation. Mapping, filtering, hairpin and external reachability remain separate facts; insufficient evidence is `UNKNOWN` or `INCONCLUSIVE`.

Invite v7 remains the default. The existing planner, shared attempt budget, consent, exact Peer ID confirmation, authentication, proof, candidate freshness, generations, Recovery, Relay and legacy Invite behavior remain authoritative. Recording is disabled by default; when disabled, strategy selection follows its original path. Optional predictor tracing does not change candidate order or budget.

## User surfaces

| Command | Behavior |
|---|---|
| `nat test` | Bounded quick report from the current snapshot; no new network probe. |
| `nat test full` | Starts a bounded diagnostic, or returns the active run while it is running; obeys current External STUN allow/deny policy. Invoke once, then poll with `nat status`. |
| `nat status` | Bounded state, report and recording counters. |
| `nat cancel` | Cancels the active full diagnostic if one is running. |
| `nat record start\|stop` | Explicitly starts/stops local in-memory sanitized event recording. |
| `nat export <new-path>` | Shows a privacy notice and writes a new local ZIP without overwriting an existing file. |
| `pornaul nat analyze <bundle.zip>` | Validates and summarizes an archive offline; it performs no network access. |

The TUI and Automation CLI use the same profile-local IPC/Core implementation. Full diagnostics do not launch a connectivity worker. Recording remains in memory and is discarded on Core exit unless explicitly exported.

## Data, bounds and privacy

`internal/natinspector` owns schema v1 JSONL events, redaction, recorder bounds, ZIP I/O and offline analysis. The recorder retains at most 1,024 events / 512 KiB for 30 minutes; drops are counted. Session and peer identifiers are randomized HMAC pseudonyms scoped to one recording. Endpoints, credentials, Invite values, raw errors, local paths and full Peer IDs are rejected before retention; event fields and attributes use allowlisted enums/scalars.

Exports contain fixed `manifest.json`, `summary.json` and `events.jsonl` entries. ZIP output is capped at 4 MiB, entry count at four, each entry at 2 MiB and expanded total at 4 MiB. Output uses exclusive creation and mode 0600 on Unix. The analyzer accepts only the supported schema and fixed entry names, rejects malformed/oversized archives, reconstructs per-bundle timelines and reports the last observed boundary without inferring root cause.

The report separates local/listener availability from external reachability; mapping from filtering; supported/enabled/available capability from session eligibility; planner scheduling from actual dials; transport authentication from local authorization and Invite proof; and a successful local proof write from unknown remote receipt. Local connection direction and actual dial initiator are separate. Neither is inferred from Invite role.

## Attribution boundaries

Planner stages and actual local dial starts/completions are recorded at existing execution boundaries. Signed v7 local/remote capability profiles, Fast Path versus Interactive Fallback, revisions/readiness, generation, ICE nomination, nominated-path QUIC attempts, proof/authorization transitions, Recovery and connection paths are captured only when directly observed. Six predictor evaluations and candidate dedup/source indices are recorded only while diagnostics are enabled; predicted endpoints are never recorded.

Pinned libp2p callbacks do not expose every per-address rejection or all ICE candidate-pair/model causality. Those facts remain `UNKNOWN`; candidate summaries give freshness/generation counts, not an exhaustive explanation of every lower-level policy rejection. Recovery correlates to an Invite session only when that local session is available. A generic Core status snapshot exceeded the bounded IPC response size after a WAN session; NAT-specific status, session, connection, export and analyzer operations remained usable. These are observability limits, not evidence of connectivity failure.

## Validation

All production-source checks apply to `97fe91a`; the standard binaries were built from clean tree `5ceb31a` with `vcs.modified=false`. Commit `940caed` changes only the lab harness and its regression test to leave compact-v7 `prediction_models: null` unknown instead of treating it as an iterable list. No production source changed after `97fe91a`.

| Check | Result |
|---|---|
| Focused Go packages and lifecycle regressions | PASS: `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./internal/natprediction ./internal/natinspector ./internal/node ./internal/tui ./cmd/pornaul -run 'Test(Portfolio|Combined|NATInspector|NATDiagnostic|NATBundle|Analyzer|Recorder|Bundle|AutomationCommand|InteractiveV5|InteractiveV7FastPathUsesAuthenticatedBootstrapAndExplicitPeerReview|InteractiveV7FastPathFailureFallsBackToFreshRevisionWithinSameBudget|DaemonIPCStartsOneProfileAndStopsCleanlyWithoutPTY)' -count=1`. |
| Python harness/analyzer tests | PASS: pre-correction suite 194 tests with one existing skip; post-correction `python3 -B -m unittest scripts.test_research_harness` PASS, 71 tests with one existing skip. |
| Shared-UDP regression | The original existing test failed intermittently because its Ping worker could start after a fast ICE completion. A test-only start barrier was added; targeted test passed 25/25. No production network behavior changed. |
| Full Go suite | PASS: `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 ./... -count=1`; `internal/node` 334.619 s. An earlier attempt was resource-aborted, and one intermediate run exposed the test scheduling flake described above. |
| Targeted Race | PASS: `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 ./internal/natinspector ./internal/node ./cmd/pornaul ./internal/tui -run '^Test(Recorder|Bundle|Analyzer|NATInspector|NATProfileIsAvailableThroughLocalControlAndDiagnostics)' -count=1`. |
| Go vet | PASS: `GOMAXPROCS=1 GOMEMLIMIT=600MiB go vet -p 1 ./...`. |
| Linux amd64 standard build | PASS at `5ceb31a`; Go `go1.27.3-X:nodwarf5`; `vcs.modified=false`; SHA-256 `0a13460bfbcf95ea5633dee1a5dbdb1e258a7f7244723c8cb392c2eda09d3d02`. |
| Windows amd64 cross-build | PASS at `5ceb31a`; Go `go1.27.3-X:nodwarf5`; `vcs.modified=false`; SHA-256 `509be5dd7c58cd5fa50faeb223c68dfbed4624fbf666b7c7f02969867e482dc5`. Physical Windows runtime: NOT RUN. |
| Isolated laboratory | Rootless namespace/preflight passed. Outcomes are detailed below; Linux NAT emulation is approximate, not a real-router/CGNAT model. |
| WAN | Limited authorized Arch↔Ubuntu checks passed for the stated NAT-to-public cases. They do not establish private-to-private connectivity. |
| Graphify and final JSON/diff checks | PASS after final documentation edits: JSON parsing, `git diff --check`, Graphify scope check/build and freshness all passed. |

## Isolated laboratory results

All Core experiments used fresh task-owned profiles and the standard binary from `5ceb31a`. Keep the following evidence cohorts separate:

| Scenario | Result | Evidence boundary |
|---|---|---|
| Invite v7 Public↔Public, both invite orientations, seed 20261214 | PASS after the harness correction | Authenticated expected peer and session proof, Direct QUIC, Control/Ping, bidirectional Chat and cleanup. The initial run was INCONCLUSIVE due to the harness `null` parsing bug. No ICE pair/model attribution was recorded. |
| Invite v7 NAT↔Public, both orientations, seed 20261215 | PASS | Cold Direct QUIC, authentication/proof, Control/Ping/Chat and cleanup; packet capture and conntrack independently confirmed the modeled path. This is an approximate isolated Linux NAT model. |
| UDP unavailable, v5 coordinator/Relay preservation control, one orientation, seed 20261216 | PASS for authenticated Relay retention | Coordination grant was issued; Direct/DCUtR failed and authenticated Relay remained available with proof and applications. The existing three-Core fixture does not support this as a v7 result. |
| Invite v3 Public↔Public warm Recovery control, seed 20261217 | PASS for the structured scenario | Controlled UDP block was verified; Recovery restored authenticated Direct TCP in 31 ms with proof, Control/Ping/Chat and cleanup. The top-level runner summary was INCONCLUSIVE because the standard binary had no v3 trace. This is a legacy preservation control, not v7 evidence. |

## Authorized WAN results

The local Arch and remote Ubuntu binaries were independently built natively from the same clean production source tree `5ceb31a`; Go versions and artifact hashes differ. Local SHA-256: `0a13460bfbcf95ea5633dee1a5dbdb1e258a7f7244723c8cb392c2eda09d3d02`. Remote SHA-256: `a1307cd95bf072a410bdd6ecd7baece4b2e12314451b6316d5b5e0ae56f36e9b`. Both report the exact VCS revision and `vcs.modified=false`.

Fresh task-owned profiles, detached Core processes, short IPC paths and the approved restricted SSH workflow were used. Process health and IPC were checked around significant operations. Both daemons stopped cleanly; task wrappers recorded exit 0, IPC sockets disappeared, logs had no panic/fatal errors, and the available OOM-kill counter remained zero. No user process or system network configuration was changed.

| Flow | Result |
|---|---|
| Default Invite v7, fresh Arch inviter → Ubuntu recipient | PASS on authenticated Direct QUIC. No authenticated contact route existed before this session, so the Interactive Fallback was used: three manual out-of-band transfers (Invite 1,781 bytes, Accept 1,705 bytes, signed revision 2,004 bytes). The initiator verified session proof locally; the responder reported its proof response sent and correctly left remote receipt unknown. Control, two-way Ping and bidirectional Chat with delivery acknowledgements passed. |
| Controlled disconnect and Recovery after the successful session | PASS for observed Direct restoration. A new Direct QUIC connection appeared after Recovery; the remote bundle recorded `recovery-connected`. The local Recovery attempts included failures, and this peer-level recovery event was not correlated to the original Invite session. Do not infer a precise per-session Recovery cause or latency. |
| Default Invite v7 warm Fast Path | PASS. An authenticated Direct contact route already existed. Only the Invite required manual transfer; Accept was returned internally over that route. Exact signer identity review still occurred. The existing Direct QUIC connection was reused; this is warm Fast Path evidence, not a second cold dial. |
| Reverse independent cold v7 WAN session | NOT RUN. This bounded NAT.8.1 series did not establish a fresh independent session with Ubuntu as inviter. Do not infer both-orientation cold coverage from Fast Path. |

Both local and remote exported bundles analyzed offline successfully: local 353 events / 3 sessions / 0 dropped; remote 296 events / 3 sessions / 0 dropped. Sanitized analysis separated fallback/Fast Path phases, transport/path, observed proof state and Recovery. It recorded no ICE nomination; predictor/model causality remains UNKNOWN. Identifiers and endpoints are omitted from this report.

Quick WAN NAT snapshots reported complete local capability state but mapping/filtering remained UNKNOWN due to insufficient fresh independent observations. External STUN observations were marked unverified. One bounded full-diagnostic observation recorded a packet returning to its own shared UDP socket; that single path observation does not establish external reachability or general hairpin support, and later snapshots correctly returned UNKNOWN when evidence was no longer fresh. The lab/field evidence does not classify ISP filtering, nested NAT or CGNAT.

## Completion and remaining limits

The NAT Inspector, bounded recorder/export/analyzer and normal CLI/TUI/IPC lifecycle are implemented and validated for the scoped cases. The planner skip-reason attribution defect was fixed and recorded as `PRNL-REG-NAT-INSPECTOR-SKIP-REASON-001`; it affected diagnostic explanation only, not connectivity decisions or budgets. The shared-socket test barrier and compact-v7 harness correction are test-only fixes.

Known limitations:

- WAN topology was NAT-to-public/research endpoint, not private-to-private; only one independent cold v7 orientation was run.
- Physical Windows runtime was NOT RUN; Windows amd64 cross-build passed.
- The v7 third-Core coordinator/Relay lab fixture is unsupported; Relay preservation evidence is the separate v5 control.
- Filtering, ISP/nested-NAT characteristics, general hairpin behavior, per-address rejection, some ICE pair/model causality, and model-specific authenticated contribution remain UNKNOWN or unvalidated.
- A generic status response may exceed the bounded IPC limit for a sufficiently large snapshot; NAT-specific commands and sanitized bundles remained available in this run.
- Duration for the overall stage was not measured. Repeated work was limited to the failed harness parse, one flaky shared-socket regression and their targeted corrections; no full NAT matrix was repeated.

NAT.8.1 is complete as an implementation/diagnostics stage with the validation limits above and was fast-forward integrated in `main` from feature checkpoint `65cde3e`. No release, Freeze tag, Data Plane ref or NAT.8.2 implementation is included.
