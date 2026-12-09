# Connection Coordination Protocol

## Peer-assisted genesis extension

The local stage documented in [Peer-assisted genesis](peer-assisted-genesis.md)
also invokes this same protocol for an explicit target Peer ID after ordinary
Core Connect fails. Current candidate collection may refresh observations over
already-authenticated Control connections and inherits the caller/session
deadline. Coordinated dialing first permits ordinary outbound QUIC, then the
simultaneous mode, within the existing bounded plan. A reverse authenticated
connection can satisfy a locally failed dial before its deadline. No message,
signature domain, trust policy, protocol ID or registry-disclosure expansion
is introduced. The historical v0.5.8 flow below describes the original baseline.

## Scope

The coordination service supplements libp2p DCUtR and existing Relay paths. It exchanges short-lived endpoint candidates and prepares a bounded direct QUIC connection attempt. It does not replace discovery, Recovery, DCUtR, Relay, or the Data Plane. Starting in v0.5.9, the existing Recovery worker invokes the service automatically after ordinary libp2p dialing fails and only when usable local candidates and a connected compatible coordinator exist. The manual command remains available for diagnosis.

Any connected peer that supports the protocol and is already connected to both endpoints can coordinate one session. There is no required coordinator account, central server, or persistent coordinator. The coordinator forwards endpoint-signed offers and relative timing only; it cannot sign candidates for either endpoint or authenticate a resulting connection.

## Wire protocol and authentication

The stream protocol is `/pornaul/connection-coordination/1.0.0`. Its version is fixed by the libp2p protocol ID. Messages are JSON, limited to 16 KiB, strictly decoded (unknown fields and trailing JSON are rejected), and exchanged on authenticated libp2p streams with five-second stream deadlines. The remote peer ID is taken from the secured stream, never from the JSON body.

Each endpoint offer contains a random session ID, endpoint Peer ID, intended other endpoint Peer ID, random nonce, bounded relative TTL, at most 12 candidate addresses, the endpoint public key, and a signature. The signature covers a domain-separated canonical JSON representation of the complete offer except the signature itself. Receivers derive the Peer ID from the included public key and verify both the signature and the intended session/endpoint pair. Candidate multiaddresses must end with that endpoint's Peer ID. A signature establishes who made a hint; it does not prove the address is currently reachable.

Candidate timestamps are informational. Freshness uses local receipt time and a TTL no greater than the session lifetime, so peers do not need synchronized wall clocks. Offers are valid for at most 20 seconds. Completed and failed session IDs are retained for a bounded replay window. Per-peer request rate, global active sessions, per-peer sessions, message size, candidate count, dial concurrency, and dial duration are bounded.

No session candidate, nonce, signature, or schedule is placed in `/pornaul/control/1.0.0`, DHT records, or propagated peer state. Control State advertises only the static coordination capability and protocol identifier.

## Message flow and state

1. Endpoint A selects one known target B and up to three already-connected peers that advertise the coordination capability.
2. A sends its signed QUIC candidate offer to coordinator C over the authenticated stream A–C.
3. C verifies A's offer and requires an existing authenticated connection to B. C asks B, over B–C, for an endpoint offer specifically addressed to A's session.
4. B returns its own signed offer. C verifies it and stores bounded candidate hints with local receipt-time expiry.
5. C sends the signed offer pair and a relative delay to B first. B acknowledges readiness and schedules a direct attempt.
6. C returns the same signed pair to A with the remaining delay, adjusted for the coordinator round trip. A and B then make a bounded simultaneous direct QUIC dial using their existing libp2p QUIC transport/socket.
7. The direct connection is authenticated by libp2p Peer IDs. Each endpoint reports a bounded result to C. A successful result updates the local session view, but does not claim NAT traversal in general.

States are `pending`, `candidate exchange`, `awaiting readiness`, `scheduled`, `connecting`, and terminal `connected`, `failed`, `cancelled`, or `expired`. There is one active local session per target, a bounded global and per-peer session cap, cancellation through the caller or node context, and a short terminal retention period. If the selected coordinator fails before scheduling, the caller may try another currently connected candidate. v0.5.8 does not continuously retry or automatically start this work from Recovery.

## Candidates and socket reuse

