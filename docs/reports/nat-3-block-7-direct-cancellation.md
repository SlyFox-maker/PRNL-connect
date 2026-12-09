# NAT.3 implementation block 7 — Stop coordination after target authentication

## Finding

The v4 target proof remained mandatory, but a coordinator connection/authorization or responder grant-wait operation could continue after the target Peer ID had already authenticated a connection. The initiator and responder were bounded by their existing operation and session deadlines, yet they did not cancel that in-flight coordinator operation when Direct connectivity arrived. The responder also needed to avoid starting another coordinator wait once the target was already connected.

## Change

- Added a per-attempt context watcher that subscribes to libp2p's authenticated `ConnectedF` event for the exact target Peer ID. It cancels only the current coordinator operation and unregisters when that operation ends.
- Applied the watcher to initiator coordinator connection/authorization and responder grant waiting. Both paths stop before starting another coordinator attempt after target authentication.
- An attempt already in progress still consumes its bounded coordinator-attempt slot. A session is not marked authenticated by this connection event; the existing target session proof is still required.
- Added an isolated three-Core public↔public coordinator/Relay fixture as the needed direct-path control for matrix case H. The existing NAT↔NAT three-Core fixture remains unchanged. Both share the same maximum of three live Core processes.
- Corrected the H fixture after its first run exposed a harness setup assumption: public↔public direct control must verify authenticated coordinator links and v2 opt-in, but must not require participants to hold Relay reservations. NAT↔NAT still requires and verifies those reservations.
- Corrected lab STUN summary selection so public↔public/no-route report External STUN disabled when no observer is configured.

## Validation

- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^TestInteractiveV4CoordinatorContextCancelsAfterAuthenticatedTargetConnect$' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -race -p 1 ./internal/node -run '^TestInteractiveV4CoordinatorContextCancelsAfterAuthenticatedTargetConnect$' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^TestInteractiveV4(CoordinatorContextCancelsAfterAuthenticatedTargetConnect|CoordinatorWaitsSkipAlreadyConnectedTarget)$' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^TestInteractiveV4' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./... -count=1` — PASS; serial full suite, including `internal/node` (290.760 s).
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go vet -p 1 ./...` — PASS.
- Linux amd64 and Windows amd64 standard builds — PASS with `CGO_ENABLED=0`; both embedded revision `4eae157ad63376377117a0c9db774fbcc682c649` and `vcs.modified=false`. SHA-256: Linux `973d3ae1b06b3a15fe929e250ec91cbb3e9e252355d25dfc56d7326013deaf17`; Windows `2808e193ec2178d54668b528a6a64300370ba7e3875b9053649c14a25bc70e15`. The temporary build outputs were removed. Physical Windows runtime was not run.
- `python3 -B -m unittest lab.test_lab scripts.test_research_harness` — PASS, 94 tests, 1 existing skip; CLI help and `git diff --check` also pass.
- The first H attempt, seed `20261217`, used the lab binary built from checkpoint `4eae157` (`vcs.modified=false`) and passed preflight at 1,399,267,328 bytes available. It stopped before Invite/Accept because the fixture waited for participant Relay reservations, which public↔public direct control does not require. Both participant/coordinator cleanup and coordinator cleanup were `PASS`; no Core target connectivity result was produced. Sanitized stage record: `/var/tmp/prnl-nat3-v4-h-public-coordinator-4eae157.jsonl`.
- The harness now verifies authenticated coordinator links and v2 opt-in without imposing a Relay reservation in public direct-control mode. The new regression tests pass. A post-fix H Core rerun is `NOT_RUN`: the latest available-memory sample was 748,097,536 bytes, below the 1 GiB gate. The prior lab binary remains preserved as `lab/artifacts/pornaul-lab-6594765`; the current canonical lab binary is for checkpoint `4eae157` with `vcs.modified=false`.
- The preceding block-6 NAT↔NAT three-Core run remains `PASS` in both Invite directions over QUIC Relay, with coordinator authorization, grant receipt, proof, Control/Ping/Chat, cleanup and Relay preservation.

## Limits

The new context watcher proves cancellation at the libp2p authenticated-peer notification boundary and the tests prove that a previously connected target skips coordinator waits. Matrix case H still needs a post-fix Core run with a coordinator entry present; the first attempt was fixture setup timeout, not a network result. Cases C, F, G, I and J still need multi-coordinator or recovery fixtures; D/E/K have unit/security/legacy coverage but do not yet constitute complete matrix lab runs. No WAN or external network test was performed.

## Graphify

`python3 -B scripts/graphify_project.py --check` and `build` passed; `--freshness` reports `CURRENT`. The graph covers 329 inputs and contains 5,003 nodes, 13,570 edges, and 226 communities. Graphify emitted the bounded aggregate HTML view with 226 community nodes and 923 cross-community edges; the scoped builder's freshness check validates this documented large-graph mode. The generated JSON is 6,978,262 bytes and HTML is 273,778 bytes.
