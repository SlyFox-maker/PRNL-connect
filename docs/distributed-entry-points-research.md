# Distributed Entry Points — v0.5.11.7

**Status:** local implementation and integration tests. No WAN test was run for this stage. The shared `pornaul-main` DHT still cannot be scoped to only the authorized A/B/C identities, so the previously documented WAN diagnostic restriction remains in force.

## Finding

PRNL already treated Bootstrap as a startup hint rather than a special DHT role. Every node creates the same `/pornaul` Kademlia DHT with `ModeAutoServer`, uses the existing Routing Discovery namespace, accepts Control Protocol exchanges, and runs one Recovery worker over the bounded per-identity Peer Registry. Recovery can try configured entry points, recent direct peers, relay paths, and fresh routing hints. When ordinary dialing fails and the DHT has routing peers, the same worker can use `FindPeer` to refresh an address. Any successful connection is still authenticated by libp2p against the requested Peer ID before it becomes a live neighbor.

The audit found one restart gap. Control Exchange can give A a peer hint for B from authenticated neighbor C, and this hint is saved with B's addresses, revision, source peer ID, and receipt time. At registry load, records are deliberately demoted to `historical`. The prior eligibility rule then rejected B when A had never connected to B directly and the hint did not come from DHT or explicit configuration. The saved address appeared in Peers but could not serve as an alternative entry point after restart.

## Implemented change

`historicalRecoveryEligible` now admits an address record if its source is a valid authenticated-neighbor Peer ID distinct from the target and the hint was received within the existing 24-hour `recoveryHistoryLifetime`. This only makes the record a candidate. The existing Recovery address policy still filters every endpoint by provenance, freshness, transport, address scope, and diagnostic-mode restrictions. A third-party hint remains unverified; it does not declare public reachability or a live connection. The eventual libp2p dial must authenticate the expected target Peer ID.

Configured/manual entries, recent direct success, and source-limited DHT hints retain their existing rules and TTLs. Registry capacity remains 256 peers and the persisted file remains capped at 1 MiB. Recovery remains a single cancellable worker with per-peer exponential backoff and jitter, bounded dial concurrency, and the existing libp2p dial backoff. No new scheduler, DHT record, Control message, database, dependency, or global peer score was added.

## Entry-point eligibility and selection

| Record | Recovery treatment |
| --- | --- |
| Configured or manually imported full multiaddress | Retained as an explicit hint; parsed, checked for its embedded Peer ID and usable IP/port, then dialed through the existing libp2p path. |
| Recent authenticated direct connection | Reusable as a historical endpoint within the existing successful-address and Recovery history lifetimes. This records past success from this node, not universal inbound reachability. |
| Fresh Control peer hint from a connected neighbor | Eligible after restart for at most 24 hours from its most recent received hint. It remains an unverified address claim and must pass Recovery policy. |
| DHT peer-routing/provider result | Kept separately as an indirect routing hint, with existing source-specific 30-minute or 5-minute TTL and maximum of eight addresses. |
| Arbitrary old registry address | Not a candidate without a recent direct success, valid fresh neighbor hint, explicit configuration, or valid routing hint. |

The existing worker orders recent successful peers first, then explicit entries, freshness, and stable Peer ID ordering. It attempts one eligible candidate at a time. A failure advances that peer's exponential cooldown so another eligible candidate can be tried; it does not fan out to every saved participant. A successful connection triggers the existing DHT bootstrap call and Discovery continues through its normal cancellable loop. Existing connections remain available while alternatives are considered.

Addresses learned through a third party are not proof of endpoint availability. Recovery rejects inappropriate private, loopback, virtual-interface, unspecified, link-local, multicast, shared-address-space, and otherwise disallowed destinations under the current policy. Local loopback use in the added topology test is explicitly gated by `RelayDiagnostic` and is not a production reachability exception.

## Existing mechanisms retained

- **Dynamic Bootstrap:** the role does not select a different DHT protocol or server mode. All nodes run Control Protocol and Discovery; the DHT's `ModeAutoServer` follows libp2p reachability policy.
- **Persistent Registry:** per-identity local storage keeps bounded peer addresses, successful direct endpoints, address provenance, and routing hints. Restored routes and peer connections are unverified until re-established.
- **Control Exchange:** a connected neighbor may share a small set of recent direct peer hints. Private/local endpoints are filtered from ordinary propagation. Hints are learned only from an authenticated stream but are not signed by the hinted target.
- **Persistent Rendezvous:** DHT `FindPeer` and provider discovery remain separate sources of fresh hints. Neither makes a route or proves reachability.
- **Smart Recovery:** the existing worker controls attempts, backoff, new-address wakeups, direct/relay/coordination strategies, cancellation, and status reporting.
- **Network configuration:** `network.json`, profile settings, and CLI entry points remain portable bootstrap hints. Import/export still excludes local-only, diagnostic, and unconfirmed claims.

