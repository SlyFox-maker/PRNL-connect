# NAT.4 — TCP Hole Punching validation

Base: `e39f8ce8e96484001202f8141875718e779ca7ae`. Branch: `feature/nat-4-tcp-hole-punching`.

Pinned go-libp2p v0.50.0 includes transport-aware DCUtR and TCP simultaneous open. PRNL enables `libp2p.EnableHolePunching` by default. Existing Relay-to-Direct upgrade uses that service; TCP candidates are supported by Invite Genesis. No independent puncher or dependency was warranted. PRNL custom Coordination direct candidate plans remain QUIC-only; that path is distinct from libp2p DCUtR negotiated across an authenticated Relay connection.

Test changes require the relay-upgrade fixture to confirm a non-limited direct TCP connection after tracer-confirmed DCUtR, and add v4 TCP-only Genesis proof coverage. Ordinary direct TCP Genesis is measured separately from hole punching.

PASS: `GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/node -run '^(TestLocalDCUtRUpgradeThroughRelay|TestLocalDCUtRFailurePreservesRelay)$' -count=1 -v`. The TCP-only relay fixture observed tracer-confirmed DCUtR success, a non-limited direct TCP connection to the expected authenticated Peer ID, Control, Ping, and Chat. After closing the direct connection, the Relay path remained available and carried Ping and Chat. A separate test-only direct-peer gate forced DCUtR failure; Relay remained and carried Ping and Chat. This gate validates fallback behavior, not NAT behavior.

Previously completed at checkpoint `76f28ac`: broader focused Genesis/transport tests, targeted Race on both DCUtR relay tests, and Coordination candidate/three-peer tests passed. The TCP transport assertion uses the established `libp2p-tcp` classifier.

The requested NAT↔NAT topology with UDP unavailable between target peers was **UNSUPPORTED / NOT RUN** in the existing lab. `python3 -B -m lab.cli scenarios` reports `extreme-udp-unavailable` as unsupported because UDP-only blocking and TCP fallback are not implemented. The current `block-udp` namespace action blocks all UDP, including the target-to-Relay path, so it cannot prove a TCP punch while retaining Relay. The kernel NAT fixture is an NAPT approximation, not independently configurable mapping/filtering behavior. No lab infrastructure was added. Carry this exact topology into NAT.8 Grand Challenge.

The local fixture uses real Core/libp2p hosts and TCP listeners over isolated loopback with controlled Relay/test gates. It proves the Relay→Direct TCP DCUtR code path and Relay fallback behavior, not TCP traversal through heterogeneous NAT or WAN effectiveness. Full Go suite, vet, cross-build, WAN and physical Windows were not run; no production Go code/dependency changed. Merge awaits approval; NAT.5 not started.
