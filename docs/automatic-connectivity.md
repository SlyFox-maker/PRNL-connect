# Automatic Connectivity Strategy

## Scope

v0.5.9 connects the existing Recovery Manager to the already implemented libp2p, Distributed STUN, connection coordination, Relay, and DCUtR paths. Recovery remains the single owner of outbound retry state for a known peer. This is Control Plane connectivity; it does not forward user traffic or guarantee connectivity through every NAT or firewall.

## Attempt lifecycle

For each known peer, Recovery keeps a bounded address set, failure count, jittered next-attempt time, current strategy, last successful strategy, selected transport, latest error, and coordination session ID. One Recovery worker selects a due peer, and existing dial semaphores and protocol session limits bound concurrent work. New registry hints, address changes, reachability changes, and fresh STUN observations wake the worker; they do not start a second dial loop.

An attempt proceeds as follows:

1. Restore only validated, unexpired registry addresses to the libp2p Peerstore and call the regular libp2p connect path. The stack may choose an available direct TCP, direct QUIC, or valid relay address. A successful authenticated connection is the only evidence that the peer is connected.
2. If the peer is still disconnected and local QUIC candidates are currently eligible, gather connected peers whose authenticated Control State advertises the coordination protocol. Ask the existing coordination service to try those coordinators in bounded order. Offers remain signed, peer-bound, short-lived, and local to the coordination protocol. The resulting QUIC dial is forced direct by libp2p.
3. If a reservation-backed Circuit Relay path succeeds, keep it available. Do not delay that working connection to pursue coordination. The normal libp2p DCUtR service may independently upgrade an eligible relayed connection. A DCUtR success is reported only from its tracer; an ordinary direct or coordinated connection is not labeled as a hole-punch success.
4. If all eligible paths fail or are unavailable, record the actual cause and schedule one exponential-backoff retry with jitter. No STUN, coordinator, or relay path is fabricated when the required provider or candidate is absent.

Coordination's own active-session and dial limits remain authoritative. Recovery does not run a second coordinator scheduler or retry a target while its current attempt is active. The manual `coordinate` command remains for diagnosis; normal recovery invokes the same service after an ordinary dial fails.

One recovery attempt reserves two `operationTimeout` windows: ordinary dialing has its existing per-dial timeout, and coordination can still use a bounded window after a slow direct timeout. The total attempt remains cancellable and bounded.

## Candidate gathering and invalidation

The existing shared QUIC UDP socket is used by both libp2p QUIC and Distributed STUN. Authenticated Control State may advertise a supported STUN provider. Recovery probes eligible providers through the existing bounded queue and per-provider backoff; it does not use third-party STUN services. A successful Binding response gives an observed endpoint only, not proof of inbound reachability. AutoNAT observations and remote Identify claims remain separate from STUN observations.

Fresh observations are tied to the local UDP socket identifier and generation, have a short coordination-candidate TTL, and are discarded when expired. Local listener changes, AutoNAT reachability updates, and new STUN observations refresh the candidate set and wake Recovery. Current libp2p host and shared QUIC sockets are retained; this version does not recreate the host when network interfaces change. Interface and mapping changes are therefore handled when libp2p emits address/reachability updates or a fresh observation arrives. There is no platform-specific interface watcher in this stage.

Candidates from authenticated peers are still hints, not reachability guarantees. Production policy rejects loopback, private, link-local, unspecified, and multicast coordination endpoints. The existing explicit local diagnostic mode can permit loopback candidates only for local testing; it is not enabled or advertised by normal mode.

## Path choice and diagnostics

The strategy is adaptive to what is already available, rather than a mandatory sequence. Normal libp2p dialing is attempted first because it can select TCP, QUIC, or a relay address. Coordination is considered only after that dial fails and a connected compatible coordinator plus valid local QUIC candidates exist. AutoRelay and reservation renewal remain owned by libp2p. DCUtR remains an independent relay-to-direct upgrade. An existing direct or relayed stream is not closed to force another path.

Overview reports aggregate Recovery state, candidate count, current errors, active coordinations, and coordination statistics. Peer details distinguish live Direct and Relayed links from the last successful recovery strategy, selected transport, pending retry, most recent error, and session ID. These values are local diagnostic metadata and do not make peer hints or routes verified.

