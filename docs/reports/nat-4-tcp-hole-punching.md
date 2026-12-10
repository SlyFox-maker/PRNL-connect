# NAT.4 — TCP Hole Punching validation

Status: **not merge-ready; TCP DCUtR failure remains unresolved**. The tested code checkpoint is `431b870dc7481c9d4bcde7831d18db3ee0e4b46d` on `feature/nat-4-tcp-hole-punching`. That exact feature ref is published. `main` remains `e39f8ce8e96484001202f8141875718e779ca7ae`; no tag or release changed. This follow-up changes documentation only; no production source or dependency changed.

## Builds and WAN validation

Both standard Linux binaries were built from the exact checkpoint with clean VCS metadata. The Arch build SHA-256 is `5b22d3f3f94c7a6284bd8b66ef7df3ce3f550a2aa1d42eee36a8291ae1ba87a7`; the native Pornaul build SHA-256 is `c9b1bb1649a1ed7310f1dffa36a3e18e73729f4083633443ab56a99c225b9ec8`. Both reported `vcs.revision=431b870dc7481c9d4bcde7831d18db3ee0e4b46d` and `vcs.modified=false`. The ignored lab binary SHA-256 is `ca9da3b6e97a5ed48db2e72874055045be4678072d644e9bb7b057f4b395aa5e`.

The WAN runs used only task-owned short XDG profile roots, Cloudflare as the sole eligible external STUN provider, Russian providers denied, port mapping disabled, and Relay disabled. In the dual-transport run, on-demand Cloudflare observations provided candidates; no Russian or other provider was queried. Cores and IPC were checked across separate local/SSH invocations; both task-owned daemons were stopped cleanly. No panic/fatal or OOM-kill was observed. No user process, profile, identity, firewall, route, or system network setting was changed.

| Scenario | Result | Evidence |
| --- | --- | --- |
| TCP-only v4 Genesis, Arch invite → Ubuntu | **INCONCLUSIVE — no candidate setup** | Invite/Accept and explicit identity confirmation completed. Both sides had `candidate_count=0`, `attempts=0`, no UDP socket, no STUN request, and no authenticated connection. No TCP dial or application check could run. |
| TCP-only v4 Genesis, Ubuntu invite → Arch | **INCONCLUSIVE — no candidate setup** | Same result in the reverse orientation: accepted v4 workflow, zero candidates and attempts; responder remained waiting and initiator became unreachable. Ping, Chat, and Recovery were skipped because there was no authenticated path. |
| Dual-transport v4, Arch invite → Ubuntu | **PASS — Direct QUIC/IPv4** | Exact target Peer ID, authenticated session proof, and Control passed. Ping passed both ways at about 253 ms RTT; acknowledged Chat passed both ways. The observed connection was Direct QUIC, not TCP. |
| Controlled disconnect and Recovery | **PASS** | After the Arch side disconnected the task peer, Recovery reconnected the exact target over Direct QUIC. The status returned to connected and showed direct QUIC paths. |
| Dual-transport v4, Ubuntu invite → Arch after Recovery | **PASS — warm session only** | The reverse v4 Invite/Accept authenticated on the already connected pair and the Direct QUIC path remained. This is not an independent cold-direction run; no fresh TCP-only path was available. |
| WAN TCP DCUtR through an independent Relay | **NOT RUN** | The two authorized machines did not provide an independent third Relay path for this scenario. No third-party Relay was used. |

TCP-only Genesis is therefore **not a demonstrated TCP connection failure**. With TCP listeners only, the current pipeline produced no usable endpoint candidates; the external STUN client needs a UDP socket and a UDP observation cannot safely stand in for a TCP NAT mapping. Enabling UDP only to manufacture a candidate would not prove TCP reachability, so that was not done. The working dual-transport result confirms that v4, authentication, proof, applications, Recovery, and QUIC remain functional at this checkpoint.

## Invite v4 TCP Relay laboratory results

The corrected `udp-unavailable` fixture uses two independently NATed participants, a task-local coordinator/Relay, the production `invite v4` / `connect <URL>` IPC path, and a target-pair UDP guard with two-way drop canaries. The coordinator is entered over TCP, so the signed v4 messages contain current TCP candidates. The lab binary SHA-256 is recorded above. Linux nftables/conntrack mapping and filtering remain **APPROXIMATED**.

