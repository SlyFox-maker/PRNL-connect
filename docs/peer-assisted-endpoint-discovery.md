# Distributed Peer-Assisted Endpoint Discovery

## Purpose and trust boundary

PRNL can now ask an already-connected, authenticated Direct peer what endpoint it currently sees for the requester on that same connection. Any ordinary `peer` can act as an observer; the observer does not need AutoNAT Public reachability, Bootstrap, Relay, or STUN-provider status. The response is an **observed, unverified hint**. It is not proof that another machine can dial the endpoint and does not change local or remote AutoNAT state.

The existing libp2p Identify event already supplies `ObservedAddr` and is the preferred source when a fresh Identify observation arrives. The pinned go-libp2p Identify API does not provide an on-demand refresh method for an unchanged connection. The additional request is therefore a bounded freshness operation over the existing `/pornaul/control/1.0.0` stream, not a replacement for Identify.

## Request and validation

The requester sends `observe_endpoint` with its own Peer ID and a cryptographically random request ID. The responder verifies the claimed ID against the authenticated libp2p connection and reports only that connection's current remote multiaddress, transport, address family, direction, and timestamp. The request cannot name a third-party subject. No endpoint probes are sent to an address supplied by a peer.

The request uses an existing Direct `network.Conn`, `WithNoDial`, and the normal Control Protocol negotiation. It cannot create a connection or silently fall back to a Relay. Both endpoints verify the authenticated Peer ID, request ID, direct connection type, address/transport/family agreement, valid nonzero port, direction, timestamp, and a 30-second freshness bound. Relay, DNS, malformed, and stale observations are rejected. Observation requests are limited to three direct peers per invite refresh, 1.2 seconds per request, four seconds total, two concurrent local requests, one request per peer per 15 seconds, and a one-minute replay window. The Control stream retains its 16 KiB message and five-second deadline limits.

## Candidate use

Fresh observations are stored only in the local Reachability snapshot with observer provenance and the current local network generation. They are not persisted in Peer Registry, sent through DHT, gossiped in Control State, or included with observer identities in invite payloads. The Advanced Invite v2 collector reuses the existing wire values `source=identify` and `claim=observed-unverified`; its schema is unchanged. The issuer signs its own candidate list as before. Interactive Invite and Accept call the same Advanced Invite candidate collector, so they receive the same bounded refresh.

The candidate must match the local address family and transport. For TCP, the requester must have accepted the connection and its local port must match an active TCP listener; an outbound ephemeral TCP source port is never advertised as a listener. For QUIC, the connection must match the current libp2p shared UDP socket and socket generation. Network-generation changes stale the observation. Private, loopback, link-local, and special-use candidates remain excluded from production invitation and coordination policy. Even a global-looking observation remains unverified and subject to the existing candidate policy.

Fresh QUIC observations can refresh local Connection Coordination candidates. Recovery requests observations only when its normal direct and DHT attempts have failed, a compatible coordinator is connected, and the local coordination candidate set is empty. It reuses the existing Recovery worker, per-peer request cooldowns, cancellation, and native libp2p backoff. There is no periodic polling worker and no global observation gossip. If there are no connected Direct neighbors, the feature cannot obtain a fresh peer-assisted observation.

## Tests and limits

Local integration tests cover a regular Direct observer with `Private` reachability and a regular Direct observer with `Unknown` reachability, independent observations from multiple peers, authenticated subject/observer binding, TCP inbound-listener matching, rejection of outbound TCP ephemeral endpoints, QUIC shared-socket matching, relay-path rejection, freshness and network-generation invalidation, rate limits, invite candidate integration, and observer-ID omission from the invite. Local tests use loopback and synthetic public-looking candidate data; they do not demonstrate Internet reachability, endpoint-independent NAT mapping, or usability from an uninvolved peer.

On NATs with endpoint-dependent mapping, an endpoint observed by peer A may differ from the endpoint used toward peer B. Filtering policy can also prevent a new receiver from reaching it. Multiple matching observations do not establish endpoint-independent mapping. Keep Relay or another working path when available; do not remove it based on an observation.

## WAN validation

In the v0.5.13.4 WAN run, A (Arch) and B (Pornaul VM) had an authenticated Direct QUIC connection while C (VPS2) was offline. An Interactive Invite created during that interval contained one fresh QUIC/IPv4 candidate labelled `source=identify` and `claim=observed-unverified`; it was about eight seconds old when inspected. The invite did not contain the observer's identity, and the raw endpoint and Peer IDs are intentionally omitted from this report.

The code path performs the bounded peer-assisted refresh during invite candidate collection, but the current invite provenance intentionally reuses the Identify label and the headless log does not emit a distinct refresh-result event. Consequently this run proves that a fresh unverified candidate was available to the invite while C was off, but it does **not** prove that the candidate was newly produced by the peer-assisted RPC rather than a recent Identify event. B reported IPv4 Public reachability in this run; it therefore does not validate a Private/Unknown observer behind NAT.

No additional clean-profile receiver was available, so the invite was not imported or accepted. There is no evidence from this run that an uninvolved peer could dial the candidate, and the existing A↔B connection is not a new-connection result. The full conditions and caveats are recorded in [Autonomous Recovery v0.5.13.4](autonomous-recovery-v0.5.13.4.md).

The implementation permits an ordinary authenticated Direct neighbor to serve as an observer without requiring Bootstrap, Relay, STUN-provider role, or Public reachability. This is an architectural property of the request path; WAN operation specifically with a Private/Unknown observer remains unverified.
