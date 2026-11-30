# PRNL Connect v0.5.6 Connectivity Research

**Status:** practical connectivity research, updated 2026-11-29. This report records the `research/nat-traversal` branch and the existing v0.5.0 binary. No application source was changed during the experiments.

## Executive summary

The initial ordinary TCP and QUIC dials to the independently assigned PRNL ports timed out, and a reverse dial to Arch's private LAN address timed out. Follow-up experiments then gathered external UDP candidates with STUN. RFC 5780 tests on both selected UDP ports reported Endpoint-Independent Mapping and Address-and-Port-Dependent Filtering. A synchronized direct UDP punch succeeded, and the existing PRNL binary later established a direct libp2p QUIC connection after both peers exchanged those candidates and dialed concurrently.

The follow-up proves that a coordinated direct UDP path is possible for this specific Arch/VPS pair; it does not prove that ordinary unsolicited inbound dials work, nor that the app's DCUtR, AutoNAT, or Relay flows work across these networks. Candidate exchange was manual over SSH control, and the direct QUIC connection was not a tracer-confirmed DCUtR upgrade. A three-node loopback control experiment separately verified TCP, QUIC, peer discovery, Control Protocol state exchange, and libp2p Ping.

At the time of the v0.5.6 experiments, the Startup Wizard and ordinary CLI defaults listened on TCP only, so QUIC required an explicit UDP/QUIC address. This was changed in v0.5.7: current ordinary defaults listen on both TCP and QUIC over IPv4 and IPv6 with OS-assigned ports. The historical observation below is retained to explain that experiment's setup, not to describe current defaults.

## Environment and method

- Local machine: Arch Linux on Wi-Fi; private IPv4 `192.168.11.0/24`, ULA IPv6 only, and no IPv6 default route.
- VPS test environment: Ubuntu x86-64; private IPv4 `192.168.0.0/24`, link-local IPv6 only, and no IPv6 default route. The selected PRNL process had an outbound route through its private gateway.
- Both machines ran the same prebuilt v0.5.0 Linux binary. SHA-256 was checked on both endpoints before the first VPS run; the hashes matched. No rebuild was performed for this research continuation.
- Initial test nodes used separate, research-only identities and OS-assigned listener ports; the later fixed-port QUIC trial used separate temporary identities. The VPS process was verified listening on `0.0.0.0` for the active TCP and UDP sockets. No firewall, router, UPnP, NAT-PMP, system service, or existing application configuration was changed.
- Addresses, Peer IDs, and ephemeral port numbers are redacted here. Initial baseline logs remain in their research-only temporary locations and were not added to Git. Temporary probes, identities, and state files created for the follow-up were removed afterward.

The initial VPS process was behind a private network interface. Its public SSH management endpoint is not evidence that arbitrary PRNL ports are forwarded to this process. The initial OS-assigned PRNL endpoints were unreachable from the opposite machine; later STUN-guided QUIC dialing succeeded on a separately tested pair of UDP ports. The initial TCP/QUIC timeouts do not distinguish provider-side NAT, port filtering, or an upstream firewall. No network changes were permitted to determine which upstream mechanism caused those initial timeouts.

## Existing implementation audit

The module pins `github.com/libp2p/go-libp2p v0.50.0`. The core uses libp2p's TCP and QUIC transports, Ping, AutoNAT v2, AutoRelay with a peer source, Circuit Relay v2, DCUtR, and Identify. The app does not implement its own NAT protocol, custom relay protocol, UPnP mapping, or data-plane tunnel.

- `libp2p.New` receives the configured listen multiaddresses. A transport being compiled into go-libp2p does not by itself create a listener for that transport.
- `cmd/pornaul` and the Startup Wizard defaults configure TCP listeners. A QUIC listener appears only when a `/udp/<port>/quic-v1` listen address is supplied. The loopback and inter-network QUIC tests below supplied one explicitly.
- AutoNAT v2 is enabled in the host options. Its reachability checks need a connected peer that supports the v2 dial-request protocol and a candidate address that can be checked. With no usable external candidate and no connected cross-network peer, `Unknown` is correct.
- The app does not opt in to serving legacy AutoNAT v1 dial-back requests (`EnableNATService` is not configured). The libp2p host's AutoNAT v1 client can only obtain a v1 result from connected peers that do provide that service. The v2 server/client path is enabled separately.
- AutoRelay candidates come from authenticated peer-registry records declaring a Relay role. libp2p owns protocol checks, reservation requests, renewal, and backoff. A Relay candidate is not an active reservation.
- The Relay Service, reservations, reachability, live neighbors, and route candidates are represented separately. Recovery only promotes an authenticated successful dial to a live connection. Circuit addresses are useful only when the Relay and destination reservation are reachable.
- DCUtR is enabled in normal mode and observed using the libp2p tracer. A Direct connection alone is not counted as DCUtR success. A relayed signaling path is a prerequisite for the standard Relay-to-Direct upgrade.
- `-relay-only` intentionally prevents the direct path; it cannot be used to claim a successful upgrade. Loopback DCUtR diagnostics are local protocol tests only.

