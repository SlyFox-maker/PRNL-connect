# PRNL Connect Handoff

## Working state — NAT.4 TCP Hole Punching

This worktree is `feature/nat-4-tcp-hole-punching`. The tested code checkpoint `431b870dc7481c9d4bcde7831d18db3ee0e4b46d` is published at the same feature ref; `main` and Freeze tags are unchanged. The follow-up WAN and laboratory evidence is in `docs/reports/nat-4-tcp-hole-punching.md`.

WAN dual-transport v4 passed over Direct QUIC in Arch→Ubuntu, including exact target authentication, session proof, Control, bidirectional Ping/Chat, controlled disconnect, Recovery, and preserved QUIC. A reverse v4 session passed warm on the recovered pair. TCP-only v4 was attempted in both orientations but is inconclusive: no UDP socket meant no observed candidates and no dial attempts. Do not call it a TCP connection failure.

The isolated v4 TCP Relay flow passed in both Invite directions with target proof, applications, and Relay preservation. The targeted root-cause follow-up found raw TCP simultaneous open works in the Linux conntrack NAPT approximation: source port 45173 was preserved across both NATs, both sockets reached `ESTABLISHED`, payloads exchanged, and no RST was seen. The earlier PRNL capture’s RSTs came from the participant sides, not demonstrably from NAT; pinned libp2p’s outbound TCP transport uses `SO_LINGER(0)`, so endpoint RSTs are consistent with a socket closed after an upgrade failure. The exact PRNL upgrade failure remains unresolved. A standalone libp2p `Connect` passed authenticated Direct TCP, but its packet capture missed the target flow and both reported directions were outbound, so it does not prove simultaneous open. TCP-only v4 with no UDP observation, prior authenticated TCP Identify path, port mapping, or Relay reservation correctly has no eligible candidate and makes no dial attempt; this is a cold-NAT topology limitation, not a failed TCP dial. Focused Go regressions passed. No production defect was confirmed. See `docs/reports/nat-4-tcp-hole-punching.md`. Do not merge or start NAT.5. Preserve the persistent remote research repository, SHA-keyed build, Go caches, and ignored lab binary.

## Stable project and evidence

NAT.3 is completed and integrated on main. Canonical architecture, decision history and preserved Data Plane refs are in [PROJECT_CONTEXT](PROJECT_CONTEXT.md); stages and Grand Challenge obligations are in [ROADMAP](ROADMAP.md) and [detailed roadmap](docs/roadmap.md).

NAT.3 current-code v4 WAN Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair with authentication, target proof, Direct QUIC IPv4, Control and bidirectional Ping/Chat. Full Go suite, vet, targeted Race and platform builds passed on code `7fe1cf599dde251e7a7750be43190b9bd0415a0e`. Physical Windows runtime is NOT RUN. See the [canonical evidence](docs/reports/nat-3-final-integration-wan-validation.md).

NAT.2 mixed-version 3/4 is historical and remains an explicit NAT.8.2 item; do not reinterpret it as full PASS or rerun it during ordinary stages. Independent WAN coordinator/Relay, alternate-coordinator Recovery and in-flight grant cancellation remain Grand Challenge obligations. Freeze refs, Data Plane branches, profiles and caches are preserved.
