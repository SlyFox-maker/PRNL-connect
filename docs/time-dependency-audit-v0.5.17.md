# v0.5.17.1–v0.5.17.5 — Time Dependency Audit and Clock Resilience

Status: .1–.5 implemented locally on `feature/v0.5.17-clock-resilience`; awaiting architecture review. This is a development candidate, not a production release; no merge or push is included.

## Scope and method

The audit searched `internal/` Go source and test files for wall-clock reads, elapsed-time helpers, timers, Unix timestamps, persisted timestamps, and expiry fields. The search found 914 relevant matches across 80 files, including 362 direct time API calls in non-test Go source. Matches were reviewed by behavior rather than mechanically replaced. The installed versions are `go-libp2p v0.50.0` and `go-libp2p-kad-dht v0.43.0`; no dependency was added or updated.

| Category | Existing users | Time semantics and handling |
| --- | --- | --- |
| A — Local elapsed time | `internal/node/recovery.go`, `recovery_policy.go`, `relay.go`, `external_stun.go`, `stun_state.go`; `internal/control`, `internal/localapi`, `internal/stunservice`, `internal/chat`, `internal/coordination`; port-mapping retry and renewal workers; TUI animation and display; libp2p AutoNAT, AutoRelay, swarm dial backoff and DHT maintenance | In-memory `time.Now().Add(...)`, `time.Since`, `time.Until`, `time.NewTimer`, and `time.NewTicker` preserve/use Go's monotonic reading when both operands originate from `time.Now`. Keep these APIs and their existing bounds; do not convert them to Unix timestamps. `coordination.CandidateManager` already derives candidate expiry from local receipt time, not a peer timestamp. |
| B — Network freshness and local caches | Peer Registry (`LastSeen`, address observations, successful endpoints, routing hints, routes and revision tombstones); Advanced and Interactive Invite candidates; Control endpoint observations; AutoNAT and STUN observations; NAT profile records; Persistent Rendezvous; DHT/peerstore hints and DHT value-record receive time | Signed or received wall-clock values remain subject to their existing freshness checks. JSON and Unix encodings remove the monotonic component. Once persisted records pass the existing bounded validation on load, their local age/expiry is re-anchored to the current in-process monotonic base without extending the remaining TTL. Expired data is rejected; serialization remains wall-clock based and cannot preserve monotonic state across a restart. The installed Kademlia DHT v0.43.0 stamps value records with local RFC3339 `TimeReceived` and evaluates `maxRecordAge` with `time.Since` after persistence; that dependency-owned freshness rule still uses absolute wall time after deserialization and has no application-level clock injection here. |
| C — Absolute or cryptographic protocol constraints | Signed Advanced Invite v2 and Interactive Invite v1/v2 `issued_at`/`expires_at` fields; libp2p TLS certificate validity | Keep the current absolute-time checks, signatures, replay/freshness checks, and wire formats. Do not infer validity from arrival time alone or relax checks. v0.5.17.5 makes already-accepted local session and candidate deadlines monotonic but does not remove cross-peer absolute-time validation. |

Additional findings:

- Chat message/event timestamps are descriptive UTC values; they are not used as proof of identity or freshness. Chat stream deadlines remain local and bounded.
- Port-mapping lease duration and retry-after values are protocol durations. The manager schedules finite renewal/expiry from local `time.Now()` values. A gateway lease is not evidence of public reachability.
- `time.Now().UnixNano()` was used to manufacture the local Control route revision. A wall-clock rollback could make a later revision lower, and restart had no logical high-water mark. This path now uses a persisted, saturating logical sequence seeded from wall time only when that seed is larger. The existing wire field and validation are unchanged.
- libp2p AutoNAT, AutoRelay, swarm dial backoff, connection age, and address-cache deadlines use local timers and `time.Now`/`time.Since` in the installed source. The swarm package has internal clock abstractions, but they are not a public application-wide clock injection API.
- The installed QUIC transport also seeds a `math/rand` instance from `time.Now().UnixNano()` for Hole Punch packet payload generation. This is not used for TLS identity, Peer ID authentication, signatures, or key material. It is dependency-owned and unchanged here; do not equate this finding with a demonstrated cryptographic weakness.

## Clock abstraction and diagnostics

`internal/networkclock` separates `WallNow()` from `MonotonicElapsed()` and provides a deterministic manual source. A monitor compares their deltas and reports a discontinuity only when the difference exceeds two seconds. It records the signed wall/monotonic delta and cumulative count. Sampling runs in the already-existing reachability worker every ten seconds; no extra goroutine or external time query is added.

