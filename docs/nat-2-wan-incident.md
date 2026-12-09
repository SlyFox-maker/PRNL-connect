# NAT.2 WAN Incident Investigation and Corrective Work

## Scope and safety boundary

This work investigates the reported contradiction between an apparently active Direct QUIC connection, bidirectional Chat, one-way Ping failure, and failed Interactive Invite v3 proof. The source checkpoint is NAT.2.5 `af998a3ae746a52455383b0145fa5f21176b4b2f`; the local corrective branch is based on documentation child `ea903f5c788b52912702a579841cb510c3ba1bca`.

WAN access is restricted to the explicitly authorized Arch workstation and Pornaul Ubuntu account. Tests use temporary named profiles and identities, no coordinator/Relay/third-party STUN, and only task-owned Core processes. User processes, profiles, identities, system routes, firewall, and SSH configuration are left unchanged. No NAT.3, merge, tag, or release is part of this work.

## Source review findings

### Interactive Invite v3 proof failure — confirmed defect

`runInteractiveV3Checks` marked every accepted v3 session `unreachable` when the accepted Invite contained no usable direct or relay candidates. The proof handler treats that state as terminal and rejects a later signed proof, even if the initiator has since established an authenticated connection to the responder. Thus a valid responder-side Cold Genesis sequence could accept consent, wait for the reverse connection, and then reset the proof stream instead of proving the session.

The same no-candidate responder transition was present in Connectivity Core Freeze R2 and the pre-NAT.2 implementation. The evidence therefore identifies a legacy defect, not a demonstrated NAT.2 regression.

The minimal fix keeps a responder in `waiting for initiator connection` after its candidate checks have no path, while retaining `unreachable` for an initiator whose own attempts have ended. It adds no candidate, dial attempt, timeout, authentication bypass, consent change, or proof exception.

`TestInteractiveV3ResponderAcceptsProofAfterNoCandidateChecks` creates real signed Invite and Accept values, waits for the zero-candidate responder check to finish, establishes an authenticated libp2p connection from the initiator, sends the signed proof request over the production v3 stream handler, and verifies the signed response. Before the fix, this path reproduced the terminal responder state and stream reset; after the fix, the regression passes.

### Ping and Peer Registry discrepancy — not confirmed

Ping checks `host.Network().Connectedness` for the exact full Peer ID. If it is disconnected, Ping attempts its ordinary policy-approved dial path; the reported “no usable policy-approved addresses” error is consistent with that exact ID not having an active connection at the check instant. The TUI's shortened suffix is not sufficient to prove that the `connected` and `disconnected` rows were the same Peer ID.

Registry records and live libp2p connection state are separate. Registry updates use full Peer IDs. On a disconnect notification the connection lifecycle checks whether any connections to that peer remain before treating the peer as disconnected. The reported full IDs and precise event timeline are unavailable, so a Registry collision, duplicate full-ID record, or missed notification is not established. No Ping/Registry code was changed.

NAT.2 Recovery and Coordination do not close an already authenticated connection. Recovery events for unrelated Peer IDs do not explain the primary peer's state.

### Invite session disappearance

Terminal v3 sessions are retained for a bounded five-minute period before pruning. A later `No local Interactive Invite v3 sessions` result is compatible with ordinary expiry/cleanup, but the incident's timestamps are not available to confirm that explanation. The v3 proof failure is independently explained by the prematurely terminal responder state above.

## Harness and WAN execution

An earlier binary-transfer attempt reached Core readiness, created and transferred a v3 Invite, then failed at remote `invite.import` with an SSH command error and no structured CLI response. That outcome is `INCONCLUSIVE`: no authenticated WAN connection or application test occurred. The original harness recorded only stderr length, so it could not distinguish SSH transport failure from a remote command failure.

The harness implementation and its regression tests were retained, including a Git-native remote builder and safe CLI/SSH diagnostic fields. Following the latest direction, the actual WAN operations use the standard headless CLI directly in local shell and SSH commands; no further Python WAN layers are being added. The remote account has Go installed at `/usr/local/go/bin/go`, although its non-login `PATH` does not include that location. The first Git-based build command failed because SSH began in the account's home directory and the command did not `cd` into the detached repository before `go build`; the builder now enters the exact checkout. Credential-free HTTPS fetch of the published corrective ref succeeded and confirmed the requested checkpoint is contained in it; no credentials were transferred.

