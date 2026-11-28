# Next-Hop Routing Foundation (v0.3.3)

Each node keeps its own view of peers and chooses the next hop locally. A sender does not carry a complete network map or choose transports for subsequent hops. This release computes route candidates only; there is no multi-hop forwarding service or user traffic transport.

## Local records

The in-memory peer registry holds Peer ID, version, roles, capabilities, control and proxy protocols, implemented transport IDs, IPv4/IPv6 multiaddresses, information source, last observation, revision, process incarnation, and confidence (`direct`, `indirect`, or `historical`). `direct` means the declaration came over an authenticated libp2p connection to that peer; it does not mean the peer is connected now. Indirect hints carry only Peer ID, addresses, revision, and incarnation and are never promoted to authenticated metadata without contacting that peer. The libp2p Peerstore holds addresses learned from authenticated state. Indirect addresses remain in the registry and are not automatically dialed; an explicit `Connect` action may try them, with libp2p authenticating the resulting remote Peer ID.

The separate neighbor registry holds only active direct connections. It tracks local and remote transport IDs, verified connection transport, per-transport connection counts, control-plane status, RTT, last check, and explicit transit flags. The runtime recognizes `libp2p-tcp` and `libp2p-quic-v1` only when a libp2p connection actually uses them. No Xray, WireGuard, Relay, Exit, or data-plane transport is advertised. The transit flags remain false because forwarding is not implemented.

Route candidates hold destination, next hop, local transport, plane, hop count, cost, source, expiry, revision, path vector, and verification state. Multiple next hops and multiple local transports per next hop can be stored for a destination. Selection requires a live compatible local transport, a connected next hop, unexpired verified route, and an explicit service grant for any transit hop. Lower cost wins, then fewer hops. A remote node's later transport choices are not part of local route selection. Disconnection invalidates candidates through that neighbor; a withdrawal removes the candidate. Route revisions and expiry reject stale replay, and path vectors reject local or repeated Peer IDs. The maximum path is eight remote hops. Runtime advertisements describe only the sender itself, so a route through another node cannot become verified until a forwarding service exists and is explicitly allowed. Unit tests use mock grants solely to test future selection logic.

## Persistent format

Named profiles use `pornaul/profiles/<name>/network-state.json` in the user config directory. Without a profile, the registry uses `<identity path>.network.json`. The top-level JSON object is:

```json
{"schema":1,"peers":[{"peer_id":"...","version":"0.3.3","roles":["peer"],"capabilities":["dht","ping","control"],"control_protocols":["/pornaul/control/1.0.0"],"proxy_protocols":[],"transports":["libp2p-tcp"],"addresses":["/ip4/127.0.0.1/tcp/4001/p2p/..."],"source":"...","last_seen":"2026-01-01T00:00:00Z","revision":1,"incarnation":"...","confidence":"direct"}],"routes":[],"revisions":[]}
```

The file is limited to 1 MiB, 256 peers, 512 route candidates, and 512 short-lived revision tombstones (the `revisions` array). A temporary file in the same directory is synchronized and renamed into place. Peers older than seven days, expired routes, and expired tombstones are omitted. Tombstones retain withdrawal revisions across restarts until their bounded expiry. Corrupt or unsupported files are left untouched and generate a load error event; saving is disabled for that process so the original file is not overwritten. On load, all peer records become `historical`; routes become unverified and neighbors are empty. There is no persisted connection or transit permission. The file contains public metadata only and uses restrictive permissions where supported.

## Scope

The DHT and Routing Discovery continue to find direct peers independently of Bootstrap roles. The Control Protocol exchanges limited hints and self-route claims with direct neighbors. A route claim is information about possible reachability, not authority to forward Control Plane or Data Plane traffic. Future Exit selection will use a separate resource reachability cache described in [resource reachability](resource-reachability.md).

Future transport access is negotiated only with each node's own next hop; see [transport negotiation](transport-negotiation.md). Route candidates never carry transport credentials.
