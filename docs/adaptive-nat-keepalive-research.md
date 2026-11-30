# v0.5.11.1 — Adaptive NAT Keepalive Research

## Outcome

This stage audited the current connection-maintenance behavior and did not add an application-level keepalive loop. The pinned transport stack already sends native keepalive traffic on idle established QUIC connections and enables OS TCP keepalive. A second periodic Ping worker would duplicate traffic, would not preserve a mapping while a process or computer is off, and would not fix stale endpoint discovery after a long outage.

This is an implementation decision based on source inspection, not a claim that the current settings preserve every NAT mapping. Mapping lifetimes and behavior vary by network and were not measured in this session. The requested 5/10/15/30-minute physical-machine trial remains a manual WAN test.

No network code, dependency, TUI, system networking setting, or profile was changed for this stage.

## Existing PRNL and libp2p behavior

The repository pins go-libp2p `v0.50.0` and quic-go `v0.62.0`.

| Mechanism | Existing behavior | What it does not establish |
| --- | --- | --- |
| QUIC transport keepalive | go-libp2p's `p2p/transport/quicreuse/config.go` sets `KeepAlivePeriod: 15s`; `ConnManager` clones that config for client and server connections. quic-go emits native QUIC PING frames for an otherwise idle connection, subject to negotiated idle timeout and transport timing. | It does not prove a peer is publicly dialable, guarantee that a NAT retains state, or preserve a connection after either process, socket, router, or path stops. |
| TCP keepalive | go-libp2p's TCP transport enables socket keepalive and requests a 30-second period through Go's `net.TCPConn` API. Kernel probe/retry behavior remains OS-specific. | It is not a PRNL Ping Protocol exchange and is not a portable guarantee about a particular NAT's expiration timer. |
| libp2p Ping Protocol | PRNL sends a single Ping after a qualifying new peer connection and exposes explicit user-requested Ping. There is no periodic application Ping loop. | A successful Ping is an authenticated round trip at that moment, not proof of public reachability or future NAT mapping lifetime. |
| DHT Discovery | The existing discovery worker periodically advertises/finds peers using the DHT. Its five-second cycle is for discovery, not a per-peer keepalive contract. | Discovery cannot refresh a disconnected peer's old mapping unless a currently reachable path returns fresh information. |
| Control state synchronization | Connected peers are synchronized on connection/state events and periodically in a bounded queue (45-second cadence, up to eight peers queued per pass). | This is not a mapping-lifetime protocol and cannot run while there is no connected peer/path. |
| Distributed STUN | STUN request/response processing uses the existing shared QUIC UDP socket. It is request-driven; it does not send an unbounded periodic binding stream. | A STUN observation is not proof that a third party can reach the endpoint and does not by itself maintain a mapping while PRNL is stopped. |
| AutoNAT | The host has the libp2p AutoNAT v1 service and v2 client integration. Results are reachability evidence with their own scope and freshness. | AutoNAT is not a keepalive mechanism. An observation or outbound connection does not prove public inbound reachability. |
| Endpoint cache and Recovery | Saved endpoints are bounded hints; Recovery uses per-peer retry state, backoff/jitter, and libp2p dial outcomes. | Persisting a previous endpoint cannot keep its NAT mapping alive or guarantee that the same external endpoint will be assigned later. |

The app's `lastActivity` field is updated from node/peer activity and explicit successful Ping. It is not a timestamp for a native QUIC PING frame or TCP keepalive probe. Current libp2p/quic-go APIs used by this application do not expose truthful per-connection native keepalive timestamps or timeout counters in the app Snapshot. Therefore no `last successful keepalive`, transport-level timeout counter, or adaptive interval is shown in the TUI; presenting `lastActivity` as one would be misleading.

The QUIC and Distributed STUN paths share libp2p's QUIC UDP socket, which is important because the NAT mapping belongs to the socket. This removes one common source of incorrect observations, but does not prove endpoint-independent mapping or reachability from a different peer.

