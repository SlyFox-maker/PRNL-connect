# NAT.6.0 — Cold Genesis Root Cause Investigation

**Status:** research complete; no production defect confirmed and no production code changed. **Checkpoint:** local feature branch based on main `36fc4c86a0c72120f24dc3c19c10e31650b524f8`.

The earlier NAT.5 Direct benchmark had 0/12 authenticated cold Direct outcomes across the tested NAT↔NAT cells. This investigation narrows the question to the simple one-layer-per-side Level 2 case without coordinator or Relay; it does not re-run the broad benchmark.

## Result

The Level 2 cold NAT↔NAT Direct failure is localized to the external UDP mapping/forwarding path in the tested Linux nftables/conntrack model. The server-reflexive endpoint PRNL observed by sending from its shared QUIC UDP socket to the laboratory STUN observer did not always equal the translated source endpoint when that same socket sent to the remote peer. Peer packets addressed to the advertised endpoint reached the virtual NAT's WAN interface but were not delivered to the endpoint's LAN socket. Consequently, the QUIC handshake did not reach libp2p authentication or Interactive Invite session proof.

This is a confirmed proximate cause for these captures, not proof that every real NAT has the same behavior, nor proof of a specific real-router filtering category. Linux masquerade plus conntrack is an **APPROXIMATED** NAT behavior model. The experiments do not establish that current Core would fail on endpoint-independent mappings or on actual consumer/CGNAT equipment.

Standalone Pion ICE established a direct srflx↔srflx UDP path and exchanged a small payload in one reported run under the same nominal topology and seed. However, the A-side packet capture did not contain the peer-check/data packets that Pion's software reported as successful. This mismatch means the run proves that Pion can succeed in this lab case, but does not isolate whether triggered checks, peer-reflexive discovery, packet timing, a transient conntrack state, or an instrumentation gap explains the contrast with PRNL and raw UDP. No one-run claim is made that a specific ICE feature overcame the mapping mismatch.

## Scope and method

- Started from main `36fc4c86a0c72120f24dc3c19c10e31650b524f8` in `feature/nat-6-0-cold-genesis-investigation` and its separate worktree.
- Used two independent task-owned network namespaces, one Linux NAPT layer per participant, seed `20261213`, no static forwarding, no router port mapping, no coordinator, no Relay, no target-peer guard, and no external network access. The host network namespace was unchanged; all namespace cleanup checks passed.
- For Core runs, used the lab-only `pornaul-lab` build, real local STUN Binding exchanges over the existing shared QUIC UDP socket, the production Automation CLI/IPC Invite v4 flow, fresh task-owned profiles/identities, and bounded 20-second connectivity sessions. Separate clean A→B and B→A runs avoided carrying NAT state from one Invite direction into the other.
- The standalone raw UDP control used one UDP socket per participant for observer mapping and peer probes; candidates and timing were exchanged out of band in memory. It did not implement authentication and is not an application connectivity result.
- The standalone Pion control used Pion ICE v4.0.10, already present transitively in `go.mod`, with one srflx candidate per peer, no TURN, no Relay, a memory-only out-of-band ICE credential/candidate exchange, and a small bidirectional payload check. It used its own UDP sockets. It is not a PRNL identity or session-proof result.
- Linux memory pressure remained below the configured stop conditions and OOM counters stayed at zero. No WAN, SSH, STUN service outside the isolated namespaces, public probe, production implementation, or Go dependency change was used.

The lab's independent packet-vector NAT emulator was not connected transparently to real Core sockets; those calibrated vectors are not used as Core evidence. The active Core topology remains the documented approximate kernel backend.

## Experiment results

