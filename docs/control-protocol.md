# Pornaul Control Protocol 1.0.0

The control plane uses authenticated libp2p streams with protocol ID `/pornaul/control/1.0.0`. It carries node declarations only. It does not carry user traffic.

Each stream carries one JSON request and one JSON response. For `get_state`, the requester sends its authenticated Peer ID and closes its write side; the responder verifies the ID against the libp2p connection and returns `state`. Other request types are described below. Both sides apply a 5 second stream deadline. Each JSON message is limited to 16 KiB. Malformed, oversized, unknown type, or identity mismatched messages are rejected.

Request:

```json
{"type":"get_state","peer_id":"<requester Peer ID>"}
```

Response:

```json
{"type":"state","state":{"peer_id":"<responder Peer ID>","version":"0.5.1","roles":["peer","bootstrap"],"capabilities":["dht","ping","control","autonat-v2"],"control_protocols":["/pornaul/control/1.0.0"],"proxy_protocols":[],"transports":["libp2p-tcp"],"listening_multiaddresses":["/ip4/127.0.0.1/tcp/4001/p2p/<responder Peer ID>"],"revision":1,"incarnation":"<random per-process ID>","reachability":{"global":"unknown","ipv4":"unknown","ipv6":"unknown","source":"none","updated_at":"0001-01-01T00:00:00Z"}}}
```

Roles are an array so a node can activate several at once. This release reports `peer` for every node and additionally `bootstrap` when that role is active. `relay` and `exit` are not advertised. Proxy protocols are empty. Revision starts at `1` and increases once per committed role change; repeated assignments leave it unchanged. `incarnation` changes on each process start so a lower revision after a restart can be accepted. Older peers without this optional field still work with `get_state`.

Version 0.3.3 adds `state_changed` (current authenticated state, `ack` response) and `sync` (`sync_result` response). A sync carries current state, up to 16 third-party `peers` hints and 16 `routes` advertisements. Each hint has `peer_id`, optional IPv4/IPv6 multiaddresses, revision, and optional incarnation; it is never treated as authenticated state of that third party. Each route has destination and advertising Peer IDs, a path vector, hop count, cost, `control` or `data` plane, revision, expiry, `reachable` or `withdrawn` state, and a transit permission claim. A receiver binds the advertiser to the authenticated immediate sender and rejects loops, stale revisions, excessive hops, and invalid expiry. Claims do not prove transport availability or transit permission. The current runtime advertises only a direct route to itself on the Control Plane, with transit disabled.

Role or public listening-address changes notify currently connected neighbors. A bounded periodic sync (45 seconds, up to eight neighbors per cycle) repairs missed updates. Received hints are not re-gossiped, preventing unbounded broadcast. Each message remains limited to 16 KiB and a 5 second stream deadline. Each direct sender is limited to 32 requests per 10 seconds; rate-limit state is capped at 256 senders. Old peers can continue using `get_state` even if they reject the new message types.

Bootstrap role changes keep the libp2p host, Peer ID, identity, listening addresses, DHT instance, discovery, and existing connections. All nodes use libp2p DHT `ModeAutoServer`, which follows libp2p reachability events: it serves DHT requests when reachability is unknown or public and acts as a client when reachability is private. The Bootstrap role is only an entry-point declaration; any reachable peer can be used as an entry point by supplying its full multiaddress as the bootstrap peer hint. Control Protocol and discovery run on every node regardless of roles. `Snapshot.DHTServing` reports the presence of the DHT server stream handler separately from the role. The capability `dht` means protocol support, not current service availability. An unavailable role or a closed node rejects changes without updating the declaration. Relay and Exit remain unsupported.

In v0.5.1 the optional `reachability` state contains `global`, `ipv4`, `ipv6` (`unknown`, `public`, or `private`), `source` (`none`, `stale`, `autonat-v1`, or `autonat-v2`), `updated_at`, and up to 16 `public_addresses`. A change to observed status or confirmed public addresses increases the state revision and notifies direct neighbors. AutoNAT v1 supplies global status; the libp2p AutoNAT v1 server is enabled with the library's default bounded policy. AutoNAT v2 supplies address-specific results; only successful checks of public IPv4/IPv6 literals can enter `public_addresses`. A negative v2 result is address-specific and is never converted to global `private`; because the current wire enum has no `unreachable` value, that family is sent as `unknown` while the local Snapshot and address diagnostics retain `unreachable`. Every declared public address must carry the authenticated sender's Peer ID. Invalid, private, oversized, or mismatched addresses are rejected. Reachability is still an untrusted assertion by the sender, not proof of connectivity for the receiver. The receiver keeps it in the peer/neighbor registry as reported metadata and does not bypass recovery backoff or connection checks. See [Network Reachability](network-reachability.md).

