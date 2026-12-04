# v0.5.17.1–v0.5.17.3 — Time Dependency Audit and Clock Resilience

Status: implemented and locally validated on `feature/v0.5.17-clock-resilience`. This is a development candidate, not a production release; no merge or push is included.

## Scope and method

The audit searched `internal/` Go source and test files for wall-clock reads, elapsed-time helpers, timers, Unix timestamps, persisted timestamps, and expiry fields. The search found 914 relevant matches across 80 files, including 362 direct time API calls in non-test Go source. Matches were reviewed by behavior rather than mechanically replaced. The installed versions are `go-libp2p v0.50.0` and `go-libp2p-kad-dht v0.43.0`; no dependency was added or updated.

| Category | Existing users | Time semantics and handling |
| --- | --- | --- |
| A — Local elapsed time | `internal/node/recovery.go`, `recovery_policy.go`, `relay.go`, `external_stun.go`, `stun_state.go`; `internal/control`, `internal/localapi`, `internal/stunservice`, `internal/chat`, `internal/coordination`; port-mapping retry and renewal workers; TUI animation and display; libp2p AutoNAT, AutoRelay, swarm dial backoff and DHT maintenance | In-memory `time.Now().Add(...)`, `time.Since`, `time.Until`, `time.NewTimer`, and `time.NewTicker` preserve/use Go's monotonic reading when both operands originate from `time.Now`. Keep these APIs and their existing bounds; do not convert them to Unix timestamps. `coordination.CandidateManager` already derives candidate expiry from local receipt time, not a peer timestamp. |
| B — Network freshness and local caches | Peer Registry (`LastSeen`, address observations, successful endpoints, routing hints, routes and revision tombstones); Advanced and Interactive Invite candidates; Control endpoint observations; AutoNAT and STUN observations; NAT profile records; Persistent Rendezvous; DHT/peerstore hints and DHT value-record receive time | Signed or received wall-clock values remain subject to their existing freshness checks. JSON and Unix encodings remove the monotonic component. Once persisted records pass the existing bounded validation on load, their local age/expiry is re-anchored to the current in-process monotonic base without extending the remaining TTL. Expired data is rejected; serialization remains wall-clock based and cannot preserve monotonic state across a restart. The installed Kademlia DHT v0.43.0 stamps value records with local RFC3339 `TimeReceived` and evaluates `maxRecordAge` with `time.Since` after persistence; that dependency-owned freshness rule still uses absolute wall time after deserialization and has no application-level clock injection here. |
| C — Absolute or cryptographic protocol constraints | Signed Advanced Invite v1/v2 and Interactive Invite v1/v2 `issued_at`/`expires_at` fields; libp2p TLS certificate validity | Keep the current absolute-time checks, signatures, replay/freshness checks, and wire formats. Do not infer validity from arrival time alone or relax checks. These constraints are not made independent of the system clock by the first three sub-stages. |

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

## Restart and suspend/resume limits

Monotonic readings are process-local and are not serialized. Local caches can preserve only a bounded wall-clock remainder across a restart; without a trusted absolute-time source, the application cannot determine how much real time elapsed while it was stopped. Existing protocol bounds and conservative stale-data handling remain in force. A forward/backward clock discontinuity relative to monotonic elapsed time is observable, but on some platforms a long suspend can produce a similar signal. The event intentionally reports the cause as unknown.

## Proposed remaining stages — no implementation authorized here

1. **v0.5.17.4 Peer-Assisted Time Estimation:** design only. Reuse authenticated Control streams, collect bounded RTT-bracketed observations from independent peers, and retain provenance/uncertainty. One peer, a median of untrusted peers, or a Sybil-controlled group must not establish UTC. Define trust, quorum, rate limits, privacy, and failure behavior before implementation. Do not add external time services by default.
2. **v0.5.17.5 Invite & Session Time Resilience:** design a versioned future option only if absolute expiry causes demonstrated false rejection. Preserve existing invite formats and checks. Consider nonce/challenge/session identifiers and bounded replay state, but local receipt alone is not freshness proof. Any new wire format or security model requires separate approval.
3. **v0.5.17.6 TLS & Genesis Clock Research:** first identify a reproducible TLS error and isolate certificate-generation versus verification time. Review public libp2p APIs and upstream options. Do not bypass X.509 validity, trust certificate-supplied time, or fork libp2p without separate agreement.
4. **v0.5.17.7 Integration:** only after the above designs are reviewed; validate startup, active connections, recovery, persistence/restart, and cross-platform behavior. Separate unit/integration evidence from WAN validation.

No trust policy, cryptographic model, protocol schema, or invite wire format is selected by this proposal.