| Control | Runs | Result | What was established |
|---|---:|---|---|
| PRNL Core, cold Invite v4, no coordinator/Relay | A→B and B→A, one clean topology each | **TIMEOUT 0/2** | Each Invite/Accept transcript contained one fresh external UDP/QUIC candidate from each side (two total). Each Core submitted three bounded `Host.Connect` rounds with one IPv4 QUIC endpoint per request; native results were network timeout/transport errors. No authenticated target connection or session proof; applications were correctly skipped. |
| Raw UDP hole-punching control | Two bounded clean runs, including source ports matched to the Pion control | **TIMEOUT** | Each endpoint sent 20 peer datagrams and received zero. In both runs one socket had a different external UDP port for observer traffic and peer-destination traffic. Packets to the advertised port were visible at the virtual WAN edge but did not reach the intended LAN socket. |
| Standalone Pion ICE, UDP4, no TURN/Relay | One reported run | **PASS, limited** | Both agents reported a selected srflx↔srflx pair and received the expected payload from the other test process. The run did not authenticate a PRNL identity. The A-side packet capture showed only observer/STUN traffic while the B-side capture showed peer traffic; packet-level correlation is therefore **PARTIAL / INCONCLUSIVE**. |
| TCP simultaneous open | Not run | **NOT RUN** | The observed failure was localized to the tested UDP path; a TCP experiment would not discriminate its cause. NAT.4's separate TCP DCUtR evidence remains unchanged. |

### Core packet and lifecycle evidence

Source inspection confirms that PRNL obtains a [`quicreuse.ConnManager.SharedNonQUICPacketConn`](../../internal/node/quic_shared.go) for its existing QUIC listener and runs local STUN through that shared socket ([`stun_state.go`](../../internal/node/stun_state.go)). The Invite candidates are freshly observed and bound to the current socket/network generation, but remain observations, not reachability proofs. The source socket being shared does not force a NAT to reuse one external mapping for different remote destinations. Candidate checks flow through the existing bounded v4 worker and native `Host.Connect` calls ([`interactive_v4_node.go`](../../internal/node/interactive_v4_node.go)); no early cancellation or authentication failure was observed here.

In the A→B clean run, A's local socket used one external port for the STUN observer and another for its peer-directed QUIC flow; B's corresponding flow kept the observer port. In the B→A clean run, A's mapping was stable while B's peer-directed flow used a different external port from its observer mapping. Thus, in these two runs, the endpoint whose socket mapping differed was the Invite creator. This is a correlation from two runs only; it does not establish that Invite role caused the mapping behavior. The order effect, NAT allocator state, and timing were not isolated.

On each side the first `Host.Connect` request occurred at about 1.45 seconds into the session; the two peers' first requests in A→B were about 10 ms apart. Each request had one IPv4/QUIC candidate and each native connect lasted about five seconds. Three attempts were made per participant within the original deadline. There is no evidence that the session budget was consumed before useful dials began or that an early cancellation stopped the first attempt. Existing lab tracing has no per-address dial-start callback, so it cannot give exact native address execution order. The failure happened before an authenticated libp2p connection; it is not a Peer ID, TLS, Noise, muxer, or session-proof rejection.

The packet evidence places the drop between the virtual NAT's WAN and LAN sides. Conntrack summaries show a local UDP socket with multiple external mapping ports on one side of each directional run. Because the kernel fixture is approximate and the experiment does not independently select exact kernel filtering semantics, report this as **mapping mismatch with no LAN delivery**, not as a universally classified APDM/APDF NAT.

### Why the Pion contrast is not yet explained

ICE is more than repeated application datagrams. RFC 8445 defines a paced candidate-pair checklist and STUN connectivity checks with session credentials. A successful check can create peer-reflexive candidates from the mapped address, and an inbound check can schedule a triggered check. RFC 8863 adds a minimum patiently-awaiting interval so an agent does not fail before a remote check could reveal a peer-reflexive path. These mechanisms are plausible explanations for a difference, but the Pion capture did not record both sides' check sequence and the helper collected candidate-pair statistics only on the failure path. Therefore this experiment does not show which feature mattered or whether the capture missed traffic.

Pion's `UDPMux` accepts a `net.PacketConn`, and pinned go-libp2p exposes a non-QUIC packet view over its QUIC listener. This is a possible integration seam for later investigation, not proof that two independent readers can safely consume that shared non-QUIC stream. A production design would need one bounded packet dispatcher to demultiplex PRNL STUN, ICE checks, and other non-QUIC traffic, and must retain one socket/generation and the existing Host lifecycle. A second independent UDP socket would weaken the mapping correspondence this task was testing.