The first direct `invite create v3` attempt exposed a separate CLI dispatcher defect before an Invite was sent. Automation help and `parseAutomationOptions` accept documented global options before the command, but `run` only routed Automation CLI when the first argument itself was a command. Thus `pornaul --profile a --json invite ...` fell through to application configuration parsing and rejected `--json`. `isAutomationInvocation` now recognizes a command after valid leading Automation options; the existing daemon/IPC lifecycle regression test exercises this exact options-first form and passes. The same mismatch also explains why an options-first status readiness command failed locally. The documented command-first form worked for remote readiness, so this was CLI dispatch, not remote IPC readiness or WAN behavior.

The initial long profile roots exceeded the Linux local API socket path limit; direct status then correctly returned `daemon_unavailable`. Re-running with short task-owned XDG config roots allowed the remote Core to reach active network-monitor readiness, and the local Core is now ready as well. A conflicting SSH alias selected a different account; the documented restricted `prnl-research` account works when passed explicitly. These were setup issues, not connectivity outcomes.

The remote build uses a persistent restricted-account research directory, exact ref/SHA verification, SHA-keyed build artifacts, existing persistent Go caches, and a fresh task-owned profile directory per run. CLI diagnosis records IPC readiness, command shape/deadline, input-file size/hash/framing, process exit status, and a coarse sanitized SSH stderr category; raw stderr, Invite URI, tokens, keys, and profile identities are not written into results.

The CLI dispatcher correction must first be committed, published on the authorized corrective branch, and built by Git at the exact SHA on both devices. Then repeat IPC readiness and isolate `invite import v3 --input FILE` before the full v3 WAN run. Until the isolated import and later authorized v3 scenario complete, authenticated WAN connectivity, proof, Ping, Chat, and Recovery remain `NOT RUN` for the corrected final checkpoint. The currently ready instances are task-owned and will be restarted from the final SHA before testing.

## Validation evidence available before the remote rebuild

- Focused Go tests for the responder proof path, existing v3 proof cases, and cancellation: PASS.
- Targeted Race Detector for the new proof regression and cancellation lifecycle: PASS.
- `go vet -p 1 ./internal/node`: PASS.
- Local pinned and unpinned Interactive Invite v3 Automation CLI/IPC scenarios: PASS for proof, Control, bidirectional Ping/Chat, candidate update/cancellation, and cleanup. These are loopback results, not WAN evidence.
- Python harness and lab tests: 75 passed, 1 skipped after the safe diagnostic and input-size changes.
- Graphify scoped check/build/freshness: PASS, CURRENT (312 inputs, 4,684 nodes, 12,485 edges, 215 communities); generated HTML parsed by the builder. Graphify is local-only and was followed by source/test verification.
- The first remote Invite import failure remains `INCONCLUSIVE`; the new diagnostic and Git-native build must replace it with concrete CLI/SSH evidence before connectivity is assessed.
- The options-first CLI dispatcher regression test passed through the actual `run()` entry point in `TestDaemonIPCStartsOneProfileAndStopsCleanlyWithoutPTY`; this only validates local command routing, not the WAN Invite operation.
- Physical Windows runtime and WAN testing are not implied by cross-compilation or loopback evidence.

## Remaining work

1. Complete targeted harness tests, shell syntax validation, Graphify update, Linux/Windows cross-builds, and local regression checks.
2. Commit the corrective work and publish only the explicitly authorized corrective feature branch; verify local/remote SHA equality.
3. On Pornaul, fetch the permitted branch and build the exact checkpoint natively, or reuse a verified SHA-keyed binary.
4. Run exactly one isolated remote `invite.import` diagnostic through the ordinary headless CLI. Diagnose any failed CLI operation from readiness, arguments, file framing/size, exit, and sanitized stderr-category evidence.
5. Only after import passes, run the bounded full WAN v3 scenario and then the separately authorized version-compatibility cases as budget and readiness permit.
6. Update this report and stop before NAT.3, merge, or release.
