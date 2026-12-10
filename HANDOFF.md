# PRNL Connect Handoff

## Working state — NAT.5 HTTPS/WSS Relay: IMPLEMENTED / PARTIALLY VALIDATED

This worktree is `feature/nat-5-https-wss-relay`, based on main checkpoint `3cec88b816ea2c46872331691fb4a6d5dada7128`. NAT.5 is locally implemented and partially validated; merge, push, and NAT.6 have not been authorized. Detailed evidence is in [`docs/reports/nat-5-https-wss-relay.md`](docs/reports/nat-5-https-wss-relay.md).

NAT.5.1 changes WSS trust to autonomous Peer-ID-bound TLS using the pinned libp2p TLS identity extension. Secure WSS listeners need no DNS, CA, or manual cert/key; clients verify the exact expected Peer ID and then retain the independent libp2p Peer ID handshake. A bounded in-memory manager rotates certificates on a later TLS handshake without restarting Core. Optional WebPKI mode remains available. TCP, QUIC, WebTransport, and WebRTC remain registered. Signed v4 coordinator entries can include WSS underlays; Invite v3 and target candidate policy remain unchanged. WSS is an underlay to existing Coordination/Relay v2; target sessions remain Relayed, never Direct. It still requires an existing discovered, reachable endpoint and does not solve NAT by itself.

The first v4 lab attempt exposed a confirmed omission: coordinator candidate collection and verification excluded WSS, leaving no WSS coordinator entry. A narrow correction admits WSS only for signed v4 coordinator underlays. The autonomous WSS NAT↔NAT lab then passed both Invite directions with target authentication/session proof, Control, bidirectional Ping/Chat, WSS packet evidence, and blocked direct TCP/UDP peer canaries; target paths were Relay v2. Targeted tests also pass negative identity/certificate cases, parallel peer dials, resumption/rotation, and bounded clock checks. The initial retry was INCONCLUSIVE before network attempts due to a harness SNI derivation mismatch, corrected in the harness. WAN validation of the current NAT.5.1 checkpoint is NOT RUN: its source SHA has not been authorized for feature-branch publication for Git-native remote build. NAT.4's failed TCP DCUtR remains open for Grand Challenge.

The separate preliminary Direct Connectivity Benchmark is complete. Its outcomes and unsupported approximate Linux NAPT models remain in [`docs/reports/nat-5-direct-connectivity-benchmark.md`](docs/reports/nat-5-direct-connectivity-benchmark.md). This evidence does not change NAT.5's partial-validation status or start NAT.6.

Final local NAT.5.1 checks pass on the fixed tree: full Go suite, full vet, targeted WSS Race, 57 lab unit tests, isolated NAT↔NAT Invite v4 Relay in both orientations, and Linux/Windows amd64 builds. The shared TCP/WSS listener omission is fixed and recorded in the Regression Knowledge Base. Physical Windows runtime is NOT RUN. WAN is NOT RUN for NAT.5.1 because its exact source checkpoint has not been authorized for publication to the feature branch for Git-native remote build.

## Stable project and evidence

NAT.3 is completed and integrated on main. Canonical architecture, decision history and preserved Data Plane refs are in [PROJECT_CONTEXT](PROJECT_CONTEXT.md); stages and Grand Challenge obligations are in [ROADMAP](ROADMAP.md) and [detailed roadmap](docs/roadmap.md).

NAT.3 current-code v4 WAN Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair with authentication, target proof, Direct QUIC IPv4, Control and bidirectional Ping/Chat. Full Go suite, vet, targeted Race and platform builds passed on code `7fe1cf599dde251e7a7750be43190b9bd0415a0e`. Physical Windows runtime is NOT RUN. See the [canonical evidence](docs/reports/nat-3-final-integration-wan-validation.md).

NAT.2 mixed-version 3/4 is historical and remains an explicit NAT.8.2 item; do not reinterpret it as full PASS or rerun it during ordinary stages. Independent WAN coordinator/Relay, alternate-coordinator Recovery and in-flight grant cancellation remain Grand Challenge obligations. Freeze refs, Data Plane branches, profiles and caches are preserved.