## Source and design review

- [go-libp2p v0.50.0 QUIC reuse config](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/quicreuse/config.go) sets the native QUIC keepalive period; [connection manager](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/quicreuse/connmgr.go) clones the config for both sides.
- [go-libp2p v0.50.0 TCP transport](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/tcp/tcp.go) enables the platform TCP keepalive facility and configures its period.
- [quic-go QUIC connection documentation](https://github.com/quic-go/docs/blob/master/content/docs/quic/connection.md#keeping-a-connection-alive) explains that QUIC keepalive sends PING frames before idle timeout, while also warning that keepalive does not prevent a path failure or peer crash.
- [RFC 9000](https://www.rfc-editor.org/rfc/rfc9000.html) defines QUIC idle timeout and PING behavior. [RFC 9308](https://www.rfc-editor.org/rfc/rfc9308.html) discusses QUIC keepalive applicability and warns protocol designers to account for the cost of keepalive traffic.
- [Tailscale's NAT traversal explanation](https://tailscale.com/blog/how-nat-traversal-works) describes why periodic bidirectional traffic can retain an existing stateful UDP path, why socket sharing matters, and why mappings can still disappear after NAT restart or path changes. Its example timing is not a universal NAT timeout.
- [HyperDHT](https://github.com/holepunchto/hyperdht) documents a configurable `connectionKeepAlive` default of 5 seconds and a separate randomized punching interval default of 20 seconds. These serve different purposes and reflect that project's own transport and traffic policy; they are not safe values to copy into libp2p without measurements.
- The [Tox protocol specification](https://github.com/TokTok/spec/blob/master/spec.md) documents short-interval NAT-ping attempts for hole-punch readiness and separate longer TCP connection pings. It explicitly trades traffic against responsiveness. PRNL does not adopt Tox's packet protocol or its port-discovery strategy.
- The prior [persistent recovery comparison](persistent-recovery-research.md) covers Hyperswarm/Pear, Keet, Tailscale, ZeroTier, Iroh, Tox, Jami, and Berty. Their recovery and rendezvous designs depend on their respective protocols and infrastructure; this review does not infer undocumented keepalive intervals for those systems or copy code.

These sources support a distinction between (a) traffic that may keep an already established transport/NAT state active, (b) liveness detection, and (c) discovering and establishing a new path after the old one is gone. Keepalive addresses only the first two while an endpoint remains running. Recovery, fresh rendezvous information, coordination, and a relay path address the third.

## Why no adaptive app-level loop was added

1. QUIC already has a native keepalive configured by the pinned transport. Its setting is package-internal to go-libp2p's `quicreuse` configuration; the application's public `QUICReuse` options do not expose a supported per-node period. Changing it would require an upstream API or dependency change, or an unsupported fork.
2. TCP has an OS-level keepalive request. An app-level libp2p Ping would add independent protocol traffic without replacing transport failure detection.
3. A timer that periodically pings every peer would duplicate QUIC keepalive and could create an unbounded fan-out in a mesh. A more selective/adaptive policy needs measured per-path data and a clear owner with Recovery; neither should be invented from the reported outage alone.
4. No keepalive can preserve a mapping on a powered-off computer. When a participant returns, the old external mapping may have expired or changed. It needs a still-reachable peer/entry point, a fresh endpoint observation, and normal direct/coordination/relay recovery.
5. Current snapshots cannot truthfully report native keepalive success or timeout counts. Adding UI fields from generic last-activity timestamps would misrepresent transport internals.

If future WAN measurements show a problem on an active QUIC path, first determine whether the transport connection remains established and whether native QUIC keepalive packets are emitted on the shared socket. Any tuning should be exposed through a supported transport configuration, bounded per connection, and tested against idle power/bandwidth and recovery behavior. Do not add a second ping loop as a proxy for unavailable transport metrics.

## Interpretation of reported WAN observations

The user supplied these v0.5.10 manual-test observations; they were not independently reproduced in this session:

- A physical Windows participant worked with Linux participants, including Windows/Linux connectivity, multiple participants behind the same NAT, initial Windows entry through a public VPS, and Windows recovery after restart without that VPS.
- The three reported participants recovered after a brief full stop; UDP listening ports were reused across restarts in the tested profiles.
- Separate tests confirmed WAN Connection Coordination, direct QUIC between two participants without Bootstrap/Relay, and recovery after individual Arch/VPS restarts.
- In a different scenario where Windows was the only live NAT participant and Arch was offline for about ten minutes, the direct connection did not recover. A longer total outage also required the public VPS to return before recovery. The exact cause of these failures was not isolated.
- Cold-joining a new Windows participant from externally observed Arch/PRNL endpoints did not succeed in the reported attempt.

These reports establish behavior only for those machines, builds, profiles, and network paths. They do not establish a universal NAT lifetime or prove that a keepalive defect caused a failed recovery. In particular, loss of a peer's path while the machine is offline is expected to require fresh coordination or another reachable entry path; it cannot be prevented by a packet sender on the offline machine.

## Manual comparison: v0.5.10 and current branch

This is a physical-network experiment; a local Go test cannot emulate the participant being powered off while another machine stays online. Use the same machines and network placement for each run, and do not infer NAT/CGNAT behavior beyond that topology.

1. Record the executable version/build hash, profile names, local TCP/UDP listening ports, connected peer IDs, connection types, Recovery candidates, last Recovery reason, and current endpoint provenance on Windows and Arch.
2. Start Windows as the only online PRNL participant. Stop the VPS #2 PRNL process and ensure Arch PRNL is stopped. Do not send manual Ping, Connect, or Coordinate commands.
3. Stop or disconnect Arch for 5 minutes. Start the same Arch profile and record whether recovery is automatic, time to first connection, selected strategy (direct, coordination, relay), and whether the saved local UDP port is unchanged. Repeat with 10, 15, and 30 minutes.
4. Repeat each duration on the v0.5.10 baseline and the candidate build, sequentially. Never run both binaries concurrently against one profile/identity. Keep the other machine state and network conditions as similar as practical.
5. Record whether Windows remained connected to a still-live path, which endpoints were refreshed after Arch returned, whether a coordinator was connected to both peers, whether a Relay reservation/circuit existed, and typed dial/backoff/coordination errors. Do not count an explicit manual action as automatic recovery.
6. Repeat failed durations at least three times before assigning a pattern. A port value staying the same locally does not imply that the router retained the same external UDP mapping.

The application currently cannot distinguish native QUIC PING from other encrypted QUIC packets in its Snapshot. To prove the native frame cadence would require a transport-level trace/instrumentation build; do not label generic `Last activity` or an app Ping RTT as keepalive telemetry.

## Validation and scope

- Source audit: completed against the pinned module source in the existing persistent Go module cache.
- WAN 5/10/15/30-minute experiment: not run by this implementation session; it requires physical network state changes and controlled sequential comparison. The reported Windows/Arch observations above came from the user.
- Build, Go tests, Race Detector, and cross-compilation: not run. At the time of this documentation work, the workspace filesystem had 4.8 GB free, below the 5 GB minimum in `AGENTS.md`; available RAM was about 1.0 GiB with approximately 5.0 GiB swap in use. No build or test was started and no caches were cleared.
- No source code or dependency changes were made, so no new regression tests were applicable to this research-only decision.

## Related research

- [Real network testing](real-network-testing.md) records the v0.5.10 field conditions and their limits.
- [Persistent recovery research](persistent-recovery-research.md) describes endpoint persistence, bounded Recovery, other P2P architectures, and the no-path boundary.
- [Connection coordination](connection-coordination.md), [Automatic connectivity](automatic-connectivity.md), and [Network reachability](network-reachability.md) describe the existing path-formation and evidence models.
