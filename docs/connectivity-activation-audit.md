# Connectivity Activation Audit — v0.5.13 Research

This is a source review of the v0.5.12.1 checkout at `94c0b652bff94ad8d2ff5afba69215291374dad5`. It explains what the source currently does and what runtime evidence is still needed. It is not a production-code change or proof that every behavior has been exercised on WAN.

## Pinned stack and host wiring

The checkout pins go-libp2p v0.50.0 and go-libp2p-kad-dht v0.43.0. `internal/node/node.go` constructs one libp2p host with persistent identity, TCP/QUIC listeners, Ping, AutoNAT v2, AutoNAT v1 NAT service, shared QUIC UDP sockets, recovery dial ranking, AutoRelay peer source and optional DCUtR tracer. The Kademlia DHT is configured with `ModeAutoServer`; Discovery is enabled for every node and is not conditional on Bootstrap role. The local user-defined network ID and DHT namespace remain unchanged.

Relevant source map:

| Concern | Current source | Existing behavior / tests |
|---|---|---|
| Host, AutoNAT, AutoRelay, DHT | `internal/node/node.go` | `StartWithOptions`; host options include `EnableAutoNATv2`, `EnableNATService`, `QUICReuse`, `EnableAutoRelayWithPeerSource`, optional `EnableHolePunching`; DHT uses `ModeAutoServer`. Existing node and DHT tests cover local startup and role-independent DHT. |
| Local reachability state | `internal/node/reachability.go`, `reachability_worker.go` | Separate global v1 result, per-address v2 result, Identify observation, listening addresses, network generation, expiry and Snapshot. |
| Network invalidation | `internal/node/network_change.go`, `reachability_worker.go` | Polls bounded local route/interface state; generation changes make previous evidence stale and wake existing systems. It does not prove Internet reachability. |
| Relay role policy | `internal/node/relay_policy.go`, `relay.go` | Local Auto policy gates service, drains before shutdown where possible, uses resource headroom, cooldown, hysteresis and jitter. Relay admission stats are separate from reachability. |
| STUN policy | `internal/node/stun_state.go`, `stun.go` | Auto mode serves only from confirmed public UDP/QUIC listener candidates; provider probes have per-peer/address backoff and bounded queues. |
| Coordination candidates | `internal/coordination/candidates.go`, `internal/node/coordination.go` | Candidate has Peer ID, transport, address family, source, priority, observed time, TTL, verification label and local socket generation; candidate registry is bounded and expires by local receipt time. |
| Coordination protocol | `internal/coordination/protocol.go`, `internal/node/coordination.go` | Authenticated protected stream, bounded messages/sessions/rates, short session TTL, direct QUIC candidates only; request may fail if selected coordinator is not connected to target. |
| Registry and peer snapshots | `internal/node/registry.go`, `internal/node/node.go` | Direct authenticated state, indirect hints, routing hints and last successful endpoints have separate provenance/lifetimes; live Snapshot connection endpoints take priority. |
| Recovery | `internal/node/recovery.go`, `recovery_policy.go` | One cancellable worker, bounded concurrency, per-peer retry and selected address cap; uses saved authenticated success, current registry/route hints, DHT `FindPeer`, normal libp2p dialing and optional coordination. |
| Portable invitation | `internal/config/connect_uri.go` | v1 accepts up to 16 validated addresses and max 8 KiB, only supported TCP/QUIC/relay forms; a link is a hint, not a signed reachability statement. |