These code paths match libp2p's intended flow: learn reachability, use a reservation-backed circuit as a temporary connection, coordinate simultaneous hole-punch attempts over that circuit, and retain the Relay path if direct upgrade fails. [libp2p Hole Punching](https://docs.libp2p.io/concepts/hole-punching/), [libp2p Standalone Connectivity](https://docs.libp2p.io/guides/standalone-connectivity/), [go-libp2p v0.50.0 options](https://github.com/libp2p/go-libp2p/blob/v0.50.0/options.go).

## Practical experiments

### A. Arch to VPS: direct TCP

**Conditions:** The VPS test process was actively listening on an OS-assigned TCP port bound to `0.0.0.0`. Arch dialed the VPS's known management IPv4 address plus that exact current PRNL TCP port and Peer ID. The listener process and socket were checked immediately before/after the attempt.

**Expected:** If that public endpoint reached the PRNL listener, libp2p would establish an authenticated connection and log Bootstrap connected.

**Observed:** Dial timed out (`i/o timeout`); zero active connections. The process was listening inside the VPS's private IPv4 network. The same public address still served the separate SSH management connection.

**Conclusion:** This test endpoint was not externally reachable on the PRNL port. It does not show that libp2p TCP punching fails; there was no reciprocal peer path or mapping available to perform a coordinated punch.

### B. Arch to VPS: QUIC over UDP

**Conditions:** Same VPS process and current OS-assigned UDP/QUIC listener, verified bound to `0.0.0.0`. Arch used the exact current UDP/QUIC multiaddress.

**Expected:** Successful QUIC handshake if the path to that VPS listener was open.

**Observed:** Dial timed out with `no recent network activity`; zero active connections.

**Conclusion:** QUIC was also unreachable at the tested endpoint. This is consistent with the missing public listener mapping/path, not a QUIC-specific result. No conclusion about UDP blocking in general can be drawn from this one endpoint.

### C. VPS to Arch: reverse initiation

**Conditions:** Arch ran a PRNL listener on its active Wi-Fi private address and an OS-assigned TCP port. A second, separately identified PRNL process on the VPS attempted a libp2p dial directly to that address. SSH was used only to start the process and collect its log; no SSH tunnel carried PRNL traffic.

**Expected:** A connection would succeed only if the VPS had a route to the Arch private address or a public mapping existed for the listener.

**Observed:** Dial timed out; the local listener remained active and saw no connection.

**Conclusion:** The private LAN address is not routed between these networks. A reverse connection does not overcome two private address spaces without an externally reachable address, a Relay, or a coordination mechanism that produces a valid path.

### D. Three local nodes: TCP, QUIC, discovery, Control Protocol, Ping

**Conditions:** Three independent application processes ran simultaneously on loopback with distinct identities and OS-assigned TCP and QUIC ports. Peer B bootstrapped to Peer A over its TCP address. Peer C bootstrapped to Peer A over its QUIC address. Relay Service was disabled.

**Expected:** Both direct connections, peer discovery, initial Control Protocol exchange, and libp2p Ping should succeed on the local host.

**Observed:** Both Bootstrap connections succeeded. A discovered the other participants. Control state revision 1 was received. Automatic libp2p Ping succeeded; observed RTTs were sub-millisecond to approximately 9 ms. All processes reported clean shutdown.

**Conclusion:** The binary's TCP and QUIC listeners, authenticated direct libp2p connections, Discovery, Control Protocol, Ping, and shutdown work on loopback. Loopback is not a NAT or WAN test and these results do not establish that either address is Internet-reachable.

### E. AutoNAT, AutoRelay, Relay, and DCUtR over the WAN

