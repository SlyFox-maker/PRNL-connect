# PRNL Connect Handoff

## Working state — NAT.4 TCP Hole Punching

This worktree is `feature/nat-4-tcp-hole-punching`, based on `e39f8ce8e96484001202f8141875718e779ca7ae`. Pinned libp2p DCUtR supports TCP simultaneous open and is enabled in the normal Core. The local Core fixture confirms tracer-reported Relay→Direct TCP, authenticated target identity, Control/Ping/Chat, and retained Relay after direct-path closure or DCUtR failure. The requested UDP-unavailable NAT↔NAT fixture is unsupported by the current lab: UDP blocking is namespace-wide and would also disable Relay transport. This NAT experiment is NOT RUN and is carried into the NAT.8 Grand Challenge. Details: `docs/reports/nat-4-tcp-hole-punching.md`. No WAN or full suite was run. Merge requires approval; NAT.5 is not started.

## Stable project and evidence

NAT.3 is completed and integrated on main. Canonical architecture, decision history and preserved Data Plane refs are in [PROJECT_CONTEXT](PROJECT_CONTEXT.md); stages and Grand Challenge obligations are in [ROADMAP](ROADMAP.md) and [detailed roadmap](docs/roadmap.md).

NAT.3 current-code v4 WAN Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair with authentication, target proof, Direct QUIC IPv4, Control and bidirectional Ping/Chat. Full Go suite, vet, targeted Race and platform builds passed on code `7fe1cf599dde251e7a7750be43190b9bd0415a0e`. Physical Windows runtime is NOT RUN. See the [canonical evidence](docs/reports/nat-3-final-integration-wan-validation.md).

NAT.2 mixed-version 3/4 is historical and remains an explicit NAT.8.2 item; do not reinterpret it as full PASS or rerun it during ordinary stages. Independent WAN coordinator/Relay, alternate-coordinator Recovery and in-flight grant cancellation remain Grand Challenge obligations. Freeze refs, Data Plane branches, profiles and caches are preserved.
