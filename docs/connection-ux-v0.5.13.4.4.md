# v0.5.13.4.4 — Connection UX & Automation CLI

Status: implementation, local automated validation, and Linux↔Linux WAN validation complete on `feature/connection-ux-automation-cli`, based on the v0.5.13.4.3 checkpoint. This research candidate is not a production release. Native Windows runtime remains unverified. VPS2, PCP, Russian external STUN, merge, push, and release are out of scope.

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
- After WAN fixes, the full suite passed with `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./...` (exit 0). Focused tests covered the saved port-mapping policy and candidate-update export/redaction across local IPC. No Race Detector rerun was needed: the changes are config serialization and request/response handling and add no concurrent worker or shared-state path.
- Code fix commit: `08a6287edd22295c1fa76fb177226cc73f1ddb1d`. A new Windows amd64 portable build from this commit is `dist/pornaul-v0.5.13.4.4-windows-amd64-cli-fix.exe`, 30,104,064 bytes, SHA-256 `3e743153190240d9c3d3753f5b2dd7c2994bbd53368495320ff6a4289dbda8ad`. `file` and `llvm-readobj` confirm PE32+, AMD64, Windows console subsystem; the import table contains only `kernel32.dll` (Windows system API). This was a cross-build from Linux, not a Windows runtime test. The previous EXE remains untouched.
- The size difference is a linker configuration difference, not removal of application functionality or dependencies. Both executables report Go 1.27.3, `GOOS=windows`, `GOARCH=amd64`, `CGO_ENABLED=0`, and `-trimpath=true`. The earlier 42,451,456-byte PE has 15 sections including seven `.zdebug_*`/GDB debug sections, and `go tool nm` lists symbols. The newer build used `-ldflags='-s -w'`; it is 30,104,064 bytes, has 8 sections, no debug sections, and `go tool nm` reports no symbols. The reduction is 12,347,392 bytes. Both retain the same console subsystem and system DLL import.

The full suite, targeted Race Detector, vet, and source diff checks passed at the original implementation checkpoint. Subsequent Linux↔Linux WAN evidence is recorded below. The current execution host is Linux, so native Windows Named Pipe runtime and Windows↔Pornaul VM validation were not performed. The `.4.3` checkpoint audit found the Windows↔Pornaul VM Interactive Invite attempt had failed before Control/Ping; that is not represented as a Windows runtime result here. VPS2 has not been used for this stage.

## v0.5.13.4.4 WAN validation (2026-12-02)

Experiments used only Arch Linux in Mexico and Pornaul VM in Russia. Each direction used newly created, separate profiles under task-owned temporary configuration roots, with no imported registry or observations from the other direction. Each node used a QUIC/UDP listener, Relay disabled, port mapping disabled, and Russian external STUN denied. No firewall, router, route, or system network setting was changed. VPS2 was not used. The WAN binary contained the port-mapping persistence fix but predated the later CLI candidate-update export fix; the network core was unchanged by that CLI fix, and its IPC path was verified by the post-fix automated integration test rather than repeating the full WAN run.

| Direction | Invite initiator | Manual file handoffs | Connection result | Validation |
|---|---|---:|---|---|
| A | Arch | 9 total: Invite + Accept, then 7 signed candidate-update deliveries | Direct QUIC over IPv4; no Relay | Control state validated; Ping succeeded both ways at about 259–269 ms |
| B | Pornaul VM | 2: Invite + Accept | Direct QUIC over IPv4; no Relay | Control state validated; Ping succeeded both ways at about 259–268 ms |

The runtime remote endpoint in both directions matched the candidate selected by the Interactive Invite session. The endpoint source was external STUN (`stun.cloudflare.com:3478`) and its claim remained `observed-unverified`; no address is reproduced here. There was no relay circuit, advertised relay path, or router mapping. AutoNAT remained `Unknown`; these successful dials demonstrate connectivity for these two observed network paths only, not general NAT/CGNAT traversal.

Scenario A exercised candidate refresh within the same session. The session ID and original signed Invite/Accept transcript remained unchanged. Signed candidate updates advanced monotonically through sequence 4; the original expired candidate timestamps were not edited or extended. Later updates contained new observation times and finite expiry. The early update attempts aged out during out-of-band handoff and direct checks; the final fresh update set connected. Scenario B completed without a candidate-update handoff.

