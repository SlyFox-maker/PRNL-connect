# PRNL CONNECT Glossary

- **AutoNAT reachability:** libp2p's observation of whether the local host or an individual address can be reached externally. `Unknown` means there is insufficient evidence; a listening socket alone is not proof of public reachability.
- **Bootstrap:** an optional entry-point declaration and connection hint. It does not control the network or determine DHT service mode.
- **Circuit Relay v2:** libp2p transport that carries a secure peer connection through a volunteer Relay node. A reservation is required for the receiving participant.
- **Admission Control:** a Relay's local decision to accept or refuse a new reservation or circuit under its configured capacity and libp2p resource limits. A role claim does not guarantee admission.
- **Relay policy mode:** local Auto, Enabled, or Disabled setting. Auto may activate Relay Service only after confirmed public reachability and conservative local capacity and demand checks; the policy mode and active Relay role are separate facts.
- **Reservation TTL:** the maximum lifetime of one Relay reservation before renewal or expiry; libp2p clients manage renewal.
- **Control Plane:** authenticated libp2p connections, discovery, DHT, role and reachability declarations, and routing candidates. It does not carry user internet traffic.
- **DCUtR:** libp2p Direct Connection Upgrade through Relay. It coordinates a direct connection attempt over an established relay circuit. Only a successful DCUtR tracer result is reported as a hole-punch success.
- **Direct connection:** a current authenticated libp2p connection that does not use `/p2p-circuit`. It may arise from an ordinary dial or DCUtR; its presence alone does not prove NAT traversal.
- **Mixed connection:** one participant currently has both Direct and Relayed connections to the same peer. libp2p prefers a direct connection for new streams.
- **Reachability claim:** network status declared by a remote peer. It is authenticated to that peer's identity but remains untrusted as evidence of actual connectivity.
- **Relayed connection:** a current authenticated libp2p connection whose multiaddress contains `/p2p-circuit`. A relay address retained in the registry is only a dial hint until connected again.
- **Route candidate:** a bounded Control Plane path record. `direct` and `relayed` statuses require a verified live neighbor connection; a candidate is not user-traffic forwarding.
- **Entry point:** a full libp2p multiaddress used as a connection hint. Any reachable participant can be one; it is not a central authority or proof that the address remains available.
- **Portable network invitation (`network.json`):** a versioned file containing supported network/protocol identifiers and entry-point hints. It contains no device identity or local profile data.
- **Peerstore restoration:** placing a validated address in libp2p's address book as a dial hint. It does not mean the peer is connected or reachable.
- **Zero-configuration startup:** reusing a saved profile or automatically creating a peer profile from a valid invitation. It does not guarantee connectivity when all entry points and relays are unavailable.
