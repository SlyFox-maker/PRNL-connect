# Interactive Invite v3 Core — v0.5.17.5.2

Status: Core contract and implementation checkpoint for v0.5.17.5.2. The v0.5.17.5.3 follow-up exposes these APIs through the TUI and profile-local Automation CLI/IPC; see [the integration contract](interactive-invite-v3-integration-v0.5.17.5.3.md). This is not a public release and does not make TLS or QUIC independent of the operating-system clock.

## 1. Scope and compatibility

The implementation adds a separate clock-independent *Interactive Invite authorization protocol* to `internal/invite` and `internal/node`. It reuses the existing libp2p Host, identity, candidate collector, shared dial semaphore, session table, cancellation, Recovery coordination, and snapshots/events. It does not create a second Connectivity Manager.

Interactive Invite v1/v2, Advanced Invite v1/v2, Candidate Update v2, Control Protocol, Recovery policy, Chat, and profile IPC schemas remain unchanged. Legacy absolute-time, skew, expiry, signature, and Peer ID checks remain strict. There is no automatic fallback from a v3 validation error to a legacy format. No dependency was added.

v3 does not alter ordinary libp2p authorization. A cryptographically authenticated libp2p connection may already trigger the existing connection notifications, Control synchronization, discovery/DHT, Neighbor Registry, Recovery, routes, and Chat before v3 proof completes. A v3 proof is a session-specific confirmation only; it is not a global gate for existing Control Plane or application behavior and does not authorize future Data Plane traffic.

## 2. Wire messages and portable format

Online protocol ID: `/pornaul/interactive-invite/3.0.0`.

Portable messages use `prnlconnect://session/v3/<kind>/<raw-base64url-json>`, where `<kind>` is exactly `invite`, `accept`, or `candidate-update`. Proof messages are length-prefixed JSON frames on the v3 stream; they are not portable tokens.

| Message | Required fields |
| --- | --- |
| `invite-v3` | `schema`, `type`, `protocol`, `session_id`, `initiator_peer_id`, optional `expected_responder_peer_id`, `initiator_challenge`, `state`, `public_key`, `signature` |
| `accept-v3` | `schema`, `type`, `protocol`, `session_id`, `invite_sha256`, `initiator_peer_id`, `responder_peer_id`, both challenges, `consented_candidate_set_sha256`, `state`, `consent`, `public_key`, `signature` |
| `candidate-update-v3` | `schema`, `type`, `protocol`, `session_id`, `transcript_sha256`, sender and recipient Peer IDs, sender-specific `sequence`, `state`, `public_key`, `signature` |
| `session-proof-request-v3` | `schema`, `type`, `protocol`, `session_id`, `transcript_sha256`, both participant Peer IDs and challenges, `requester_peer_id`, `recipient_peer_id`, `proof_nonce`, `public_key`, `signature` |
| `session-proof-response-v3` | `schema`, `type`, `protocol`, `session_id`, `transcript_sha256`, both participant Peer IDs and challenges, requester and proof-responder Peer IDs, echoed `proof_nonce`, `public_key`, `signature` |

The nested signed candidate `state` fields are `peer_id`, `network_id`, `app_version`, sorted arrays `roles`, `protocols`, `transports`, `capabilities`, `proxy_protocols`, unsigned `revision`, `network_generation`, sorted `candidates`, and optional `diagnostic_local`. Each candidate has `observation_id`, `multiaddr`, `transport`, `family`, `source`, `claim`, `network_generation`, and `socket_generation`.

No v3 wire field contains a wall-clock timestamp, peer-clock timestamp, expiry timestamp, or serialized monotonic time. The `revision` and generations are signed metadata, not proof of freshness or reachability. `session_id` is a 128-bit CSPRNG value; observation IDs are 128-bit values represented as lowercase hex (the current issuer derives them from a process-local keyed HMAC, as described in the KI-19 follow-up below). Each challenge and proof nonce is a 256-bit CSPRNG value, represented as lowercase hex.

### Canonical bytes and signatures

This implementation's canonical JSON is **the exact output of Go `encoding/json.Marshal` on the concrete v3 struct or its private payload struct in declared field order**. The schema contains no maps. Lists are validated as sorted and unique; candidate arrays sort by `observation_id`; `omitempty` fields follow Go's struct tags; byte slices use Go JSON base64 encoding. This is a Go-specific serialization contract, not RFC 8785. Cross-language canonicalization has not been tested or claimed.