**Conditions:** Local and VPS interfaces had no globally routable addresses. The PRNL listeners could not reach one another. There was no externally reachable PRNL Relay in the allowed environment.

**Expected:** AutoNAT would need a connected AutoNAT-capable peer; AutoRelay would need a usable Relay candidate; DCUtR would need a live reservation-backed relay circuit.

**Observed:** Reachability remained `Unknown`; no WAN reservation, relay circuit, or DCUtR attempt was possible. The initial connection failed before those mechanisms could be exercised.

**Conclusion:** The experiment was blocked by lack of a reachable PRNL entry/Relay endpoint. It does not test reservation renewal, circuit recovery, or NAT hole punching. Repeating the same dial against the same private-network endpoint would not add evidence.

## Alternative approaches considered

| Approach | Practical role | PRNL assessment |
|---|---|---|
| TCP/UDP simultaneous hole punching | Both endpoints create outbound mappings, exchange candidates, then dial in a coordinated window. | Requires address/port candidates and a signaling path. Mapping-dependent or restrictive NAT can prevent it. DCUtR already supplies libp2p's coordination after a Relay connection exists; a custom punch protocol is not justified. |
| ICE + STUN | Gather server-reflexive candidates and check candidate pairs over a signaling channel. ICE is designed to exchange multiple candidates and perform checks; STUN alone only reports a mapped address and is not a traversal solution. | Useful comparison for candidate selection, but adds a separate signaling and candidate model. It is not a substitute for a reachable initial entry point. |
| TURN | A client requests a relay allocation and sends traffic through a server; RFC 8656 supports UDP relay transport and several client-to-server transports. | Conceptually overlaps with Relay fallback. PRNL's authenticated Circuit Relay v2 is the more direct fit for libp2p streams and existing Peer IDs. No external TURN service was used. |
| QUIC | Secure multiplexed transport over UDP; may work where TCP paths differ, but still needs reachable UDP or successful NAT traversal. | Already available in the pinned libp2p version. The current application defaults do not listen on QUIC, so deployments need explicit UDP/QUIC configuration today. |
| Global IPv6 | Direct addresses can remove IPv4 NAT from the path, while stateful firewall rules can still block unsolicited inbound traffic. | Neither test host had a global IPv6 address/default route. IPv6 could not be evaluated. Do not assume ULA or link-local IPv6 is Internet reachable. |
| Reverse connection | A peer with an outbound connection to a reachable rendezvous/Relay can receive a request and initiate toward the other peer. | This is the basis of relay-assisted coordination, not a stand-alone solution. The tested VPS PRNL listener was not reachable on its dynamic app port. |
| libp2p Circuit Relay v2 + DCUtR | Reservation-backed relay connectivity first, then libp2p DCUtR coordination and direct upgrade when NAT mappings permit. | Best architectural fit and already implemented. Needs at least one Relay endpoint reachable by both peers. Not tested across these two networks due the missing endpoint. |
| BitTorrent BEP 55 | The `ut_holepunch` extension lets a connected intermediary coordinate uTP connection attempts to a known peer. | Demonstrates the same dependency on an intermediary already connected to both participants. It is torrent/uTP-specific and not reusable as PRNL's general Control Plane transport. |
| Tailscale DERP / peer relay | Starts with a reachable relay path, exchanges candidate details, attempts direct UDP, then retains relay or chooses a peer relay when direct fails. | A useful operational pattern for reliable fallback and path upgrades. It relies on reachable DERP/peer-relay infrastructure, so it cannot create initial connectivity from nothing. |
| ZeroTier TCP relay | Uses direct UDP where possible and a TCP relay fallback when direct UDP is unavailable. | Shows the value of a separate fallback transport when UDP is blocked. It still requires a reachable relay service; no ZeroTier components were installed or used. |

