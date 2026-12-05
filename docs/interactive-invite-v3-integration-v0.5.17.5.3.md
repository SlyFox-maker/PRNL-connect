# Interactive Invite v3 TUI, CLI & IPC Integration — v0.5.17.5.3

Status: local feature-branch checkpoint for architecture acceptance. This is not a release. The integration exposes the existing Core APIs; it adds no protocol, validator, session manager, listener, dependency, or network decision path.

## Scope and ownership

`internal/node` remains the authority for v3 parsing, signatures, identity binding, consent, candidate validation, bounded connectivity checks, online proof, cancellation, and session state. TUI and Automation CLI call those existing methods through the running Node. Local IPC keeps its existing protocol version, endpoint, deadlines, limits, permissions, and per-profile scope; v3 operations are additive and explicitly named `invite.v3.*` / `session.v3.*`. No second Host or Core is created.

Interactive Invite v1/v2, Advanced Invite v1/v2, Candidate Update v2, default CLI behavior, and existing IPC command names are unchanged. A malformed or unsupported v3 value is rejected by the Core and is never retried as a legacy Invite.

## TUI workflow

Open the manual command row with `:`. Complete values can be pasted into the existing editor or loaded from a file; the editor preserves long single-line values and supports its existing cursor/edit/paste controls. Bracketed terminal paste and the application clipboard shortcut enter the same field. Multi-line clipboard content is rejected with an explanation; it is not normalized by dropping CR/LF bytes. File import removes only one final LF/CRLF framing sequence written by the exporter.

| Action | TUI command |
| --- | --- |
| Create an unpinned v3 Invite | `invite v3` |
| Pin an expected responder when already known | `invite v3 <expected-peer-id>` |
| Compatibility alias | `invite interactive-v3 [expected-peer-id]` |
| Import a file | `invite import <path>` (detects v1/v2/v3 by the URI contents) |
| Import a complete v3 Invite URI | `invite import <complete-uri>` or `invite import-v3 <complete-uri>` |
| Explicitly accept an imported Invite | `invite accept-v3 <session-id>` |
| Import an Accept at the initiator | `invite import-accept-v3 <complete-uri>` |
| Confirm the exact previously displayed responder ID | `invite confirm-v3 <session-id> <peer-id>` |
| Decline/cancel the pending session | `invite decline-v3 <session-id>` or `session cancel v3 <session-id>` |
| Create a signed Candidate Update | `invite update-v3 create <session-id>` |
| Import a Candidate Update without dialing | `invite update-v3 import <complete-uri>` |
| Send through an existing authenticated connection | `invite update-v3 send <session-id>` |
| Approve the exact pending Candidate Update | `invite update-v3 approve <session-id>` |
| Inspect all local v3 sessions | `session status v3` |

Created Invite, Accept, and Candidate Update values use the existing clipboard action panel: native clipboard, OSC 52 request, exclusive file export, or explicit full-value view. If the system clipboard fails, the TUI does not claim success and offers the existing fallbacks. The latest value remains available through `invite show latest` and `invite export latest <path>`.

Importing an Invite does not dial. The responder sees the full initiator Peer ID and must invoke the explicit Accept action. An Invite with a pinned expected responder needs no additional identity prompt after Core validation. For an unpinned Invite, importing an Accept displays the exact responder Peer ID and waits for explicit `invite confirm-v3 <session-id> <peer-id>`; `invite decline-v3 <session-id>` is the decline path. The Core rejects another identity after the first Accept identity has been selected. The regular `help` command and the `?` panel both list the v3 commands and the generic URI/file import forms.

The TUI displays the Core state, whether a transport is authenticated and its Direct/Relay transport label, proof state, required user action, local time remaining, and the remote candidate age as `unknown`. A responder state of `proof response sent · peer receipt unknown` is rendered literally as an unconfirmed receipt. Full tokens are never echoed in the command history/output or Events; the existing explicit token view remains user-invoked.

## Automation CLI contract

All commands address the already-running named profile through its profile-local IPC endpoint. Start/stop behavior is unchanged. Use `--timeout` for bounded operations that need more than the default 20 seconds; the existing IPC maximum remains five minutes. The 20-minute Core manual-action window is not spent waiting inside one CLI request.

