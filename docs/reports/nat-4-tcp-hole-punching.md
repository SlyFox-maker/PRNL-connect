# NAT.4 — TCP Hole Punching validation

Status: **IMPLEMENTED / PARTIALLY VALIDATED; not a full pass**. The TCP DCUtR implementation is present, but authenticated Direct TCP upgrade through NAT was not established. Two fresh v4 NAT↔NAT runs localize their first direct attempts to a timing-sensitive failure at the receiving Linux NAT/conntrack boundary, before TCP security or mux negotiation. A separate earlier run reached the TCP handshake and then reset; the new evidence does not explain that later failure mode. The tested code checkpoint is `431b870dc7481c9d4bcde7831d18db3ee0e4b46d`; the investigation started at documentation checkpoint `db8c55646029cdc9b0eb7b08dd8bc9025a293d58`. The code diff from `431b870` through `db8c556` is documentation-only. No production source or dependency changed.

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

The reverse orientation closes the previously missing laboratory v4 integration cell. Across the earlier packet diagnostic and the two runs below, the observed failure phase varies: one run reached SYN/SYN-ACK/ACK before endpoint-side RST, while the two new runs failed before SYN-ACK. The latter localize a concrete failure mode but do not explain the earlier post-handshake reset. No production defect is confirmed.

## Failure diagnosis

In the two new directions, a target SYN reaches the opposite NAT's WAN interface before that NAT emits its reciprocal SYN. The NAT-side endpoint returns RST; the inbound peer SYN is absent from the target LAN capture. The RST then aborts the first socket, and the later reciprocal SYN is also reset. No SYN-ACK is emitted by either target side. This is consistent with Linux conntrack having no matching reverse mapping yet and the router's local TCP stack responding to an unmapped SYN. Captures do not expose a per-flow conntrack trace, so the exact internal kernel decision remains unproven.

This failure occurs before TCP authentication and mux negotiation. The target DCUtR log errors are `connect: connection refused`, `i/o timeout`, `context deadline exceeded`, `context canceled`, and `failed to open hole-punching stream: connection failed`; one error also reports `hole punching attempted; no active dial`. No Noise/TLS or Yamux negotiation error was logged for these failed target flows. A separate `basichost` message, `protocol mux failed: message did not have trailing newline`, occurred during coordinator setup before the DCUtR attempt and is not attributed to the target flow.

Pinned go-libp2p `v0.50.0` uses `WithSimultaneousConnect` for DCUtR and owns hole-puncher/service contexts independently of the PRNL v4 session context. PRNL's `finishInteractiveV4` and `CancelInteractiveSession` cancel the session worker but do not call `Network().ClosePeer`; no local disconnect request was recorded in either run. Both runs did show a target peer-level disconnect close to the final `context canceled`/hole-punch stream failure, followed by Recovery activity. The existing libp2p disconnection notification does not expose the close cause, so the source of that adjacent peer disconnect is **not established**. It cannot be used as evidence that PRNL canceled DCUtR.

Reuseport was active. Captures show traffic sourced from the advertised listener port and from additional ephemeral ports, so the shared listener path was in use; this does not prove every parallel dial used the same mapping. The lab backend is Linux nftables masquerade plus conntrack, with no TCP port-forward rule or independent TCP mapping/filter controls. The raw TCP simultaneous-open probe previously passed under a more closely synchronized start, confirming that this kernel approximation can pass one tuple; it does not establish robust behavior under the observed sub-millisecond to few-millisecond SYN skew or model consumer NATs.

TCP DCUtR remains unsuccessful in these experiments. NAT.4 is recorded as **IMPLEMENTED / PARTIALLY VALIDATED**, not full pass: v4 Relay operation and application checks succeeded, while Direct TCP hole punching remains unconfirmed. In the two new runs the failure was before the target Core, consistent with the lab NAT/conntrack boundary rather than a demonstrated libp2p security or mux defect. The earlier post-handshake RST remains a separate unresolved mode. No production Core change was made, no authentication or socket policy was weakened, and Relay remained available through the v4 application checks.

## Targeted root-cause investigation

Investigation checkpoint: local documentation checkpoint `6e5854188c39540baac5e241efa46f85cbd06293`; production source remains the published `431b870dc7481c9d4bcde7831d18db3ee0e4b46d`.

### A. TCP simultaneous open and post-handshake reset