External STUN was the only source of the selected candidates in these clean-profile runs. Russian providers were not queried. Scenario A used five Cloudflare requests per node during candidate refresh; an additional deliberately created Invite after connection triggered one more Arch request, for a final count of six on Arch and five on the VM. Scenario B used one request per node for the successful session; a later diagnostic Invite on Arch caused one additional request, for final counts of two on Arch and one on the VM. No periodic external request was observed after an established session. The separately created post-connect Invites did request external fallback because the peer-assisted response was rejected.

Candidate provenance diagnostics distinguished `external-stun` from peer-assisted events. The post-connect diagnostic Invites produced `peer-assisted-request` followed by `peer-assisted-response-rejected` with the error `peer-assisted response failed validation`, then external-STUN fallback. The reason the response failed validation was not isolated in this experiment. The selected Invite candidates and the successful runtime endpoint were separately compared; STUN observation alone was not treated as proof.

### Confirmed CLI defect and fix

In Scenario A, `ImportInteractiveAcceptV2` returned both a signed candidate-update URI and a connectivity-check error. The local IPC handler previously discarded the returned URI whenever the error was non-nil, so `--output FILE` could not save an update needed by the responder. The handler now retains the update in the failed response. The CLI writes it only when an explicit output destination is supplied; otherwise JSON diagnostics redact token contents and report that an update is available. Regression coverage verifies both behaviors through the local IPC path. This defect explained one lost candidate-update handoff; the remaining refreshes were caused by candidate freshness expiring during manual transfer/check timing, and were not “fixed” by extending old candidate lifetimes.

The experiment also found that an explicit initial `-port-mapping disabled` setting was omitted from the saved last-run config and could revert to the research default on a later `daemon start --profile`. The config now persists/restores `PortMappingMode`, with an explicit CLI flag taking precedence; regression tests cover both paths. The final runtime configuration stayed disabled for the tested profiles.

### Lifecycle, IPC, and scope

The CLI created independent identities for each fresh profile. `status --json`, `diagnostics --json`, file-based Invite operations, session status/cancel, `wait peer-connected`, Ping, and `daemon stop` were exercised without PTY or TUI input. Scenario A cancelled an additional pending session while retaining the already established direct connection; Ping still succeeded. Both daemons then stopped with exit status 0, and subsequent `daemon status` calls reported no endpoint because each profile's `control.sock` had been removed. The existing automated lifecycle test separately verifies identity-lock reacquisition after shutdown.

Scenario A had nine manual handoffs because stale candidates needed repeated signed refreshes; Scenario B needed only the two initial files. The Automation CLI avoided interactive terminal handling, clipboard use, and URI slicing, but there is no shared authenticated signaling channel yet, so candidate-update files must still be transferred out of band. The experiment lasted minutes rather than waiting for 20-minute action deadlines or 90-minute session expiry; controlled-clock automated tests remain the expiry validation.

These were Linux↔Linux WAN experiments. They do not validate native Windows runtime, Windows↔Linux WAN, all NAT mapping/filtering behaviors, CGNAT, or general-purpose public reachability. No claim is made that all nodes can connect without a usable rendezvous path or suitable NAT behavior.

## Current limitations

- A fresh session with fresh candidates can start checks after the two signed handoffs. No global signaling channel exists for genesis peers; stale candidates require the explicit extra candidate-update handoff.
- Authenticated shared-peer signaling for automatic candidate-update delivery is not implemented.
- `peer-assisted-response-rejected` occurred in the post-connect diagnostic Invite tests; its validation failure reason is unresolved and is explicitly carried forward as an open question for NAT Behavior Profiling. No candidate validation or reachability checks were weakened.
- Local IPC lifetime depends on the foreground app process; `daemon start` does not fork or install a system service.
- Windows Named Pipe behavior is cross-compiled and still needs physical Windows runtime validation.
- The completed WAN run covers Arch Linux↔Pornaul VM only. Native Windows runtime and Windows↔Pornaul VM WAN remain unverified; VPS2 remains prohibited.