| Invite direction | v4 Relay/authentication/application flow | TCP DCUtR | Relay after failure |
| --- | --- | --- | --- |
| A → B | **PASS** — target authentication, coordinator grant, session proof, Control, bidirectional Ping/Chat, cleanup | **FAILED**; no authenticated Direct TCP | **PASS** |
| B → A | **PASS** — target authentication, coordinator grant, session proof, Control, bidirectional Ping/Chat, cleanup | **FAILED**; no authenticated Direct TCP | **PASS** |

The reverse orientation closes the previously missing laboratory v4 integration cell. A targeted packet diagnostic then found the failure phase varies across runs:

- With the default libp2p TCP reuseport behavior, a peer TCP flow showed the SYN, simultaneous SYN-ACK, and ACK handshake across both WAN and LAN sides of the NATs. Both peers then sent RST shortly afterward. The libp2p tracer still reported `dcutr_failed`; no authenticated Direct TCP path formed and Relay remained usable.
- In one earlier run, target SYN-ACK was not observed. A controlled repeat with `LIBP2P_TCP_REUSEPORT=false` also showed target peer SYNs but no peer SYN-ACK and no Direct TCP. Relay and the v4 application flow remained available.
- The packet and aggregate conntrack evidence does not retain the raw 4-tuples. It cannot prove that every observed candidate port matched the intended TCP listener, nor identify which libp2p upgrade stage caused the RST. No production defect is confirmed.

## Failure diagnosis

The evidence does not support a single confirmed root cause:

- **NAT mapping/filtering:** not a universal blocker in this fixture. One default-reuseport TCP handshake crossed both NAT interfaces, while other attempts did not. Aggregate conntrack counts do not associate a specific observed endpoint with a specific target tuple. The approximate Linux NAPT model cannot represent all router behaviors.
- **TCP endpoint and socket reuse:** pinned go-libp2p v0.50.0 implements DCUtR with `network.WithSimultaneousConnect`; its default TCP transport uses reuseport when supported. Disabling `LIBP2P_TCP_REUSEPORT` removed peer SYN-ACK in the controlled repeat. Reuseport materially affects whether this model reaches the TCP handshake, but enabling it did not complete the authenticated libp2p connection.
- **Timing:** repeated attempts and native dial backoff were present; one run reached TCP handshake only after earlier failed attempts. This suggests timing and mapping state affect individual attempts, but does not explain the immediate post-handshake reset by itself.
- **Laboratory model:** conntrack NAPT is only an approximation, so the result cannot be generalized to real routers or operator networks. The captured handshake and RST are real packets within this isolated model, not an emulator-only claim.

TCP DCUtR therefore remains an **unresolved failure after variable TCP setup progress**. No production Core change was made, and no NAT restriction was weakened to obtain a pass. Existing QUIC, authenticated TCP Relay, and Relay preservation passed.

## Targeted root-cause investigation

Investigation checkpoint: local documentation checkpoint `6e5854188c39540baac5e241efa46f85cbd06293`; production source remains the published `431b870dc7481c9d4bcde7831d18db3ee0e4b46d`.

### A. TCP simultaneous open and post-handshake reset

| Probe | Result | What it establishes |
| --- | --- | --- |
| Minimal TCP simultaneous open without PRNL/libp2p, two independent NAT namespaces, seed `20261210` | **PASS in the Linux conntrack NAPT approximation** | Both peers bound a listener and outgoing TCP socket to the same task-local port with `SO_REUSEPORT`, then connected concurrently to the other peer's observed WAN endpoint. Packet capture correlated each LAN source port `45173` with the same WAN source port `45173`. Both sockets reached `ESTABLISHED`, exchanged a short payload, and no RST was captured. Cleanup passed. |
| Temporary standalone libp2p Host probe, seed `20261211`, TCP transport only | **INCONCLUSIVE for simultaneous open** | Both `Host.Connect` calls returned authenticated Direct TCP connections using the default libp2p security stack and the supplied opposite-role `WithSimultaneousConnect` contexts. The calls returned in about 3 ms, but router packet capture contained only its readiness canaries and both reported connection directions were outbound. This does not prove that the target flow traversed the NATs as a simultaneous open, so it is not counted as a hole-punch result. The temporary probe and binary were not retained. |

The raw probe rules out a universal TCP simultaneous-open failure in this particular virtual topology. It does not verify that the NAT model matches consumer routers, and it does not explain the PRNL DCUtR result. The earlier PRNL capture places the observed RST packets on the two participant sides of the NATs; it does not associate them with an exact 4-tuple or a specific socket. The router/NAT itself is therefore not shown to originate those RSTs.