For each signature, the signed bytes are:

```text
UTF8(domain string, including the final NUL byte) || json.Marshal(message-specific payload struct)
```

The payload struct contains every signed envelope field except `signature`. The exact domain strings are:

```text
PRNL CONNECT Interactive Invite v3\x00
PRNL CONNECT Interactive Accept v3\x00
PRNL CONNECT Interactive Candidate Update v3\x00
PRNL CONNECT Interactive Session Proof Request v3\x00
PRNL CONNECT Interactive Session Proof Response v3\x00
```

The libp2p public key is checked by deriving its Peer ID and comparing it to the declared signer. No private key or credential is transmitted.

`InviteDigest` is lowercase SHA-256 hex of `json.Marshal` over the complete signed Invite envelope. `ConsentedCandidates` is SHA-256 hex of `json.Marshal` over the Invite's exact candidate array. The transcript is lowercase SHA-256 hex over:

```text
UTF8("PRNL CONNECT Interactive Invite v3 transcript\x00")
|| uint32-big-endian(len(canonical signed Invite envelope))
|| canonical signed Invite envelope
|| uint32-big-endian(len(canonical signed Accept envelope))
|| canonical signed Accept envelope
```

Candidate Update signs this transcript digest, session, sender/recipient, sequence, and the replacement state. Proof Request and Response bind that same digest, both challenges, participants, and the one-use nonce.

### Parser limits and strictness

- Complete portable URI: 32 KiB maximum.
- Decoded portable JSON envelope: 24 KiB maximum.
- Proof JSON payload: 4 KiB maximum; stream framing adds a 4-byte big-endian length.
- Candidate address: 1,024 bytes maximum; 16 candidates maximum per state.
- State lists: 32 entries maximum, each at most 128 bytes, sorted and unique.
- Unknown fields are rejected, exactly one JSON value is accepted, and decoded JSON must byte-match a re-marshal of the typed struct. This also rejects duplicate keys, extra whitespace, alternate field order, trailing data, noncanonical encodings, and numeric overflow.
- URI base64url must be unpadded and canonical. The stream dispatcher accepts only proof requests and Candidate Updates for this version; unknown or malformed messages are reset and recorded as bounded local rejection events without logging message payloads.

### Golden vectors

`TestInteractiveV3GoldenTranscript` uses fixed test identities and deterministic transcript inputs. It asserts these SHA-256 values:

| Value | SHA-256 |
| --- | --- |
| Signed Invite JSON | `647038dab0f164a37e808fc8011423b684113661df7998d6177ee785f1fb6e7a` |
| Signed Accept JSON | `5eef3a554d50fc51156da0ce61074384ca68bafd64b01402619c21b4d0486a24` |
| Transcript digest | `fc2d815e7217bcdff0f7bce9f5e6e61fdb814ba663bd9420a0fb6d320e29295f` |
| Signed Candidate Update JSON | `297153e83acc1d1a19c2f9a9f5bae5bf1026ea4fca66c3911ac262cf47ca3f55` |
| Signed Proof Request JSON | `4a0abf3279cde9049301173e5ea901316d4565e2b58fd45476e51e081c8bf5f7` |
| Signed Proof Response JSON | `86ec628f8c1d2bde206faf40291d58df5abc8383ae119f810498e3a981c4939d` |

These are Go implementation vectors only; no inter-language vector or RFC 8785 claim is made.

## 3. Candidate validation and freshness

Candidate collection reuses the existing Advanced Invite collector. V3 keeps address policy and provenance checks: public literal direct endpoints are required outside explicit relay-diagnostic loopback tests; Relay candidates must have the supported public Relay v2 shape and remain unverified hints. Every multiaddress must identify exactly the state owner's Peer ID. Identify, peer-assisted, STUN, mapping, historical, and AutoNAT labels retain their existing claim semantics; a signed claim is not proof that another participant can reach it.

Each source observation is mapped to a process-local random observation ID. The mapping is stable for the same original candidate record; the diagnostic listener's ID is stable across diagnostic refreshes. The bounded per-process map retains up to 256 distinct observation fingerprints and fails closed at capacity instead of evicting an ID and later making unchanged data look newly observed. This is a deliberate bounded-liveness limit.

