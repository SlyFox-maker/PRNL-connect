# NAT.3 implementation block 7 — Stop coordination after target authentication

## Finding

The v4 target proof remained mandatory, but a coordinator connection/authorization or responder grant-wait operation could continue after the target Peer ID had already authenticated a connection. The initiator and responder were bounded by their existing operation and session deadlines, yet they did not cancel that in-flight coordinator operation when Direct connectivity arrived. The responder also needed to avoid starting another coordinator wait once the target was already connected.

## Change

- Added a per-attempt context watcher that subscribes to libp2p's authenticated `ConnectedF` event for the exact target Peer ID. It cancels only the current coordinator operation and unregisters when that operation ends.
- Applied the watcher to initiator coordinator connection/authorization and responder grant waiting. Both paths stop before starting another coordinator attempt after target authentication.
- An attempt already in progress still consumes its bounded coordinator-attempt slot. A session is not marked authenticated by this connection event; the existing target session proof is still required.
- Added an isolated three-Core public↔public coordinator/Relay fixture as the needed direct-path control for matrix case H. The existing NAT↔NAT three-Core fixture remains unchanged. Both share the same maximum of three live Core processes.
- Corrected lab STUN summary selection so public↔public/no-route report External STUN disabled when no observer is configured.

## Validation

- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^TestInteractiveV4CoordinatorContextCancelsAfterAuthenticatedTargetConnect$' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -race -p 1 ./internal/node -run '^TestInteractiveV4CoordinatorContextCancelsAfterAuthenticatedTargetConnect$' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^TestInteractiveV4(CoordinatorContextCancelsAfterAuthenticatedTargetConnect|CoordinatorWaitsSkipAlreadyConnectedTarget)$' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^TestInteractiveV4' -count=1` — PASS.
- `python3 -B -m unittest lab.test_lab scripts.test_research_harness` — PASS, 92 tests, 1 existing skip, rerun after the output-label correction.
- Direct-path-with-coordinator Core lab case H is `NOT_RUN`. The three-Core public↔public coordinator fixture is prepared. Available memory measured 779,714,560 bytes at the latest check, below the laboratory's 1 GiB gate, so no topology was started and the existing lab binary was not used to claim validation of the new Go fix.
- The preceding block-6 NAT↔NAT three-Core run remains `PASS` in both Invite directions over QUIC Relay, with coordinator authorization, grant receipt, proof, Control/Ping/Chat, cleanup and Relay preservation.

## Limits

The new context watcher proves cancellation at the libp2p authenticated-peer notification boundary and the tests prove that a previously connected target skips coordinator waits. Matrix case H still needs its corresponding lab run with a coordinator entry present. Cases C, F, G, I and J still need multi-coordinator or recovery fixtures; D/E/K have unit/security/legacy coverage but do not yet constitute complete matrix lab runs. No WAN or external network test was performed.

## Graphify

`python3 -B scripts/graphify_project.py --check` and `build` passed; `--freshness` reports `CURRENT`. The graph covers 329 inputs and contains 4,998 nodes, 13,563 edges, and 241 communities. The generated JSON is 6,973,820 bytes and HTML is 5,702,986 bytes.