Relevant existing test anchors include `TestLibp2pReachabilityStateRefreshAndNetworkGeneration`, `TestReachabilityControlPropagationAndShutdown`, `TestAutoSTUNDoesNotRequireExistingProvider`, `TestAutoRelayPolicyRequiresConfirmedReachabilityDemandAndHeadroom`, `TestLocalQUICDCUtRUpgradeThroughRelay`, `TestLocalDCUtRFailurePreservesRelay`, `TestIdentifyQUICObservationBecomesUnverifiedCoordinationHint`, `TestRecoveryDefersCoordinationForLibp2pBackoffAndUDPBlackHole`, `TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure`, `TestRegistryAcceptsControlStateWithMoreThanPeerRegistryAddressLimit`, and `TestAuthenticatedEndpointSurvivesStateReplacementAndRegistryRestart`. These test code paths locally; only the WAN evidence documented in `wan-connectivity-stabilization-report.md` applies to the named external machines.

## 1. AutoNAT and Reachability

### Evidence sources are not interchangeable

| Signal | Scope | Current treatment | Must not be interpreted as |
|---|---|---|---|
| AutoNAT v1 `EvtLocalReachabilityChanged` | Global reachability as estimated by dial-back service | Updates `ReachabilitySnapshot.Global`; freshness is tied to current network generation. | Family-specific proof for every listener. |
| AutoNAT v2 `EvtHostReachableAddrsChanged` / `ConfirmedAddrs()` | Individual public address check | Stores reachable/unreachable/unknown address results and derives IPv4/IPv6 state from currently checked public IP addresses. | Proof that an untested address, transport, port or family is reachable. |
| Identify `ObservedAddr` | What one authenticated remote peer observed for this connection | Stored as `observed · unconfirmed`, with source peer, transport, socket ID/generation and local network generation. | Inbound reachability or a mapping valid to a different destination. |
| Listening address | Local socket is bound | Shown separately from external/advertised addresses. | A globally routable or dialable address. |
| Successful outbound QUIC/Ping | Local node can dial the remote endpoint and exchange authenticated traffic | Live connection/latency fact. | Remote ability to dial back into this node. |