ICE checks also need their own security and resource policy. Their short-lived credentials must be unpredictable and bound to the exact confirmed Invite/Accept transcript and participant identities; packet checks must be paced, bounded by the existing deadline and pair budget, and protected from unauthenticated amplification. A peer-reflexive address is a candidate observation, not a Peer ID or an authenticated PRNL connection. The ordinary libp2p handshake and v4 proof remain required.

## Causes, hypotheses, and limits

### Confirmed for the tested runs

1. The Core candidates were present, fresh and submitted to the normal Direct dial path; candidate collection did not produce an empty-set failure.
2. For one endpoint in each clean directional run, the STUN-observer mapping differed from the peer-destination mapping on the same local socket.
3. Peer traffic to the announced candidate reached the virtual WAN boundary but did not arrive at the Core socket on the LAN side.
4. PRNL and raw UDP both failed before application-level or authenticated connectivity. The PRNL dial deadline was spent on actual native `Host.Connect` calls, not solely on readiness or coordinator setup.
5. Pion reported a direct ICE pair and bidirectional payload once, but its asymmetric capture leaves the packet-level reason for success unresolved.

### Not established

- The exact conntrack/NAT rule responsible for each undelivered packet, or an exact consumer-router mapping/filtering class.
- Whether the two-run Invite-creator correlation is caused by Invite/Accept sequencing, background traffic, NAT port allocation, or chance.
- Whether Pion succeeded because of triggered checks, peer-reflexive candidate creation, different retransmission/pacing, or a lab capture/setup issue.
- Cold direct success on real residential NATs, CGNAT, dual-stack IPv6, or arbitrary ISP firewalls.
- A PRNL production defect. No regression was reproduced in source-level Core behavior, and no production fix is justified by current evidence.

## Mechanism comparison and fit