```text
pornaul --profile alice invite create v3 [expected-peer-id] --output invite.txt
pornaul --profile bob invite import v3 --input invite.txt --json
pornaul --profile bob session status v3 --json
pornaul --profile bob invite accept v3 <session-id> --output accept.txt
pornaul --profile alice invite import-accept v3 --input accept.txt --json
pornaul --profile alice invite confirm-responder v3 <session-id> <exact-peer-id> --json
pornaul --profile alice invite decline v3 <session-id> --json
pornaul --profile bob invite update v3 create <session-id> --output update.txt
pornaul --profile alice invite update v3 import --input update.txt --json
pornaul --profile bob invite update v3 send <session-id> --json
pornaul --profile alice invite update v3 approve <session-id> --json
pornaul --profile alice session cancel v3 <session-id> --json
```

`--input FILE|-` accepts exactly one complete UTF-8 token on one line and removes at most one final LF/CRLF framing sequence; it does not unwrap or rewrite signed content. The existing 32 KiB token limit applies. Token output is redacted from ordinary human and JSON responses. Use `--output FILE` for exclusive creation with mode 0600 and no overwrite, or choose `--output -` when raw token bytes on stdout are explicitly required. Structured status adds `protocol_version`, the authoritative `session`, `session_state`, `action_required`, `acceptance_state`, `session_outcome`, `transport`, `transport_authenticated`, `proof_state`, `local_time_remaining_seconds`, `remote_candidate_age: "unknown"`, and terminal outcome booleans. The stable outcome values distinguish awaiting acceptance, identity confirmation, accepted connection checks, proof completion, failure, cancellation, expiry, and exhausted connectivity budget. Raw Invite/Accept/Update values are not returned in JSON unless explicit raw output is selected.

Typical `action_required` values are `deliver_invite_and_wait_for_accept`, `explicitly_accept_or_cancel`, `confirm_exact_responder_peer_id_or_cancel`, `approve_candidate_update_or_cancel`, and `create_candidate_update_or_cancel`. Proof values distinguish `completed`, `pending`, `waiting_for_initiator_proof`, and `response_sent_peer_receipt_unknown`. The session's exact Core state remains included; these fields summarize it for automation and do not make independent connectivity decisions.

## IPC additions

The existing version-1 local JSON envelope is unchanged. New command names and required fields are:

| IPC command | Args | Input | Core operation |
| --- | --- | --- | --- |
| `invite.v3.create` | optional expected responder Peer ID | — | create signed Invite |
| `invite.v3.import-invite` | — | complete Invite URI | validate/store; no dial |
| `invite.v3.accept` | session ID | — | explicit accept and bounded checks |
| `invite.v3.import-accept` | — | complete Accept URI | validate; pinned ID starts checks, unknown ID waits for confirmation |
| `invite.v3.confirm-responder` | session ID, exact Peer ID | — | confirm identity and start checks |
| `invite.v3.decline` | v3 session ID | — | cancel only that v3 session |
| `invite.v3.update-create` | session ID | — | create signed update |
| `invite.v3.update-import` | — | complete update URI | validate/store; no dial |
| `invite.v3.update-send` | session ID | — | send over existing authenticated connection with no-dial behavior |
| `invite.v3.update-approve` | session ID | — | explicit local consent and bounded checks |
| `session.v3.status` | — | — | sanitized v3 session summaries |
| `session.v3.cancel` | v3 session ID | — | cancel only that v3 session |

Request payloads, tokens, credentials, and private identity data are not logged. Existing request size, concurrency, timeout, rate, socket/pipe permissions, and endpoint isolation still apply. Cancellation refuses to act on a non-v3 session through a v3-specific command.

## Candidate Updates and action semantics

A Candidate Update imported out of band is stored as `candidate update awaiting local consent`; neither the CLI nor TUI dials on import. The explicit approve action calls the Core approval API, which retains the original session expiry, sequence, candidate TTL, and shared connectivity budget. `send` can only use an already-authenticated connection and returns a no-dial error when no such path exists. A successful stream write is not a remote receipt acknowledgement. If no authenticated signaling path exists, the existing full signed token may still be transferred out of band; this is not an additional mandatory exchange in the ordinary Invite/Accept flow.

## Cancellation and Recovery semantics

