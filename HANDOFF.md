# HANDOFF

**Updated:** 2026-12-14 (America/Mexico_City)

## Active task

NAT.7.2 — Unified Compact Invite & Connection Readiness. Branch/worktree: `feature/nat-7-2-unified-compact-invite`, `/home/sly/PRNL Connect-nat72`. Base and production build revision: `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`; the final local checkpoint is the single commit containing this completed tree. No push, merge, WAN, release, or NAT.8.1.

## Completed

- Added canonical CBOR Interactive Invite v7; bare `invite` / `invite create` default to v7 on this branch. v1–v6 remain explicit and supported; TUI/Automation CLI/IPC retain one `connect <URL>` consent and full-Peer-ID review lifecycle.
- Added bounded signed candidate revision, symmetric readiness and acknowledgement. Messages bind the signed Invite/Accept transcript, participants, recipient challenge, sequence and network generation. Genesis starts through the existing planner only after readiness.
- Separated 30-minute parent session, at-most-120-second active attempt, and per-item candidate/ICE/WebRTC/predictor freshness. Fixed a confirmed TTL-restart defect: remote signed evidence is reduced to remaining lifetime and installed on local monotonic deadlines; receipt/re-signing never restores freshness.
- Added signed WSS transport enum preservation and regression test; added legacy TUI URI wording after full-suite regression detection.
- Matched six v6.1/v7 deterministic Invite/Accept fixtures. Payload/URI reductions: 74.5–85.9%. Detailed values are in `docs/reports/nat-7-2-unified-compact-invite.md` and the evidence ledger.
- Five controlled-clock delayed Accept/update/readiness Core cases (30 s, 2 min, 5 min, 15 min, 29:59) now assert authenticated Direct TCP, Invite proof, expected-peer Control, and bidirectional Ping/Chat. These are isolated loopback Core lifecycle checks, not NAT/WAN evidence.
- Updated AGENTS, user guides, PROJECT_CONTEXT, both roadmaps, stage report, inventory/index/evidence ledger, Regression Knowledge Base.

## Validation on production sources based on `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`

- `GOMAXPROCS=2 go test -p 1 ./internal/invite -run '^TestInteractiveV7MatchedV61SizeMatrix$' -count=1 -v -timeout=120s` — PASS, 6 fixtures.
- Targeted v7 Invite/Node/TUI/CLI/IPC tests — PASS. The 5 delayed Core subcases also passed separately after final Control/transport assertions.
- `GOMAXPROCS=1 go test -race -p 1 ./internal/node -run '^(TestInteractiveV7.*|TestInteractiveInviteV7.*)$' -count=1 -timeout=360s` — PASS.
- `GOMAXPROCS=1 go test -p 1 ./... -count=1` — PASS on final production sources; the first run found only missing legacy `connect <URI>` help wording, which was fixed. All packages, including `internal/node` (332.160 s) and TUI, passed on the corrected production tree. Later test-only additions for explicit path/Control assertions were verified by the focused five-delay test and Race; production source did not change.
- `GOMAXPROCS=1 go vet -p 1 ./...` — PASS after final test updates.
- Linux production build PASS, `vcs.revision=969dfa545d8aef62106cea6f7d561ed0eabaa5fb`, `vcs.modified=true`, SHA-256 `2317721c079bb70b857d7a9a0de48cedb327f0481d93414aa44182cda18f80a7`.
- Windows amd64 cross-build PASS (`CGO_ENABLED=0`), same revision/dirty status, SHA-256 `bfac9a09a187af2de0ab161a3c57c47ac0fbeae6a595fe2cbbf5bc9de2dcd2c4`. Physical Windows runtime NOT RUN.
- `python3 -B scripts/test_research_harness.py` — PASS, 70 tests, one existing skip. No lab code changed and no NAT packet matrix was rerun.
- JSON format/reference checks PASS: 62 unique ledger records; 55 linked records; 32 mechanisms; zero dangling evidence IDs.
- Build artifacts were verified and removed from task-owned `/var/tmp`; no task process remains. Latest resource snapshot: 7.4 GiB free on `/home`, about 2 GiB MemAvailable, about 6 GiB free swap, no OOM increase.

## Closure state and checkpoint action

- All implementation, report, inventory/index/evidence, Knowledge Base, roadmap and context edits are complete. `git diff --check` passes and main/origin/main remain at the base SHA.
- Final Graphify closure is run after this HANDOFF content is stable: check scope, build once, then confirm `CURRENT`. Generated graph output is ignored. No tracked documentation will be changed after that graph build.
- Create one local checkpoint on this feature branch after confirming the final Graphify result. Do not push/merge; no NAT.8.1.

## Limits

No WAN, public probes, or physical Windows runtime. Signed OOB revision/readiness/ack exchanges still use the same `connect <URL>` entry when no authenticated channel exists; short-lived evidence can expire during manual exchange. Protocol-size savings do not establish connectivity. No production transport, NAT algorithm, predictor policy, deadline, or budget was added/changed.