go-libp2p `EnableNATService()` enables the v1 AutoNAT dial-back provider with library rate limits. In the pinned v0.50.0 API, `EnableAutoNATv2()` constructs the v2 client and server components; v2 performs address-specific checks. The exact implementation is linked in [the pinned AutoNAT v2 source](https://github.com/libp2p/go-libp2p/tree/v0.50.0/p2p/host/autonatv2) and [v1 source](https://github.com/libp2p/go-libp2p/tree/v0.50.0/p2p/host/autonat).

### Current refresh and freshness path

`runReachability` subscribes to the v1 and v2 events, Identify completion, and local address changes. It periodically re-reads libp2p's current `Reachability()` and `ConfirmedAddrs()` every five minutes, but only after evidence for the current network generation exists. The manager expires evidence after 30 minutes and treats data from a previous network generation as stale. A network generation change does not assert that an old mapping still exists. Published Control State contains only confirmed public addresses; an observed address remains unconfirmed.

The preceding `74b0a35` stabilization change added reconciliation because event-only consumers can miss that a libp2p state value remains unchanged while local snapshot freshness expires. This is a **source-grounded rationale**, not proof of a runtime stale-state defect or proof that the patch resolves every race. `updateGlobal` and `updateConfirmed` arrive as different events and can be observed in different event-loop turns. There is no evidence in the current reports that this has produced an incorrect Public state, but it deserves an ordering/fake-clock regression test.

### Small-network address aggregation threshold

The pinned libp2p observed-address manager uses `ActivationThresh = 4`. It groups/deduplicates observers by network prefix (IPv4 address or IPv6 /56 in this implementation). A three-peer network supplies at most two remote observers per target in a fully connected topology. This can prevent an observed external mapping from being promoted into the aggregated `host.Addrs()` result. It does **not** mean that AutoNAT v2's single-address dial-back check is impossible, and it does not prove the endpoint is unreachable. Keep the library threshold unchanged; instrument observed-address candidate availability and per-address AutoNAT results separately.

### Candidate exchange, TCP/QUIC, socket reuse and timing

PRNL's Coordination candidate manager currently holds a bounded set with source, family, transport, priority, local receipt expiry, and (for QUIC) the local shared UDP socket ID/generation. Identify observations can be admitted only while fresh (the current coordination path uses a two-minute window) and remain unverified. The coordinator sends one short-lived candidate exchange and schedules a bounded direct QUIC attempt. This is an ICE-like limited checklist, not full ICE: it does not expose a general candidate-pair matrix, peer-reflexive candidate state, Trickle ICE, consent freshness, or the RFC ICE checklist/role conflict machinery. A candidate change can trigger refresh/retry through current Control/Recovery mechanisms, but there is no continuously trickled ICE session.

PRNL's v0.50.0 libp2p host uses QUIC socket reuse. This is important because using the same local UDP socket preserves the source tuple needed by the supported libp2p hole-punch path; it does not keep an upstream NAT mapping alive after its lifetime or network path changes. The pinned libp2p QUIC transport config uses native QUIC keepalive (15 seconds in the audited source); TCP asks the operating system for keepalive (30 seconds in the audited source). PRNL's explicit Ping is user/diagnostic-driven, not a periodic mapping keepalive. These transport defaults are source facts, not proof of mapping persistence on Megacable, Sibseti, or any other provider. See [Adaptive NAT Keepalive Research](adaptive-nat-keepalive-research.md).

The standard DCUtR integration tests in `internal/node/hole_punch_test.go` cover local TCP and QUIC relay-to-direct paths. They do not show that every WAN TCP NAT permits simultaneous open. TCP behavior is described separately by [RFC 5382](https://datatracker.ietf.org/doc/html/rfc5382); the attempt still needs a usable relay signal and peer candidates. There is no separate PRNL Connection Reversal protocol. The library's DCUtR flow, its direct-dial fast path and the normal Recovery dial must be distinguished in metrics.

Coordination takes RTT/scheduling information along its existing exchange, but RTT is a round trip. It cannot measure one-way delay asymmetry without synchronized clocks or a special test harness. A large/asymmetric path can make a tightly scheduled check less effective; no such real WAN asymmetry was measured in the v0.5.12.1 report. Future test plans should use a controlled shaper only in an authorized lab, not alter production routes.

### Discriminating tests still needed

1. Deterministic manager test: emit public global v1, per-address v2 positive for IPv4, and v2 unknown for IPv6; confirm no family cross-contamination.
2. Repeat with only v2 per-address positive and global unknown; verify the TUI/Control state does not silently promote global reachability.
3. Advance controlled time through the 30-minute freshness boundary with unchanged libp2p state; verify the five-minute reconciliation refresh behavior and stale status.
4. Change network generation while old public and Identify results are present; assert old evidence cannot reactivate STUN/Relay or be published as current.
5. Interleave v1 and v2 events and a network change in controlled order; assert no stale positive resurrection.
6. In a three-node test, record the observed-address manager's source aggregation and AutoNAT v2 address result independently. Do not assert that threshold 4 should be lowered.
7. On WAN, record provider/server identity and protocol, exact address family/transport/port, request result/time, current generation, and expiry.
8. For candidate exchange, test address refresh arriving during an active session, duplicate/reordered messages, and a candidate whose mapped port is specific to a different observer. Confirm that no remote hint becomes trusted just because it was signed.
9. Separate TCP and QUIC simultaneous-open outcomes, socket IDs, and native keepalive configuration; measure actual mapping expiry only with a controlled authorized test.

## 2. Relay and Distributed STUN activation

### No proven cyclic dependency in the current source

The local STUN Auto predicate is `len(confirmedPublicCandidates) > 0`. It does not query for or require an existing STUN provider. Thus there is no source-level cycle of “STUN service cannot start until another STUN service starts.” The actual dependency is conservative: Auto STUN waits for a current public UDP/QUIC address confirmed by Reachability. The STUN server can serve once activated and peers can then probe it; successful outgoing STUN is still an observation, not an inbound reachability test.

Local Relay Service Auto is distinct from AutoRelay client reservations. In `relay_policy.go`, service Auto requires all of: fresh global `public`, a public listening address, at least one authenticated neighbor, fewer than two connected ready alternatives, available resource-manager counters, memory/connection/stream headroom below the 75% thresholds, and nonzero configured reservation/circuit limits. It requires two eligible evaluations to activate, uses jitter/cooldown, and drains new admission before waiting for existing circuits on shutdown. A node with an active identity or Bootstrap role does not bypass those gates.

AutoRelay is a client-side subsystem that chooses remote relay candidates from authenticated peer data and requests reservations. A peer denied a *local* reservation can still create an outgoing circuit through another participant; local provider capacity and outgoing relay client capability are separate facts.

### Possible evidence chain, not a cycle

The observed policy chain can look circular from a dashboard: a small network has too few independent observations to promote an address, current AutoNAT evidence is absent/stale, local Auto STUN and Relay Service remain in Auto standby, and there may be no usable reservation to provide a DCUtR signaling path. But the source does not require an existing STUN provider to activate the first STUN server, and DHT/Discovery/Control are available independent of Bootstrap/Relay roles. This is an evidence/eligibility dependency chain, not a proven deadlock. A future diagnostic should show each gate and its exact reason.

Record separately: policy mode, role requested, role active, global reachability, per-address reachability, service-ready, reservation count, advertised relay path, active circuits, authenticated connected peers and admission resource state.

## 3. DCUtR stability and interpretation

The pinned go-libp2p DCUtR implementation tries its direct-dial fast path when it already has public candidates. If the target is already directly connected, it has no reason to upgrade that same peer path by DCUtR. A successful ordinary direct dial or a Direct connection in the topology is therefore not proof of a hole-punch attempt. Only the libp2p tracer's `DirectDialSuccessful`/hole-punch success event provides the relevant protocol evidence; path type and tracer result are separate.

When the peers do need hole punching, they normally need an authenticated relay relationship as the signal channel, usable candidate addresses, and a started DCUtR exchange. A current direct connection or lack of a relay path can account for zero attempts without a failed punch. Other setup failures can include missing reservation, stale/filtered candidate, Identify not yet completed, native per-address dial backoff, UDP black-hole refusal, timeout, or a reset before the tracer reaches its normal attempt callback.

The local intermittent test record in [DCUtR Test Stabilization](dcutr-test-stabilization.md) shows zero-attempt setup timeouts and one pre-counter reset, with isolated reruns passing. The exact cause remains **UNKNOWN**; do not describe it as fixed or use WAN outcomes to mask it.

Required diagnostic sequence:

1. Capture both endpoint event sequences from startup through reservation, circuit connection, Identify and the tracer result.
2. Assert that the test starts without an existing direct connection; separately test the direct fast path and assert no DCUtR claim there.
3. Validate both peers have the expected relayed connection and current advertised candidates immediately before invocation.
4. Attach typed dial-backoff/black-hole reasons and record the transport/family for every candidate.
5. Distinguish: exchange not started, CONNECT stream failed, direct dial attempted/failed, direct dial succeeded, tracer-confirmed simultaneous hole punch succeeded.
6. Repeat serially with exact test identity and build, then as part of the suite; preserve current assertions and timeouts unless a measured timing budget justifies a specific change.
7. Confirm cancellation, reservation release, stream closure and no accumulated workers after each repetition.

The 2026 IPFS study reports a conditional result after prerequisites, not an unconditional network join success. Its definition and measurements are in [arXiv:2604.12484](https://arxiv.org/abs/2604.12484); the authors' [DCUtR testbed](https://github.com/probe-lab/dcutr-project) separates punch and readiness failures. PRNL must keep its own metrics aligned with those stages.

## 4. Connection Coordination

`internal/node/coordination.go` selects connected peers that advertise the required capability/protocol, then the coordinator-side protocol requires an active authenticated connection to the target. `internal/coordination/protocol.go` returns `coordinator is not connected to target` if this precondition is absent when the request is handled. This is a confirmed source path. It does not prove a dial/QUIC failure, nor that an offline target's address was filtered incorrectly.

Current safeguards include bounded sessions and per-peer rate, signed offers tied to libp2p identities, a short session lifetime, candidate count/size caps, candidate expiry based on local receipt time, source/transport/socket-generation labels, per-peer/address target negative caching and material-hint fingerprint re-evaluation. Production policy rejects loopback, private and special-use candidates; local diagnostic exceptions are explicitly scoped.

When troubleshooting, record:

- chosen coordinator Peer ID and whether it was connected to requester **and** target at selection/handle times;
- target state revision/incarnation and target hint fingerprint;
- candidate source, source peer, age, network/socket generation, transport/family, validation class and sanitized rejection reason;
- negative-cache reason/expiry and whether a changed target fingerprint bypassed the old entry;
- whether the request was rejected before session creation or an established session failed;
- which alternative coordinator was attempted and why it was ineligible.

Do not add a global topology exchange, private DHT, peer allowlist, or new network identifier to solve this. Existing public Control State/Neighbor state and a bounded per-target observation should suffice for diagnosis. Avoid logging raw private IPs or full invitation strings by default.

## 5. Control State and Peer Registry address bounds

`internal/control/control.go` accepts up to 64 state entries. `internal/node/registry.go` normalizes peer state addresses and limits saved address entries to 16, while retaining prior circuit-address hints where applicable. `internal/node/recovery.go` builds a candidate set from successful and current hints and dials up to 8 per peer. The separate `LastSuccessfulAddresses` list is authenticated local history with its own age, and indirect/control routing hints do not become live connections.

Potential source-level risk: sorting canonical multiaddresses before truncation can make the retained subset independent of semantic utility. A lexically early loopback/LAN/transport variant or numerous records can crowd out a fresh public/relay/other-family endpoint. The current WAN reports do not prove this caused a specific failure. Avoid rewriting registry behavior based on that possibility alone.

Suggested regression coverage before any ranking edit:

1. Permute identical candidate input order and assert identical retained set/rank.
2. Fill above 16 with current direct-success, confirmed public IPv4/IPv6, TCP, QUIC, valid relay, fresh observed, LAN, loopback and historical records; verify the policy preserves useful diversity and never elevates unverified claims.
3. Ensure a stale relay address cannot outrank a currently authenticated direct endpoint and that an outgoing relay dial does not require the target's local reservation.
4. Ensure old indirect hints do not renew address freshness and stale network generation does not survive restart as confirmed.
5. Verify a successful authenticated dial records the exact active endpoint/transport in Snapshot before display fallback candidates.

If this test establishes a concrete selection defect, a bounded semantic ranker should retain per-entry provenance and expiry separately, then choose for each dial at time of use. It should not create one “best public IP” field or merge the local registry, neighbor set, route candidates and reachability cache.

## Diagnostic additions recommended before behavior changes

The next controlled run should show, with counters and redacted reason labels:

- AutoNAT v1: supported, provider/client state, event time, current global result, expiration.
- AutoNAT v2: each address family and candidate check state, last update, generation, result.
- Identify: observation scope and source count without promoting it to confirmed.
- Observed address aggregation: observer diversity and whether threshold is reached.
- STUN: Auto policy reason, eligible local candidates, known provider count, probe attempts/outcomes/RTT/age.
- Relay: policy gate reason, active service, reservation count, advertised paths, active circuits, drain state and resource availability.
- Coordination: coordinator selection, reachability to both parties, candidate accept/reject reasons, backoff/cache.
- DCUtR: relay prerequisite, exchange start/stop reason, tracer attempt outcome, direct/relay path state.
- Recovery: strategy selected, retry due time, typed app/libp2p reason, address source/age, concurrency occupancy.

All endpoints should be redacted or scoped to local debug export. These observations are local operational state, not a new public topology protocol.