## Comparison with other P2P systems

These systems provide design context only; their source code and protocols were not copied.

| System | Observed approach | Implication for PRNL |
| --- | --- | --- |
| [go-libp2p Kad-DHT](https://github.com/libp2p/go-libp2p-kad-dht/tree/v0.43.0) | Bootstrapping populates the routing table; later peer routing and refresh use known DHT peers. Provider discovery and `FindPeer` have different semantics. | Use the existing DHT and Discovery, preserve source/TTL distinctions, and do not treat DHT results as live connectivity. |
| [HyperDHT](https://github.com/holepunchto/hyperdht) / [Hyperswarm](https://github.com/holepunchto/hyperswarm) | Bootstrapping accepts one or more known DHT nodes; the documented isolated deployment needs a persistent node, and its bootstrap node must be reachable. | Multiple entry hints help resilience, but do not remove the need for at least one reachable initial path. |
| [Tox specification](https://github.com/TokTok/spec/blob/master/spec.md) / [c-toxcore](https://github.com/TokTok/c-toxcore) | Joining starts from a well-known bootstrap node; the DHT is self-organizing after joining, with separate relay and NAT-traversal behavior. | Distinguish first join from re-entry. PRNL's current work targets returning identities; it does not claim Cold Join without an invitation or reachable entry. |
| [Jami distributed network](https://docs.jami.net/user/jami-distributed-network.html) / [OpenDHT](https://github.com/savoirfairelinux/opendht) | Jami documents a persistent node cache for reconnecting after the first session and also documents a configurable default bootstrap service. | Local durable peer hints are useful, but do not imply the network can recover from a total partition. |
| [Iroh](https://github.com/n0-computer/iroh) | Endpoint address lookup is extensible and carries endpoint and relay information; relays can establish an initial path while direct connectivity is attempted. | Keep typed address sources and direct/relay paths distinct. This is a comparison, not a reason to replace libp2p. |
| [ZeroTier](https://docs.zerotier.com/faq/relaying/) | The documentation distinguishes direct peer links from relay through root infrastructure. | A distributed overlay still needs a functioning rendezvous/relay path when peers cannot connect directly. |
| [BitTorrent BEP 5](https://www.bittorrent.org/beps/bep_0005.html) | DHT nodes keep known-good routing peers and distinguish responsive contacts from merely learned contacts. | Discovery is not evidence of a usable connection; responsiveness and address history should remain local, bounded state. |

The architecture remains intentionally simpler than a global reputation system or generic ICE agent. The candidate source and address are locally bounded; only authenticated libp2p connections establish neighbor state.

The policy in this v0.5.11.7 stage note was extended in v0.5.11.8: Peer Registry identity history now survives address expiry, while direct endpoint candidates use their separate seven-day freshness bound. Authenticated-neighbor hints retain their 24-hour freshness bound and repeated identical hints do not renew it. See [Long-Term Recovery Research](long-term-recovery-research.md).

## Validation

- Added a unit test for a fresh persisted third-party peer hint, expiry, self-source rejection, and invalid source rejection.
- Added a three-node local integration test: A and B first join through C; a diagnostic-only direct gate prevents A from connecting to B; A receives and saves B's hint through C; A and C stop; A restarts with its previous profile while B remains online; A recovers through ordinary peer B, verifies its stable Peer ID, restores Control State and a DHT routing peer, and pings B. B has no Bootstrap role. The loopback exception is explicit test-only configuration.
- The test uses OS-selected local TCP ports and does not contact external peers or claim WAN/NAT/CGNAT reachability.

The precise fix addresses Recovery eligibility after registry load. It does not guarantee that a saved endpoint remains current, that a third-party hint is honest, or that a path exists after a total partition. If every saved endpoint is stale and no live DHT, Discovery, Relay, coordinator, or direct route can provide new information, recovery cannot manufacture connectivity. First-join Cold Join and broader WAN validation remain outside this stage.

## References in the repository

- [Persistent Rendezvous](persistent-rendezvous-research.md)
- [Smart Recovery](smart-recovery-research.md)
- [Persistent Recovery](persistent-recovery-research.md)
- [Portable Network Configuration](network-config.md)
- [Real Network Testing](real-network-testing.md)
