# HANDOFF

**Updated:** 2026-12-14 (America/Mexico_City)

## Active task

NAT.7.2 corrective integration, adaptive fast path, and complete capability exchange. Worktree `/home/sly/PRNL Connect-nat72`, branch `feature/nat-7-2-unified-compact-invite`. Main baseline `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`; accepted local docs checkpoint `19f6624b8074dba7487355f28c2872d0372890fa`; latest published production source `8f512e9af84d3869c71ba39c450e94766f8ec8ce`. Corrective checkpoints may be pushed only to this feature branch. No merge, release, or NAT.8.1.

### Objective and completion gate

- Compare explicit v6.1 and default v7 under matched authorized WAN conditions; localize any v7 regression at the actual execution boundary.
- Preserve the one-user-command UX while adding a consent-reviewed authenticated Fast Path when a signed contact candidate is usable, with provisional transport authentication kept separate from Invite authorization, session proof, and application access.
- Audit capability retention from local collection through v7 signing/CBOR/import/freshness/session eligibility/planner execution; fix confirmed losses and add semantic round-trip coverage.
- Ensure bounded planner fallthrough and fresh evidence updates without renewing expired observations or creating new sessions/budgets.
- Keep existing connectivity, security, privacy, cancellation, generation, and resource invariants. No new transports, predictors, roadmap stages, or mandatory infrastructure.
- After coherent source changes, run focused protocol/lifecycle tests and matched lab checks; at final source checkpoint run full Go suite, vet, targeted Race, Linux/Windows builds, relevant harness tests, and the authorized bounded WAN gate. Preserve prior WAN TIMEOUT records.

## Completed

- Corrected v7 snapshot issue-time binding. A delayed Accept previously failed because its issue timestamp preceded the just-collected signed connectivity profile. Invite, Accept, candidate revision and readiness now use the collected profile's issue time. Regression tests are in `internal/invite/interactive_v7_test.go` and `internal/node/interactive_v7_node_test.go`; see the new `PRNL-REG-V7-SNAPSHOT-ISSUETIME-001` record.
- Built standard Linux and Windows amd64 artifacts, plus native remote Ubuntu binary, from exact SHA `8f512e9af84d3869c71ba39c450e94766f8ec8ce`; all report `vcs.modified=false`. Hashes and commands are in `docs/reports/nat-7-2-unified-compact-invite.md`.
- Tested default Invite v7 in both WAN orientations using task-owned fresh profiles and approved Arch/Pornaul endpoints. Both signed 5-message exchanges completed, but each 120-second connection window timed out with zero connected target peers. No authenticated path, session proof, peer Control/Ping/Chat, or Recovery was established. IPC stayed ready; both task Cores stopped with exit 0 and no panic/fatal logs.
- Historical WAN source `8f512e9` used a 30-minute parent Invite. A delayed exchange showed that initial short evidence could expire independently, but later revision/readiness messages also exceeded their 15-second TTL before receipt; no evidence was revived, no Direct dial or Relay path was recorded. This remains an OOB freshness limitation; no NAT/firewall/ISP cause is assigned. The current local source extends only the v7 parent to 90 minutes; no WAN result yet validates this extension.
- URI sizes, exchange count, clock-test boundaries, exact WAN event timing, and all validation results are in the stage report and evidence ledger. Full Go suite, vet, targeted Race and Linux/Windows builds pass on the corrective source.
- All WAN Core processes stopped. User profiles, unrelated remote processes, Go caches, main, Freeze tags, Data Plane refs, and `.vscode/` were not touched.

## Current source and evidence

- Latest published production source and previous WAN build SHA: `8f512e9af84d3869c71ba39c450e94766f8ec8ce`. Current local source adds the 90-minute v7 parent/evidence TTL separation and the Fast Path/capability/fallback corrective delta; no new source checkpoint is committed yet.
- Full `GOMAXPROCS=1 GOMEMLIMIT=1500MiB go test -p 1 ./... -count=1`: PASS on the current production source; all packages, `internal/node` 332.681 s. A test-only listener fixture was simplified afterwards to remove a Race-only startup mutation; the final targeted Race includes and passes that fixture.
- `GOMAXPROCS=1 go vet -p 1 ./...`: PASS on current source.
- `GOMAXPROCS=1 GOMEMLIMIT=1500MiB go test -race -p 1 ./internal/node -run '^(TestInteractiveV7.*|TestInteractiveInviteV7.*)$' -count=1 -timeout=360s`: PASS after the fixture correction.
- Targeted Invite/Node/TUI/CLI tests for 90-minute boundaries, 30m/60m/89:59 delayed acceptance, signed expiry display, and legacy v6.1's unchanged 30-minute lifetime: PASS. Linux and Windows amd64 builds of the current exact source and post-correction WAN are pending. Physical Windows runtime: NOT RUN.
- Historical WAN at SHA `8f512e9`: Arch→Ubuntu TIMEOUT; Ubuntu→Arch TIMEOUT, both before authenticated target path. No Recovery test because neither connected. These do not validate the new 90-minute source.
- Main/origin/main remain at `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`; no merge.

## Current continuation