The owner's candidate expiry is converted to a local monotonic deadline from the existing collector data and is capped by the local session expiry. A network-generation change invalidates the local snapshot and cancels active v3 checks; a new update and new local consent are needed. This is covered by `TestInteractiveV3NetworkGenerationInvalidatesLocalCandidateSnapshot`. Socket generation is carried and signed with the candidate, but is sender-local metadata, not a cross-process comparable counter. The current libp2p QUIC shared UDP socket is created as part of the Host and is not independently recreated in-place by PRNL; closing/restarting the Host drops all ephemeral v3 sessions. The existing Network Monitor reports interface/route changes and conservative long-pause changes. There is no separate event for an unexpected low-level socket replacement while the same Host and network generation remain active; current code has no such replacement path. If that lifecycle is introduced, it must bump the network generation or invalidate affected sessions before reusing candidates.

The receiver does not know the remote observation's real age. It starts a local two-minute retention period on first receipt, keyed by `observation_id`. Repeated receipt of an identical ID does not renew that period. Reusing an ID for different candidate bytes or provenance is rejected atomically; failed multi-state validation does not partially mutate sequence, consent, or retention state. `revision` is preserved in the signed state, while the strictly increasing per-sender Candidate Update sequence orders v3 updates.

Receiving a Candidate Update over an authenticated existing connection is automatic, but the new snapshot becomes `candidate update awaiting local consent`. No newly introduced candidate is dialed until the local Core API explicitly approves it. The update can also be exported for out-of-band transfer. The existing connection is used with no-dial behavior and allows an existing limited Relay circuit; a successful stream write is not an acknowledgement that the peer received the update.

## 4. Local session lifecycle and resource bounds

All authorization deadlines use the existing process-local monotonic clock. Wall time is used only for display fields in local snapshots; those fields are not serialized in v3.

| Bound | Implemented value |
| --- | --- |
| Local session lifetime | 90 minutes, anchored independently by each endpoint |
| Manual Accept / identity confirmation / candidate approval | 20 minutes per local action |
| Connectivity-check window | 60 seconds per active check run |
| One dial timeout | Existing 7-second `interactiveDialTimeout` |
| Session-wide dial budget | At most 6 `Host.Connect` calls per session across candidate updates; the value reuses the existing `interactiveDialRounds` limit |
| Shared dial concurrency | Existing per-Node semaphore, capacity 2 |
| Active sessions | Existing shared table: 32 total and 4 per peer across legacy and v3 formats |
| Terminal record retention | Existing five-minute local retention; active Session ID replay mark expires with the 90-minute local session deadline |
| Candidate state | 16 candidates per message; 64 distinct observations retained per session |
| Candidate updates | 16 total locally received/created per session |
| Proof | 10-second stream deadline; at most 4 proof requests per session; at most one new request per peer per second; peer tracking bounded to 256 recent entries |
| Incoming v3 stream handlers | At most 2 concurrently admitted by this handler |
| Per-process candidate observation ID map | 256 distinct fingerprints; fail closed rather than evict |

There is one checks worker per session. Re-import, Accept, revision change, proof, failed dial, and candidate update do not extend the 90-minute session deadline. Cancellation uses the existing `CancelInteractiveSession`; node shutdown cancels worker contexts and the existing Node worker wait group. An exhausted dial budget enters the finite `connectivity budget exhausted` state. A local network-generation change enters `waiting for fresh local candidates` rather than automatically reusing the old snapshot.

## 5. State machine and identity policy

### Responder

1. `ImportInteractiveInviteV3` validates URI, signature, key/Peer ID binding, Network ID, state, and address policy. It creates `pending explicit accept`; it does not dial, refresh candidates, request External STUN, reserve a Relay, or start a Recovery worker.
2. The explicit `AcceptInteractiveInviteV3` action collects a bounded local candidate snapshot, signs consent over the exact Invite and candidate set, stores the transcript, and starts the bounded candidate checks.
3. Once an authenticated transport exists, the responder reports `authenticated transport · awaiting initiator proof` and waits for a request. It does not send a second proof request.
4. A valid initiator request is checked against the active session, exact transcript, both challenges, remote Peer ID, public key, nonce, and local monotonic deadline. The responder signs the response and reports `proof response sent · peer receipt unknown`. It cannot infer that its response was received.

### Initiator

