# NAT.3 implementation block 2 — Coordination v2 grant state

## Scope

This block implements the local Coordination v2 permit and recipient-bound grant state. It remains separate from Coordination v1. It does not yet register a v2 libp2p stream handler, advertise the opt-in capability, or create entries through the Node lifecycle; those are part of the Node integration block.

## Implemented behavior

- A coordinator must be constructed with explicit local opt-in. Opt-out prevents entry issuance and authorization.
- Signed coordinator entries are limited to one inviter/session, carry bounded candidates, and have an in-process monotonic deadline. Each inviter may hold at most four live permits; the service has a hard cap of 128.
- After the inviter has validated the signed Accept and confirmed its responder, a signed participant authorization binds both identities, the selected coordinator/permit, exact Invite and Accept digests, and session ID.
- The coordinator validates the signed Invite, signed Accept, authenticated inviter identity, permit ownership, session/challenge, and current coordinator network generation before issuing a coordinator-signed, responder-specific grant.
- Grants live for at most 60 seconds, are retained only in volatile memory, and can be redeemed once by the authenticated responder. Replays, recipient substitution, transcript tampering, expiration, generation change, and service restart fail closed.
- `Close` drops all permits and grants. Memory is hard-capped; a full store rejects new requests instead of growing or evicting live authorization state.
- The authorization envelope carries only transcript digests. The signed Invite/Accept are supplied to the coordinator only in the post-confirmation authorization request, so no candidate data is sent to it before the inviter's signed authorization.

## Validation

- `GOMAXPROCS=1 GOMEMLIMIT=700MiB TMPDIR=/var/tmp go test -p 1 ./internal/coordination ./internal/invite -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB TMPDIR=/var/tmp go test -race -p 1 ./internal/coordination -run '^TestCoordinationV2' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB TMPDIR=/var/tmp go vet -p 1 ./internal/coordination ./internal/invite` — PASS.
- Regression cases cover explicit opt-in, exact signed session bindings and allow-list checks, recipient identity, altered Accept/grant, invalid TTL encoding, expired/stale-generation permits, restart and orderly-close invalidation, per-inviter caps, and concurrent authorization/redemption single-use behavior.
- No libp2p processes or network experiments were started. Lab A–L remain `NOT_RUN` pending Node integration.

## Limits and next block

Coordination v2 is not yet exposed over libp2p or represented in Control capabilities. The current tests validate the authorization and volatile-state boundary only. Next, integrate a v2 handler and opt-in with the existing Host and Node lifecycle, then join the grant path to the single existing connectivity worker without changing Coordination v1.

## Graphify

The checkpoint records the Graphify result after rebuilding the scoped local graph and verifying freshness.