In v0.5.2, `relay` may appear beside `peer` and `bootstrap` in the roles array. `relay-client-v2` indicates transport support; `relay-service-v2` indicates that the service handler was started. The optional boolean `relay_service_ready` becomes true after the service successfully handles at least one reservation. None of these declarations proves that a remote peer can reach the relay; AutoRelay checks the protocol and reservation itself. Control streams explicitly use libp2p's limited-connection allowance, so state exchange works over a Circuit Relay v2 connection while retaining the existing stream size and timeout limits. See [Circuit Relay](circuit-relay.md).

In v0.5.4, a peer hint may contain a full public circuit multiaddress. Validation binds the **last** `/p2p/<destination Peer ID>` to the hint's `peer_id`; the earlier `/p2p/<Relay Peer ID>` identifies the relay. Such a hint is an unverified dial candidate, not proof of an active reservation. Private or loopback diagnostic circuit paths are never included in third-party hints or advertised as public ControlState addresses. There is no JSON schema or size-limit change.

In v0.5.7, `state.stun` is an optional backward-compatible declaration with `supported`, `service_ready`, and at most eight `candidates`. Each candidate is a literal public IPv4/IPv6 UDP multiaddress (for example `/ip4/198.51.100.20/udp/4001`); TCP, QUIC suffixes, peer IDs, circuit paths, private, loopback, link-local, and DNS names are rejected. The authenticated Control stream identifies the announcing peer but does not authenticate ownership of the UDP endpoint. Candidates are untrusted probe hints; only a response matching an outstanding transaction and source endpoint is recorded as an observation, still not as AutoNAT proof or a route. Existing 16 KiB message and 5 second timeout limits remain unchanged.

## Peer-assisted endpoint observation (v0.5.13.4)

The protocol accepts an additive `observe_endpoint` request on the existing stream:

```json
{"type":"observe_endpoint","peer_id":"<requester's authenticated Peer ID>","request_id":"<32 hexadecimal characters>"}
```

The responder returns one of:

```json
{"type":"observation_result","request_id":"<same request ID>","observation":{"request_id":"<same request ID>","observer_peer_id":"<responder Peer ID>","subject_peer_id":"<requester Peer ID>","observed_multiaddr":"/ip4/203.0.113.10/udp/43000/quic-v1","transport":"quic-v1","address_family":"ipv4","connection_direction":"inbound","connection_type":"direct","observed_at":"<RFC3339 timestamp>"}}
```

or a fixed `observation_error` reason (`not-direct`, `unsupported-transport`, `non-literal-endpoint`, `unknown-connection-direction`, `invalid-endpoint`, `busy`). The example address is illustrative only; documentation/test ranges are not dial candidates.

This request is permitted only over an already-established Direct connection. The initiator uses `WithNoDial`; the responder reports only the authenticated stream connection's remote endpoint and cannot query another Peer ID. Requester and responder bind both claimed identities to the protected libp2p connection and match the random request ID. Address, transport, family, direction, nonzero port, and timestamp are validated; Relay paths, DNS names, malformed addresses, and observations older than 30 seconds are rejected. One request per peer is allowed every 15 seconds, replay IDs are retained for one minute, and a process allows at most two concurrent observations. Invite refresh asks at most three Direct neighbors, with a 1.2 second per-request deadline and a four second total limit. The generic Control limit of 32 requests per sender per 10 seconds, 256 sender cap, 16 KiB message limit, and five second stream deadline also apply.

The observation is local, ephemeral, and unverified. It does not alter AutoNAT, reachability, Relay/STUN readiness, or advertised Control state, and is never stored in Peer Registry or gossiped through DHT/Control hints. Candidate collection retains the existing Advanced Invite v2 `identify`/`observed-unverified` values, so the wire schema is unchanged. Observer Peer IDs are not placed in the invitation. TCP source ports are eligible only when the requester accepted the connection on a matching active listener; a TCP dialer's ephemeral port is rejected. QUIC requires a match to the requester's current shared UDP socket and socket generation. Private and loopback observations remain local and are filtered by ordinary production candidate policy. See [Distributed Peer-Assisted Endpoint Discovery](peer-assisted-endpoint-discovery.md).