## Resource and security boundaries

- Reuse the existing Peer Registry, Peerstore, Control Protocol, Candidate Manager, Coordination service, Relay Manager, and Next-Hop snapshots.
- Per-peer exponential backoff includes jitter; request, session, candidate, event, and dial limits remain in force.
- Context cancellation stops connect, STUN, and coordination work at shutdown.
- Endpoint offers retain their existing signature, target binding, TTL, replay checks, and size limits.
- No arbitrary address scanning, UDP flooding, public diagnostic candidate gossip, credentials, firewall changes, router mapping, or new external service is introduced.
- Relay capacity reports are not trusted as a promise that a future reservation or circuit will be admitted.

## NAT and deployment limits

Direct dials can fail because of NAT mapping/filtering, upstream firewalls, CGNAT, stale port mappings, or missing routes. STUN alone does not punch a hole. Coordinated simultaneous QUIC attempts can work only when the observed candidates and NAT behavior permit it. Relay requires a reachable Relay and a usable destination reservation. If there is no common reachable entry point, coordinator, Relay, or direct path, Recovery waits and retries at a bounded rate; connectivity cannot be guaranteed.

The local loopback tests validate application coordination and connection authentication, not WAN reachability. Real multi-network, NAT, and CGNAT validation remains a v0.5.10 field-test task. The intermittent DCUtR integration-test startup timeout observed in v0.5.7/v0.5.8 is still unresolved and is a release-blocking stabilization item; see [DCUtR test stabilization](dcutr-test-stabilization.md).

## Local verification scenarios

1. Start a diagnostic loopback coordinator C with TCP and QUIC listeners. Start A and B with separate identities, the C multiaddress, and reciprocal `-relay-block-direct` values. Verify A and B establish only their C connection first.
2. Let DHT or an authenticated hint make B known to A. Do not run `coordinate`. Verify Recovery records an ordinary direct failure, then coordinates via C and establishes authenticated QUIC; Ping succeeds.
3. Stop C after A–B connects. Verify the existing A–B connection and Ping remain usable.
4. Run a second compatible coordinator and stop the first during a later attempt. Verify the existing coordination service tries its eligible alternative without parallel per-target loops.
5. Turn off or withhold STUN provider declarations. Verify no provider-less request loop appears and ordinary Direct/Relay behavior remains intact. With a provider, check that observations remain unverified and expire.
6. Run existing Circuit Relay recovery and DCUtR tests. Verify relay fallback remains available after an unsuccessful upgrade and an ordinary direct connection does not increment DCUtR success.

These diagnostic commands use loopback exceptions and must not be used to claim NAT traversal. External tests should record both peer-side logs, AutoNAT state, observed mapping, provider and coordinator loss, Relay fallback, and DCUtR tracer events on genuinely separate networks.

Manual v0.5.9 verification ran `scripts/test-automatic-connectivity.sh` against three separate headless CLI processes. The user confirmed that A and B coordinated through C with their ordinary direct path blocked, connected without issuing the manual `coordinate` command, and passed libp2p Ping. This validates process-level local behavior only.

## Deferred field testing for v0.5.10

- Verify Direct TCP and QUIC recovery between genuinely separate networks, including changed local interfaces and changed external UDP mappings.
- Measure STUN observations and provider failover through real NATs; confirm stale observations expire and that observed endpoints remain distinct from verified public reachability.
- Exercise automatic coordination with real public candidates, coordinator loss, multiple eligible coordinators, and cancellation during a slow direct dial.
- Verify Circuit Relay fallback and DCUtR upgrades across NAT/CGNAT, including relay loss, reservation renewal, and preservation of existing streams.
- Identify the intermittent zero-attempt DCUtR integration timeout documented in `dcutr-test-stabilization.md`. It remains a blocker for public release; three passing local repeats do not resolve it.
- Record cases where no common reachable entry point, coordinator, Relay, or direct path exists and verify Recovery settles into bounded backoff rather than an active retry loop.

No WAN, NAT, or CGNAT result is inferred from the loopback CLI test.
