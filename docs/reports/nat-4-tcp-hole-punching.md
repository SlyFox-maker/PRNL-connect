# NAT.4 — TCP Hole Punching validation

Base: `e39f8ce8e96484001202f8141875718e779ca7ae`. Branch: `feature/nat-4-tcp-hole-punching`.

Pinned go-libp2p v0.50.0 includes transport-aware DCUtR and TCP simultaneous open. PRNL enables `libp2p.EnableHolePunching` by default. Existing Relay-to-Direct upgrade uses that service; TCP candidates are supported by Invite Genesis. No independent puncher or dependency was warranted. PRNL custom Coordination direct candidate plans remain QUIC-only; that path is distinct from libp2p DCUtR negotiated across an authenticated Relay connection.

Test changes require the relay-upgrade fixture to confirm a non-limited direct TCP connection after tracer-confirmed DCUtR, and add v4 TCP-only Genesis proof coverage. Ordinary direct TCP Genesis is measured separately from hole punching.

PASS: `GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/node -run '^(TestLocalDCUtRUpgradeThroughRelay|TestLocalDCUtRFailurePreservesRelay|TestInteractiveV3DirectTCPProof|TestInteractiveV4DirectTCPGenesisProof|TestInteractiveV4UnpinnedConsentConnectAndProof|TestInteractiveV3AsymmetricGenesis|TestConnectFallsBackAcrossTransportAddressesFromOneInvitation)$' -count=1 -v`.

PASS: targeted Race on both DCUtR relay tests; Coordination candidate/three-peer tests PASS. First assertion attempt used incorrect helper label `tcp`; corrected to established `libp2p-tcp` classifier and reran successfully.

The fixture uses real Core/libp2p hosts and TCP listeners over isolated loopback with controlled Relay/test gates. This proves the selected code path, not heterogeneous NAT or WAN effectiveness. Full Go suite, vet, cross-build, WAN and physical Windows were not run; no production Go code/dependency changed. Merge awaits approval; NAT.5 not started.