Cancellation marks the selected local v3 session cancelled and cancels its session-owned check context. It does not close an already established connection, delete peer registry or route data, revoke the peer's identity, or globally ban the Peer ID. Independent Recovery and normal Control/Discovery behavior can still reconnect that participant when their own inputs and policies permit. Proof failure and expiry are likewise session outcomes, not a global deny list. This matches the current `CancelInteractiveSession` implementation; no Recovery behavior was changed.

## Architecture questions retained from v0.5.17.5.2

This section records the state at the v0.5.17.5.3 checkpoint. KI-19 was later remediated locally; see [the current KI-19 remediation report](audit/remediation-ki-19-observation-identity.md).

- The process-local observation-ID map is capped at 256 fingerprints and fails closed rather than evicting an ID. Long-running-node behavior and a cleanup design that cannot mint a fresh ID for an unchanged old observation remain future review; this stage does not alter the map.
- Session cancellation/proof failure/expiry do not promise global peer exclusion. Future work may inspect the interaction with independent Recovery, but must not silently convert one session's cancellation into registry deletion or a Peer ID ban.
- TLS certificate validation and QUIC setup still depend on OS time. Fake-clock v3 tests do not establish TLS clock independence.

## Validation record

### TUI parser and clipboard follow-up

The source at the v0.5.17.5.3 checkpoint already contained an exact `invite import-v3 <URI>` dispatcher case, but its primary creation command was named only `invite interactive-v3`, and `invite import <...>` always interpreted its argument as a path. The old fallback also reported a v1/v2-only usage line when a malformed/extra-field `invite` command fell through. Consequently, the reported legacy usage response to a syntactically complete `invite import-v3 <URI>` did not reproduce from this checkpoint: a different/older executable or altered input is the strongest explanation, but the exact binary/input was unavailable and the cause is unconfirmed. The prior model regression called `submit()` with short fake values and did not emulate clipboard key events or put two running Nodes behind the TUI model, so it could not validate the reported runtime path.

The TUI now exposes `invite v3 [expected-peer-id]`, retains `invite interactive-v3` as an alias, detects raw URI types for `invite import <URI>`, and continues to detect type from file contents. Explicit URI commands reject a token of the wrong v3 message type, while imports remain Core-validated. Unknown and incomplete commands explain the supported forms instead of showing the legacy-only fallback. Paste preserves long one-line values exactly and rejects CR/LF instead of allowing the text field to remove those bytes silently. No Core parser, signature format, consent state, or network behavior changed.

- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/tui -run 'TestInteractiveInviteV3(TUIUsesCoreOperationsAndRedactsTokens|ParserImportsExactLongClipboardAndFileTokens|ParserRejectsMalformedAndIncompleteCommands|TwoNodeTUIParserAndDispatcherFlow)$' -count=1` — passed.
- The two-Node regression drives colon, character entry, Enter, Ctrl+Shift+V, and bracketed paste through `model.Update`; its two fresh temporary Core identities use loopback QUIC with Relay, STUN, port mapping, and Hole Punching disabled. It covers A→B pinned and B→A unpinned exchanges, explicit responder pinning, no dialing on Invite import, Direct connection, Control state, Ping and Unicode Chat in both directions, plus Candidate Update create/import/send/approval. It is a Bubble Tea event/model integration test with real Nodes, not an OS PTY, built-process, physical clipboard, WAN, or physical Windows test.
- A separate long-paste test passes a 9 KiB URI through the application's clipboard shortcut, then confirms byte-for-byte input/Core delivery and output redaction. File import verifies one-line framing and v3 content detection; the explicit `invite import v3 <path>` form rejects a legacy Connect URI rather than routing it to the v3 importer. Incomplete/wrong-type/unknown commands and the existing manual public endpoint form are covered.
- The stale runtime binary itself was not available for forensic identification. The earlier old help text is inconsistent with this source checkpoint; use the rebuilt branch binary and confirm `help` lists `invite v3` before repeating the manual test.

### Follow-up final validation

- The targeted parser/dispatcher tests, full `internal/tui` package, `internal/invite` compatibility package, and `internal/node` `TestInteractiveV3|TestInteractiveInvite` tests passed with `GOMAXPROCS=1`, `GOMEMLIMIT=700MiB`, and `-p 1`. `go vet -p 1 ./internal/tui ./cmd/pornaul` and `git diff --check` passed. The full repository suite was not repeated because the production change is confined to the TUI dispatcher; no concurrent state or Core code changed, so no new Race Detector run was indicated.
- Linux amd64 static binary: `dist/pornaul-v0.5.17.5.3-tui-invite-v3-linux-amd64`, 43,468,790 bytes, SHA-256 `4e6bcf9b3b74a066d60c6fbdffe79be192e77dc9254bea28b92fb596651a860e`.
- Windows amd64 cross-build: `dist/pornaul-v0.5.17.5.3-tui-invite-v3-windows-amd64.exe`, 43,748,352 bytes, SHA-256 `96d7821aa0e58ec9688740ca5de46152ad356110d31841d3176a0dfb5984b2a8`. `file`/`llvm-readobj` confirm PE32+, AMD64, Windows console subsystem, with `kernel32.dll` as the only static import. This is a cross-build, not Windows runtime evidence.
- Builds used `CGO_ENABLED=0`, persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=700MiB`, `-p 1`, `-buildvcs=false`, and `-trimpath`. These task-owned `dist/` artifacts are ignored by Git.
- No OS PTY, physical clipboard, physical Windows, or WAN session was run. The UI workflow evidence is Bubble Tea `Update` event/dispatcher integration with two live local Nodes and a test clipboard adapter.

