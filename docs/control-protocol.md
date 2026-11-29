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

In v0.5.1 the optional `reachability` state contains `global`, `ipv4`, `ipv6` (`unknown`, `public`, or `private`), `source` (`none`, `stale`, `autonat-v1`, or `autonat-v2`), `updated_at`, and up to 16 `public_addresses`. A change to observed status or confirmed public addresses increases the state revision and notifies direct neighbors. AutoNAT v1 supplies only global status. AutoNAT v2 supplies address-specific results; only successful checks of public IPv4/IPv6 literals can enter `public_addresses`. Every declared public address must carry the authenticated sender's Peer ID. Invalid, private, oversized, or mismatched addresses are rejected. Reachability is still an untrusted assertion by the sender, not proof of connectivity for the receiver. The receiver keeps it in the peer/neighbor registry as reported metadata and does not bypass recovery backoff or connection checks. See [Network Reachability](network-reachability.md).

In v0.5.2, `relay` may appear beside `peer` and `bootstrap` in the roles array. `relay-client-v2` indicates transport support; `relay-service-v2` indicates that the service handler was started. The optional boolean `relay_service_ready` becomes true after the service successfully handles at least one reservation. None of these declarations proves that a remote peer can reach the relay; AutoRelay checks the protocol and reservation itself. Control streams explicitly use libp2p's limited-connection allowance, so state exchange works over a Circuit Relay v2 connection while retaining the existing stream size and timeout limits. See [Circuit Relay](circuit-relay.md).

In v0.5.4, a peer hint may contain a full public circuit multiaddress. Validation binds the **last** `/p2p/<destination Peer ID>` to the hint's `peer_id`; the earlier `/p2p/<Relay Peer ID>` identifies the relay. Such a hint is an unverified dial candidate, not proof of an active reservation. Private or loopback diagnostic circuit paths are never included in third-party hints or advertised as public ControlState addresses. There is no JSON schema or size-limit change.

Received declarations are untrusted metadata. The response Peer ID must match the authenticated remote connection, but capabilities, roles, and addresses are not proof of service availability. A cache contains the most recently validated declaration. On connection, each side requests the other's state. `ControlState` requests a fresh declaration explicitly.

Future transport negotiation and private access exchange are specified separately in [Transport Negotiation and Access Exchange](transport-negotiation.md). The current one-request/one-response protocol does not implement that exchange.