- Compared the published v6.1/v7 execution paths. The v7 path had inherited v6.1's short maximum candidate lease. It now rechecks an exact public listener against the active Host listener set and same network generation before issuing a bounded refreshed lease. External/STUN mappings keep their original monotonic deadline and short signed TTL. `TestInteractiveV7RefreshesOnlyStillListeningStableCandidates` covers this boundary.
- The published shared planner could start an eligible ICE check (up to 20 seconds) before a 15-second ordinary Direct hint. v7 now tries eligible ordinary Direct first, then continues through the same ICE/WebRTC/coordinator/Relay planner and shared deadline/budget. Historical WAN results had no dial/per-flow evidence; this is a source-level strategy starvation defect, not proof that a WAN packet was rejected.
- Added an authenticated Fast Path Accept stream. It stages only an Accept signed by the authenticated stream peer and bound to the exact local Invite transcript. The inviter still explicitly reviews the full responder Peer ID; transport authentication does not grant session or application authorization. A local test verifies authenticated Core proof and application checks after confirmation.
- v7 now advertises supported, enabled and snapshot-available capability categories separately, including model-level predictor names and WSS coordinator underlay. Compact encoding has semantic round-trip tests. v6.1 retains its original capability vocabulary and 12-category bound.
- The requested v7 parent lifetime is now 90 minutes. `InteractiveV7MaxSnapshotTTL` is decoupled and remains 30 minutes; ICE, candidate, WebRTC and prediction evidence keep their own shorter signed freshness. The 120-second active window is unchanged, and legacy v1–v6 lifetimes are untouched. Controlled-clock Core accepts at 30m, 60m and 89:59 with fresh signed refresh, authenticated Direct TCP, proof, Control, bidirectional Ping/Chat; exact 90m and 90m+1s are rejected without creating a session. TUI signed-expiry review and CLI/IPC session expiry assertions pass.
- Targeted current-source tests: `GOMAXPROCS=1 go test -p 1 ./internal/invite -run '^TestInteractiveV7Parent' -count=1 -timeout=120s` PASS; `GOMAXPROCS=1 go test -p 1 ./internal/node -run '^(TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline|TestInteractiveV7AcceptRejectsInviteAfterParentLifetime)$' -count=1 -timeout=360s` PASS; targeted v7 TUI and CLI/IPC tests PASS. One initial Node test assertion failed because the profile itself correctly expired at its 30-minute snapshot TTL; it now asserts exact remaining snapshot freshness and expired evidence is discarded. One initial test compile failed due to missing test import, fixed before successful run.
- Current-source major gates: full `GOMAXPROCS=1 GOMEMLIMIT=1500MiB go test -p 1 ./... -count=1` PASS (all packages; `internal/node` 332.681s); `GOMAXPROCS=1 go vet -p 1 ./...` PASS; `GOMAXPROCS=1 GOMEMLIMIT=1500MiB go test -race -p 1 ./internal/node -run '^(TestInteractiveV7.*|TestInteractiveInviteV7.*)$' -count=1 -timeout=360s` PASS. Race initially identified unsafe test-only Host replacement during worker startup; the regression now uses a local minimal Host/clock fixture and passes under Race. Linux/Windows builds and WAN revalidation remain pending.
- OOB fallback now starts the shared planner from the signed Accept and candidate revision; it requires three URI transfers if Fast Path is unavailable. The Fast Path needs only the initial Invite transfer when a usable authenticated contact path forms and the inviter completes identity confirmation. No authenticated-channel exchange is assumed in a cold join before a route exists.
- Targeted checks on this uncommitted delta: Invite v6.1/v7 tests PASS; Node v3 freshness and v6.1/v7 lifecycle tests PASS; CLI/IPC default-v7 single-connect test PASS; TUI default-v7 test PASS; strict Fast Path failure→revision test PASS; research harness 70 tests PASS (1 existing skip). Matched size matrix PASS across six fixtures, with v7 URI reduction 74.1–83.2%. The new 90-minute boundary/delayed lifecycle, TUI expiry, and CLI/IPC expiry tests also PASS. Full suite, vet, Race, builds, new WAN runs, and final Graphify update remain pending on the complete current source.
- Current checkout is still local docs checkpoint `19f6624b8074dba7487355f28c2872d0372890fa`, with production and test changes uncommitted. No new WAN run has started.

### Next actions

1. Run the final focused v7 lifecycle/freshness tests and `git diff --check`; after checking disk/RAM/swap/pressure, build Linux/Windows binaries sequentially and commit/push only this feature branch before authorized WAN revalidation.
2. Re-run relevant harness/CLI regressions, inspect the local Pornaul SSH instructions, verify branch refs, then commit and push only the corrective NAT.7.2 feature checkpoint.
3. Deploy exact clean SHA natively and run the authorized matched explicit-v6.1/default-v7 WAN cases in both orientations, delayed signed refresh, Fast Path opportunity, and Recovery after any successful connection. Verify daemon and IPC health around each significant operation.
4. Update the stage report, evidence ledger, inventory/index, KBase, HANDOFF, PROJECT_CONTEXT/ROADMAP as affected, and Graphify once at the end. No merge, release, or NAT.8.1.

## Limits

Prior v7 WAN attempts needed five OOB URI transfers and timed out; this continuation reduces the fallback to Invite, Accept and one signed candidate revision while preserving bounded freshness. The new production source has not yet been revalidated on WAN. The available Arch/Ubuntu runs remain NAT→public-endpoint controls rather than private-to-private proof. Recovery after successful connectivity remains untested. No NAT.8.1.
