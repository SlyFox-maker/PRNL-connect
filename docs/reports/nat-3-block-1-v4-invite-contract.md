# NAT.3 implementation block 1 — Invite v4 contract

## Scope

This block adds the signed, unpinned Invite v4 and Accept v4 value contract, canonical URI parsing, and target-session proof messages. It is an additive protocol implementation; it does not change Invite v1/v2/v3 or Coordination v1. Node lifecycle, coordinator grants, CLI/TUI integration, and network experiments are not part of this block.

## Implemented behavior

- Invite v4 contains no expected-recipient Peer ID. The recipient identity is learned from a separately signed Accept v4.
- Accept v4 binds the exact Invite digest, inviter and responder identities, both challenges, the candidate set and the coordinator-entry set, and explicit consent.
- Optional coordinator entries are signed by each coordinator and bound to the inviter, session, permit ID, challenge, network generation, capability, and bounded endpoint hints. An entry is not by itself authorization to disclose target candidates or perform coordination.
- Invite, Accept, and session-proof messages use v4 protocol identifiers and domain-separated signatures. Proof is bound to the complete Invite/Accept transcript, a fresh nonce, and the authenticated remote Peer ID.
- Parsing rejects unknown fields, noncanonical encodings, malformed signatures, excessive payloads, duplicate or unsorted coordinator entries, and unsupported URI message kinds.
- The existing invitation normalizer recognizes only the v4 Invite and Accept URI forms in addition to the existing formats.

## Validation

- `GOMAXPROCS=1 GOMEMLIMIT=700MiB TMPDIR=/var/tmp go test -p 1 ./internal/invite -count=1` — PASS.
- The package suite includes existing Invite v1/v2/v3 regression coverage and the new v4 tests for unpinned identity, exact session binding, consent, signatures, coordinator entry binding, proof peer verification, canonical parsing, tampering, unknown fields, duplicate entries, and URI normalization.
- No Core processes or network experiments were started in this contract-only block. Lab A–L validation is deferred until the Node and coordinator-v2 lifecycle blocks provide an executable flow.

## Limits and next block

The v4 messages currently reuse the existing v3 candidate-state validation shape. This avoids duplicating candidate policy, but does not imply compatibility with v3 wire messages or proof protocols. Coordinator-entry expiry is represented as a bounded relative TTL; the coordinator service must enforce actual expiry using its own monotonic receipt-time state and invalidate permits on restart. The next block implements Coordination v2 opt-in, signed grants, replay protection, and volatile bounded state.

## Graphify

Graphify must be refreshed after this indexed source change set is complete. The final implementation report records the freshness result for this block's checkpoint.