Without an authorized trusted time estimator, the reported state is `unknown`; offset, uncertainty, confidence, and successful synchronization are explicitly unknown. After a detected discontinuity, state becomes `uncertain`. The source is labelled local and unverified. This monitor diagnoses local clock behavior; it does not estimate UTC and does not alter network/authentication decisions. The Settings technical details show the wall reading, elapsed process time, unknown offset/uncertainty, source, jump count, and last jump. A bounded Events record explains that manual adjustment and suspend/resume cannot be distinguished reliably.

## Monotonic TTL behavior

Go `time.Time` values produced by `time.Now()` retain a monotonic component for in-process arithmetic. That component is omitted by JSON/text/Unix serialization and must not be treated as portable state. The new `networkclock.AnchorExpiry` helper first requires the existing absolute-time validation to succeed, then derives a bounded local deadline from receipt time. `AnchorPast` preserves an already-validated persisted age when reconstructing local in-process timestamps.

These helpers are used for imported Advanced Invite address hints, restored peer/address history, finite routing hints, routes, and route tombstones. Candidate coordination already uses local receipt plus a bounded TTL. Original signed timestamps remain untouched in the invite and Control Protocol formats. A process restart cannot recover elapsed monotonic time while it was stopped; persisted entries are revalidated against the current wall clock and existing maximum-age/future-skew limits before a new monotonic lifetime is established. No lifetime is extended beyond the existing protocol or local TTL bound.

The route revision high-water is an additive optional field in the existing per-profile `network-state.json` schema; older files without it continue to load. It is local metadata and is not part of Control State or the wire protocol.

## libp2p TLS and QUIC audit

The exact installed source at `github.com/libp2p/go-libp2p@v0.50.0/p2p/security/tls/crypto.go` verifies the self-signed peer certificate with `cert.Verify(x509.VerifyOptions{Roots: pool})`. It does not supply `VerifyOptions.CurrentTime`, so Go's X.509 verification uses the local system clock. Certificate generation sets `NotBefore` to approximately one hour before `time.Now()` and `NotAfter` approximately 100 years after it. QUIC uses the same TLS security transport; no independent QUIC time override was found. The inspected public transport construction path provides no application time-source option for this certificate verification/generation path.

Identity binding, libp2p certificate signature verification, Peer ID matching, and TLS verification remain enabled. No module-cache source was modified, no libp2p fork was created, and no certificate validity check was bypassed. The earlier `bad_certificate` observation remains unexplained; clock skew is not established as its cause. Real TLS behavior under a changed host clock was not tested.

## Tests and evidence limits

Unit tests use the injectable manual source to check normal progression and forward/backward jumps at ±5 minutes, ±1 hour, ±6 hours, ±24 hours, ±30 days, and ±1 year (365 days). Registry tests cover monotonic re-anchoring and route-revision continuity across wall rollback/reload. A node-level test checks that a discontinuity creates one sanitized local event; TUI tests check clock diagnostics and event visibility. Concurrent monitor sampling/snapshot access is covered by Race Detector. These are deterministic unit tests, not OS clock changes.

Validation completed:

- Targeted `go test -p 1 ./internal/networkclock ./internal/node ./internal/tui`: passed.
- Full `go test -p 1 ./...`: passed.
- `go test -race -p 1 ./internal/networkclock`: passed.
- `go vet -p 1 ./...`: passed.
- `git diff --check`: passed.
- Linux amd64 and Windows amd64 cross-builds with `CGO_ENABLED=0`, `-p 1`, and the existing persistent caches: passed. Windows output is PE32+, AMD64, Console subsystem, and has no imported DLL table. This is cross-build evidence only, not Windows runtime validation.

Portable outputs are ignored by Git and were built from the same application source tree as this checkpoint:

| Target | Artifact | Size | SHA-256 |
| --- | --- | ---: | --- |
| Linux amd64 | `dist/pornaul-v0.5.17-linux-amd64` | 42,827,371 bytes | `f6998cadb9689366c1078c1c3b4be232451dc20a4760cf32c046716fcd38c4c8` |
| Windows amd64 | `dist/pornaul-v0.5.17-windows-amd64.exe` | 43,094,016 bytes | `51b5027d01855c75d7be9c2cf2337d464276eeca1940e454c1b8ac47651a27fd` |

No system time was changed. There was no WAN test, no Pornaul VM/VPS2 use, and no real TLS/QUIC clock-skew validation. Passing fake-clock tests does not demonstrate that libp2p TLS/QUIC is independent of system time.

## v0.5.17.5 — Invite & Session Time Resilience