| Mechanism | What it adds / prerequisites | Fit for PRNL |
|---|---|---|
| **Pion ICE** | Go ICE implementation with host/server-reflexive/peer-reflexive/relay candidates, connectivity checks, nomination, and optional STUN/TURN. Candidate credentials and addresses still need a signalling exchange; without TURN, it cannot make an impossible packet path reachable. | Best first prototype candidate: Go-native and `github.com/pion/ice/v4 v4.0.10` already exists in the module graph. Test integration over the current shared QUIC socket and bounded packet dispatcher before adopting. ICE success must only select a candidate path; libp2p's existing cryptographic Peer ID authentication and PRNL session proof remain mandatory. [Pion ICE](https://github.com/pion/ice) |
| **libnice** | Mature GLib ICE agent with STUN and TURN support; requires native C/GLib packaging and a Go FFI boundary. Still depends on candidate signalling and a usable NAT path or TURN. | Functionally relevant as a reference or interop target, but greater CGO, platform packaging, lifecycle, and cross-build cost for the Go Core. [libnice](https://libnice.freedesktop.org/) |
| **libjuice** | Smaller C ICE implementation with UDP ICE and STUN/TURN support; project lists Linux, Windows and Android. It still needs signalling and a real route; adopting it brings CGO/C packaging and MPL-2.0 notice/review work. | Alternative if Pion cannot meet a demonstrated socket requirement; do not integrate both. [libjuice](https://github.com/paullouisageneau/libjuice) |
| **ICE PAC / RFC 8863** | Prevents premature ICE failure while remote checks may still reveal peer-reflexive candidates. Requires running an ICE check process and consumes time from the existing session deadline. It does not create candidates, fix a mapping that cannot pass packets, or provide a relay. | Add as part of a bounded ICE checklist if adopted; do not just extend PRNL's existing deadline or attempt budget. [RFC 8863](https://www.rfc-editor.org/rfc/rfc8863.html) |
| **Iroh-style QUIC traversal** | Exchange endpoint addresses over an authenticated relay/rendezvous side channel, send synchronized UDP probes, then move QUIC onto the direct path. The relay provides both coordination and fallback. | Useful design reference for path migration and synchronization, but assumes an available relay path. Iroh has publicly documented direction-sensitive hard/easy NAT behavior in prior versions, illustrating that direction can matter to a specific algorithm; it is not evidence about PRNL's NAT. [Iroh multipath](https://www.iroh.computer/blog/iroh-on-QUIC-multipath), [Iroh 1.0 RC](https://www.iroh.computer/blog/iroh-1-0-0-rc-1) |
| **Tailscale-style rendezvous + relay** | A side channel synchronizes peer probes; DERP provides an encrypted relay fallback and can assist path upgrades. Endpoint-dependent mappings remain hard; no finite unbounded probing guarantee is appropriate for PRNL. | Strong operational pattern if an authorized coordinator/Relay already exists. It conflicts with a strict no-third-party/no-reachable-mediator cold-start premise unless peers already have a local/out-of-band signaling path. Avoid random port scanning. [How NAT traversal works](https://tailscale.com/blog/how-nat-traversal-works) |
| **ZeroTier-style roots/rendezvous** | Root infrastructure forwards rendezvous information and may relay traffic; direct attempts can be triggered and retried. It also describes LAN discovery, port prediction, and optional UPnP/NAT-PMP. | Another example that robust cold connection commonly uses a reachable rendezvous/fallback layer. It is not infrastructure-free. Port prediction is probabilistic and must not become unrestricted scanning. [ZeroTier protocol](https://docs.zerotier.com/protocol/) |
| **PCP** | A compatible upstream NAT/firewall can create an explicit mapping. PCP does not publish the mapping or provide peer rendezvous; every intervening upstream layer and filtering device still matters. | Optional path source only when locally supported and consented. PRNL's current port-mapping manager supports UPnP/NAT-PMP; PCP is not in the current production path. [RFC 6887](https://www.rfc-editor.org/rfc/rfc6887.html) |
| **IPv6 direct** | A globally routed address can avoid IPv4 NAT where both peers have a shared family/path and the firewalls admit inbound packets. Candidate exchange and authentication are still needed. | Prefer as an ordinary candidate when observed and policy-approved; never infer reachability from a global address or route alone. Not universally available. |
| **TCP simultaneous open** | Attempts coordinated outbound TCP opens; needs eligible TCP candidates and NAT/firewall behavior that permits both SYN directions. | Not diagnostic for this UDP failure. NAT.4 remains only partially validated for DCUtR Direct TCP; do not count ordinary Direct TCP as hole punching. |

Across ICE-based designs, the offline Invite/Accept exchange can carry candidate/check credentials without requiring a prior PRNL mesh. It cannot itself make subsequent IP packets cross endpoint-dependent mapping or filtering. Where that direct path cannot be opened, a reachable Relay remains the dependable connectivity fallback. The project goal should therefore be high direct success in feasible conditions plus authenticated relay connectivity where direct traversal is impossible—not a guarantee that two NAT-only peers connect without any reachable side channel or fallback.

## Recommendations

### NAT.6 implementation gate

1. Prototype a minimal, bounded ICE-style UDP checklist using the existing libp2p QUIC shared socket. Keep candidate source, family, socket/network generation, expiry, and invite transcript binding explicit. Do not equate a successful STUN check with a trusted peer connection.
2. Add credential-authenticated checks, candidate-pair pacing, peer-reflexive learning, triggered checks, and a deadline-aware PAC wait. Preserve the global attempt/session deadlines, cancellation, and Relay budget. Do not add random port scans.
3. On a nominated pair, continue the existing libp2p QUIC dial on the same socket/path. Require the existing libp2p identity handshake and Invite v4 proof before reporting success. Keep Relay/coordinator use separate from target success.
4. Before production integration, run a discriminating standalone/Core pair with packet capture on both LAN and WAN sides, plus per-packet socket/tuple correlation and ICE event counters. Reproduce both the mapping mismatch and the Pion success with complete captures. A single successful seed is a feasibility demonstration, not a performance rate.
5. Use authenticated coordinator or Invite/Accept signalling when available to synchronize the bounded checks. A strict no-coordinator cold test remains valuable, but no implementation should claim reliable traversal when peers have no route to exchange candidates or no feasible inbound path.

### NAT.7 Unified Genesis requirements

- One owner for all candidate gathering/checking across QUIC, TCP, IPv4/IPv6, peer-reflexive evidence, and current supported UPnP/NAT-PMP mappings; do not add a second Host or Recovery worker.
- Reuse libp2p transport negotiation, authenticated peer state, existing Invite v4 consent/proof, candidate validation, Network Generation invalidation, and Direct/Relay fallback.
- Add PCP only as a separately consented, capability-detected mapping source with bounded leases and an explicit unsupported result; mapping acceptance alone is not reachability.
- Keep relay-assisted rendezvous and direct upgrade distinct in diagnostics and product claims.

## Criteria for a reproducible cold Direct NAT↔NAT result

A future claim requires all of the following in the same isolated run: two fresh profiles and identities; independently checked, identical topology parameters and NAT state reset; candidate provenance and observer/socket/peer destination tuples; packet evidence on both sides of each NAT; ICE checklist and cancellation timing; authenticated target Peer ID; valid Invite v4 proof; Direct QUIC classification; Control, bidirectional Ping and Chat; cleanup PASS. Report additional seeds and repeats separately. Clearly label the Linux model approximate and make no hardware/ISP generalization without field evidence.

## Validation record

- `python3 -B -m lab.cli preflight`: **PASS** before experiments; rootless namespace and capture tools available; external access disabled; host namespace unchanged.
- Lab build: `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOPROXY=off go build -p 1 -tags=pornaul_lab -o lab/artifacts/pornaul-lab ./cmd/pornaul`; built from code revision `36fc4c86a0c72120f24dc3c19c10e31650b524f8`. `vcs.modified=true` reflected the task's initial HANDOFF documentation update; no Go source was edited. Binary SHA-256: `cfc1c18f1dc78cd0c7963914d4106d079ff1c1ec2426511697daa5bd2134f8cc`.
- Core A→B: `python3 -B -m lab.cli run --topology nat-nat --binary lab/artifacts/pornaul-lab --commit 36fc4c86a0c72120f24dc3c19c10e31650b524f8 --source-state working-tree --seed 20261213 --results /var/tmp/prnl-nat60-evidence/core-l2-a2b.jsonl --connect-timeout 20 --invite-protocol v4 --direction a-to-b --capture-packets --keep-artifacts`; Core B→A used the same arguments with `--direction b-to-a` and `/var/tmp/prnl-nat60-evidence/core-l2-b2a.jsonl`. Two separate clean runs, both **TIMEOUT**, cleanup PASS. Sanitized task-local JSON summaries were retained; raw captures are not committed.
- Raw UDP: `python3 -B /var/tmp/prnl-nat60-evidence/raw_driver.py`; two bounded runs, both **TIMEOUT** (20 sends per peer, zero receives), cleanup PASS.
- Pion helper build: `GOPROXY=off GOFLAGS=-mod=readonly go build -o /var/tmp/prnl-nat60-evidence/pion-agent /var/tmp/prnl-nat60-evidence/pion_agent.go`; run: `python3 -B /var/tmp/prnl-nat60-evidence/pion_driver.py`. It used the already-resolved Pion ICE v4.0.10 module. One valid reported run **PASS** for selected srflx pair and payload; packet correlation partial. An earlier output aggregation error was fixed in the temporary driver and is not classified as a connectivity failure.
- Two earlier controller setup attempts failed before useful test traffic (temporary Python module search path and capture-directory placement); both were corrected in the task-owned controller. They are setup failures, not network results. A separate first Pion summary pass raised after the agents returned; its summary reader was corrected before retaining the valid Pion result.
- Elapsed wall time was not measured. Builds and experiments were sequential; no concurrent Go suite or lab series was run. The experiments had a fixed topology/seed and bounded attempts; no identical retry was run after the two raw controls and Pion's incomplete A-side capture were understood.
- No production Go tests, full suite, `go vet`, Race Detector, cross-build, WAN, or TCP experiment was run: no production code or dependencies changed. Documentation diff check and final Graphify freshness are recorded with this checkpoint.

No entry was added to the Regression Knowledge Base because no production defect was confirmed. Follow-up diagnostics and possible implementation are separate NAT.6/NAT.7 authorizations.