| Probe | Result | What it establishes |
| --- | --- | --- |
| Minimal TCP simultaneous open without PRNL/libp2p, two independent NAT namespaces, seed `20261210` | **PASS in the Linux conntrack NAPT approximation** | Both peers bound a listener and outgoing TCP socket to the same task-local port with `SO_REUSEPORT`, then connected concurrently to the other peer's observed WAN endpoint. Packet capture correlated each LAN source port `45173` with the same WAN source port `45173`. Both sockets reached `ESTABLISHED`, exchanged a short payload, and no RST was captured. Cleanup passed. |
| Temporary standalone libp2p Host probe, seed `20261211`, TCP transport only | **INCONCLUSIVE for simultaneous open** | Both `Host.Connect` calls returned authenticated Direct TCP connections using the default libp2p security stack and the supplied opposite-role `WithSimultaneousConnect` contexts. The calls returned in about 3 ms, but router packet capture contained only its readiness canaries and both reported connection directions were outbound. This does not prove that the target flow traversed the NATs as a simultaneous open, so it is not counted as a hole-punch result. The temporary probe and binary were not retained. |

The raw probe rules out a universal TCP simultaneous-open failure in this particular virtual topology. It does not verify that the NAT model matches consumer routers, and it does not explain the PRNL DCUtR result. The earlier PRNL capture showed endpoint-side resets after the TCP handshake. The two new captures show a different phase: a WAN-visible RST from the receiving NAT's external address before the incoming SYN reaches that target's LAN. Neither capture exposes a per-flow conntrack tuple, so the two failure modes must remain distinct.

Pinned go-libp2p `v0.50.0` sets `SO_LINGER(0)` on an outbound TCP socket before calling the transport upgrader. Its source explicitly documents that closing such a socket emits RST rather than FIN. This remains a plausible explanation for the earlier post-handshake endpoint RST, but that failure's initiating side and exact upgrade step are still unknown. Reuseport is active by default where supported; the earlier `LIBP2P_TCP_REUSEPORT=false` run removed peer SYN-ACK. The two new failures occur before any TCP handshake, so they provide no evidence of a Noise/TLS or Yamux failure. No confirmed PRNL production defect was found, so no source change or regression-knowledge-base entry was justified.

### B. TCP-only Invite v4 candidate discovery

The `candidate_count=0`, `attempts=0` WAN result is a **confirmed limitation of the tested cold NAT topology**, not evidence of a failed TCP dial. `CreateInteractiveInviteV4` reuses `localInteractiveCandidateStateV3`, which obtains candidates through `CreateAdvancedInviteContext` and its common candidate collector. That collector may include a TCP candidate only from an eligible public literal TCP listener, confirmed AutoNAT address, fresh TCP Identify observation, an active port mapping, or a confirmed Relay reservation. A TCP Identify observation requires a pre-existing authenticated TCP connection. External PRNL STUN observations are UDP/QUIC candidates and cannot safely supply a TCP mapping.

In the tested TCP-only WAN setup, both nodes were behind NAT, had no UDP socket/STUN observation, no existing authenticated TCP path, no port mapping, and no Relay reservation. Thus neither side had a policy-approved endpoint from which to bootstrap cold Genesis. The collector correctly produced no candidates and the dial scheduler correctly made no attempts. Substituting a UDP observation or an unverified TCP endpoint would violate candidate provenance and would not establish that the TCP mapping is reachable. No candidate-policy bypass or production change is warranted for this topology.

### C. Two bounded Invite v4 DCUtR diagnostics

Both runs used the existing isolated `udp-unavailable` NAT↔NAT topology, Invite v4, Relay coordination, packet capture, seed `20261214`, and the unchanged lab binary built from code checkpoint `431b870dc7481c9d4bcde7831d18db3ee0e4b46d`. Temporary go-libp2p logging enabled debug output for hole-punching, swarm, TCP transport/demultiplexing, host, Noise, Yamux, and Identify. No additional run was made.

| Direction | v4 Relay session and applications | DCUtR Direct TCP | Packet sequence at WAN captures | Total session time |
| --- | --- | --- | --- | ---: |
| A → B | **PASS** — target authenticated, session proof, Control, bidirectional Ping/Chat; Relay retained | **FAILED** | First SYN at `+0.490159 s`; receiving NAT address returned RST `22 µs` later, before reciprocal SYN at `+0.490834 s`; the other side's later RST followed its SYN by `11 µs`. No SYN-ACK. | 16.439 s |
| B → A | **PASS** — target authenticated, session proof, Control, bidirectional Ping/Chat; Relay retained | **FAILED** | First SYN at `+0.080638 s`; receiving NAT address returned RST `22 µs` later, before reciprocal SYN at `+0.083841 s`; the other side's RST followed its SYN by `22 µs`. No SYN-ACK. | 10.365 s |