Implemented locally without a wire-format or dependency change. A signed offline Invite cannot safely become clock-independent from its local receipt timestamp or peer-relative consensus: neither establishes UTC nor proves freshness. Advanced Invite v2 remains a signed, bounded, offline hint; its issue/expiry and candidate checks remain strict. Interactive Invite v1/v2 and Candidate Update signatures, skew limits, session/transcript binding, candidate TTL, update sequence, and Peer ID checks are unchanged.

Once a signed Interactive session/candidate set has passed those existing checks, its local lifetime now uses an injectable monotonic elapsed deadline. The same applies to the Confirm one-use marker and terminal retention. Re-signing an unchanged endpoint/observation cannot extend its local candidate deadline. A legacy Interactive v1 responder insertion path initially missed deadline initialization; the Direct QUIC/TCP round-trip regression test exposed it and the insertion path now anchors both Invite and Accept candidates. TUI adds `invite interactive-v2`; Accept and v2 Accept import use existing Node APIs, retaining the normal two-exchange flow.

Stable error categories distinguish local clock uncertainty, future-issued values, expired Invite/session, stale candidates, and replay. If a validation failure follows a detected local jump, the diagnostic wraps both the clock warning and strict original rejection. No timestamp comparison, skew bound, candidate TTL, or signed field was relaxed or rewritten.

The active session/replay table remains process-local. A restart discards active session and Confirm-use state; a still-valid old token may be re-imported if the original absolute checks pass. Durable replay tombstones under an untrusted wall clock need a separately reviewed bounded storage design. See the [v0.5.17.5 stage report](invite-session-time-resilience-v0.5.17.5.md) for the format matrix, clock-offset test matrix, and proposed live challenge design. TLS/QUIC clock independence remains unresolved; the prior `bad_certificate` has no confirmed clock-related cause.

## Restart and suspend/resume limits

Monotonic readings are process-local and are not serialized. Local caches can preserve only a bounded wall-clock remainder across a restart; without a trusted absolute-time source, the application cannot determine how much real time elapsed while it was stopped. Existing protocol bounds and conservative stale-data handling remain in force. A forward/backward clock discontinuity relative to monotonic elapsed time is observable, but on some platforms a long suspend can produce a similar signal. The event intentionally reports the cause as unknown.

## v0.5.17.4 — Peer-Assisted Time Estimation

Implemented as a local-only development candidate. The exchange reuses authenticated libp2p Control streams under `/pornaul/control/1.0.0`; no new protocol ID, dependency, external time service, or Invite format is introduced. The requester initiates observations only for connected peers whose authenticated Control State advertises `peer-time-observation-v1`. Existing direct and Circuit Relay connections are eligible. The stream uses `WithNoDial`, so this feature never establishes a connection by itself. A legacy peer that does not advertise the capability is not sent these message types.

Request:

```json
{"type":"time_observe","peer_id":"<authenticated requester Peer ID>","request_id":"<16 random bytes as 32 lowercase hexadecimal characters>","clock_request":{"schema_version":1,"wall_sent_at":"<RFC3339Nano>","network_generation":7}}
```

Response:

```json
{"type":"time_observation","peer_id":"<authenticated responder Peer ID>","request_id":"<same request ID>","clock_observation":{"schema_version":1,"requester_peer_id":"<requester Peer ID>","responder_peer_id":"<responder Peer ID>","wall_sent_at":"<echoed RFC3339Nano>","responder_received_at":"<RFC3339Nano>","responder_sent_at":"<RFC3339Nano>","responder_processing_ns":1200000,"request_network_generation":7,"responder_generation_start":12,"responder_generation_end":12}}
```

The responder's processing interval is measured from its process-local monotonic source. The requester records local send and receive wall values, monotonic elapsed values, clock epoch, and network generation locally; monotonic values are never sent. Both parties match the request ID and claimed Peer IDs to the pending request and authenticated stream. The requester's generation must still match at receipt, and the responder's start/end generations must match. Remote wall processing duration must agree with the reported monotonic interval within the two-second discontinuity tolerance. Unsupported/malformed requests receive only bounded fixed error reasons (`busy`, `rate-limited`, `network-changed`, `clock-unstable`, `unsupported`).

The extension inherits the 16 KiB message limit, five-second stream deadline, authenticated identity validation, and generic limit of 32 requests per sender per ten seconds. It additionally uses at most two in-flight Control observations, one request per peer per 60 seconds, at most eight outgoing and eight served requests per rolling minute, a 256-peer rate/replay-state cap, and up to four recent request IDs per peer retained for one minute. The node has one cancellable worker with a 32-item queue and bounded attempt state. Observation storage is ephemeral: one latest sample per Peer ID, at most 32 peers, a ten-minute monotonic TTL. No observation is gossiped or persisted.

