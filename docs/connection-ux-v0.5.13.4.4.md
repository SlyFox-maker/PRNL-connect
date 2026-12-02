# v0.5.13.4.4 — Connection UX & Automation CLI

Status: implementation and local automated validation complete on `feature/connection-ux-automation-cli`, based on the v0.5.13.4.3 checkpoint. Native Windows runtime and Windows↔Pornaul VM WAN validation remain open. This research candidate is not a production release. VPS2, PCP, Russian external STUN, merge, push, and release are out of scope.

## Scope

- Separate session lifetime, manual interaction deadlines, candidate TTL, and direct-connect check duration.
- Add an additive signed Interactive Invite v2 while preserving the v1 wire format.
- Add profile-local UDS (Linux) and Windows Named Pipe IPC for the running Core.
- Add non-PTY Automation CLI commands, JSON output, file/stdin token exchange, and bounded structured diagnostics.
- Retain the existing libp2p host, identity, listeners, Recovery worker, and TUI architecture.

## Interactive Invite v2

The immutable signed Invite starts a session with a maximum lifetime of 90 minutes and a signed one-time preauthorization for bounded checks. The responder explicitly signs an Accept. Each manual action gets a separate 20-minute deadline; the direct-connect attempt remains 60 seconds. V1 continues to use its existing schema and validator limits.

If the Invite candidates expire while the user is handling the exchange, the responder may still accept the structurally valid, unexpired session and returns fresh local candidates. When the initiator imports that Accept, it checks the original candidate timestamps and current network generation. If its own candidates are stale, it uses the existing candidate collector and emits a separately signed candidate update. The update binds the exact Invite/Accept transcript, both identities, a monotonically increasing sequence, network-generation-bearing candidate state, and a finite expiry. It never edits either signed message and never advances an old observation timestamp.

Two manual transfers suffice when the candidates remain fresh long enough. Without an authenticated shared signaling path, refreshing the initiator's candidates requires delivering one additional signed update to the responder. The responder applies the update once; replayed/out-of-order sequence numbers fail. Candidate updates remain in process memory and are not gossiped or persisted. A candidate statement remains an unverified dial hint.

## Local control API and Automation CLI

`internal/localapi` provides version 1 JSON frames over a per-profile local endpoint:

- Linux: `control.sock` in the private profile directory (`0700` directory, `0600` socket).
- Windows: deterministic profile-scoped Named Pipe with owner-only SDDL ACL.
- Maximum request/response frame: 64 KiB; invite input field: at most 32 KiB.
- Default request timeout: 20 seconds; maximum: 5 minutes.
- At most 8 concurrent requests and 120 accepted requests per rolling minute per profile.
- No public listener, request-body logging, token logging, or key serialization.

The existing profile lock prevents a second Core for a profile. `daemon start --profile NAME` restores its saved profile and runs in the foreground. `daemon stop/status`, `status`, `peers`, `connections`, `connect`, `disconnect`, `ping`, `invite create|accept|confirm|connect|update`, `session status|cancel|refresh`, `wait peer-connected`, `diagnostics`, `events`, and `stun status|external` use the running process. `invite create` defaults to v2; `v1` remains an explicit option. The legacy command/TUI flow is not removed.

File token exports use create-only semantics and mode `0600` where supported. `--input -` and `--output -` support complete stdin/stdout exchange. JSON mode returns a versioned response, request ID, full error text, and data; shell exit codes are 0 success, 2 usage, 3 no running daemon, 4 operation failure, and 5 timeout.

## Structured diagnostics

The local export contains schema version, timestamp, node Snapshot, current local candidate provenance/transport/family/address/socket generation and computed age/remaining TTL, all current signed Interactive Session candidate claims (local and remote side, Invite direction, address, transport, family, source, claim, original observation time, expiry, network generation, socket generation, and candidate-update sequence), plus the bounded 200-event history. Events record time, kind/failure stage, Peer ID, next hop, connection count, RTT, candidate source names, network generation, and complete sanitized error text. Interactive session summaries include session ID, protocol version, attempt number, interaction deadline, candidate freshness, categorized failure stage, native libp2p dial-backoff indication, Control validation state, Ping RTT, and last error. Active connection summaries include the actual local and remote multiaddresses, transport, direction, and connection state.