Received declarations are untrusted metadata. The response Peer ID must match the authenticated remote connection, but capabilities, roles, and addresses are not proof of service availability. A cache contains the most recently validated declaration. On connection, each side requests the other's state. `ControlState` requests a fresh declaration explicitly.

Future transport negotiation and private access exchange are specified separately in [Transport Negotiation and Access Exchange](transport-negotiation.md). The current one-request/one-response protocol does not implement that exchange.

## Peer-assisted time observation (v0.5.17.4)

The optional `peer-time-observation-v1` capability enables a four-timestamp diagnostic exchange over the existing authenticated Control stream. It does not introduce a new protocol ID. A node schedules the exchange only after receiving a remote Control State that advertises this capability, and only while an authenticated connection already exists. The client uses `WithNoDial`; `WithAllowLimitedConn` permits an existing Circuit Relay connection. A legacy node that does not advertise the capability is not queried with the new message type.

Request:

```json
{"type":"time_observe","peer_id":"<authenticated requester Peer ID>","request_id":"<32 lowercase hex characters>","clock_request":{"schema_version":1,"wall_sent_at":"<RFC3339Nano>","network_generation":7}}
```

Success response:

```json
{"type":"time_observation","peer_id":"<authenticated responder Peer ID>","request_id":"<same request ID>","clock_observation":{"schema_version":1,"requester_peer_id":"<requester Peer ID>","responder_peer_id":"<responder Peer ID>","wall_sent_at":"<echoed RFC3339Nano>","responder_received_at":"<RFC3339Nano>","responder_sent_at":"<RFC3339Nano>","responder_processing_ns":1200000,"request_network_generation":7,"responder_generation_start":12,"responder_generation_end":12}}
```

The request ID is 16 random bytes encoded as 32 lowercase hexadecimal characters. The requester records its send/receive wall times, monotonic elapsed times and clock epochs locally. The responder reports its receive/send wall times, monotonic processing duration, and network generation at both ends. Monotonic values are never transmitted. Both claimed Peer IDs are checked against the protected stream; response ID and echoed timestamp/generation must match the pending request. A changed generation, local wall jump, inconsistent remote wall/monotonic interval, invalid timestamp, replay, excessive RTT or uncertainty rejects the measurement. Bounded error codes are `busy`, `rate-limited`, `network-changed`, `clock-unstable`, and `unsupported`.

The extension inherits the 16 KiB message cap, five-second stream deadline, authenticated connection identity check and generic Control limit of 32 requests per sender per 10 seconds. Additional limits are two in-flight Control observations, one request per peer per 60 seconds, at most eight sent and eight served per rolling minute, 256 tracked peers, and four recent request IDs per peer with one-minute replay retention. The single node worker has a bounded queue and is cancelled during node shutdown. The estimator stores only the latest sample per peer, up to 32 peers, for at most ten monotonic minutes. Samples are neither persisted nor gossiped.

For timestamps `t1` (request send), `t2` (responder receive), `t3` (responder send), and `t4` (requester receive), the displayed peer-relative offset is `((t2 - t1) + (t3 - t4)) / 2`; a positive value means the responder appears ahead. RTT is measured locally with the monotonic clock. Uncertainty is at least half the estimated path RTT plus timestamp tolerance to reflect unknown path asymmetry. The estimator uses an uncertainty-weighted median and bounded outlier filtering. Three agreeing authenticated identities may be labeled `peer-consensus`; authentication does not establish clock correctness or Sybil independence. No value can produce verified UTC or an anchored clock in this implementation.

This is diagnostic metadata only. It never changes system time or influences TLS certificate validation, Invite/session expiry, authorization, dialing, Discovery, Recovery, candidate ranking, or route selection. Older implementations retain existing behavior because the optional capability gates requests; the existing `State`, endpoint observation, and Invite schemas are unchanged. The new message types and their schema version are explicitly additive within Control Protocol `/pornaul/control/1.0.0`.