### TUI

- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/tui` — passed. The v3 model regression exercises create, invite import, explicit Accept, unknown responder display and exact identity confirmation, Candidate Update create/import/send/approve, token redaction, and file URI routing. It also checks that Help lists the v3 commands. The complete interface workflow was tested at the model/API adapter level; no physical terminal or clipboard runtime session was performed for this stage.

### Automation CLI and profile-local IPC

- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./cmd/pornaul` — passed. The production CLI/IPC integration test starts two independent temporary Cores and profile-local IPC servers, creates/exports and imports a pinned Invite, verifies import does not connect, explicitly accepts, imports the Accept, waits for authenticated transport plus online proof, checks structured status, and runs Ping.
- The same two-profile test exercises Candidate Update send over the already-authenticated path, pending receiver consent and explicit approval; then exercises an unpinned identity flow, verifies zero attempts before pinning, rejects a wrong Peer ID, accepts the exact responder identity, and cancels a separate pending session without closing the established connection.
- The focused command-contract test verifies all version-explicit v3 mappings and default token redaction. Tokens in this integration test are moved through task-owned files with exclusive creation; test stdout is redirected.

### Core regression and stage gates

- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/node -run 'TestInteractiveV3' -count=1` — passed, including the no-existing-path Candidate Update send regression. This stage adds no production Core behavior.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./...` — passed; the full `internal/node` package completed in 269.683 s. Go reused valid cached results for unchanged packages. After the final structured `session_outcome`/`acceptance_state` mapping was added, the full `cmd/pornaul` and `internal/tui` package tests were run again; no Core implementation changed afterward.
- Targeted Race Detector commands passed for the real two-profile Automation CLI/IPC workflow and command contract, the v3 TUI adapter regression, and all `TestInteractiveV3` Core tests. The CLI and TUI race targets were repeated after the structured status fields were added.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go vet -p 1 ./cmd/pornaul ./internal/tui ./internal/node` — passed. `git diff --check` passed at the final review.

At the original v0.5.17.5.3 integration checkpoint, no WAN test, SSH/VPS use, system-clock change, binary build, cross-compilation, physical Windows runtime, merge, push, tag, or release was performed. This TUI follow-up's build record is above.

### Remaining validation limits

- TUI behavior was verified with model-level Core fakes and the existing package suite, not a physical terminal session. Existing clipboard backend behavior was reused; no new clipboard backend was added.
- The CLI/IPC integration uses two local independent Cores and confirms authenticated QUIC/Control/Ping within the test environment. It is not WAN/NAT evidence.
- Active v3 session and replay state remains process-local; OS-clock independence for libp2p TLS/QUIC is not established. See [Known Issues](known-issues.md) KI-19 and KI-20 for the retained Core architecture questions.

The changes are a local feature-branch checkpoint for joint architecture acceptance only.
