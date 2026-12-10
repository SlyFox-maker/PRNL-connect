# PRNL Connect Handoff

## Working state — NAT.5 HTTPS/WSS Relay: IMPLEMENTED / PARTIALLY VALIDATED

This worktree is `feature/nat-5-https-wss-relay`, based on main checkpoint `3cec88b816ea2c46872331691fb4a6d5dada7128`. NAT.5 is locally implemented and partially validated; merge, push, and NAT.6 have not been authorized. Detailed evidence is in [`docs/reports/nat-5-https-wss-relay.md`](docs/reports/nat-5-https-wss-relay.md).

NAT.5 adds opt-in TLS-validated WSS listeners using pinned libp2p WebSocket transport and preserves TCP, QUIC, WebTransport, and WebRTC registration. Signed v4 coordinator entries can include a public, current-generation WSS underlay candidate; Invite v3 and v4 target candidate policy remain unchanged. Authenticated WSS is an underlay to existing Coordination/Relay v2; target sessions remain Relayed, never Direct. The lab's ephemeral CA is trusted only inside isolated task-owned processes. Production clients use normal system certificate validation; relay operators provision certificate/key paths and restart Core to load renewed certificates.

The first v4 lab attempt exposed a confirmed omission: coordinator candidate collection and verification excluded WSS, leaving no WSS coordinator entry. A narrow correction admits WSS only for signed v4 coordinator underlays. The NAT↔NAT WSS lab then passed both Invite directions with target authentication/session proof, Control, bidirectional Ping/Chat, verified WSS handshake counters, and blocked direct TCP/UDP peer canaries; target paths were Relay v2. A matched v4 no-WSS run passed over the existing non-WSS Relay path, including Relay preservation after failed DCUtR. WAN WSS validation is NOT RUN because no authorized public WSS Relay hostname/certificate fixture was available. NAT.4's failed TCP DCUtR remains open for Grand Challenge.

The separate preliminary Direct Connectivity Benchmark is complete. Current Invite v4 passed Direct QUIC in both directions for Public↔Public and both NAT↔Public placements. In the tested approximate Linux NAPT model, cold Direct NAT↔NAT timed out at one layer per side, at heterogeneous one-vs-two-layer depth, and under 40 ms / 1% loss. Authenticated coordinator links did not produce a target Direct session in the matched base and impairment cells; the grant flow was not triggered. Exact filtering-policy combinations, shared CGNAT, and jitter remain unsupported for Core. See [`docs/reports/nat-5-direct-connectivity-benchmark.md`](docs/reports/nat-5-direct-connectivity-benchmark.md). This preliminary evidence does not change NAT.5's partial-validation status or start NAT.6.

## Stable project and evidence

NAT.3 is completed and integrated on main. Canonical architecture, decision history and preserved Data Plane refs are in [PROJECT_CONTEXT](PROJECT_CONTEXT.md); stages and Grand Challenge obligations are in [ROADMAP](ROADMAP.md) and [detailed roadmap](docs/roadmap.md).

NAT.3 current-code v4 WAN Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair with authentication, target proof, Direct QUIC IPv4, Control and bidirectional Ping/Chat. Full Go suite, vet, targeted Race and platform builds passed on code `7fe1cf599dde251e7a7750be43190b9bd0415a0e`. Physical Windows runtime is NOT RUN. See the [canonical evidence](docs/reports/nat-3-final-integration-wan-validation.md).

NAT.2 mixed-version 3/4 is historical and remains an explicit NAT.8.2 item; do not reinterpret it as full PASS or rerun it during ordinary stages. Independent WAN coordinator/Relay, alternate-coordinator Recovery and in-flight grant cancellation remain Grand Challenge obligations. Freeze refs, Data Plane branches, profiles and caches are preserved.
