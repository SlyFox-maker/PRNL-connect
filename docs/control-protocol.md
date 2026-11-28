# Pornaul Control Protocol 1.0.0

The control plane uses authenticated libp2p streams with protocol ID `/pornaul/control/1.0.0`. It carries node declarations only. It does not carry user traffic.

Each stream carries one JSON request and one JSON response. For `get_state`, the requester sends its authenticated Peer ID and closes its write side; the responder verifies the ID against the libp2p connection and returns `state`. Other request types are described below. Both sides apply a 5 second stream deadline. Each JSON message is limited to 16 KiB. Malformed, oversized, unknown type, or identity mismatched messages are rejected.

Request:

```json
{"type":"get_state","peer_id":"<requester Peer ID>"}
```

Response:

```json
{"type":"state","state":{"peer_id":"<responder Peer ID>","version":"0.3.3","roles":["peer","bootstrap"],"capabilities":["dht","ping","control"],"control_protocols":["/pornaul/control/1.0.0"],"proxy_protocols":[],"transports":["libp2p-tcp"],"listening_multiaddresses":["/ip4/127.0.0.1/tcp/4001/p2p/<responder Peer ID>"],"revision":1,"incarnation":"<random per-process ID>"}}
```

Roles are an array so a node can activate several at once. This release reports `peer` for every node and additionally `bootstrap` when that role is active. `relay` and `exit` are not advertised. Proxy protocols are empty. Revision starts at `1` and increases once per committed role change; repeated assignments leave it unchanged. `incarnation` changes on each process start so a lower revision after a restart can be accepted. Older peers without this optional field still work with `get_state`.

Version 0.3.3 adds `state_changed` (current authenticated state, `ack` response) and `sync` (`sync_result` response). A sync carries current state, up to 16 third-party `peers` hints and 16 `routes` advertisements. Each hint has `peer_id`, optional IPv4/IPv6 multiaddresses, revision, and optional incarnation; it is never treated as authenticated state of that third party. Each route has destination and advertising Peer IDs, a path vector, hop count, cost, `control` or `data` plane, revision, expiry, `reachable` or `withdrawn` state, and a transit permission claim. A receiver binds the advertiser to the authenticated immediate sender and rejects loops, stale revisions, excessive hops, and invalid expiry. Claims do not prove transport availability or transit permission. The current runtime advertises only a direct route to itself on the Control Plane, with transit disabled.

Role or public listening-address changes notify currently connected neighbors. A bounded periodic sync (45 seconds, up to eight neighbors per cycle) repairs missed updates. Received hints are not re-gossiped, preventing unbounded broadcast. Each message remains limited to 16 KiB and a 5 second stream deadline. Each direct sender is limited to 32 requests per 10 seconds; rate-limit state is capped at 256 senders. Old peers can continue using `get_state` even if they reject the new message types.

Bootstrap role changes keep the libp2p host, Peer ID, identity, listening addresses, DHT instance, discovery, and existing connections. All nodes use libp2p DHT `ModeAutoServer`, which follows libp2p reachability events: it serves DHT requests when reachability is unknown or public and acts as a client when reachability is private. The Bootstrap role is only an entry-point declaration; any reachable peer can be used as an entry point by supplying its full multiaddress as the bootstrap peer hint. Control Protocol and discovery run on every node regardless of roles. `Snapshot.DHTServing` reports the presence of the DHT server stream handler separately from the role; `Snapshot.Reachability` is currently `unknown` because no independent reachability reading is exposed by the application. The capability `dht` means protocol support, not current service availability. An unavailable role or a closed node rejects changes without updating the declaration. Relay and Exit remain unsupported.

Received declarations are untrusted metadata. The response Peer ID must match the authenticated remote connection, but capabilities, roles, and addresses are not proof of service availability. A cache contains the most recently validated declaration. On connection, each side requests the other's state. `ControlState` requests a fresh declaration explicitly.

Future transport negotiation and private access exchange are specified separately in [Transport Negotiation and Access Exchange](transport-negotiation.md). The current one-request/one-response protocol does not implement that exchange.
