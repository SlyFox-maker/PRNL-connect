# HANDOFF

**Updated:** 2026-12-14 (America/Mexico_City)

## Active task

Close NAT.7.2 corrective integration and authorized WAN validation. Worktree `/home/sly/PRNL Connect-nat72`, branch `feature/nat-7-2-unified-compact-invite`. Main baseline `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`. Production source `1424b4d2d4eeaa1a4f3011e65b775335ffce2840` is pushed only to the feature branch. Documentation/evidence closure is in progress. No merge, release, or NAT.8.1.

### Objective and invariants

- Preserve default `invite` → `connect <URL>` and explicit consent/identity review.
- v7 parent Invite lifetime: 90 minutes. Active connectivity window: at most 120 seconds. Candidate, ICE, WebRTC and prediction freshness remains separate, bounded, generation-bound, and never renewed at receipt. Legacy Invite lifetimes remain unchanged.
- Use authenticated Fast Path only when a usable contact route exists; otherwise use the signed interactive fallback. No manual transport or endpoint selection.
- Preserve historical timeout evidence by exact source; do not infer private-to-private reachability from the public Pornaul endpoint.

## Completed production work and checks — source 1424b4d

- Controlled-clock parent lifetime checks: accept at 30m, 60m and 89:59; reject at 90m and 90m+1s before session/Accept creation. Active window remains 120s; v6.1 30-minute lifetime control unchanged.
- TUI signed expiry and default CLI/IPC v7 expiry regressions pass.
- Targeted Invite/Node tests, full `GOMAXPROCS=1 GOMEMLIMIT=1500MiB go test -p 1 ./... -count=1`, `go vet`, targeted v7 lifecycle Race, Linux amd64 build and Windows amd64 cross-build all pass on exact source 1424. Physical Windows runtime: NOT RUN. Exact commands and binary hashes are in the stage report.
- Source was deployed from a clean Git-native checkout to approved Arch/Ubuntu endpoints; local and remote standard binaries embed 1424 and report `vcs.modified=false`.

## Current-source WAN evidence — bounded cohort

- Default v7 Arch→Ubuntu (`n72c90`): authenticated Direct QUIC/IPv4; expected peer; initiator session authenticated, responder proof response sent/peer receipt unknown; Control, bidirectional Ping/Chat passed. Controlled disconnect and Recovery returned to Direct QUIC, and post-recovery Ping passed. Fast Path automatically returned Accept after one manual Invite transfer and explicit identity confirmation. Cores stopped; PIDs exited; no panic/fatal output. Wrapper exit status was not recorded for this first run. A remote full `status` call exceeded the IPC response bound; smaller IPC operations worked.
- Explicit v6.1 current-source controls passed Direct QUIC/IPv4, Control, bidirectional Ping/Chat in both orientations (`n72c91`, `n72c92`). Initiator-side authentication was recorded; responder final UI/state was not fully converged in the reverse orientation. Both wrapper exit statuses were 0.
- Delayed default v7 Ubuntu→Arch (`n72c93`): waited until the original signed candidate snapshot was actually expired (about 10 minutes); the 90-minute parent had about 80 minutes remaining. Fresh signed Accept and candidate revision were processed via `connect <URL>`. Three OOB transfers: Invite 1370 chars, Accept 2255, revision 1456. Both peers showed the expected authenticated Direct QUIC/IPv4 connection; Control and bidirectional Ping/Chat passed. Ubuntu initiator recorded `session authenticated`; Arch responder remained `waiting for v4 initiator` and its worker ended at deadline. No proof-rejected event. Treat session-proof state as asymmetric/inconclusive, not a confirmed production defect. No Recovery repeated for this delayed run. Both wrapper exit statuses were 0; PIDs exited; logs had no panic/fatal output.
- No ICE nomination was recorded. These are NAT-to-public controls, not private-to-private evidence. No network root cause is assigned to the responder state mismatch.
- Earlier source 8f512e9 had two v7 WAN TIMEOUTs; preserve these as a separate historical cohort. Do not replace them with current-source outcomes.

## Cleanup and current repository state

- Task-owned `n72c93` local and remote Core processes were stopped through Automation CLI. Local and remote wrapper exit status: 0; both PIDs exited; no panic/fatal output. Task run artifacts and persistent remote repository/builds/caches remain intact.
- Local run paths are under `/var/tmp/n72c90` through `n72c93`; remote run paths are under the existing persistent research workspace. No unrelated process, profile, firewall, route, cache or server setting was changed.
- Modified docs: stage report, `connectivity-evidence.json`, canonical mechanism inventory, `PROJECT_CONTEXT.md`, `ROADMAP.md`, regression knowledge, and this HANDOFF. The documentation-only delta passes `git diff --check` and ledger JSON/count/ID checks (69 unique records). Graphify check/build/freshness is the final validation before publication.

## Next actions

1. Run the final Graphify check/build/freshness workflow once against this frozen documentation delta.
2. Commit one documentation/evidence closure checkpoint and ordinary-push only to `origin/feature/nat-7-2-unified-compact-invite` (WAN authorization covers the feature branch). Verify exact remote SHA and clean worktree.
3. Report source SHA, documentation checkpoint, validation outcomes and limitations. Do not merge, release, modify main/tags/Data Plane refs, or start NAT.8.1.

## Preserved limitations

- Arch↔Ubuntu is not a private-to-private traversal test.
- Delayed v7 responder-side session-state convergence remains unexplained; no confirmed production defect or proof rejection.
- Remote full status output can exceed the local IPC response-size bound after peer discovery; smaller IPC operations were ready.
- WRTC/private-to-private applicability, physical Windows runtime, and broader NAT cases are not established here.