1. `CreateInteractiveInviteV3` snapshots and signs a fresh Invite; its local 20-minute Accept-action deadline and 90-minute session deadline start locally.
2. If the Invite pins an expected responder, only its matching Accept is accepted and bounded checks start automatically. For an unpinned Invite, the first valid Accept is retained, but no checks start until the local caller explicitly confirms that exact Peer ID through `ConfirmInteractiveInviteV3Responder`. A competing identity cannot replace it. This is a local Core decision, not an extra required out-of-band message.
3. After an authenticated transport is available, only the Invite initiator sends `session-proof-request-v3` over an existing connection, using no-dial behavior; an already authenticated Relay circuit is allowed. It verifies the signed response and echoed nonce. Only this endpoint reports `session authenticated` after a valid response.

The state distinguishes pending Accept, candidate collection, bounded checks, authenticated transport, pending proof, sent response with unknown receipt, authenticated session, waiting for fresh candidates, unreachable/proof failure, cancellation, and expiry. Transport authentication alone does not set `session authenticated`.

## 6. Replay, restart, and time limits

The accepted design is **ephemeral active sessions (option A)**. It intentionally has no persistent replay registry, digest ring, tombstones, or restoration of active state. Session IDs, challenges, nonce caches, candidate approvals, deadlines, and replay marks live only in process memory. Same-process Session ID reuse is rejected while its local 90-minute mark remains, including after a terminal view is pruned. Exact duplicate active Invite/Accept handling is idempotent; conflicting transcript reuse is rejected. Proof retries with the same nonce and exact signed request return the cached response while the session is active; a different request under the same nonce is rejected. No new dial or authorization is created by that idempotent response.

After process restart, active challenges and replay marks are gone. An unseen or old offline Invite can pass signature validation at a first-time receiver; it is not treated as proof of freshness. Explicitly accepting it may cause only the bounded local checks, and it cannot finish unless the issuer still has matching active state and answers the transcript-bound online proof. An old Accept/proof cannot complete a new or restored initiator session. This is not eternal replay prevention; restarting can reset a receiver's bounded per-process work. This residual limitation is accepted for this stage rather than storing durable identifiers or user history.

No test changes the host's system clock. A manual clock test jumps wall time forward ten years and backward twenty years while checking that local 20-minute and 90-minute monotonic deadlines are unchanged. This validates local authorization timing only. It does not prove that libp2p TLS certificate validation or QUIC works with an incorrect OS clock.

Suspend/resume accounting depends on the OS monotonic source. Existing network-generation invalidation cancels stale address checks when the Network Monitor reports a change; no dedicated cross-platform suspend detector was added. Linux/Windows suspend semantics and actual OS clock jumps remain untested. If suspend leaves the monotonic clock paused and no network generation changes, an active local deadline may not account for suspended time; do not claim otherwise.

## 7. Existing Core boundary and residual limitations

- A v3 import itself has no dial side effect. Explicit Accept does.
- The proof handler never creates a Host, dials, starts Recovery, restores a missing session, or extends a deadline.
- A proof only demonstrates that the transcript-bound peer was live on the authenticated path used for that request. It does not prove other candidates, future reachability, public endpoint status, or trusted time.
- Existing Control/DHT/Registry/Recovery/Chat behavior is not blocked until proof. v3 is not application-wide authorization.
- At the v0.5.17.5.2 checkpoint, no TUI, Automation CLI, or IPC command was wired to these APIs. The v0.5.17.5.3 follow-up now provides adapters; see [the integration report](interactive-invite-v3-integration-v0.5.17.5.3.md).
- Candidate Update receipt is automatic only over an already-authenticated connection; offline transfer still needs the separate user action, and new candidates require local approval.
- Peer-relative clock observation remains untrusted diagnostic data. No NTP, UTC service, clock change, TLS bypass, external provider, WAN experiment, or Windows runtime test was performed.
- Go `encoding/json` canonicalization has not been proven interoperable with another implementation or language.

## 8. Differences from v0.5.17.5.1 research

- The implementation follows the user's selected ephemeral-session option A, not the research document's recommendation for optional persistent digests. No persistent replay state was added.
- Only the Invite initiator starts the proof exchange. A symmetric double request caused both peers to race their terminal state and reset a valid proof stream. The responder verifies the initiator's signed request and returns one signed response; it does not claim receipt. This keeps completion intentionally asymmetric.
- Observation-ID storage is bounded to 256 process-local fingerprints and fails closed at capacity instead of evicting an old mapping and potentially assigning a fresh ID to unchanged data.
- The aggregate v3 dial budget is exactly six `Host.Connect` calls per session, reusing the existing limit, rather than a per-candidate-revision budget.
- This section records the v0.5.17.5.2 boundary. The proposed TUI/Automation CLI/IPC workflows were implemented in v0.5.17.5.3 without changing this Core protocol or its validation; see the follow-up report.

