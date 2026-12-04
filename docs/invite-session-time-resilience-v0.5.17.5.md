# v0.5.17.5 — Invite & Session Time Resilience

Status: implemented locally on `feature/v0.5.17-clock-resilience`; awaiting architecture review. No merge, push, tag, or release is included.

## Audit findings

The signed invite/session formats contain absolute Unix timestamps. Their signatures establish who signed the claims and bind the transcript; they do not establish that an offline message is fresh. The existing validators also enforce bounded lifetimes, issue-time skew, candidate age, Peer ID binding, address policy, and session/update correlation. Peer-relative observations have no trusted UTC anchor and cannot safely replace those checks.

The audit also found that in-memory Interactive Session expiry, replay retention, and active candidate freshness were compared against wall time after import. A local clock jump could therefore shorten or lengthen an already-accepted local interval. The legacy Interactive Invite responder also inserted its session entry directly and did not establish local candidate deadlines; this surfaced as a regression while converting the active paths to monotonic time.

## Implemented changes

- Keep all existing signed fields, canonical encodings, signatures, issue/expiry checks, clock-skew limits, candidate TTL limits, session IDs, transcript binding, sequence checks, and protocol versions unchanged.
- Add typed errors for clock uncertainty, a signed message issued in the future, expired Invite/session, stale candidate, and replay. User-facing error text remains explicit. If a validation failure coincides with a locally detected wall-clock discontinuity, the error preserves both `ErrClockUncertain` and the original strict validation category.
- Anchor each accepted local Interactive Session expiry and signed candidate expiry to the local monotonic elapsed source. The original signed timestamps remain unchanged. The local session deadline is capped at the format's existing maximum lifetime (10 minutes for v1, 90 minutes for v2), even when an allowed clock skew leaves a longer apparent interval. Candidate keys include peer, endpoint, and observation time but exclude signed expiry; re-signing the same observation cannot renew its local deadline. Candidate deadlines are capped by the local session deadline, and local candidate deadline storage is bounded to 64 entries per session.
- Use monotonic elapsed time for the one-use Confirm marker and terminal-session retention. Interactive v2 also records the local and remote candidate sequence pair that already started checks: retrying the same Accept or same sequence is rejected, while a newly signed higher-sequence Candidate Update can authorize the next bounded attempt. Restored or imported protocol data still passes the original absolute-time checks before a local monotonic deadline is established.
- Initialize deadlines on all legacy and v2 session insertion paths. A regression in the legacy responder's direct insertion path was found by the round-trip integration test and fixed.
- Add the TUI `invite interactive-v2` command and route v2 Invite/Accept imports through the existing Node APIs. The normal workflow is Invite → Accept → `session connect`; a candidate update is an additional out-of-band exchange only when candidates need refreshing. Existing v1 commands remain available. No parser, signature implementation, or connection logic was copied into the TUI.

No wire format, dependency, TLS setting, system clock, Control Protocol schema, or external service was changed.

## Invite compatibility and time behavior

| Input / flow | Format and current bound | Validation at import | Local active lifetime / replay behavior |
| --- | --- | --- | --- |
| Connect URI v1 (`prnlconnect://invite/v1`) | Address hints; no signed envelope or protocol expiry | Address syntax/policy and expected Peer ID are checked; actual identity is authenticated by libp2p after dialing. It is not a signed offline freshness proof. | No Interactive Session is created. |
| Advanced Invite v2 (`prnlconnect://invite/v2`) | Signed envelope, 10-minute maximum lifetime, 2-minute issue skew; candidate observations have their existing maximum age | Signature, key-to-Peer-ID binding, absolute issue/expiry, candidate bounds and address policy remain strict. An unexpired envelope may still contain candidates that are no longer usable. | Imported addresses are local, unverified hints with bounded local expiry; an offline signature alone does not prove freshness or reachability. |
| Interactive Invite v1 | Signed Invite/Accept/Confirm transcript; 10-minute session maximum and 2-minute issue skew | Every imported signed message still uses absolute issue/expiry and candidate-time checks. The normal manual flow has three messages. | Accepted session and candidate TTL use local monotonic deadlines. Confirm start is one-use within the running process. Identical repeated Invite/Accept handling remains idempotent where the existing API returns the already-created response. |
| Interactive Invite v2 | Signed Invite/Accept; up to 90-minute session, 20-minute manual-action deadline, 60-second connectivity-check window | Absolute signed timestamps, candidate freshness, explicit consent, session/transcript binding, and candidate-update sequence are unchanged. Normal flow has two manual exchanges. | Accepted session and candidate TTL use local monotonic deadlines. The same local/remote candidate sequence pair starts checks once; a higher signed update sequence can start a new bounded attempt. Candidate Update has its existing maximum lifetime and cannot extend the session or renew the same observation. |
| Interactive Candidate Update v2 | Separate signed, sequenced update bound to the original Invite and Accept | Absolute update issue/expiry, recipient, session, transcript, sequence, candidate policy, and existing lifetime limits remain strict. | On acceptance, its candidate deadlines are anchored locally and cannot be extended by re-signing identical observations. |
| Restart | Active Invite/session entries are not persisted | A token re-import after restart is checked against the local wall clock and its original signed limits. | Active monotonic deadlines and in-memory replay markers do not survive process restart. See the open limitation below. |

## Freshness, replay, and local clock jumps

Absolute checks are still required before accepting an offline Invite or a signed update. A local monotonic deadline only governs an operation after that data passes the existing validation. This avoids letting a forward or backward wall-clock jump extend an already-accepted local session or candidate set, without pretending that monotonic time can validate an offline token.