In both captures, neither incoming target SYN appeared on the target-side LAN interface (`tcp_peer_syn_inbound_packets=0`). The RST source address matched the receiving NAT's WAN address. This localizes the observed reset before the target Core's TCP listener. It is consistent with a Linux NAT/conntrack mapping race: the first inbound SYN arrives before reciprocal outbound traffic has installed usable reverse state, and the router-side TCP stack resets the unmapped flow. Because the experiment did not retain a matching per-flow conntrack tuple or trace, this is a supported localization, not proof of the exact kernel rule/state that generated the RST.

The go-libp2p hole-punch tracer reported concrete direct-dial errors: `connect: connection refused`, `i/o timeout`, `context deadline exceeded`, `context canceled`, `failed to open hole-punching stream: connection failed`, and once `hole punching attempted; no active dial`. There was no target-flow Noise/TLS authentication or Yamux negotiation error: no TCP handshake reached either target in these two runs. A `basichost` `protocol mux failed: message did not have trailing newline` occurred during coordinator setup before target DCUtR and is unrelated to the captured target TCP flow.

Source inspection found that the pinned libp2p hole-puncher and its service use host/service contexts rooted independently of the PRNL v4 session context. `finishInteractiveV4` and `CancelInteractiveSession` cancel PRNL session work but do not call `Network().ClosePeer`; neither capture recorded a local disconnect request. Both runs did show a target peer disconnect near the final `context canceled`/hole-punch stream failure, followed by Recovery activity. The libp2p notifier does not expose the close cause. Therefore PRNL-triggered cancellation of the unfinished DCUtR upgrade was not demonstrated, but the adjacent peer disconnect's cause cannot be ruled out from available evidence.

The fixture uses nftables masquerade and Linux conntrack, with no TCP port-forward and no independently tunable TCP mapping/filtering behavior. Reuseport was active; packets used the advertised listener source port as well as additional ephemeral source ports, so not every dial is proven to share one mapping. The earlier raw simultaneous-open PASS used tighter synchronization and a matched source port; it is evidence only for that particular tuple and timing. These two failures reveal timing sensitivity in this approximate Linux fixture and do not establish behavior of retail routers or CGNAT.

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
- Two bounded Invite v4 packet/log diagnostics, A→B and B→A — v4 authenticated Relay flow and applications **PASS**; DCUtR **FAILED** in both; early RST localized to the receiving NAT boundary before target LAN/TCP upgrade. The exact conntrack decision remains unproven.
- Earlier targeted post-handshake reset diagnostic, including default reuseport and `LIBP2P_TCP_REUSEPORT=false` — **UNRESOLVED**; distinct from the two early-RST runs above.
- WAN TCP-only v4 both directions — **INCONCLUSIVE** because candidate count and dial attempts were zero.
- WAN dual-transport v4, bidirectional application checks, Recovery — **PASS** over Direct QUIC.
- Resource preflight passed; memory pressure remained controlled and OOM-kill count stayed zero.
- No production Go source changed, so Go tests, Race Detector, `go vet`, and cross-builds were not repeated.

Raw packet captures, temporary Core logs, identities, and short-lived profiles from the two diagnostics were task-owned and removed after analysis. The persistent remote repository, SHA-keyed build, Go caches, and ignored lab binary were preserved. The current diagnostic cycle is closed with the limitations below carried forward; this status does not authorize merge or NAT.5.

### Required follow-up

- **NAT.7 — Unified Genesis:** implement TCP candidate discovery and integrate TCP into the unified Genesis strategy; preserve existing QUIC, Relay, and evidence-validation behavior.
- **Grand Challenge:** validate TCP Hole Punching across multiple supported NAT models and an appropriate WAN topology. The present Linux conntrack fixture is approximate and the authorized two-node WAN setup did not provide an independent Relay point for this scenario.
- Separately investigate pre-handshake NAT-side rejection and post-handshake connection reset. Do not assume they share a cause.
- Capture per-flow conntrack state and correlate LAN/WAN socket 4-tuples in future diagnostics, so the source and mapping of SYN/RST events can be established.