## 9. Verification record

Commands and results for this checkpoint:

- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/invite ./internal/node -run 'TestInteractiveV3' -count=1` — PASS, including canonical/golden vectors, clock jumps, replay, Direct TCP, Direct QUIC proof over an existing connection, Relay proof and Candidate Update, cancellation/restart, explicit identity confirmation, and bounded observation IDs.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -race -p 1 ./internal/invite ./internal/node -run 'TestInteractiveV3' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 -count=1 -timeout 600s ./...` — PASS on the final implementation and test sources; `internal/node` completed in 272.621 s.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go vet -p 1 ./...` — PASS.
- `git diff --check` is recorded for the final committed checkpoint. These are local tests, not WAN validation.

### Coverage boundaries

- `TestInteractiveV3ExchangeIgnoresLargePeerWallClockOffsets` uses independent application `ClockSource` values, changes them by tens of years between Invite, Accept, proof, and Candidate Update, and confirms the existing authenticated Direct connection still completes v3. `TestInteractiveV3SessionAndActionDeadlinesIgnoreWallClockJumps` checks forward/backward jumps against the 20/90-minute local monotonic deadlines. The test suite does not enumerate every requested offset as a separate case because v3 validators contain no peer-clock input; it also does not change the operating-system clock.
- Protocol tests cover deterministic signed-message vectors, canonical JSON rejection (including duplicate keys/unknown/trailing or noncanonical data), domain/identity/transcript binding, cross-network binding, update sequencing, and replayed proof nonce behavior. Node tests cover Invite-import no-dial, explicit Accept, unpinned identity confirmation, same-process Invite replay, restart state loss, duplicate Accept import, cached idempotent proof response, observation-ID exhaustion, nonrenewal/conflict rejection for repeated candidate IDs, and network-generation invalidation.
- Connectivity tests cover Direct TCP dialing, proof over a previously established Direct QUIC connection, and proof plus Candidate Update over a Relay circuit. The Direct QUIC fixture intentionally starts with an existing transport; this is not evidence that a fresh QUIC candidate dial works under arbitrary NAT conditions.
- Not directly stress-tested here: mass session/proof-handler flooding, maximum handler saturation with slow streams, every malformed length boundary, exhausting all six dial attempts, active proof cancellation at every I/O point, low-level socket replacement within a live Host, Linux/Windows suspend behavior, Windows runtime, real TLS under an incorrect OS clock, WAN/NAT/CGNAT, or cross-language JSON compatibility. The implementation's stated bounds and failure behavior are documented, but these scenarios remain explicit follow-up validation.

The local integration suite does not change system time and is not evidence of OS clock independence for TLS/QUIC, WAN/NAT behavior, Windows runtime, cross-language canonicalization, or persistence across restart.

## KI-19 observation identity follow-up (current remediation branch)

The process-local fingerprint map and its 256-entry fail-closed threshold described above are historical v0.5.17.5.2 behavior. The current KI-19 remediation replaces that map with a fixed-size process-keyed, domain-separated HMAC identity; per-session receiver retention, monotonic candidate deadlines, conflicting-payload rejection, and ephemeral restart semantics are unchanged. The detailed decision, source canonicalization, tests, and limitations are recorded in [KI-19 remediation](audit/remediation-ki-19-observation-identity.md). This follow-up does not change the v3 wire schema or claim remote observation age.

## 10. v0.5.17.5.3 interface follow-up

The version-explicit TUI and profile-local Automation CLI/IPC adapters now call only these Core APIs for Invite create/import, explicit Accept, unknown responder identity confirmation, Candidate Update create/import/send/approve, status, and cancellation. Full tokens use the existing bounded file/stdin and clipboard/file workflows; ordinary output and Events redact token contents. The interfaces distinguish local session time, unknown remote candidate age, authenticated Direct/Relay transport, proof progress, and responder-side unknown receipt. v1/v2 defaults and parsers remain unchanged. Exact commands, IPC operations, tests, and limitations are recorded in the [v0.5.17.5.3 integration report](interactive-invite-v3-integration-v0.5.17.5.3.md).
