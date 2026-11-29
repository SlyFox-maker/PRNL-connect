# Distributed STUN Service

## Scope

v0.5.7 adds optional STUN Binding service and client support over the UDP socket already used by libp2p QUIC. It reports the external UDP address observed by a provider. It does not prove that this address accepts arbitrary inbound traffic, establish a peer connection, or coordinate a hole punch. Circuit Relay and the existing direct/relay connection behavior remain independent.

The service is decentralized: eligible peers announce bounded STUN service candidates in the existing authenticated Control Protocol state. There is no mandatory public STUN vendor or central coordinator. Initial participants still need an invitation, entry point, or another existing path by which to exchange Control State.

## Components and lifecycle

1. **UDP Socket Manager** obtains a QUIC `ConnManager` from the installed go-libp2p version. After the host has created its QUIC listeners, it opens `SharedNonQUICPacketConn` handles for those listeners. These handles use libp2p's existing packet demultiplexer, so STUN packets and QUIC packets share the same bound UDP socket and port. If no QUIC listener exists, STUN service/client status is unavailable; the implementation must not silently create a second socket and reuse its observation as a QUIC candidate.
2. **STUN Engine** accepts only bounded RFC 8489 Binding Requests, returns XOR-MAPPED-ADDRESS, and correlates client responses by the 96-bit transaction ID and expected server endpoint. Each socket has one cancellable reader. Closing the node cancels STUN work and closes the shared handles before the libp2p host.
3. **Reachability records** keep Local UDP Endpoint, Observed External UDP Endpoint, Advertised UDP Candidate, and Verified Reachable Endpoint distinct. An observation records the socket family, provider Peer ID, provider endpoint, observation time, and expiry. STUN results expire and are never copied into AutoNAT's confirmed state.
4. **Provider discovery** consumes optional, bounded STUN declarations in Control State. Old peers omit the field and remain compatible. Provider declarations are untrusted hints. A client selects a small number of fresh candidates, probes them with bounded concurrency and per-provider backoff, checks transaction IDs and response source, and can try another candidate after timeout or malformed response. Successful response means that provider answered this probe; it is not proof of general public reachability.
5. **TUI Snapshot** reads the core's thread-safe STUN snapshot. It reports policy, service readiness, known/selected providers, local socket and observed endpoint, source/age/TTL, request counters, failures, and rate limits. AutoNAT IPv4/IPv6 status stays separate.

## Service policy

- **Auto** is the default. It may serve when there is fresh evidence that the specific UDP/QUIC listener is reachable and local resource limits permit service. It does not require an existing STUN provider, so the first suitable node can activate the service. TCP reachability alone is never sufficient. Automatic deactivation first stops admitting new STUN requests and keeps the UDP socket open for QUIC.
- **Enabled** permits local service even before an external reachability result exists. The node may expose only public-looking UDP candidates as *unverified* hints, never private, loopback, link-local, or diagnostic addresses. The UI must say `unverified` until a real request or supported reachability check confirms service behavior. Enabled does not override AutoNAT state.
- **Disabled** stops responding and suppresses local STUN service declarations. It does not disable ordinary QUIC, TCP, discovery, Control Protocol, Relay, or other peers' STUN clients.

Active service, policy mode, local listener, candidate announcement, AutoNAT reachability, and successful response to an independent probe are separate facts. A public TCP address cannot qualify an endpoint for this UDP service.

## Control Protocol and trust

The existing `/pornaul/control/1.0.0` JSON state gains an optional STUN declaration. It has a capability/version, policy-independent service state, a bounded list of UDP candidates, and a revision/time marker. Existing decoders ignore the new optional field; new decoders accept old states without it. Schema changes, maximum field counts, address validation, and peer-identity checks are recorded in `docs/control-protocol.md`.

The authenticated stream identifies the peer that made a declaration, but does not prove that a UDP endpoint belongs to that peer. STUN responses are accepted only for an outstanding random transaction ID and from the endpoint being probed. The candidate remains a peer-specific observed service endpoint, not a routing authorization. No STUN metadata is gossiped through DHT records, and it contains no credentials or user history.

## Packet and resource limits

- Accept Binding Request only; reject malformed, unsupported, or over-limit packets without response.
- Bound STUN packet size, pending transactions, provider list, observation count, and observation TTL.
- Use both global and per-source-IP token buckets. Responses are small, rate-limited, and do not include arbitrary payloads or third-party addresses.
- Never let a request select a target to scan or reflect to. A Binding response contains only the observed source endpoint of that request.
- Bound provider probes to a small worker count, per-provider exponential backoff with jitter, request timeout, and node context cancellation.
- Store STUN metrics as counters/snapshots; do not retain unbounded raw packets or addresses.

STUN does not authenticate a peer. Random transaction IDs and endpoint matching reduce off-path spoofing, while subsequent libp2p connections must still authenticate Peer ID normally. Remote announcements are hints and do not become verified routes or neighbours.

## AutoNAT interaction and bootstrap

AutoNAT answers whether a libp2p address can be reached through its own checks; a STUN Binding response answers which source address a particular provider observed. They are not interchangeable. The STUN client may run while reachability is Unknown, but its result remains `observed · unverified`. It cannot turn a private or loopback address into a public one.

Auto mode requires independent UDP reachability evidence, but not a pre-existing provider or another provider's declaration. A node with a confirmed public UDP/QUIC endpoint can become the first automatic provider. If no externally usable UDP endpoint or shared entry path exists, the service cannot guarantee first contact. An unavailable distributed STUN service must never block TCP/QUIC connections or ordinary network operation.

## Later connection coordination

STUN candidate gathering is a prerequisite that can help v0.5.8 Connection Coordination. That later stage may exchange short-lived candidates and schedule checks over an already authenticated Control Protocol or Relay path. v0.5.7 does not implement synchronized hole punching, ICE, DCUtR changes, NAT mapping, or a fallback to hidden third-party STUN servers. STUN alone is not NAT traversal.

## Current limitations

- AutoNAT v2's UDP/QUIC reachability evidence depends on available libp2p observers and may remain Unknown.
- An advertised candidate or successful STUN reply does not guarantee that another peer's network permits the same path.
- Mapping/filtering can vary by source port, destination, NAT layer, and time.
- No mechanism can guarantee direct connectivity through restrictive CGNAT, blocked UDP, or without any common entry/relay path.
- Router/firewall changes (UPnP, NAT-PMP, PCP) are not performed.

## Local verification

Run the automated package tests with the repository's existing Go caches:

```sh
GOMAXPROCS=1 go test -p=1 ./internal/stunservice ./internal/control ./internal/node
```

The Binding engine tests use a loopback packet socket and verify request/response matching, counters, and bounded rate state. Loopback results are test-only and are never eligible for Control Protocol announcements. For a local peer-to-peer diagnostic, start the target and initiator with `-stun-diagnostic`; set the target to `-stun-mode enabled`, connect them over QUIC, then enter `stun <peer-number|peer-id>` in the initiator's command mode (`:`). The one-shot request uses only that connected peer's authenticated ControlState UDP/QUIC listen addresses. The mapped endpoint is displayed as `diagnostic · observed, unverified`; it cannot affect AutoNAT, Auto-mode eligibility, or advertised public addresses. For a production-style test, use two independent hosts and inspect `Overview → Distributed STUN`. `Enabled` does not force an address to be advertised; only public-looking endpoints reported and confirmed by libp2p can be candidates. External NAT reachability still requires a third-party network test and is not claimed by local tests.