Sources: [RFC 8445 ICE](https://www.rfc-editor.org/rfc/rfc8445.html), [RFC 8489 STUN](https://www.rfc-editor.org/rfc/rfc8489.html), [RFC 8656 TURN](https://www.rfc-editor.org/rfc/rfc8656.html), [BitTorrent BEP 55](https://www.bittorrent.org/beps/bep_0055.html), [Tailscale connection types](https://tailscale.com/docs/reference/connection-types), [ZeroTier TCP Relay](https://docs.zerotier.com/relay/).

## Findings and recommendations

1. **Do not infer a public app endpoint from a public SSH management endpoint.** Advertise only an address verified by libp2p/AutoNAT or by a successful connection from an independent network. The observed private interface and failed dials explain why the test VPS could not serve as the public Relay in this run.
2. **Keep `Unknown` honest.** Without a connected AutoNAT v2 server peer and a candidate address, `Unknown` is expected. Do not force `Public` and do not convert an Identify observation into a confirmed endpoint.
3. **Consider QUIC in normal startup configuration.** The library supports it, but Wizard and CLI defaults are TCP-only. A separate change should decide whether to add an OS-assigned UDP/QUIC listener to new profiles and how existing profiles opt in. This improves transport choice but cannot bypass an upstream block or create a port mapping.
4. **Decide whether legacy AutoNAT v1 service support is required.** The current node serves v2, but does not opt in to legacy v1 dial-back service. Enabling it should use libp2p's service limits and address restrictions; it is not needed to make v2 tests work.
5. **Do not replace Circuit Relay/DCUtR based on these failures.** They were unreachable at their prerequisite stage. ICE/STUN/TURN, BitTorrent holepunch, Tailscale, and ZeroTier all still require a usable signaling or relay path when direct connectivity cannot be established.
6. **Next validation should focus on in-app coordination and fallback.** Preserve invitation-based initial discovery, then exchange short-lived candidates over an authenticated common path (direct connection or Relay), attempt the libp2p direct dial/standard DCUtR flow, and retain Relay fallback. A reachable Relay is still required when direct candidate checks fail or peers have no shared signaling path. No firewall/router change is needed for the tests described here.

## Known limits and untested scenarios

- The exact upstream cause for the VPS endpoint failure (NAT mapping versus provider firewall/filtering) was not distinguishable without changing or inspecting infrastructure outside the allowed process.
- RFC 5780 behavior was measured on the selected UDP ports: both reported endpoint-independent mapping and address-and-port-dependent filtering. This does not classify other ports/transports, CGNAT layers, future network state, or NAT binding lifetime.
- No public IPv6 path was available.
- WAN AutoNAT address checks, AutoRelay discovery/reservation renewal, Relay-only Control/Ping, WAN DCUtR, tracer-confirmed direct upgrade, Relay fallback, and cross-network recovery after address change remain untested.
- The direct QUIC run exchanged initial Control State, but the standard libp2p Ping operation was not manually invoked. The app reported `Unknown` at startup and no confirmed AutoNAT result was observed during this trial.
- Local loopback successes must not be used as claims of public connectivity or NAT traversal.

## Reproducibility and resource status

Experiments used the existing prebuilt binary; no additional build or Go cache was created. The only VPS service run was the research-owned PRNL test process, which was stopped after testing. No firewall, router, UPnP/NAT-PMP, production service, or unrelated process was changed.

## Follow-up: STUN, synchronized UDP punching, and QUIC

**Date:** 2026-11-29. These experiments used only the existing v0.5.0 binary and small Python standard-library probes. No packages were installed and no Go build/cache was used. SSH carried launch instructions and candidate strings only; test datagrams and libp2p connections went directly between Arch and the VPS.

### STUN observations

One Binding request was sent to each of `stun.l.google.com:19302` and `stun.cloudflare.com:3478` from Arch, and to the same services from the VPS. Arch received XOR-MAPPED-ADDRESS responses from both services; the mapped IP and port agreed across those two destinations. The VPS received a response from Cloudflare, while the Google request timed out. No response included RFC 5780 `OTHER-ADDRESS`. CHANGE-REQUEST responses from these services came from the original endpoint, so these probes could not classify either host.

To run the actual behavior checks, a further low-rate probe used `stunserver2025.stunprotocol.org:3478`, the public STUNTMAN test service whose implementation supports RFC 5780. Both hosts received `OTHER-ADDRESS`. The prescribed mapping tests reported **Endpoint-Independent Mapping** on each host. The filtering tests reported **Address-and-Port-Dependent Filtering** on each host: a response requested from the changed IP+port and a second response requested from the changed port did not arrive. A fixed-port follow-up separately observed a translated external port on Arch and a port-preserving mapping on the VPS. These are instantaneous observations for the tested UDP source ports, not universal labels for every socket, transport, or later network state; RFC 5780 explicitly cautions that behavior can vary by port and over time. RFC 4787 defines mapping and filtering as separate behaviors, so “NAT type” alone would hide useful differences.

**Conclusion:** STUN supplied usable candidate endpoints and the RFC 5780-capable server gave a bounded mapping/filtering characterization. It did not establish reachability by itself or guarantee how every app socket will behave. STUN is a candidate-gathering input, not a connection or a substitute for signaling, checks, or a relay.

### Synchronized direct UDP hole punch

Each host kept the same UDP socket open after obtaining a Cloudflare STUN candidate. The two candidate endpoints were exchanged using SSH only as the coordination channel. At a shared start time, both sockets sent four small UDP datagrams per second directly to the other candidate for 12 seconds while receiving on the same socket.

**Observed:** Arch sent 48 datagrams and received 43 peer datagrams from the advertised candidate tuple. The VPS sent 48 and received 46 peer datagrams from the advertised tuple. Both sides therefore received direct UDP traffic after simultaneous outbound sends in this particular run.

**Conclusion:** Synchronized UDP hole punching is viable between these two tested paths when both parties know each other's current candidates and send at the same time. This does not prove that arbitrary NAT pairs, CGNAT, other protocols, or future mapping lifetimes behave the same way. It also does not make an unsolicited inbound listener reachable before the outbound mappings and coordination exist.

### Existing PRNL binary over QUIC

To check the actual libp2p transport, both temporary PRNL nodes listened on fixed UDP/QUIC ports. A single STUN request was made from each selected port; the probe socket was closed and the existing PRNL binary was restarted on the same local port. The two resulting candidates and Peer IDs were manually supplied as each other's `-bootstrap-peer`; both nodes used `-relay-mode disabled`. Thus no Relay path was available, and no direct TCP dial was used.

**Observed:** Both nodes established a libp2p connection over the advertised UDP/QUIC candidates. Each side received the other's initial Control State at revision 1. This confirms a direct QUIC connection in this environment after STUN candidate gathering and coordinated outbound dials. It is **not a DCUtR result**: no relay circuit was present, and the application did not report a tracer-confirmed Hole Punching success. The raw-socket punch and the application QUIC trial were separate runs; the QUIC trial reused the same local UDP ports after the STUN socket closed, so it is not a packet-level proof that both libp2p sockets executed the raw probe's exact punch sequence. The standard libp2p Ping command was not manually invoked in this trial.

The VPS logged that the kernel would not raise the UDP receive buffer to quic-go's requested size (it remained at 416 KiB). The QUIC connection nevertheless succeeded. This is a resource/performance caveat for that VPS, not a reason to alter system limits in this research.

## What this says about ICE and other systems

ICE is a more complete candidate-pair procedure than a STUN lookup: it gathers candidate types, forms/checks candidate pairs, and selects a working path. ICE uses STUN and can use TURN, but signaling is deliberately outside the ICE specification. WebRTC's documentation makes this split explicit: the peers still need a signaling channel to exchange candidates. For PRNL, the authenticated Control Protocol is a plausible future signaling carrier **after** participants share an initial path (for example, an invitation/bootstrap connection or a Relay circuit). The current `control.State` already carries listening multiaddresses and optional reachability/public-address declarations, but the declarations are explicitly untrusted; the wire protocol has no pending-dial candidate offer, synchronized check, or nomination messages. A future extension could carry bounded, expiring candidates and check coordination, while requiring the resulting dial to authenticate the claimed Peer ID. Adding a separate ICE stack to libp2p would also require integrating its selected socket/path with libp2p's QUIC transport; simply exchanging ICE candidates does not make that integration happen.

The observed architecture of other systems reinforces the same prerequisite:

- Tailscale attempts direct peer connectivity and retains relay mechanisms (DERP/peer relay) when direct paths cannot be made. A coordination/relay path remains necessary when direct candidate checks fail.
- ZeroTier uses direct UDP as its preferred path and documents TCP relay fallback for networks that prevent UDP punching. That fallback is a separate reachable service and has operational/performance tradeoffs.
- BitTorrent BEP 55 uses an intermediary already connected to both peers to send each peer the other's endpoint; both peers then initiate uTP connections. The relay/rendezvous connection is part of the mechanism, not optional discovery decoration.
- WebRTC uses ICE/STUN/TURN and a separate signaling channel. Its signaling pattern is relevant to Control Protocol, but its browser transport stack cannot be directly substituted for libp2p QUIC.

For PRNL's existing libp2p streams, DCUtR remains the native relay-assisted upgrade path. The successful raw UDP test demonstrates that simultaneous candidate checks can work without DCUtR in this specific pair; the successful QUIC trial shows the existing libp2p QUIC transport can use gathered candidates under the same environment. Neither result justifies replacing DCUtR or removing Relay fallback. If future candidate coordination is added to Control Protocol, it should be authenticated, rate-limited, short-lived, transport-scoped, and followed by a normal libp2p Peer ID-authenticated dial. It must not make a peer's unverified public address claim a proven route.

## Automatic NAT mapping

STUN only observes an address/port mapping; it does not ask a gateway to forward inbound traffic. UPnP IGD, NAT-PMP, and PCP can request a mapping from a compatible local gateway. NAT-PMP explicitly automates creation of NAT port mappings; PCP gives a host control over translated/forwarded packets at a NAT or simple firewall. Those are configuration changes to network equipment, have gateway-specific policy/availability, and do not automatically control an upstream carrier NAT. They were **not invoked** here because router changes are outside the allowed experiment. PRNL should continue to require explicit user consent before trying any such mapping protocol, and should report a mapping only after the gateway confirms it and an independent peer verifies the endpoint.

### v0.5.11.5 research-build policy update

The later v0.5.11.5 research build temporarily enables finite UPnP and NAT-PMP mappings by default for active PRNL IPv4 TCP/UDP listeners, without a per-launch prompt. This supersedes the consent recommendation above only for that explicitly scoped research build; it does not mean any router mapping was attempted during the experiments documented here. PCP remains unimplemented, public-distribution consent is deferred, and a gateway's mapping response is still not proof of inbound reachability. See [Automatic Port Mapping Research](automatic-port-mapping-research.md).

## Research conclusions and next experiments

1. STUN candidate gathering plus synchronized outbound UDP sends worked between this Arch host and VPS. RFC 5780 tests on the selected UDP port found endpoint-independent mapping but address-and-port-dependent filtering on both sides. That combination is consistent with the observed result: each peer's outbound send opened the exact return path from the other candidate. The endpoints were stable enough for the tested 12-second window; longer-term mapping lifetime and behavior after idle remain unmeasured.
2. The existing libp2p QUIC transport connected directly when each process was given the other peer's STUN-derived candidate and both attempted dialing. No Relay, TCP, manual firewall/router change, or package installation was involved.
3. The existing Control Protocol state can expose address candidates over an authenticated shared connection, but its schema does not coordinate synchronized checks. It cannot be the signaling service for peers that have no common entry point until a connection or relay exists. Initial invitation-based discovery remains a sensible bootstrap requirement.
4. For PRNL today, retain DCUtR over Circuit Relay as the default relay-assisted direct upgrade and keep Relay fallback. The UDP experiment is evidence for an optional future direct candidate-check path, not a replacement for libp2p's authenticated transport lifecycle.
5. A useful next controlled test would repeat the QUIC trial across different networks and source ports, preserve the app's own candidate/socket lifecycle, and capture a standard libp2p Ping after connection. Cross-check the RFC 5780 result with another behavior-discovery-capable server or controlled alternate endpoints; do not treat this single server/port observation as a permanent label for either network.
6. The application still cannot promise a direct path when both peers have restrictive mappings, UDP is blocked, or no usable entry/relay exists. TURN-like or Circuit Relay fallback remains necessary for those cases.

References: [RFC 5780, NAT Behavior Discovery Using STUN](https://www.rfc-editor.org/rfc/rfc5780.html), [RFC 4787, UDP NAT behavioral requirements](https://www.rfc-editor.org/rfc/rfc4787.html), [RFC 8445, ICE](https://www.rfc-editor.org/rfc/rfc8445.html), [RFC 8489, STUN](https://www.rfc-editor.org/rfc/rfc8489.html), [RFC 8656, TURN](https://www.rfc-editor.org/rfc/rfc8656.html), [RFC 6886, NAT-PMP](https://www.rfc-editor.org/rfc/rfc6886.html), [RFC 6887, PCP](https://www.rfc-editor.org/rfc/rfc6887.html), [STUNTMAN official project and public test service](https://www.stunprotocol.org/), [WebRTC peer connections and signaling](https://webrtc.org/getting-started/peer-connections), [Tailscale connection types](https://tailscale.com/docs/reference/connection-types), [ZeroTier TCP Relay](https://docs.zerotier.com/relay/), [BitTorrent BEP 55](https://www.bittorrent.org/beps/bep_0055.html).
