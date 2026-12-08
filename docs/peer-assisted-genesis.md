# Peer-assisted genesis and endpoint reuse

## Scope and baseline

This local stage builds on accepted asymmetric-genesis checkpoint dd60308.
It does not change Data Plane work, identities, router policy or signed wire
formats. No WAN, SSH or external STUN/gateway probe is part of validation.

## Audit: reuse existing mechanisms

- `quic_shared.go` uses the libp2p QUIC reuse manager. Distributed STUN obtains
  a non-QUIC view of that same UDP listener; introduction does not allocate a
  per-peer listener, copy a Connection ID or reuse another peer's security keys.
- Registry successful-address history is per remote peer. It improves dialing
  that same identity, not proof that our external address works for everyone.
- Control `ObserveEndpoint` reports only the authenticated requester's actual
  direct connection endpoint. Local validation binds subject, observer,
  transport, direction, listener/socket and freshness. The result is still an
  unverified observation. Network changes invalidate old-generation evidence.
- Advanced Invite and coordination already consume current observations. No
  second persistent endpoint cache or new observation protocol is needed.
- Coordination v1 already exchanges endpoint-signed, session/target-bound offers
  via an authenticated peer connected to both endpoints. It has bounded
  sessions, rate windows, candidates, relative lifetimes and cancellable work.
- DHT/Control hints, Recovery, AutoRelay and DCUtR remain separate. Learning a
  hint is not consent to transit, a relay reservation, or a live neighbor.

## Changes

An explicit Core `Connect(ctx, targetID)` first retains an existing connection
or tries normal policy-approved addresses. On failure it may use the existing
coordination service through connected, authenticated peers advertising the
capability. The target need is supplied locally; no registry-wide introduction
or topology broadcast is added. Automatic Recovery retains its existing
bounded coordination strategy and backoff.

Before signing a coordination offer, the local provider refreshes the current
candidate snapshot. If no eligible candidate remains, it asks existing direct
peers for observations through the existing Control API. Existing observation
cooldowns/concurrency limits apply. Collection now receives the operation
context and checks cancellation before and after collection. It never invokes
External STUN. A short operation deadline cannot silently become an independent
four-second observation job. Remote offer collection uses that session's context.

Each coordinated dial retains the existing global dial slot. It first tries
ordinary outbound QUIC for half of the remaining callback window, then uses
the existing simultaneous-connect mode in the remainder. A locally rejected
dial can finish before its peer's scheduled outbound attempt: the callback
therefore permits an authenticated reverse connection to satisfy the plan
until the original deadline. No additional background worker is created.
The service still supplies its existing eight-second dial and twenty-second
session bounds. There are at most two local host dial subcalls within that
same bounded plan; the callback also has a finite Core operation cap if called
without a service deadline. Already working relayed paths remain usable.

Coordinator trust remains the existing authenticated-connection/capability
policy. No new durable trust role is inferred. The intermediary cannot change
either endpoint's signed offer or nominate unsigned third-party addresses;
the endpoint still authenticates the destination Peer ID. This does not prove
that a signed candidate is physically reachable. Existing rate, replay,
session-pair, candidate, scope and address restrictions remain unchanged.

## Local evidence and limitations

The new three-Core fixture starts B and C without knowledge of each other,
then connects each to ordinary A. To prevent DHT/Recovery from establishing
the target path before the measured request, test-owned holds and the existing
loopback-only diagnostic gate control setup. A separate ConnectionGater keeps
one outbound endpoint direction permanently denied. Both lexical orderings
place the permitted dialer in the former simultaneous-server role. Explicit
Connect triggers the production coordination path without Invite exchange.
The test checks direct authenticated connection, unchanged QUIC listener
addresses, duplicate Connect reuse, and Control/Ping/Chat ACK in both directions
after closing A. These fixtures do not emulate NAT mapping or filtering.

Additional checks cover stale cached socket/network-generation candidates,
pre-cancelled requests, caller-deadline propagation, rate bounds, signatures,
pair deduplication, candidate expiry and cancellation. A separate three-Core
local relay fixture forces a direct refusal and checks that a usable relay
path remains available for Control/Ping/Chat. This is not full six-direct-calls
exhaustion followed by Relay fallback; that final gate remains scheduled on
Arch with the accepted asymmetric-genesis work.

Use explicit profiles through the normal Automation CLI for manual testing.
There is no new public API or command: `connect PEER_ID --profile NAME --json`
uses the running Core. A target ID and a compatible, connected coordinator
with a path to that target are still required. No direct connectivity guarantee
is made when neither direct nor relay paths exist.

## Validation environment

Completed on Windows with Go 1.27.4:

- `go test -p 1 ./internal/node -run '^(TestPeerAssisted|TestInteractiveV3)' -count=1 -timeout 4m`: PASS (27.200 s).
- `go test -p 1 ./internal/node -run '^TestPeerAssistedGenesisUsesAuthenticatedCoordinator$' -count=1 -timeout 2m`: PASS (5.254 s), after adding actual connection-local UDP port assertions.
- `go test -p 1 ./internal/coordination -count=1 -timeout 2m`: PASS (3.007 s), including new caller-deadline and rate-limit tests.
- `go vet -p 1 ./internal/node ./internal/coordination ./cmd/pornaul`: PASS.
- `git diff --check` and Graphify scope check: PASS.

Tests/builds use existing Go caches, one compilation worker and a conservative
memory limit. Targeted commands and artifact hashes are recorded in the task
report. No full Go suite, user profile migration, or real network test was run.
Race Detector remains blocked by the already-confirmed missing Windows gcc;
run the affected node/coordination lifecycle tests with `-race` on Arch before
integration. Graphify is absent on Windows: its scope check can run, but graph
update/freshness must be completed on the supported Arch workspace. Generated
graphs, binaries and local diagnostics must not be committed.

## Arch follow-up

The deferred Arch Race Detector, Graphify refresh and full
Direct-budget-to-Relay integration gates are complete on the descendant
checkpoint `85877904a878b437c2fe49211125e32981b7c21d`. The Linux/Windows
cross-builds and full-suite results are in
[`peer-assisted-genesis-arch-validation.md`](peer-assisted-genesis-arch-validation.md).
The Windows test results in this report remain historical; no physical Windows
runtime or WAN test was performed during the Arch follow-up.
