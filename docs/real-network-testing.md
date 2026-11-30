# Real Network Testing Plan

The v0.5.11.5 three-machine WAN attempt and its isolation boundary are recorded in [WAN Integration Testing v0.5.11.5](wan-integration-testing-v0.5.11.5.md).

These scenarios verify production libp2p behavior across actual interfaces. A local loopback test, a successful Ping, or an AutoNAT `Unknown` state does not prove NAT/CGNAT traversal. Do not open firewall/router ports or change VPS firewall rules as part of these checks. This plan predates v0.5.11.5; that research build automatically requests finite UPnP/NAT-PMP mappings for active PRNL listeners. Follow [Automatic Port Mapping Research](automatic-port-mapping-research.md) before running v0.5.11.5 on a gateway you are not authorized to administer.

## Prepare an invitation

Use a reachable existing Pornaul participant as an initial entry point. It may be a Bootstrap node, an ordinary peer with a currently usable endpoint, or a confirmed Relay path. Any peer can be an entry point. A running application cannot guarantee first contact when every known entry point and relay is unavailable.

1. On an existing participant, inspect **Overview** for current reachability and active paths. Confirm that the endpoint you intend to share is not loopback, wildcard, or a local diagnostic address.
2. If the network is already connected, press `:` and run `network export /path/to/network.json` (PowerShell paths may use `C:\Users\...\network.json`). Export creates a new file and refuses to overwrite an existing one.
3. Inspect `network.json`. It should contain schema/network/protocol identifiers and full `/p2p/<peer-id>` entry points only. Do not hand-edit in an identity key or diagnostic option.
4. Copy the invitation to the new device. It can be placed beside the executable, in the current working directory, or in the application's config directory. For an existing profile, it can be placed in that profile's config directory.

If no usable endpoint is available for export, the file is not created. Obtain a current full multiaddress from a reachable participant and use the Startup Wizard or the TUI `network import` command. Do not replace `Unknown` reachability with a guessed public address.

## Two computers on one LAN

1. Start a Bootstrap Node on computer A with the Startup Wizard. Keep the default port `4001` unless it is occupied.
2. Join computer B using the Bootstrap multiaddress shown by A. Confirm both appear as directly connected and run Ping from **Peers**.
3. On B, export an invitation with `network export network.json` and transfer the file to a clean profile/device on the same LAN.
4. Place the invitation beside the binary and run `./pornaul` (Linux/macOS) or `./pornaul.exe` (Windows PowerShell). With no local profile, the app should create an identity and choose its listening port automatically.
5. Confirm the new device connects to a listed endpoint, receives peers through Discovery, and can Ping B. Stop A and verify existing B/new-device connectivity if a still-live direct or relay path exists.

LAN entry points may contain private addresses and are useful only within that network. They are not public reachability claims.

## Two computers on different networks

1. Ensure the invitation includes at least one endpoint that has been proven reachable from the other network, or a participant with an active Relay reservation.
2. Copy `network.json` to computer B's application config directory or place it beside the executable.
3. Run with no arguments. Check **Overview** for Recovery candidates and the latest connection reason; check **Peers** for Direct or Relayed status and **Events** for reservation, Recovery, and DCUtR changes.
4. Ping the connected participant and confirm Control Protocol state exchange. Observe whether libp2p upgrades Relayed to Direct; do not label an ordinary direct dial as a DCUtR success.
5. Stop the original entry point. Existing direct connections should continue; relayed paths continue only while their Relay and destination reservation remain usable. A later restart requires at least one still-available saved endpoint.

## Home computer and VPS

1. Use an already reachable endpoint as the invitation source. A VPS participant can join using outbound connections and does not need a manually opened inbound port.
2. Put `network.json` beside the VPS binary or in its user config directory; run `./pornaul` in a terminal or as a service with a TTY-less process. No wizard opens in headless operation.
3. Confirm the VPS identity/profile and peer registry are in its normal persistent user config directory. On restart, it should reuse the same Peer ID and restore saved peers as unverified hints.
4. If the VPS has public reachability, Auto Relay may volunteer only after libp2p AutoNAT reports the required state, a peer is connected, resources have headroom, and local policy conditions are met. `Auto` does not infer public reachability from “VPS”.

## Initial automatic Relay formation

To test the first Relay in a network with no existing active Relay, keep Relay policy set to `Auto` on a participant with sufficient resources and an existing authenticated peer connection. The participant must receive a current positive libp2p reachability result and have at least one confirmed public address; the local policy requires two eligible observations before activation, then applies cooldown and jitter. The peer can be an ordinary participant and does not need a Bootstrap role. A production host is never forced to `Public`, and unknown reachability leaves Auto Relay inactive. Use an independently reachable peer on another network as an AutoNAT observer where possible. If no suitable observer is connected or the address cannot be dialed back, this scenario cannot confirm first-Relay formation; do not substitute loopback flags or guessed public addresses. Local tests cover the eligibility decision only, not public reachability or NAT traversal.

## Mobile Internet and possible CGNAT