Replay prevention remains bounded and process-local: unique session IDs, signature/transcript binding, same-session conflict detection, v2 strictly increasing update sequence, the Confirm one-use marker, and bounded session retention. The application does not persist Interactive session tokens. Consequently, after restart a still-valid signed token can be imported again if it passes the existing absolute-time checks. Solving durable replay protection under an untrusted wall clock needs a separately reviewed bounded persistent tombstone design and lifecycle; this stage does not claim cross-restart replay prevention.

`PeerConsensus` remains explicitly untrusted as UTC. It is not used to change a token's issue time, expiry, candidate age, local deadline, TLS behavior, or authorization. If a wall-clock discontinuity is detected during a temporal validation failure, diagnostics report both the clock uncertainty and the strict original rejection reason. No validation is relaxed.

## Verification

Deterministic tests cover signed-time offsets in both directions at 5 minutes, 1 hour, 6 hours, 24 hours, 30 days, and 365 days for Advanced Invite v2, Interactive Invite v1/v2, and Candidate Update v2. Future-dated values outside the existing skew are rejected; values remain accepted only within their existing lifetime; expired values stay rejected.

Manual-source tests cover local Interactive Session expiry through forward and backward wall jumps at those offsets, the per-version local maximum lifetime, candidate expiry through a one-year backward wall jump, prevention of TTL extension by re-signing the same observation, and a detected jump that adds `ErrClockUncertain` while retaining `ErrInviteExpired`. Node regressions cover the v1 direct-insertion path, two-message v2 connection, reused session ID with a different signed Invite, Confirm replay, repeated v2 Accept after a check started, and Candidate Update replay. TUI tests cover the Interactive v2 two-exchange workflow and import command routing.

Completed local checks, using the existing persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=384MiB`, and `-p 1`:

- Targeted Invite/Node/TUI regressions passed with `go test -p 1 ./internal/invite ./internal/node ./internal/tui -run 'Test(AdvancedInvite|InteractiveInvite|InviteTime|InteractiveSession|Candidate|Clock|Import|Clipboard|TUI)'`. The added specific error-category test passed separately with `go test -p 1 ./internal/invite -run 'Test(InviteVersionsKeepAbsoluteExpiryChecksAcrossClockOffsets|TimeFailureCategoriesRemainSpecific)$'`.
- Targeted Race Detector passed for Invite offset/category checks, monotonic session/candidate deadlines, the legacy Interactive v1 TCP/QUIC round trips, Interactive v2 two-exchange connectivity and candidate refresh: `go test -race -p 1 ./internal/invite ./internal/node -run 'Test(InviteVersionsKeepAbsoluteExpiryChecksAcrossClockOffsets|TimeFailureCategoriesRemainSpecific|InteractiveSessionLocalExpiryIgnoresWallClockJumps|InteractiveCandidateMonotonicTTLCannotBeRenewedByResigningOldObservation|InteractiveInviteRoundTripConnectsTwoNodesWithoutCoordinator|InteractiveInviteV2ConnectsAfterTwoManualExchanges|InteractiveV2StaleInviteRefreshesCandidatesWithoutNewSession)$'`.
- Full `go test -p 1 -count=1 -timeout 600s ./...` passed on the final runtime and test sources; `internal/node` completed in 268.146 s.
- `go vet -p 1 ./...` passed on the final runtime sources, and `go vet -p 1 ./internal/invite` also passed after the final invite-test assertions.
- `git diff --check` is run for the final checkpoint below. No cross-build was requested or needed; no binary was produced.

Fake-clock tests do not establish that libp2p TLS or QUIC works with an incorrect operating-system clock. There was no OS clock change, WAN test, SSH, VM/VPS use, or external time service.

## Remaining constraints and future design

Offline Advanced Invite freshness cannot be established from its signature, local receipt time, or peer-relative clock estimates alone. The safe behavior is to reject a timestamp that falls outside the existing limits and offer the existing explicitly consented Interactive Invite flow; this is not an automatic override.

For a future clock-independent freshness mode, review an optional versioned live challenge rather than altering current formats. One candidate design is for a recipient to generate a cryptographically random nonce bound to the Invite digest, expected Peer ID, and session ID; the signer returns an identity-signed response containing that nonce and a fresh candidate revision. The recipient uses a local monotonic deadline for its pending challenge and consumes each nonce once. This proves liveness for that challenge, not UTC correctness or endpoint reachability. A response with no pending challenge must be rejected, including after restart; a new challenge can then be issued. The design must specify message count, whether a manual extra transfer is needed only when the first candidate set is stale, backward compatibility, bounded pending-state and restart handling before implementation. Existing formats must remain unchanged.

libp2p TLS certificate validity still uses the system clock in the inspected `go-libp2p v0.50.0` path. The prior `bad_certificate` cause remains unconfirmed. No TLS verification was bypassed.

### Follow-up status — v0.5.17.5.2

The clock-independent Interactive Invite v3 Core was implemented separately under `/pornaul/interactive-invite/3.0.0`. This supersedes the future-design wording above only for that new protocol: v1/v2, Advanced Invite, their absolute-time checks, and their defaults remain unchanged. The v3 implementation uses ephemeral replay state rather than the digest-ring option discussed here. See [the v3 Core report](interactive-invite-v3-core-v0.5.17.5.2.md). TLS/QUIC clock behavior and UI/Automation CLI/IPC support remain outside that implementation.