Candidate and observed addresses are still not reachability proof. The export does not initiate a new candidate probe, include private keys, include full invitation tokens, or write user history to the peer registry. The event history and interactive session table are local and bounded. For a successful connection, Snapshot exposes the actual local/remote connection endpoints; on a failed `Host.Connect` containing multiple candidates, libp2p does not expose which individual address it tried first, so diagnostics report the offered candidate set and full returned dial error without claiming an exact failed endpoint.

## Validation record

Validation completed so far:

- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./internal/invite -run TestInteractiveV2TwoExchangeAndSignedCandidateRefresh -count=1`
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./internal/node -run '^TestInteractiveInviteV2ConnectsAfterTwoManualExchanges$' -count=1 -timeout 90s`
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./internal/node -run '^TestInteractive(V2|InviteV2)' -count=1 -timeout 90s`
- Full suite: `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./...` passed for all packages. An earlier run exposed a race in the port-mapping generation test: the replacement worker could create a new lease before the old-lease assertion. The test now blocks the second gateway call and verifies the stale lease is unavailable before the replacement completes; the final full suite passed.
- Focused suite: `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./cmd/pornaul ./internal/localapi ./internal/node ./internal/invite -run 'TestAutomation|TestDaemonStartup|TestDaemonIPC|TestLocalAPI|TestRecentEvents|TestInteractiveSessionSnapshot|TestInteractiveV2|TestInteractiveInviteV2|TestInteractiveInviteAcceptConfirmRoundTrip|TestInteractiveCandidate' -count=1 -timeout 180s` passed.
- Race Detector: `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 ./cmd/pornaul ./internal/localapi ./internal/node ./internal/invite -run 'TestDaemonIPC|TestLocalAPI|TestInteractiveInviteV2|TestInteractiveV2|TestRecentEvents|TestInteractiveSessionSnapshot' -count=1 -timeout 240s` passed.
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./...` passed. `git diff --check` reports one warning only: the exact upstream `go-winio` MIT license ends with a blank line. Its copy matches the module-cache file byte-for-byte; all source and documentation pass `git diff --check` when that verbatim license file is excluded. The `x/sys` license copy also matches its exact module-cache file.
- CLI lifecycle test runs `daemon start --profile`, `status --profile --json`, and `daemon stop --profile` without a PTY. It verifies the second identity lock is rejected and the profile lock is released after shutdown.
- IPC shutdown test confirms context cancellation closes an in-flight local connection and `Serve` waits for its handler before returning. Rolling rate limit, strict event limit parsing, minimum representable timeout, and local/remote Interactive v2 candidate provenance checks pass.
- Linux amd64 and Windows amd64 portable builds succeeded from source commit `db1cefb239096264e1d6fc5a13572d94e0f343e4`, with `CGO_ENABLED=0`, `-p 1`, `-trimpath`, and `-buildvcs=false`. The Linux ELF was statically linked; its temporary verification copy was removed after inspection.
- Windows artifact: `dist/pornaul-v0.5.13.4.4-windows-amd64.exe`, 42,451,456 bytes, SHA-256 `a9d94e8ab7956fcb66e5a2a67771336c2291dfb973304cb503ce8236b0b78b1f`. `file` and LLVM inspection confirmed PE32+, AMD64, Windows CUI (console); the PE import table lists `kernel32.dll`. go-winio uses Windows system DLLs such as `advapi32.dll` through safe lazy system loading for named-pipe ACL operations. No non-system runtime DLL is required. This was a cross-build from Linux; native Windows runtime behavior remains unverified.

The full suite, targeted Race Detector, vet, and source diff checks passed. No `.4.4` real WAN result is claimed. The current execution host is Linux, so native Windows Named Pipe runtime and Windows↔Pornaul VM validation were not performed. The `.4.3` checkpoint audit found the Windows↔Pornaul VM Interactive Invite attempt had failed before Control/Ping and did not repeat it. VPS2 has not been used for this stage.

## Current limitations

- A fresh session with fresh candidates can start checks after the two signed handoffs. No global signaling channel exists for genesis peers; stale candidates require the explicit extra candidate-update handoff.
- Authenticated shared-peer signaling for automatic candidate-update delivery is not implemented.
- Local IPC lifetime depends on the foreground app process; `daemon start` does not fork or install a system service.
- Windows Named Pipe behavior is cross-compiled and still needs physical Windows runtime validation.
- No WAN claim is made for `.4.4` until the authorized Windows↔Pornaul VM run is performed. VPS2 remains prohibited.
