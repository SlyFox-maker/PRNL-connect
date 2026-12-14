# HANDOFF

**Updated:** 2026-12-14 (America/Mexico_City)

## Active task

NAT.7.2 final WAN integration validation. Worktree `/home/sly/PRNL Connect-nat72`, branch `feature/nat-7-2-unified-compact-invite`. Authorized base `9c67bf5740b6e9dd44e2eeefc0ad38a0ec6cb7b2`; corrective production checkpoint `8f512e9af84d3869c71ba39c450e94766f8ec8ce` is pushed to the feature branch. Do not merge, release, or start NAT.8.1.

## Completed

- Corrected v7 snapshot issue-time binding. A delayed Accept previously failed because its issue timestamp preceded the just-collected signed connectivity profile. Invite, Accept, candidate revision and readiness now use the collected profile's issue time. Regression tests are in `internal/invite/interactive_v7_test.go` and `internal/node/interactive_v7_node_test.go`; see the new `PRNL-REG-V7-SNAPSHOT-ISSUETIME-001` record.
- Built standard Linux and Windows amd64 artifacts, plus native remote Ubuntu binary, from exact SHA `8f512e9af84d3869c71ba39c450e94766f8ec8ce`; all report `vcs.modified=false`. Hashes and commands are in `docs/reports/nat-7-2-unified-compact-invite.md`.
- Tested default Invite v7 in both WAN orientations using task-owned fresh profiles and approved Arch/Pornaul endpoints. Both signed 5-message exchanges completed, but each 120-second connection window timed out with zero connected target peers. No authenticated path, session proof, peer Control/Ping/Chat, or Recovery was established. IPC stayed ready; both task Cores stopped with exit 0 and no panic/fatal logs.
- A delayed exchange confirmed the 30-minute parent Invite can be accepted after initial 15-second snapshots expire. Later revision/readiness messages themselves exceeded the 15-second freshness window before receipt; expired evidence was not revived. No Direct dial event or selected Relay path was recorded. This is an OOB freshness limitation; no NAT/firewall/ISP cause is assigned.
- URI sizes, exchange count, clock-test boundaries, exact WAN event timing, and all validation results are in the stage report and evidence ledger. Full Go suite, vet, targeted Race and Linux/Windows builds pass on the corrective source.
- All WAN Core processes stopped. User profiles, unrelated remote processes, Go caches, main, Freeze tags, Data Plane refs, and `.vscode/` were not touched.

## Current source and evidence

- Corrective production source and WAN build SHA: `8f512e9af84d3869c71ba39c450e94766f8ec8ce`.
- `GOMAXPROCS=1 go test -p 1 ./... -count=1`: PASS; `internal/node` 333.126 s.
- `GOMAXPROCS=1 go vet -p 1 ./...`: PASS.
- `GOMAXPROCS=1 go test -race -p 1 ./internal/node -run '^(TestInteractiveV7.*|TestInteractiveInviteV7.*)$' -count=1 -timeout=360s`: PASS.
- Targeted Invite/Node timestamp and freshness tests: PASS. Native Linux and Windows amd64 cross-builds: PASS. Physical Windows runtime: NOT RUN.
- WAN: Arch→Ubuntu TIMEOUT; Ubuntu→Arch TIMEOUT. Both used Invite v7 default; no authenticated target path. Recovery conditional test: NOT RUN because neither connection succeeded.
- Main/origin/main remain at `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`; no merge.

## Closure record

- The stage report, regression entry, evidence ledger and this HANDOFF contain the final WAN findings and corrective-source validation.
- Documentation checks are `git diff --check`, both JSON parses, uniqueness/reference checks, and one Graphify `--check` → `build` → `--freshness` sequence on this completed documentation set.
- A single local documentation checkpoint follows those checks. The corrective source checkpoint remains the only published NAT.7.2 feature revision; do not push this documentation-only closure checkpoint without authorization.
- No more WAN runs are planned. Main remains at the base SHA; no merge, release, or NAT.8.1 work is authorized.

## Limits

Cold v7 currently needs five OOB URI exchanges. The CLI auto-detects each signed message through `connect <URL>`, but does not send revisions/readiness/ack over an authenticated channel in a cold join. These snapshots can expire during manual exchange even while the parent Invite remains valid. WAN direct/relay connectivity remains unproven; no Recovery-after-success result exists. No NAT.8.1.
