# NAT.3 implementation block 4 — Unified Invite UX

## Scope

Expose the approved unpinned v4 lifecycle with the minimum user actions. TUI and Automation CLI/IPC must use the same Core methods and require full-identity confirmation before accepting an Invite or starting a dial.

## Implemented behavior

- TUI `invite v4` calls `Node.CreateInteractiveInviteV4`; it creates an actual signed v4 Invite and routes the token through existing copy/export/view handling. It is not an alias for Advanced Invite v2 or Invite v3.
- TUI `connect <URL>` recognizes signed v4 Invite and Accept forms. It displays the complete signer/responder Peer ID and waits for **Y/Enter** or **Esc**. On approval it calls v4 Accept or connect directly; coordinator selection and the remaining lifecycle are automatic in Core.
- Automation CLI `invite v4 --output FILE` creates the same v4 message. `connect <URL>` recognizes Invite and Accept. The first call reports `identity_confirmation_required` plus the full signed Peer ID and performs no Accept or dial; repeating the same command with `--confirm-peer <FULL_PEER_ID>` confirms that displayed identity. `--output FILE` can carry the signed Accept through the same command.
- Existing Invite formats and legacy commands remain available. No `invite interactive-v4`, manual coordinator/endpoint/transport command, grant-copy step, or separate mandatory Accept command is introduced.
- English and Russian invitation guides, README, architecture plan, root AGENTS, HANDOFF, PROJECT_CONTEXT, and Coordination/Connectivity Core architecture docs describe the same UX and protocol state.

## Regression tests

- TUI test builds and verifies signed v4 Invite/Accept URIs, checks full identities in both review panels, confirms no Core call before explicit consent, and checks ordinary TUI output does not leak the token.
- Automation CLI/IPC integration test starts two task-owned Core instances with temporary profiles, creates `invite v4`, invokes `connect <URL>` in both roles, checks the structured identity prompt and no token disclosure, repeats the same command with exact `--confirm-peer`, and confirms authenticated v4 proof over the local diagnostic loopback path.
- Command mapping tests confirm `invite v4`, `invite create v4`, URL dispatch, token input/output handling, and same-command identity confirmation.
- Existing Invite v3 and TUI regression tests remain part of the affected-package suite.

## Validation and limitations

- `GOMAXPROCS=1 GOMEMLIMIT=550MiB TMPDIR=/var/tmp go test -p 1 ./internal/node ./cmd/pornaul ./internal/tui -run '^TestInteractiveV4|^TestInteractiveInviteV4' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=550MiB TMPDIR=/var/tmp go test -race -p 1 ./internal/node -run '^TestInteractiveV4' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=550MiB TMPDIR=/var/tmp go vet -p 1 ./internal/coordination ./internal/invite ./internal/node ./internal/config ./cmd/pornaul ./internal/tui` — PASS.
- `git diff --check` — PASS.
- Regression coverage includes `TestInteractiveInviteV4AutomationCLIAndIPCUsesConnectURL`, `TestInteractiveInviteV4TUIUsesSimpleUnpinnedConnectFlow`, `TestInteractiveV4UnpinnedConsentConnectAndProof`, `TestInteractiveV4WrongConfirmedPeerIDsDoNotCreateSessionOrDial`, and `TestInteractiveV4CancellationStopsBoundedWorker`.

The local CLI/TUI proof is a loopback diagnostic test only; it is not evidence of NAT or WAN traversal. At the time this block was checked, `lab.cli run` supported only Interactive Invite v3 and the ignored lab binary was unavailable, so v4 scenarios A–L were not run. Block 5 adds the isolated CLI/IPC v4 runner; no v4 Core lab experiment is claimed in this report. Coordinator/Relay coordinator and multi-coordinator cases remain open under the NAT.3 validation block. Full package suites had passed earlier in the block before the final focused lifecycle additions; after those additions, the focused v4 tests, v4 Race Detector, and affected-package vet were rerun.

The final Graphify update and freshness result are recorded in the task completion report.

## Graphify

Graphify is a local architecture aid only. Its final update status is recorded in the task completion report after the complete indexed change set is built.
