# PRNL Connect Handoff

## Working state — NAT.4 TCP Hole Punching

This worktree is `feature/nat-4-tcp-hole-punching`, based on `deceaa46045a0f56fbdb75b655870daf2cd36220`; a local follow-up checkpoint is being prepared. The selective target-pair UDP guard and packet capture are implemented. The first v4 run with a QUIC coordinator entry had no TCP candidate and timed out in both directions. A targeted A→B v4 run using the coordinator's TCP entry obtained a TCP candidate and passed authenticated Relay, coordinator grant, session proof, Control, Ping, Chat and cleanup. DCUtR failed: peer SYNs were seen at both NAT egresses, but no SYN-ACK or Direct TCP connection formed; Relay remained. Kernel NAPT is approximate. Corrected v4 B→A is not run.

The standard authorized SSH account was verified. The persistent remote research repository does not contain the current NAT.4 checkpoint and no SHA-keyed binary exists for it; `origin` does not advertise the feature branch. WAN v4 is therefore NOT RUN until the branch becomes fetchable for the approved Git-native build. Publishing that branch requires user approval. Do not substitute an unrelated remote SHA or transfer binaries. No user process/profile or server policy was changed.

Targeted lab unit tests pass (47). The NAT↔NAT v4 lab evidence and known limits are in `docs/reports/nat-4-tcp-hole-punching.md`. Next: only after branch-publication approval, fetch the exact local follow-up checkpoint in the persistent remote repository, build/reuse its SHA-keyed standard binary, then run the scoped WAN v4 checks. If no independent Relay endpoint can be formed from the two authorized devices, classify that DCUtR WAN item NOT RUN. No mixed-version matrix, global firewall/routes, merge or NAT.5.

## Stable project and evidence

NAT.3 is completed and integrated on main. Canonical architecture, decision history and preserved Data Plane refs are in [PROJECT_CONTEXT](PROJECT_CONTEXT.md); stages and Grand Challenge obligations are in [ROADMAP](ROADMAP.md) and [detailed roadmap](docs/roadmap.md).

NAT.3 current-code v4 WAN Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair with authentication, target proof, Direct QUIC IPv4, Control and bidirectional Ping/Chat. Full Go suite, vet, targeted Race and platform builds passed on code `7fe1cf599dde251e7a7750be43190b9bd0415a0e`. Physical Windows runtime is NOT RUN. See the [canonical evidence](docs/reports/nat-3-final-integration-wan-validation.md).

NAT.2 mixed-version 3/4 is historical and remains an explicit NAT.8.2 item; do not reinterpret it as full PASS or rerun it during ordinary stages. Independent WAN coordinator/Relay, alternate-coordinator Recovery and in-flight grant cancellation remain Grand Challenge obligations. Freeze refs, Data Plane branches, profiles and caches are preserved.
