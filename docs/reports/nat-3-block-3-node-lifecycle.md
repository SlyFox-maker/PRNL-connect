# NAT.3 implementation block 3 — Node Genesis and proof lifecycle

## Scope

Wire Coordination v2 into the existing Connectivity Core and implement the unpinned Invite v4 Node lifecycle. The new code must use the existing Host, CandidateManager/candidate collectors, Recovery owner, admission semaphore, and Interactive session limits.

## Implemented behavior

- Coordination v2 is served by the existing libp2p Host. Coordinator behavior is disabled by default and can be explicitly enabled per profile; opting out overrides a saved true value. The existing Coordination v1 handler and capability remain separate.
- `invite v4` state is unpinned. Invite creation automatically requests only bounded signed entries from currently authenticated peers advertising Coordination v2. No recipient Peer ID or coordinator choice is requested.
- The receiving user must confirm the exact full Invite signer before the Core signs an Accept. Accept arms the bounded reverse path. The inviter must confirm the exact full responder Peer ID before the signed Accept can start the initiator lifecycle or any coordinator authorization.
- Coordinator authorization binds the exact v4 Invite and Accept digests, both participant identities, the coordinator, permit, and session. The coordinator returns a one-use signed grant to the already accepted responder. Permits and grants remain volatile, bounded, replay-protected, and expire from local monotonic receipt; restart clears them.
- Direct target attempts and existing signed coordinator candidates reuse the current Core Host and dial admission. Existing Relay paths can reach an invited coordinator; a coordinator connection is never target success. Completion requires an authenticated target connection and v4 transcript proof on that existing connection.
- Cancellation, network-generation checks, the shared attempt budget, session deadline, and bounded worker cleanup are reused. No second Host, Recovery worker, or production transport was added.

## Validation

- `GOMAXPROCS=1 GOMEMLIMIT=550MiB TMPDIR=/var/tmp go test -p 1 ./internal/node ./internal/invite ./internal/coordination ./internal/config -run 'TestInteractiveV3ImportConsentConnectionAndOnlineProof|TestInteractiveV3ProofOverRelayCircuit|TestInteractiveV3ExchangeIgnoresLargePeerWallClockOffsets|TestInteractiveV4|TestCoordinationV2|TestCoordinationServiceRequiresOptInAndPersistsPerProfile' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=550MiB TMPDIR=/var/tmp go test -race -p 1 ./internal/coordination -run '^TestCoordinationV2' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=550MiB TMPDIR=/var/tmp go test -race -p 1 ./internal/node -run '^TestInteractiveV4' -count=1` — PASS.
- `TestInteractiveV4UnpinnedConsentConnectAndProof` — local two-Core diagnostic-loopback Direct QUIC and authenticated v4 proof: PASS. This is a local test-only path, not a NAT traversal result. Coordinator entries were absent in this fixture.
- `TestInteractiveV4WrongConfirmedPeerIDsDoNotCreateSessionOrDial` — wrong Invite signer and Accept responder confirmations are rejected before the initiator consumes an attempt: PASS.
- Follow-up lifecycle regressions verify that replaying the same Accept after authenticated proof is idempotent and does not spend another attempt, and that cancelling an active responder worker reaches cleanup without losing the cancelled state: PASS.

## Limits

No isolated NAT laboratory scenario A–L, WAN, SSH, external probe, merge, or push was run for this block. The current `lab.cli run` supports Interactive Invite v3 only, and the ignored `lab/artifacts/pornaul-lab` binary is unavailable in this worktree; therefore v4 laboratory coverage is `NOT_RUN` (the current runner cannot exercise it). The local Direct test does not exercise a coordinator, Relay-assisted coordinator reachability, or NAT traversal. The expanded relevant laboratory matrix and major NAT.3 checkpoint remain open.

## Graphify

Graphify freshness/update is recorded in the block 4 report after the full indexed UX and documentation change set is complete.