1. Connect the mobile device to the same network using a portable invitation with at least one currently reachable peer or Relay endpoint.
2. Do not open ports on the handset or change router settings. Observe `Network Reachability`, IPv4 and IPv6 separately. `Unknown` is a valid result if AutoNAT observers cannot provide evidence.
3. Verify the actual connection type. A successful `Relayed` connection demonstrates a working Relay path for that test; it does not prove every network can be traversed. DCUtR is confirmed only by its tracer success event.
4. Disable the current relay endpoint only during an agreed test window and confirm that Recovery tries another known candidate. Restore a reachable endpoint before testing restart recovery.

## Ordinary peer with no inbound port forwarding

1. Start a normal Peer Node with an invitation and leave inbound firewall/router settings untouched.
2. Confirm its outbound entry-point connection. If there is no direct path to a second peer, verify that the destination has a reservation on an available Relay and that an outgoing circuit is attempted.
3. If neither Direct, Relay, nor another usable route exists, the app should show the last dial reason and bounded retry time. It must not report a connected peer from a saved address alone.

## Direct/Relay transitions and entry-point loss

1. In normal mode, observe `Direct`, `Relayed`, or mixed links in **Peers**, route status in **Routes**, and DCUtR/Relay events. Existing streams are left to libp2p during an upgrade.
2. For an isolated local relay-only diagnostic, use the documented flags in [Circuit Relay](circuit-relay.md#local-circuit-only-diagnostic). Diagnostic paths must not appear in exported invitations or production reachability status. `-relay-only` intentionally prevents DCUtR.
3. Stop one entry point while keeping another reachable. Recovery should continue through the second candidate without requiring a manual `connect` command.
4. Restart an existing profile and confirm its Peer ID is unchanged. Registry addresses are only hints; successful authenticated re-dial is required before a peer becomes live.

## Results to record

For each real-network run, record application version, OS, transport, network type, whether the peer had a public address, local/remote IPv4 and IPv6 reachability states, entry-point list (redact sensitive addresses before sharing), observed Direct/Relayed state, DCUtR tracer result, Ping RTT, Recovery errors/backoff, and whether the initial endpoint was stopped. Clearly separate a local test from a real NAT/CGNAT observation. Never include identity keys or profile directories in a report.

## v0.5.10 field observations and implementation review

This addendum records the real-network investigation and the follow-up comparison with other P2P designs. It does not change the network implementation. No source code from the projects below was copied, and no dependency was added.

### Experiment: Arch participant to VPS entry point

| Field | Observation |
| --- | --- |
| Hypothesis | A successful outbound QUIC connection to a public VPS might provide AutoNAT, STUN, Relay, and peer-to-peer connectivity evidence for the Arch participant. |
| Conditions | Existing v0.5.9 binaries; a dedicated research profile on Arch and VPS #2; the VPS ran the Bootstrap mode on its existing configured listener. No firewall, router, or port-forwarding changes were made. VPS #1 was not needed. |
| Observations | Arch established QUIC to VPS #2, discovered another participant, established a second connection, and Ping succeeded. On both running nodes, global and per-family reachability stayed `Unknown`; STUN Auto stayed in Standby with no provider; Relay Auto remained inactive. The peer registry contained a mixture of global-looking, private/LAN, and loopback addresses. Coordination attempts reported `coordinator is not connected to target`. |
| Result | This confirms outbound reachability to the invitation endpoint, discovery, Control Protocol/Ping, and a coordination precondition failure. It does **not** prove inbound reachability, NAT traversal, Relay reservation, DCUtR, or connectivity between two independently NATed peers. |

### Experiment (2026-11-29): three independent participants with the v0.5.9 baseline binary

| Field | Observation |
| --- | --- |
| Hypothesis | A public VPS entry point running alongside Arch and a second independent peer could provide enough AutoNAT evidence to activate Auto STUN/Relay and coordinate the two peers. |
| Conditions | Three separately profiled v0.5.9 processes: VPS #2 as the entry point, plus VPS #1 and Arch as ordinary peers. VPS #2 used its existing listener; the ordinary peers selected OS-assigned listen ports. The nodes ran for more than eight minutes. No firewall, router, port-forwarding, or system-service changes were made. |
| Observations | All three established outbound connections to VPS #2 and DHT/Control/Ping to the entry point worked. The baseline binary reported global `public` with IPv4 `public` and IPv6 `unknown` on VPS #2. The ordinary peers reported global `private` with per-family `unknown`; because that binary could infer global `private` from negative v2 checks, those reports are not evidence of an AutoNAT v1 global result. Auto STUN had no provider/probe activity, Relay Auto did not activate, there were no reservations or advertised relay paths, and no A↔B direct connection or DCUtR event was seen. A and B learned each other's DHT records, but direct dial attempts did not establish an authenticated link. Automatic coordination repeatedly encountered `coordinator is not connected to target` for other DHT-learned targets; this did not demonstrate a successful A↔B coordination attempt. |
| Result | The public VPS can provide an outbound-reachable entry point and positive IPv4 reachability evidence, but this baseline run did not form a relay or connect the two ordinary peers. The repeated coordinator rejection is a target-visibility limitation. The direct-dial failure was not recorded with enough per-address detail to assign one definitive NAT cause. |

### Experiment (2026-11-29): access check before deploying the stabilization build

| Field | Observation |
| --- | --- |
| Hypothesis | The same authorized SSH access would allow replacing the research binary in place and repeating the three-node run with the tested stabilization build. |
| Conditions | After the local tests and Linux build completed, only bounded read-only SSH commands were issued to the research hosts to check free space, verify the existing experiment binary, and test SSH command execution. No binary transfer or remote file modification was attempted. |
| Observations | One initial VPS #1 disk probe returned a measurement. Subsequent bounded file/hash and short health checks timed out; the VPS #2 check did not confirm remote command execution. The processes were not used to start or stop any application/service, and no firewall or network setting was changed. |
| Result | The updated WAN run could not be performed. The cause is limited to SSH reachability/remote-command timeout during the verification window; available evidence does not distinguish a temporary network path problem from an SSH server-side delay. No claim is made about the modified code's WAN behavior. |

### Confirmed causes and evidence boundaries

1. **The v0.5.9 binary had no AutoNAT v1 service provider.** Pornaul enabled `libp2p.EnableAutoNATv2()`, which in the pinned go-libp2p v0.50.0 constructs its AutoNAT v2 client and service. The separate AutoNAT v1 dial-back service is opt-in through `libp2p.EnableNATService()` and was absent from the v0.5.9 host options. `runReachability` updates global state from `EvtLocalReachabilityChanged` (the v1-style global result), while v2's `EvtHostReachableAddrsChanged` updates individual address results. In the observed small network, there was therefore no confirmed global result and no confirmed per-address public endpoint. The absence of a v1 server is verified for the tested binary; its contribution to the observed `Unknown` state is strongly supported by the running topology and logs, but does not establish that every possible AutoNAT v2 address probe would fail. The v0.5.10 branch now enables the library service; WAN verification is pending.
2. **Auto Relay and Auto STUN inherited that missing evidence in the tested binary.** The local Relay `Auto` policy requires fresh global `public` reachability, a public address, an authenticated connection, resource headroom, and no more than the configured number of alternative ready relays. Auto STUN requires at least one confirmed public UDP/QUIC candidate. Thus neither service self-activates from a listening socket or an Identify observation. This is a conservative evidence dependency rather than a circular dependency on an existing STUN provider: `autoSTUNEligible` does not require another STUN service. With the tested v0.5.9 configuration, no connected AutoNAT v1 service could produce the global result and v2 had not confirmed an address. The v0.5.10 branch keeps these evidence gates and enables the bounded v1 service; whether that resolves the observed policy wait remains to be tested on WAN.
3. **Four-observer address activation is a real small-network threshold.** In the exact go-libp2p v0.50.0 `observedaddrs/manager.go`, `ActivationThresh` is 4. Observers are deduplicated by IPv4 address, or IPv6 `/56` prefix; four Identify events from the same observer do not count as four independent observers. A three-peer mesh gives a node at most two remote observers, so an externally observed mapped address may not enter libp2p's advertised `host.Addrs()` set. This is a threshold for advertising an aggregated observed address, not proof that the address is unreachable. Lowering it globally would weaken the library's confidence policy and is not recommended on the strength of this test alone. The exact pinned source is [go-libp2p v0.50.0 observed address manager](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/host/observedaddrs/manager.go).
4. **Identify observations were retained but not used as coordination candidates in v0.5.9.** In that binary, the Reachability Manager stored Identify's observed address as `observed · unconfirmed`, while candidate refresh read local listening addresses, `host.Addrs()`, and fresh STUN results. The four-observer threshold could therefore leave a useful observed mapping out of both `host.Addrs()` and the candidate offer. `0 usable candidates` is consistent with that path, as well as with production policy rejecting private, loopback, stale, or otherwise non-global addresses. It was not possible to identify which exact candidate filter caused the observed real-world coordination failure because the field log did not record the candidate-manager diagnostic snapshot for that session. The v0.5.10 branch now includes fresh, globally routable Identify observations as unverified candidates bound to the shared QUIC socket; it does not mark them reachable or relax address policy.
5. **The coordinator-selection failure is confirmed and distinct from a transport failure.** The requester selects connected peers that advertise the coordination capability and protocol. The selection does not test whether that coordinator is also connected to the requested target. The coordinator's `handleCoordinate` explicitly rejects the request with `coordinator is not connected to target` when that connection is absent. The exact error appeared in field logs. This is a target-visibility/selection precondition, not a QUIC, identity, or encryption failure.
6. **Peer address churn has a code-grounded cause; its exact rate was not measured.** The Snapshot combines live remote connection addresses, Peerstore addresses, and registry hints, with live addresses first but no canonical sort or provenance for each address. The saved registry snapshots contained loopback and private/LAN hints in addition to global-looking addresses. Identify and connection changes can change the Peerstore contents and ordering, so the combined display can appear to rotate among Docker, LAN, loopback, and public-looking endpoints. The experiment confirms a mixed-scope corpus; it did not timestamp every display update, so it does not prove a specific churn interval.
7. **Recovery and libp2p dial backoff are separate bounded layers.** Pornaul has a per-peer exponential retry with jitter (2 seconds to 2 minutes) and a four-connection cap. go-libp2p v0.50.0 separately tracks failures per peer/address with a quadratic delay (`BackoffBase` 5 seconds, `BackoffCoef` 1 second, capped at 5 minutes) and exposes `ErrDialBackoff`; its swarm also has a UDP black-hole refusal path (`ErrDialRefusedBlackHole`). The two layers can make a retry return quickly or omit an address even when the application retry timer fires. The field run did not isolate a black-hole event or prove an interaction bug. Recovery diagnostics should preserve these typed causes and the peer/address/transport strategy rather than collapse every failure to “dial failed”; application retries should not clear libp2p's protective backoff just to force another attempt.

### Project comparison

| Project | Relevant design observed in public documentation/source | Comparison with PRNL |
| --- | --- | --- |
| [HyperDHT](https://github.com/holepunchto/hyperdht) | Combines Kademlia peer discovery, encrypted peer handshakes, UDP hole-punch coordination, and optional relay paths in one stack. A discovery result is a way to start the connection procedure, not a promise that the path will work. | PRNL already has Kademlia discovery, signed/authenticated coordination, libp2p DCUtR, and Circuit Relay v2, but they are separate components. Keep that separation; improve evidence/provenance and handoff between them instead of replacing libp2p with HyperDHT. |
| [Hyperswarm](https://github.com/holepunchto/hyperswarm) | Adds a higher-level topic membership and connection lifecycle over HyperDHT. Its API separates joining/leaving discovery from destroying already-established sockets and exposes connection lifecycle events. | Supports PRNL's separation between discovery state and live Neighbor state. Candidate updates or role changes should not be represented as an active connection and should not tear down existing streams. |
| [Pear P2P documentation](https://docs.pears.com/p2p/explanation/peer-to-peer-demystified/) | Presents hole punching as an operation normally handled by the DHT/swarm layer and documents an optional blind-relay fallback when direct establishment fails. | Reinforces a direct-first/relay-fallback state machine and explicit fallback visibility. Relay must remain optional and separately bounded; a DHT result alone is not reachability evidence. |
| [Tox protocol specification](https://github.com/TokTok/spec/blob/master/spec.md) and [c-toxcore](https://github.com/TokTok/c-toxcore) | The spec describes rendezvous through DHT-known peers, explicit NAT-ping readiness, repeated bounded probing, and a target of three TCP relays per peer (maximum six). It keeps one relay selected for a given peer path and advances to another when needed, while preferring direct UDP and preserving the higher-level encrypted peer session across path changes. Its own text labels some port-guessing constants as heuristic. | Useful lifecycle ideas: require both peers to be actively ready, keep probes short-lived and bounded, maintain independent relay alternatives, and preserve session identity across path changes. The speculative port-guessing behavior is not suitable for adoption without a separate security and load analysis. PRNL should continue to rely on DCUtR rather than add its own probe protocol. |
| [Berty](https://github.com/berty/berty) | Uses a Go implementation core with a distinct `go/framework/bertybridge` gomobile entry point and a React Native/native bridge. | This is a relevant future integration shape for Android: retain the current TUI-free Go core and expose a narrow lifecycle/snapshot API through a separate binding layer. It is not a reason to add gomobile or Android-specific dependencies now. |
| [Jami distributed network](https://docs.jami.net/user/jami-distributed-network.html) and [OpenDHT](https://github.com/savoirfairelinux/opendht) | Describes DHT-based encrypted announcements, ICE-assisted connectivity, joining through any already-connected node, and a persistent node cache with bootstrap used for first contact or as fallback. | Aligns with PRNL's non-central bootstrap and persistent peer hints. Jami's use of ICE is a distinct stack choice, not a drop-in libp2p component; adopting it would add another transport/control subsystem and is not justified by these observations. |

These projects are architectural references only. Their protocols, assumptions, and licenses differ; this review did not copy code or change Pornaul's dependency set. In particular, Tox's custom NAT ping and port guessing, HyperDHT's transport, and Jami's ICE integration are not proposed as incremental patches to PRNL.

### Mapping requested mechanisms to PRNL

| Area | Already present | Defect or absent mechanism | Recommendation |
| --- | --- | --- | --- |
| Address evidence | Separate listening addresses, unconfirmed Identify observations, AutoNAT global state, and per-address checks. Loopback observations are not treated as public evidence. | In v0.5.9, Identify observations did not enter candidate coordination and no v1 service supplied the global event. | The v0.5.10 branch now uses fresh, socket-bound Identify observations only as unverified candidates and enables libp2p's default-bounded v1 service. Keep `ActivationThresh` unchanged, and require actual AutoNAT or authenticated dial evidence before labeling an endpoint reachable. |
| NAT mapping and UDP lifetime | QUIC and Pornaul's STUN probes share libp2p's QUIC UDP socket via `quicreuse.SharedNonQUICPacketConn`; this is the correct basis for observing the mapping used by QUIC. STUN observations expire and are labelled unverified. | Candidate and STUN socket generation are currently fixed to `1`; there is no demonstrated socket-generation change handling. The field run did not measure mapping timeout or mapping behavior across destinations. | Preserve one socket for QUIC and STUN. Add generation changes only if sockets can actually be replaced, and invalidate observations on replacement/address change. Measure NAT mapping lifetime on controlled networks before choosing keepalive frequency; avoid speculative periodic traffic. RFC 5780 behavior discovery is experimental and requires multiple controlled probes, not a single Binding response. |
| Discovery and coordination | DHT, signed candidate offers, target-specific coordinator protocol, candidate TTL and validation, bounded coordination and Recovery, libp2p DCUtR. | Offers are snapshots rather than trickled updates. No peer-reflexive candidate learning or ICE-style triggered-check queue is present. Coordinator selection lacks target-connectivity preflight. | First fix coordinator eligibility and retain explicit reject reasons. Then consider a narrowly scoped candidate-update message or a short gather/refresh window, with identity-bound updates, per-session limits and expiry. Do not implement all ICE unless measurements show DCUtR cannot meet the supported topology. |
| Direct/relay transition | Circuit Relay v2/AutoRelay and libp2p DCUtR are integrated; tracer distinguishes DCUtR success from ordinary Direct links; Relay remains a fallback. | This field experiment did not obtain a reservation or exercise DCUtR, so real WAN Relay-to-Direct behavior remains unverified. | Keep the current libp2p transition. Test first with an actual Relayed connection and tracer-confirmed upgrade on independent networks; do not infer success from a new direct dial alone. |
| Relay diversity and intermediary choice | AutoRelay can use multiple candidates and up to two reservations in the current host setup; Relay can be provided by ordinary peers under local policy. DHT does not designate an authoritative central node. | Field topology had no confirmed Relay reservation, so no alternate relay selection or failover was observed. There is no measured relay diversity under WAN conditions. | Keep multiple independent relay candidates, classify reservation refusal/expiry/transport failure, and select only from fresh authenticated readiness hints followed by an actual reservation. A peer's advertised capacity must never guarantee admission. |
| Connection failures | Recovery tracks per-peer state, retry time and last error; libp2p maintains per-address dial backoff and UDP black-hole detection. | Coordination failures before session creation can look unlike dial failures; current coordinator precondition failure can repeat because selection is not target-aware. Candidate diagnostic snapshots were not captured in the field run. | Use phase-specific outcomes: candidate rejected (with policy category), no eligible coordinator, coordinator lacks target, reservation refused/expired, direct candidate dial failed, dial backoff, UDP black-hole, context timeout, and relay fallback. Keep cause and next retry visible, deduplicate repeated events. |
| Small meshes | Pornaul uses standard libp2p observed-address management and its four-observer activation threshold. | A three-node topology cannot meet that threshold for a node with only two independent remote observers. | Treat Identify as a hint while awaiting stronger evidence. If small-network product requirements need faster candidate formation, design an application-level confidence threshold separately with explicit abuse resistance; do not mutate the process-global libp2p threshold. |
| Android / Go reuse | Network core and TUI are separated; network state is exposed through snapshots. Berty demonstrates a separate gomobile bridge around a Go core. | No mobile binding or lifecycle contract is implemented. | Keep the current core free of TUI types and define a narrow start/stop/config/snapshot/event API before a separate Android binding task. |

### ICE, timing, and transport observations

ICE (RFC 8445) is more than exchanging a list of public-looking addresses: it coordinates candidate pairs with authenticated connectivity checks and learns peer-reflexive candidates only from checks actually received from a new source. Trickle ICE (RFC 8838) permits candidates to arrive while checks are running; ICE PAC (RFC 8863) warns against declaring failure immediately when additional pairs may still arrive. These are relevant comparisons for PRNL's signed but snapshot-based coordination offers, not an instruction to import a full ICE agent.

The current coordination path has a bounded readiness schedule and fixed candidate snapshots. It does not update a running session with late candidates. Network asymmetry can therefore cause one side's candidates to arrive later than the current window, while a global RTT estimate from the coordinator is not necessarily the requester↔target RTT. A future change should derive synchronization from the actual peer-to-peer/relay path where possible, preserve bounded deadlines, and record per-leg timing. No asymmetric-RTT WAN experiment was run in this research.

go-libp2p v0.50.0 DCUtR uses the relay connection for coordination, exchanges observed/listening addresses through its protocol, estimates a synchronization time from the peer RTT, and runs simultaneous direct dialing through supported transports. The package also has a separate identify-driven connection-reversal path for trying an outbound direct connection after Identify completes with a publicly reachable peer. That path is not equivalent to a successful DCUtR hole punch. The library tests themselves call out that TCP simultaneous-open behavior can be timing-sensitive; this aligns with the known unstable DCUtR integration tests. PRNL should retain tracer-confirmed outcomes and separately report ordinary direct dial, DCUtR attempt, and DCUtR success.

The shared UDP socket is important because NAT mappings are socket-specific and may also be destination-dependent. Tailscale's engineering explanation describes why STUN and the actual UDP transport must share the same socket, why periodic traffic may be needed to retain stateful mappings, and why endpoint-independent assumptions fail on some NATs. PRNL's shared `quicreuse` socket satisfies the first requirement for QUIC/STUN; current evidence does not establish the mapping lifetime, mapping behavior per destination, or whether current keepalive settings preserve a mapping on the tested networks. RFC 5780 can help classify mapping/filtering when a controlled server supports the required alternate-address tests, but one Binding response only yields an observed endpoint and cannot prove peer reachability.

### Status classification

**Implemented and observed:** outbound TCP/QUIC bootstrap connection; DHT discovery; authenticated peer state exchange and Ping; bounded local Recovery; explicit candidate-policy diagnostics; shared QUIC/STUN UDP socket; local Identity/registry persistence; Relay and DCUtR using libp2p APIs in the codebase. Only the first four were observed in this field run; Relay/DCUtR presence here refers to code, not successful WAN operation.

**Defects confirmed in v0.5.9 and current follow-up status:** the coordinator protocol can reject a selected coordinator that is not connected to the target; the v0.5.10 branch temporarily backs off that target/coordinator pair after this exact rejection, but does not preflight remote topology. Identify candidates are now considered as bounded, unverified hints. Address Snapshot ordering/provenance and typed dial-backoff/UDP-black-hole explanations were improved in the branch. Recovery and libp2p still own separate retry state by design; the application reports the typed deferral and does not bypass library backoff.

**Observed behavior with a confirmed code explanation:** `Unknown` reachability plus Auto STUN Standby and Relay Auto inactive; `coordinator is not connected to target`; a mixed loopback/private/global-looking address registry. The explanation for `Unknown` is the missing AutoNAT v1 service plus no positive per-address v2 evidence in this run. The address-list composition is confirmed; the exact display-change frequency is not.

**Not demonstrated in this experiment:** public inbound dial-back, AutoNAT v1/v2 success over WAN, first Relay activation, any Relay reservation or circuit, two independently NATed peers, direct QUIC/TCP hole punch over WAN, DCUtR success over WAN, relay-to-direct upgrade, failover between WAN relays, NAT mapping/filter classification, keepalive survival, recovery after a WAN intermediary outage, IPv6 reachability, and behavior under strongly asymmetric RTT. A public VPS reached by outbound dial is not evidence for any of these.

### Research sources

- [go-libp2p v0.50.0 observed address manager](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/host/observedaddrs/manager.go), [AutoNAT v1 service option](https://github.com/libp2p/go-libp2p/blob/v0.50.0/options.go), and [go-libp2p DCUtR implementation](https://github.com/libp2p/go-libp2p/tree/v0.50.0/p2p/protocol/holepunch).
- [HyperDHT](https://github.com/holepunchto/hyperdht), [Hyperswarm](https://github.com/holepunchto/hyperswarm), and [Pear P2P documentation](https://docs.pears.com/p2p/explanation/peer-to-peer-demystified/).
- [Tox protocol specification](https://github.com/TokTok/spec/blob/master/spec.md), [c-toxcore](https://github.com/TokTok/c-toxcore), [Berty Go bridge overview](https://github.com/berty/berty#main-items-in-the-repo), and [Jami distributed network](https://docs.jami.net/user/jami-distributed-network.html).
- IETF [RFC 8445 (ICE)](https://www.rfc-editor.org/rfc/rfc8445.html), [RFC 8838 (Trickle ICE)](https://www.rfc-editor.org/rfc/rfc8838.html), [RFC 8863 (ICE PAC)](https://www.rfc-editor.org/rfc/rfc8863.html), and [RFC 5780 (STUN behavior discovery, Experimental)](https://www.rfc-editor.org/rfc/rfc5780.html).
- Tailscale, [How NAT traversal works](https://tailscale.com/blog/how-nat-traversal-works), for socket reuse, UDP state, and the limits of STUN observations.

No build, test suite, firewall change, router change, or source-code change was part of this documentation addendum.

## v0.5.10 stabilization implementation review

The following fixes are based on the field observations above and source inspection. The WAN run recorded in this document used the existing v0.5.9 binaries; the implementation below must be verified with a newly built binary before it can be called a WAN fix.

| Area | Change | Evidence and limit |
| --- | --- | --- |
| AutoNAT v1 | The libp2p host now opts into `EnableNATService()` as well as AutoNAT v2. The library's default service throttles are retained. | This supplies the v1 dial-back handler that was absent from the v0.5.9 host options. It does not itself prove reachability; a remote AutoNAT client must issue a permitted probe. |
| Reachability semantics | A negative v2 dial-back is represented locally as `unreachable` for the checked address/family. It no longer becomes `private` or promotes global reachability to `private`. A successful v2 address check can still establish that specific endpoint as reachable. | Unit coverage distinguishes negative per-address evidence from an explicit v1 global `private` result. The current Control Protocol enum has no `unreachable` value, so outbound family status maps that detail to `unknown` for compatibility. |
| Identify candidates | Fresh global-looking Identify observations on the local shared QUIC socket can enter coordination as short-lived `unverified` hints. Local policy still rejects private, loopback, link-local, and non-global addresses in production; diagnostic exceptions remain explicit. Candidate records retain transport, socket ID/generation, source, and age bounds. | A test checks candidate provenance and unverified status. This does not establish that a remote recipient can reach the observed mapping; only an authenticated successful dial can do that. |
| Coordinator selection | Rejections specifically stating `coordinator is not connected to target` are cached per target/coordinator with bounded exponential delay, jitter, and expiry. The same retained session is counted once. | A local three-node integration test covers rejection caching and alternate-coordinator fallback. This avoids repeatedly choosing a known-ineligible coordinator; it cannot make a coordinator reach a target it is not connected to. |
| Recovery strategy | A direct dial suppressed by libp2p's typed per-address backoff or UDP black-hole detection is surfaced as a specific deferral and does not immediately trigger a competing coordination dial. | Unit coverage checks the typed causes. The application does not clear or bypass libp2p backoff. |
| Network Inspector | Peer address details are merged with provenance, distinguish active Direct/Relayed paths from local or unverified hints, and sort deterministically with active paths first. | Local Snapshot/UI tests cover stable ordering and prevent loopback/LAN hints from being presented as a public primary endpoint. No WAN display-stability run has yet been made against the changed binary. |
| Service policy visibility | Headless and Overview status now include why Auto Relay is ineligible and why Auto STUN is waiting, including the count of v2-confirmed public UDP/QUIC candidates. | This explains a policy wait without forcing a service role or changing production reachability. |

### Validation boundary

The earlier baseline observations apply to the v0.5.9 binary. The user has since manually tested exact commit `03c39a792972d7861a769e9e8d64bf185f39022f` over WAN and confirmed the scenarios listed below. This is a user-provided result; it was not independently reproduced during this implementation session. Results apply to those machines, paths, and network conditions only.

### Manual WAN confirmation on v0.5.10 commit `03c39a7`

The user reported these successful observations with the three existing participants:

- Automatic recovery of all three participants and successful WAN Connection Coordination.
- Reuse of the saved local UDP ports.
- A direct connection between two participants without the Bootstrap participant or Relay.
- Recovery after restarting VPS #1 and, separately, after restarting Arch.
- Recovery after a brief simultaneous stop of both ordinary participants while VPS #2 was unavailable.

The report confirms these scenarios on this particular three-machine setup. It does not classify every NAT mapping/filtering behavior, prove success through all NAT or CGNAT types, or establish the exact recovery mechanism for the simultaneous-stop scenario unless the event history and per-peer `Last success` strategy are captured for that run.

The following remain unverified on WAN: AutoNAT v1/v2 behavior across other network types, automatic Distributed STUN activation, Relay reservation/circuit fallback in this test set, DCUtR upgrade over WAN, asymmetric latency, IPv6 reachability, and address-display stability across a broader set of peer/network changes. Public VPS outbound connectivity alone is not proof of inbound reachability.

The earlier bounded SSH health checks timed out before a binary transfer. No remote files or services were changed during those checks.

### Additional user-reported physical Windows testing

After the v0.5.10 Linux/WAN report, the user reported testing the portable Windows build on a physical computer. Reported successes include Windows/Linux interoperability, several participants behind the same NAT, initial Windows entry through the public VPS, Windows recovery after restart without that VPS, and automatic recovery after a brief full stop of all three participants. These are manual observations supplied by the user; they were not independently reproduced in this session, and the exact executable hash used for those runs was not supplied.

The same report records that a longer complete outage needed the public VPS to return before the network recovered; cold-joining Windows using the externally observed Arch/Pornaul endpoints failed in the attempted scenario; and Windows did not directly reconnect when it was the only live NAT participant while Arch had been offline for about ten minutes. The exact failure cause was not established. These results do not generalize to other NAT/CGNAT implementations. See [Adaptive NAT Keepalive Research](adaptive-nat-keepalive-research.md) for the transport-source audit and controlled outage-duration procedure.

Local validation on 2026-11-29 used the existing persistent Go caches and serial package execution:

```sh
GOMAXPROCS=1 go test -p 1 -timeout 600s ./...
GOMAXPROCS=1 go test -race -p 1 -timeout 180s -run 'TestRegistryAutosavesEndpointBeforeShutdown|TestRestartedNodeAutomaticallyReconnectsPersistedPeer|TestRecoveryReconnectsPersistedDirectPeerWhileAnotherPeerIsConnected|TestStatePropagationAndIndirectPeer' ./internal/node
GOMAXPROCS=1 go build -p 1 -buildvcs=false -o /tmp/pornaul-v0510-stabilization ./cmd/pornaul
```

The full suite passed across all packages; Go reported cached results from the already completed serial suite. The targeted Race Detector command passed. The application build succeeded and overwrote the existing single research binary at `/tmp/pornaul-v0510-stabilization`; no duplicate binary was created. The historical intermittent DCUtR integration failure remains a release blocker in [DCUtR Integration Test Stabilization](dcutr-test-stabilization.md), even though the latest full-suite invocation passed. No updated binary was transferred or started on a VPS.

### Manual three-machine retest commands

Use the same branch commit on all three Linux machines. On each machine with no existing checkout:

```sh
git clone --single-branch --branch feature/real-network-stabilization https://github.com/SlyFox-maker/PRNL-connect.git prnl-connect
cd prnl-connect
GOMAXPROCS=1 go build -p 1 -buildvcs=false -o pornaul ./cmd/pornaul
```

On an existing clean checkout, update it with:

```sh
git fetch origin feature/real-network-stabilization
git switch --detach FETCH_HEAD
GOMAXPROCS=1 go build -p 1 -buildvcs=false -o pornaul ./cmd/pornaul
```

Start VPS #2 as the entry point in a terminal:

```sh
./pornaul -bootstrap -profile rn510-vps2
```

The Bootstrap default is TCP/UDP port `4001`. In its TUI, copy a currently usable advertised multiaddress from **Overview** with `Y`. Use the full address, including `/p2p/<peer-id>`, on both ordinary peers:

```sh
./pornaul -profile rn510-vps1 -bootstrap-peer '<BOOTSTRAP_MULTIADDRESS>'
```

```sh
./pornaul -profile rn510-arch -bootstrap-peer '<BOOTSTRAP_MULTIADDRESS>'
```

Replace the placeholder with the copied address. Ordinary peers select TCP/UDP listen ports automatically. Keep these profile names unique per machine; do not copy an identity key or reuse one profile directory across machines. If there is no advertised address that is actually reachable from the other networks, stop here and record that entry-point limitation; do not substitute a wildcard, loopback, LAN, or guessed endpoint and do not change firewall/router settings.

For a headless deployment, add `-headless` to each launch command. Headless mode reports reachability source, Relay eligibility, STUN waiting reason, connections, and recovery errors; use the TUI invocation above when manually pinging. In **Peers**, select the other participant and press `P`; record Direct versus Relayed state and the Ping result. In **Overview**, record global/IPv4/IPv6 reachability and Auto STUN/Relay reasons. In **Events**, record reservation, coordination, Recovery, and DCUtR results. Stop each foreground process with Ctrl+C. Restart a peer with the same profile and confirm its Peer ID is unchanged and Recovery uses saved hints.

The updated candidate displays application version `0.5.10`; identify the exact build by its `feature/real-network-stabilization` commit as well. These commands do not imply that the WAN scenarios have already passed.

Still unverified on WAN are: AutoNAT v1/v2 behavior across other network types, automatic STUN service activation, Relay reservation/circuit fallback in the reported scenarios, WAN DCUtR and Relay→Direct upgrade, usable externally observed candidates across different NATs, asymmetric latency, IPv6 reachability, and address-display stability over broader changes. Public VPS outbound connectivity is not evidence for NAT traversal.

## Persistent direct recovery implementation review

The supplied v0.5.9 field report recorded that VPS #1's external UDP port changed after restart and that Arch could not reconnect while VPS #2 was unavailable. Source inspection confirmed that an ordinary peer profile persisted `/udp/0/quic-v1`, so the OS selected a new local UDP port after restart. It also confirmed that the registry reused a single address list for declared listener addresses and the remote endpoint used by an authenticated connection; later Control State could replace the latter. Address-only changes were not included in the update predicate, and Recovery skipped all historical peers whenever a different peer was connected. These are code-path causes; they do not prove exactly which NAT mapping changed in the supplied WAN run.

The current working tree addresses these causes as follows:

| Area | Change | What it establishes |
| --- | --- | --- |
| Profile UDP port | Persist the actual active UDP/QUIC listener port in the selected profile. Reuse it for a wildcard listener where available, then fall back to an OS-assigned port if occupied. Explicit `-profile` startup now also loads the saved preference unless the user explicitly supplies `-listen`. | A stable local UDP port is attempted across restarts. It does not guarantee a stable public NAT mapping. |
| Successful peer endpoint | Store up to eight recent endpoints used by authenticated direct connections, independently of remote Control State listener declarations. Apply a 24-hour dial-hint TTL and Peer ID/address validation. | The last working endpoint survives later state replacement and normal registry persistence; it is not presented as confirmed reachability. |
| Recovery | Retry recent locally connected historical peers even when one other peer remains connected. Keep configured entry points, existing backoff/jitter, one Recovery owner, the current connection cap, and eight addresses per peer attempt. | A reachable saved peer can be restored without manually selecting the original bootstrap. Attempts remain bounded; an unreachable changed mapping still needs an available alternate path. |
| Registry writes | A single cancellable worker coalesces registry writes, and shutdown retains the final synchronous save. | Recent updates normally reach disk before an orderly process exit; power loss can still occur before the debounce flush. |
| Address updates and propagation | Normalize address lists, treat same-revision address changes as updates, refresh Peerstore dial hints, wake Recovery, and request a bounded sync to up to eight other connected peers. Only recently direct records are shared. Loopback is excluded outside explicit Relay Diagnostic Mode; public-looking successful endpoints remain unverified hints. | A connected segment can carry an updated endpoint one hop through the existing Control Protocol. This is not recursive topology gossip or proof that another receiver can use the endpoint. |
| Inspector | Show previous authenticated endpoints as historical/stale alongside active connections and current candidates. | A retained address cannot be mistaken for a live connection. |

Automated test results for this implementation, the updated-build WAN boundary, and the DCUtR blocker status are recorded below. The comparison of recovery mechanisms and architectural limits is in [Persistent Direct Recovery Research](persistent-recovery-research.md).