The candidate manager supports local, Identify-observed, STUN-derived, AutoNAT-verified, and relay-path categories. Each record carries transport, address family, source, priority, verification label, local receipt/expiry, and the local UDP socket ID and generation when applicable. Replacement is bounded to 12 candidates per peer and 256 peer sets. A stale or expired candidate is not returned for a plan.

Only direct UDP/QUIC-v1 candidates are used by the v0.5.8 connection plan. The coordinator and endpoints do not open a new UDP socket: the dial uses libp2p's QUIC transport and the same shared UDP endpoint used by the STUN service. STUN-derived endpoints remain `unverified`; a STUN Binding response is not evidence of inbound reachability. AutoNAT-confirmed addresses remain separately labeled. Private, loopback, link-local, unspecified, and multicast candidates are not exchanged in production. Explicit `-relay-diagnostic` mode permits loopback candidates only, for local protocol tests. The separate `-stun-diagnostic` mode may permit private candidates for its selected STUN test scenario; it does not change production reachability.

Relay candidates remain a separate fallback hint and are not treated as direct candidates or successful routes. Existing relay connections and streams are not closed by a coordination attempt. `network.WithForceDirectDial` and libp2p simultaneous-connect context options keep this plan direct-only while preserving libp2p's transport security and authentication. In the explicit local Relay Diagnostic test, the temporary direct-block exception is limited to the selected peer and IPv4/IPv6 loopback addresses; it cannot permit private LAN or public addresses.

## Integration boundaries

- **Control Protocol:** advertises static support only; candidate and session traffic remain private to the coordination stream.
- **STUN / QUIC:** STUN observations are optional candidate hints bound to the shared UDP socket. No second socket or public STUN dependency is introduced.
- **DCUtR:** remains libp2p's standard relay-to-direct upgrade. Coordination is a complementary explicit plan and does not claim a DCUtR tracer success.
- **Recovery:** one existing cancellable Recovery attempt first uses regular libp2p dialing, then may ask the service to try eligible connected coordinators. An already working relay or direct connection is retained. Exponential backoff belongs to Recovery; active session, candidate, and dial limits remain here.
- **Next-Hop Routing:** a successful authenticated direct connection becomes a normal live neighbor under existing network notifications. Candidate offers alone never create a route.
- **Diagnostics:** the TUI reports coordinator count, session failures, pre-session request rejections, candidate counts and filter reasons, transport, and failure reason. A rejected request is counted separately from a session that was created and later failed. Session data is local and bounded.

## Manual v0.5.8 verification

Manual testing used three independent local CLI processes and profiles. A and B connected to C while reciprocal `-relay-block-direct` rules prevented a direct connection. The `coordinate <peer-id>` command exchanged candidates through C, established an authenticated direct QUIC connection, and libp2p Ping succeeded. After C was stopped, the existing direct A–B connection and Ping remained available. The reproducible loopback commands are in the [README manual test](../README.md#local-connection-coordination-test).

This verifies the local coordination flow only. It does not demonstrate traversal through WAN NAT or CGNAT; that testing remains assigned to v0.5.10.

## Limitations

The local three-node integration test validates message authentication, candidate exchange, scheduling, and direct QUIC connection on loopback. It does not prove operation through real NAT/CGNAT, restrictive filtering, endpoint-dependent mappings, or a WAN. Both endpoints still require a usable control path to a coordinator, and an endpoint must have a current usable candidate. If no connected peer reaches both endpoints, this protocol cannot bootstrap itself.

## NAT.3 architecture checkpoint

The current v1 protocol remains unchanged. Its strict decoder and signed message contract are not extension points for adding Invite entry points. The NAT.3 audit found that v3 Invite checks do not invoke coordination, and Recovery can only coordinate through currently connected peers. The v1 coordinator also needs an authenticated path to the target before it can obtain the target's signed offer.

NAT.3 implementation is active on `feature/nat-3-distributed-coordination`. It adds an unpinned Interactive Invite v4/Accept v4 contract and a separately versioned Coordination v2 service. The current source reuses the existing Host and bounded worker owners; coordinator opt-in and session/recipient-bound grants are explicit. The user path is `invite v4` plus universal `connect <URL>` in both TUI and Automation CLI/IPC. Local protocol and loopback integration tests exist; the A–L lab matrix and major-checkpoint validation remain in progress. See [NAT.3 Distributed Coordination plan](nat-3-distributed-coordination-plan.md) for the audited gaps, state machine, limits, and required A–L evidence.