Pinned go-libp2p `v0.50.0` sets `SO_LINGER(0)` on an outbound TCP socket before calling the transport upgrader. Its source explicitly documents that closing such a socket emits RST rather than FIN. This is consistent with endpoint-originated RSTs after an upgrade failure, but does not prove which upgrade step failed or which side first initiated teardown. Reuseport is active by default where supported; the earlier `LIBP2P_TCP_REUSEPORT=false` run removed peer SYN-ACK. The exact PRNL DCUtR failure therefore remains **unresolved between its candidate/timing/role integration and the TCP upgrade path**. No confirmed production defect was found, so no source change or regression-knowledge-base entry was justified.

### B. TCP-only Invite v4 candidate discovery

The `candidate_count=0`, `attempts=0` WAN result is a **confirmed limitation of the tested cold NAT topology**, not evidence of a failed TCP dial. `CreateInteractiveInviteV4` reuses `localInteractiveCandidateStateV3`, which obtains candidates through `CreateAdvancedInviteContext` and its common candidate collector. That collector may include a TCP candidate only from an eligible public literal TCP listener, confirmed AutoNAT address, fresh TCP Identify observation, an active port mapping, or a confirmed Relay reservation. A TCP Identify observation requires a pre-existing authenticated TCP connection. External PRNL STUN observations are UDP/QUIC candidates and cannot safely supply a TCP mapping.

In the tested TCP-only WAN setup, both nodes were behind NAT, had no UDP socket/STUN observation, no existing authenticated TCP path, no port mapping, and no Relay reservation. Thus neither side had a policy-approved endpoint from which to bootstrap cold Genesis. The collector correctly produced no candidates and the dial scheduler correctly made no attempts. Substituting a UDP observation or an unverified TCP endpoint would violate candidate provenance and would not establish that the TCP mapping is reachable. No candidate-policy bypass or production change is warranted for this topology.

### Focused regression checks

- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^(TestInteractiveV4DirectTCPGenesisProof|TestLocalDCUtRUpgradeThroughRelay|TestLocalDCUtRFailurePreservesRelay|TestAdvancedInviteCollectorDoesNotExportPrivateListeners|TestAdvancedInviteCollectorUsesFreshIdentifyEvidenceAndInvalidatesOldGeneration)$' -count=1` — **PASS**.
- `python3 -B -m lab.cli preflight` — **VERIFIED** before isolated probes; rootless namespace isolation available, no external access or host-network changes. Available memory was about 788 MiB, free swap about 4.8 GiB, memory-pressure full average about 2.1%, OOM-kill counter 0, and `/var/tmp` had about 17 GiB free.
- Raw TCP simultaneous-open probe — **PASS**, limited to the Linux conntrack approximation and the exact tested tuple.
- Standalone libp2p probe — **INCONCLUSIVE as a simultaneous-open test** for the capture/direction reasons above.
- WAN, full Go suite, `go vet`, cross-build, and a repeat of successful QUIC validation — **NOT RUN**. No production code changed and the task authorized only local targeted diagnosis.

All temporary probes, binaries, captures, and namespace holders created by this investigation were cleaned up. Persistent lab artifacts, Go caches, the research workspace, and the ignored `pornaul-lab` binary were preserved.

## Checks and cleanup

- `python3 -B -m unittest lab.test_lab -q` — **47 PASS** on the unchanged lab implementation from the accepted code checkpoint; not repeated because this follow-up changed no code.
- Corrected Invite v4 TCP Relay laboratory run, A→B — **PASS** application/session flow; DCUtR **FAILED**, Relay preserved.
- Corrected Invite v4 TCP Relay laboratory run, B→A — **PASS** application/session flow; DCUtR **FAILED**, Relay preserved.
- Targeted B→A packet diagnostic, default reuseport and `LIBP2P_TCP_REUSEPORT=false` — **INCONCLUSIVE** on root cause; packet-phase difference recorded above.
- WAN TCP-only v4 both directions — **INCONCLUSIVE** because candidate count and dial attempts were zero.
- WAN dual-transport v4, bidirectional application checks, Recovery — **PASS** over Direct QUIC.
- Resource preflight passed; memory pressure remained controlled and OOM-kill count stayed zero.
- No production Go source changed, so Go tests, Race Detector, `go vet`, and cross-builds were not repeated.

Raw packet captures, temporary Core logs, identities, and short-lived profiles were task-owned and removed after analysis. The persistent remote repository, SHA-keyed build, Go caches, and ignored lab binary were preserved. NAT.4 remains open; do not merge or start NAT.5 until TCP DCUtR is resolved or explicitly accepted as a limitation.