The capability is an optional extension marker, not a trust assertion. Older implementations remain usable: they omit the capability and are not queried. No existing state or endpoint-observation JSON changes; the new message types are explicitly documented here and in `docs/control-protocol.md`. The existing `State` and signed Invite schemas are unchanged.

For local wall times `t1` (request send), `t2` (responder receive), `t3` (responder send), `t4` (requester receive), the diagnostic peer-relative offset is `θ = ((t2 − t1) + (t3 − t4)) / 2`, positive when the responder clock appears ahead of the requester. The measured local RTT is monotonic `t4 − t1`; estimated path RTT is local RTT minus responder monotonic processing time. Measurement uncertainty is at least half that path RTT plus timestamp tolerance, reflecting possible path asymmetry. Samples are rejected for RTT above four seconds, uncertainty above two seconds, offset beyond 365 days, inconsistent wall/monotonic intervals, clock epoch or network-generation changes, replay, or invalid timestamp order. Aggregation uses an uncertainty-weighted median and bounded outlier filtering. Three matching Peer IDs may be labeled `peer-consensus`, but this means agreement among authenticated identities only: Sybil independence and absolute correctness cannot be established. Coordinated false sources remain untrusted and can never produce `anchored` or verified UTC. No estimate changes system time or affects TLS, Invite/session expiry, authorization, dialing, Discovery, Recovery, or candidate ranking. Settings details show peer-relative offset, uncertainty, provenance, sample/conflict counts and last observation; the Overview remains unchanged.

The Control schema is additive: optional capability plus `time_observe`, `time_observation`, and bounded `time_observation_error` JSON message types. Existing `State`, endpoint observation, and Invite message schemas are unchanged. See [Control Protocol](control-protocol.md) for examples and limits.

### v0.5.17.4 validation

- `GOMAXPROCS=1 GOMEMLIMIT=512MiB go test -p 1 -count=1 ./...` passed. `internal/node` completed in 266.409 seconds.
- Targeted tests passed for offsets in both directions at 5 minutes, 1 hour, 6 hours, 24 hours, and 30 days; asymmetric delay and uncertainty; invalid/high-RTT/jumped clocks; generation changes; bounded aggregation/replay/storage; authenticated Control request correlation; and worker cancellation.
- A three-node local Circuit Relay test confirmed peer observations over the existing relay-only connection while the peer remained `Limited`, with one source shown as collecting and UTC unanchored. It did not create a Direct connection.
- `GOMAXPROCS=1 GOMEMLIMIT=512MiB go test -race -p 1 ./internal/networkclock ./internal/control` passed. Focused node Race Detector checks passed for automatic exchange/shutdown, relay-only exchange, and clock discontinuity events.
- `GOMAXPROCS=1 GOMEMLIMIT=512MiB go vet -p 1 ./...` and `git diff --check` passed. No dependencies changed. A separate binary/cross-build was not needed for this stage; the full Go suite compiled the changed packages.
- The first broader run exposed test-only partial Node fixtures without a Reachability Manager and without an initialized clock. Generation lookup and clock diagnostic emission now tolerate these absent optional fields; the full suite passed after the correction.

All network tests here are local integration tests. They do not validate WAN/NAT behavior, trusted time, the impact of system clock skew on TLS/QUIC, or independent identity ownership.

## Remaining stages — separate review required

1. **v0.5.17.6 TLS & Genesis Clock Research:** first identify a reproducible TLS error and isolate certificate-generation versus verification time. Review public libp2p APIs and upstream options. Do not bypass X.509 validity, trust certificate-supplied time, or fork libp2p without separate agreement.
2. **v0.5.17.7 Integration:** only after the remaining time/security design questions are reviewed; validate startup, active sessions, restart, Recovery, and cross-platform behavior. Keep deterministic tests, runtime clock changes, and WAN evidence separate.
3. **v0.5.17.8:** scope is not defined in this checkpoint and requires a separate task.

The clock-independent Interactive Invite v3 Core was implemented locally in v0.5.17.5.2 under `/pornaul/interactive-invite/3.0.0`; it does not change v1/v2 or Advanced Invite. This protocol-specific result does not alter or resolve TLS/QUIC dependence on OS time. See [the v3 Core contract](interactive-invite-v3-core-v0.5.17.5.2.md). UI/Automation CLI/IPC integration remains a separately reviewed v0.5.17.5.3 proposal.
