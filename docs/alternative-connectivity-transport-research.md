# Alternative Connectivity and Transport Research

- **Research date:** 2026-12-08
- **Source checkpoint:** Connectivity Core R2, **8780d59f8cd737da7152307c0e711894f0b6b827**
- **Prior research:** Advanced Adaptive NAT Traversal Research, **14109fe4afa9d63b010c49689547f66dfa63157c**
- **Research branch:** research/advanced-adaptive-nat-traversal-r2
- **Status:** documentation-only local checkpoint. No production code, dependency, network configuration, profile, identity, Data Plane checkpoint, or remote Git ref was changed. No WAN, SSH, STUN, gateway, port-scan, or other external probe was run.

## 1. Executive summary

Connectivity Core R2 already has a layered base: one libp2p Host and Peer ID, TCP and QUIC listeners, authenticated Control and Registry state, bounded Recovery, optional PCP/NAT-PMP/UPnP mappings, DCUtR, and Circuit Relay v2. The largest remaining opportunity is not another packet format. It is to let the existing, authenticated connection policy select more usable paths while keeping one lifecycle and preserving relay fallback.

The strongest low-cost follow-up is to validate and expose the TCP simultaneous-open path already present in pinned go-libp2p. The library includes TCP and QUIC DCUtR behavior and source-port reuse machinery, but PRNL's peer-assisted coordination candidates are currently QUIC-only and PRNL's normal listen configuration enables only TCP and QUIC. TCP hole punching should therefore be treated as a bounded extension of the existing Core, not as a new protocol stack.

Full ICE/WebRTC is the most substantial candidate for experimentation. It adds a mature candidate/checklist model, peer-reflexive discovery, Trickle ICE, ICE-TCP, and TURN options. It can improve candidate discovery and provide a relay path in environments where direct QUIC fails, but WebRTC Direct is still largely UDP-based. TURN is infrastructure-backed relay, and TURN-over-TCP is not automatically equivalent to a TCP relay allocation. A separate ICE stack would duplicate lifecycle, candidate, and connection state unless integrated behind a single authenticated Core coordinator.

The clearest new reachability class is an authenticated TCP-based relay reachable on a network-permitted HTTPS/WSS endpoint. This can help when UDP is blocked but outbound TCP to an explicitly authorized service is available. It does not create a direct peer path and requires an operator or consenting reachable peer. MASQUE CONNECT-UDP over HTTP/2 can also carry UDP over a TCP/TLS connection to a MASQUE proxy, but it remains a proxy path; the reviewed quic-go masque-go implementation is specifically HTTP/3 and therefore does not itself solve a UDP-blocked client network.

PCP Proxy, NAT-PMP, UPnP, and PCP mapping are useful only when the relevant gateway or provider actually exposes and authorizes them. Mapping the first router in a cascaded path does not map an upstream CGNAT. SCTP, DCCP, UDP-Lite, HIP, and MPTCP do not bypass the underlying firewall or NAT reachability requirement. Tor onion services and I2P destinations are genuine independent overlay options for two NATed peers when both can reach the respective overlay, at the cost of latency, third-party dependence, operational complexity, and separate adapters.

**Recommended direction:** preserve the current libp2p Host as the first transport provider; first measure bounded TCP DCUtR/coordination coverage; define a single transport/session contract and one attempt arbiter; then run local-only ICE and TCP-relay prototypes. Keep new relay infrastructure optional and consented. Do not adopt port spraying, inferred port prediction, a second Recovery loop, or any claim that two restrictive NATs are traversable without a usable public path, mapping, rendezvous/relay, or provider service.

No efficiency numbers in this report are predictions. A frequently cited 2005 study reported TCP hole-punch success in 184 of 286 TCP test observations (about 64%) across the NATs in that study; it is historical, topology-specific evidence, not a current Internet success rate, a pairwise-network probability, or a forecast for PRNL. [Ford, Srisuresh and Kegel, USENIX 2005](https://www.usenix.org/conference/2005-usenix-annual-technical-conference/peer-peer-communication-across-network-address)

## 2. Scope, method, and evidence limits

The project-local Graphify graph was checked first and was CURRENT at the source checkpoint. A scoped query identified the Host, Recovery, coordination, candidate, relay, port-mapping, invite, and address-policy owners. Conclusions were then checked against those source files, tests, go.mod, pinned go-libp2p v0.50.0 source, and existing accepted reports. Graph edges are navigation aids, not runtime evidence.

The review covers current project contracts and public protocol/library materials. It does not establish behavior on an untested router, firewall, ISP, CGNAT, corporate proxy, Android device, or public network. Library versions below are research-time references as of 2026-12-08, not dependency recommendations or compatibility approvals. Any future addition needs exact-version API/build review, Windows and Linux validation, Go-version compatibility review, transitive license review, notices, and separately authorized implementation scope.

Definitions used here:

- **Direct:** an authenticated PRNL connection whose peer-facing path reaches the other participant without an application relay. A proxy may exist in the route; the path is still not a raw direct path if it terminates and forwards the session.
- **Rendezvous/coordinator:** exchanges authenticated, fresh connection metadata and may synchronize attempts. It does not itself forward user traffic.
- **Relay/proxy:** a third party forwards bytes or packets between participants. It must have explicit authorization, admission, quotas, lifecycle, and privacy policy.
- **Candidate:** a dial hint. An observed address, mapping response, route claim, ICE candidate, or proxy target does not prove reachability or PRNL identity.
- **Two restrictive NATs:** shorthand for two endpoints whose NAT/firewall policies reject unsolicited inbound traffic and do not permit the timing or filtering behavior needed by simultaneous outbound traversal. The phrase does not identify one uniform NAT class.

## 3. Connectivity Core R2 baseline

### 3.1 Existing ownership and transports

PRNL creates one go-libp2p Host using the persistent PRNL key and Peer ID. The default application listen configuration contains IPv4 and IPv6 TCP and QUIC addresses. Pinned go-libp2p v0.50.0 has built-in TCP, QUIC, WebSocket, WebTransport, and WebRTC transport constructors in its default transport set, and its library default listen-address list includes WebTransport and WebRTC addresses. PRNL supplies its own explicit listen-address list, which currently selects only TCP and QUIC. This distinction matters: a transport existing in the dependency does not mean PRNL listens, advertises, stores, validates, coordinates, or dials it.

PRNL calls libp2p EnableHolePunching and records tracer-confirmed DCUtR separately from an ordinary direct connection. The pinned libp2p hole-punch path uses simultaneous-connect behavior and supports TCP and QUIC transports. The pinned source's TCP simultaneous-open test notes timing sensitivity. Its reuseport dialer attempts to reuse a TCP listener's local port for outbound dials when possible, with fallback behavior. These are library capabilities; they do not prove that a particular OS/NAT pair will pass a hole punch.

PRNL's custom peer-assisted Genesis coordinator currently accepts and dials QUIC candidates only. Candidate metadata, transport naming, endpoint reuse, diagnostics, registry policy, recovery, and invite validation have TCP/QUIC assumptions. Expanding candidate support is a cross-component change even though native TCP is already available.

### 3.2 Security, recovery, and fallback

The current path uses the persistent libp2p identity, authenticated Noise/TLS or QUIC TLS, authenticated Control observations, bounded signed coordination candidates, one Core-owned Recovery lifecycle, a bounded resource manager, and Relay v2 fallback. Remote address claims remain hints until the appropriate authentication and reachability evidence exists. A new transport must preserve this identity and trust boundary; TLS to an HTTP server or a WebRTC DTLS certificate alone does not authenticate the remote PRNL Peer ID.

### 3.3 Port mapping

Port mapping already uses one bounded manager integrated through the libp2p NATManager lifecycle. The current adapters include finite-lease PCP v2 ANNOUNCE/MAP, NAT-PMP, and UPnP IGD behavior. PCP PEER, PCP Proxy, and provider-coordinated cascaded mapping are not implemented. Mapping results remain unverified hints; a local-gateway response cannot establish end-to-end reachability. See [Automatic Port Mapping Research](automatic-port-mapping-research.md) and [PCP and NAT Behavior Research](pcp-and-nat-behavior-research.md).

### 3.4 Existing indirect dependencies

The current module graph already includes Pion ICE v4.0.10, Pion TURN v4.0.2, Pion WebRTC v4.1.2, and quic-go webtransport-go v0.13.0 as indirect dependencies. Their presence is not an application-level feature and is not permission to import or upgrade them. The direct pinned transport versions relevant to this review are go-libp2p v0.50.0 and quic-go v0.62.0.

Primary source checks: [go-libp2p v0.50.0 default transports](https://github.com/libp2p/go-libp2p/blob/v0.50.0/defaults.go), [go-libp2p v0.50.0 hole-punch package](https://github.com/libp2p/go-libp2p/tree/v0.50.0/p2p/protocol/holepunch), and [go-libp2p v0.50.0 reuseport package](https://github.com/libp2p/go-libp2p/tree/v0.50.0/p2p/net/reuseport).

## 4. Mechanism-by-mechanism assessment

### 4.1 TCP simultaneous open, ICE-TCP, and socket reuse

**Principle.** Both peers learn each other's public-looking TCP endpoint, bind or reuse a compatible local endpoint, and start outbound SYN attempts in a coordinated window. A NAT that tracks simultaneous outbound mappings may admit the crossed SYNs and establish a TCP connection. ICE-TCP represents TCP candidates as active, passive, or simultaneous-open and checks candidate pairs. Socket reuse preserves the source port associated with the mapping rather than creating a new ephemeral mapping.

**Already in PRNL.** The configured Host listens on TCP; Noise/TLS authenticates TCP libp2p connections with the existing Peer ID. Pinned libp2p contains TCP hole-punch logic and a TCP reuseport dialer. DCUtR is enabled. PRNL has TCP direct-connect and security tests. The custom peer-assisted coordinator, however, selects only QUIC candidates, so current peer-assisted endpoint-reuse coordination does not cover TCP.

**Missing / proposed.** First add no new stack: add bounded local regressions for simultaneous-open TCP through the existing Host and expand only the existing signed coordination plan to describe eligible TCP endpoints, socket generation, transport, freshness, and role timing. Candidate validation, diagnostic transport names, Recovery policy, endpoint reuse selection, and success accounting must all agree. Use existing libp2p logic where possible; do not write raw SYN or independent NAT state machinery. Any fallback dial that loses the mapped source port must be reported distinctly.

**Connectivity gain.** It may add a direct path when UDP/QUIC is blocked but TCP is permitted and the two NATs accept simultaneous TCP mappings. It can also improve initiation symmetry in the existing TCP path. It does not help when inbound TCP is prohibited, both NATs use incompatible endpoint-dependent filtering, the peers cannot coordinate timing, or CGNAT/firewall policy rejects the cross-flow.

**Coordinator / relay / two NATs.** Authenticated rendezvous or an already connected relay path is needed to exchange fresh endpoints and schedule the attempt. A relay is not required if simultaneous open succeeds, but must remain available for recovery. Two NATs can sometimes be crossed; there is no guarantee for restrictive NATs or CGNAT.

**Compatibility and dependencies.** Shared Go/libp2p TCP code is suitable for Linux and Windows in principle; the source-port reuse and firewall behavior still needs native runtime verification on both. Android is possible through Go networking but is not validated by this stage. No new library is needed for the first experiment. The pinned TCP/DCUtR source and any OS socket behavior must be validated before claiming equivalent behavior cross-platform.

**Limits, risks, cost.** Attempt timing, endpoint filtering, port allocation, and firewall state are variable. TCP simultaneous open is timing-sensitive and less broadly supported by NATs than ordinary outbound TCP. Socket reuse can be unavailable due to OS/socket ownership or listener selection. Adding TCP candidates increases lifecycle and race surface; keep attempts low, bounded, cancellable, per-peer, and tied to a current socket generation. Historic 64% measurements are not a modern expected success rate.

**Verdict: IMPLEMENT** as a narrow, test-first extension of the existing libp2p/DCUtR and coordination paths, only after acceptance criteria show the current custom QUIC-only selector is the blocker. Do not add a second TCP traversal library.

Sources: [RFC 5382, TCP NAT behavioral requirements](https://www.rfc-editor.org/rfc/rfc5382.html), [RFC 6544, ICE-TCP](https://www.rfc-editor.org/rfc/rfc6544.html), [libp2p DCUtR specification](https://github.com/libp2p/specs/blob/master/relay/DCUtR.md), [go-libp2p v0.50.0 hole-punch source](https://github.com/libp2p/go-libp2p/tree/v0.50.0/p2p/protocol/holepunch), [go-libp2p v0.50.0 reuseport source](https://github.com/libp2p/go-libp2p/tree/v0.50.0/p2p/net/reuseport).

### 4.2 Full ICE, WebRTC, peer-reflexive candidates, Trickle ICE, and TURN

**Principle.** ICE gathers host, server-reflexive, peer-reflexive, and relayed candidates; forms prioritized candidate pairs; performs authenticated connectivity checks; nominates a working pair; and can trickle new candidates while checks run. A peer-reflexive candidate is learned from a valid inbound connectivity check when the source address was not signaled beforehand. ICE restart replaces stale candidate/check state after a network change. WebRTC normally adds DTLS-SRTP and SCTP Data Channels; those media/session layers are not required for PRNL transport.

**Already in PRNL.** PRNL has address observations, freshness, per-peer candidate provenance, authenticated Control and signed candidate updates, DCUtR checks, network generations, cancellation, and a bounded recovery model. The pinned go-libp2p dependency includes a WebRTC transport constructor, but PRNL's default configuration does not listen on its WebRTC multiaddress and PRNL's current application candidate/registry/coordination path is not a configured full ICE agent. Pion dependencies are indirect and unused by PRNL application code.

**Missing / proposed.** If ICE is worth exploring, compare the built-in libp2p WebRTC transport first against a separate Pion ICE/WebRTC adapter. Do not import a second checklist engine into Recovery. A single Core-owned attempt arbiter must own candidate priority, pair limits, nomination, deadlines, cancellation, stale-generation rejection, and Relay fallback. Trickle updates must be signed, transcript-bound, sequenced, consented, size-limited, and preserve the existing freshness model. A successful ICE path must then authenticate the PRNL Peer ID inside the selected transport; signaling identity and DTLS fingerprint alone are not a substitute. Restart must invalidate old candidates without rewriting signed messages. Relay service selection and policy must stay separate from active Relay state.

**Connectivity gain.** ICE adds a widely tested way to check combinations, learn peer-reflexive addresses, and keep gathering/checking incremental candidates. ICE-TCP and TURN can add paths when direct QUIC checks fail. It may improve success where candidates arrive asynchronously or the NAT mapping changes during setup. It does not make a blocked network permissive, and ICE over UDP does not escape UDP filtering.

**Coordinator / relay / two NATs.** Signaling/rendezvous is required to exchange offers, credentials, and trickled candidates. Direct ICE can work through some pairs of NATs if checks cross; TURN is needed when direct checks fail and a reachable TURN server exists. Two restrictive NATs without an accessible TURN/relay or other public path remain disconnected.

**Compatibility and dependencies.** Pion is pure Go and supports Linux/Windows at the library level; exact version and native behavior still need cross-platform tests. Current module versions are behind prospective research versions and must not be silently upgraded. Research-time stable references are Pion WebRTC v4.2.27, ICE v4.4.9, and TURN v5.1.3; the Pion v5 series was release-candidate, so it is not the stable basis proposed here. Pion uses MIT-licensed modules. The alternative libdatachannel is C/C++ with C bindings, MPL-2.0 since v0.18, and dependencies including TLS libraries, usrsctp, plog, libjuice/libnice, and optionally libsrtp. It offers ICE-TCP in newer releases, but adds CMake, CGO/FFI, packaging, ABI, and Windows lifecycle work. Android would require NDK/Android packaging for libdatachannel; Go/Pion is the lower-friction experiment.

**Limits, risks, cost.** ICE increases state and candidate-check fan-out, needs rigorous caps and privacy controls, and exposes host/reflexive network information to signaling peers. Data Channels create a second stream model and would need explicit mapping to PRNL protocols. TURN bandwidth can dominate ongoing costs. Interoperability and library semantics must be tested at exact resolved versions. Do not claim WebRTC gains simply because more candidate types exist.

**Verdict: EXPERIMENTAL** for a local comparative PoC. Reuse libp2p WebRTC if it can satisfy the authenticated Core contract; otherwise evaluate a narrow adapter. Full Pion production integration is not yet justified.

Sources: [RFC 8445, ICE](https://www.rfc-editor.org/rfc/rfc8445.html), [RFC 8838, Trickle ICE](https://www.rfc-editor.org/rfc/rfc8838.html), [RFC 8863, STUN Usage for Consent Freshness](https://www.rfc-editor.org/rfc/rfc8863.html), [RFC 8835, WebRTC transports](https://www.rfc-editor.org/rfc/rfc8835.html), [RFC 8831, WebRTC Data Channels](https://www.rfc-editor.org/rfc/rfc8831.html), [Pion WebRTC releases](https://github.com/pion/webrtc/releases), [Pion ICE](https://github.com/pion/ice), [libdatachannel](https://github.com/paullouisageneau/libdatachannel).

### 4.3 Peer-reflexive candidate discovery

**Principle.** ICE creates a peer-reflexive candidate when a STUN connectivity check arrives from an address not present in the signaled candidate list. The address becomes useful only after the check's integrity, transaction, role, and peer/session context are valid. It is a dynamic observation, not an address oracle.

**Already in PRNL.** PRNL already has observed-but-unconfirmed addresses, peer-assisted observations over authenticated Control, bounded candidate exchange, candidate source/provenance, TTL, network generation, and dial validation. DCUtR performs connectivity checks over the existing relay coordination path. These capabilities are analogous in purpose but are not the complete ICE peer-reflexive candidate state machine.

**Missing / proposed.** In the first phase, make current PRNL endpoint observations less transport-specific and ensure newly observed TCP/QUIC endpoints are attached only to the authenticated peer and current socket/network generation. In a later ICE experiment, use the library's peer-reflexive implementation rather than synthesizing candidates from arbitrary packets. Require authenticated session binding, monotonic expiry, deduplication, address-family checks, rate limits, and no promotion to confirmed reachability before a PRNL-authenticated connection is established.

**Connectivity gain.** Can recover a usable source-reflexive mapping that changed between gathering and checks, and can find an address hidden by incomplete signaling. It improves discovery/selection, not the firewall path itself.

**Coordinator / relay / two NATs.** A rendezvous or existing path carries the checks/signaling. A relay remains necessary if no direct candidate pair succeeds. Two NATs are traversable only if checks create compatible mappings and pass filtering, or a relay is available.

**Compatibility, dependencies, risks.** ICE libraries provide the protocol behavior; PRNL's existing provenance and signed candidate logic can inform the adapter contract. Do not make a raw STUN listener that accepts unauthenticated peer claims into the registry. More discovered addresses mean more privacy exposure and dial attempts; use strict pair and byte caps. Shared implementation is possible on Linux/Windows/Android through Go, but must be tested.

**Verdict: IMPLEMENT** the narrower PRNL observation/provenance integration if a concrete test exposes missing discovery; **EXPERIMENTAL** for full ICE peer-reflexive behavior inside an ICE PoC. Do not implement a parallel STUN/ICE engine.

Source: [RFC 8445, ICE candidate discovery and connectivity checks](https://www.rfc-editor.org/rfc/rfc8445.html).

### 4.4 Adaptive connectivity checks and adaptive waiting

**Principle.** Schedule candidate checks based on fresh evidence, candidate type, pair priority, observed RTT, prior authenticated outcomes, and protocol pacing. Continue gathering while checks run, stop promptly when one is nominated, and retain an independent relay connection. A bounded waiting policy can extend a short check window only when useful candidates are still expected.

**Already in PRNL.** The previous Adaptive NAT Traversal report proposes per-peer evidence and event-driven attempt selection. Current PRNL already has DCUtR, coordination sessions, deadlines, Recovery backoff, candidate TTLs, and path-specific status. ICE itself supplies candidate pair pacing/checklist behavior when used.

**Missing / proposed.** Share one per-peer attempt budget across Recovery, DCUtR, candidate refresh, and any adapter. Give each attempt an explicit deadline, concurrency slot, cancellation token, reason, and telemetry category. Waiting must react to actual events (fresh candidate, generation change, authenticated peer observation, relay ready) rather than arbitrary sleeps or extended TTLs. Preserve Relay while trying Direct. Calibrate only from measured local/field evidence and never infer current NAT behavior from stale history.

**Connectivity gain.** Reduces wasted parallel dials and can give newly arriving candidates a fair bounded opportunity. It primarily improves timing and selection, not the set of physically reachable paths.

**Coordinator / two NATs.** Coordination improves synchronization; relay fallback remains necessary. It does not bypass two restrictive NATs.

**Cost and verdict.** More state and race risk; requires targeted Race Detector and lifecycle tests when implemented. The policy direction is supported by the prior research, but production implementation is a separate task. **IMPLEMENT** only under the already accepted adaptive-policy scope and test gates; this attachment itself is research-only.

Source: [Advanced Adaptive NAT Traversal Research](advanced-adaptive-nat-traversal-research.md).

### 4.5 HTTP, WebSocket, and HTTPS connectivity

**Principle.** A client establishes an outbound TCP/TLS connection to a named service. WebSocket can carry a long-lived bidirectional byte stream; HTTP/2 CONNECT can carry a TCP stream; a custom HTTPS relay can multiplex authenticated peer sessions. An explicit HTTP CONNECT proxy may permit the client to reach a destination through an organization-managed proxy.

**Already in PRNL.** go-libp2p v0.50.0 includes a WebSocket transport constructor, but PRNL's configured listeners and candidate/recovery path do not expose a complete WebSocket transport policy. PRNL already supports Circuit Relay v2 over libp2p, but has no PRNL-owned WSS/HTTPS relay service. There is no generic authorized corporate-proxy configuration in this research stage.

**Missing / proposed.** Prefer an existing libp2p WebSocket transport if it can preserve normal peer authentication and the desired address lifecycle. Otherwise prototype a small outbound-only adapter to a specifically configured, authorized relay. Bind the PRNL identity through the existing cryptographic peer-authentication layer after transport establishment; authenticate relay service identity separately; require explicit relay policy/consent, quotas, finite deadlines, and end-to-end encryption. Proxy support must be explicit configuration and honor its authentication and allowlist rules. Do not tunnel through an unknown proxy or treat an HTTP status response as peer authentication.

**Connectivity gain.** Adds a practical fallback when UDP is blocked but outbound TCP/TLS to a permitted host/port works. A WSS or HTTPS relay can be more reachable from managed networks than a bespoke QUIC/UDP endpoint. HTTP CONNECT can carry TCP to a reachable peer or relay only when the configured proxy permits it. This is a relayed path, not a direct peer connection.

**Coordinator / two NATs.** A rendezvous service is needed to locate participants; a public or otherwise mutually reachable relay is needed to forward traffic. Two restrictive NATs can communicate through that relay if both can establish outbound sessions to it. Without the service or another reachable participant, no path is created.

**Compatibility, cost, risk.** Go standard library/libp2p WebSocket APIs are cross-platform, but local proxy policy and Windows certificate/network APIs require validation. No separate library is necessarily needed. A relay pays persistent bandwidth, connection, abuse defense, and availability costs. HTTPS camouflage must not become a mechanism to bypass network owner policy; use only an explicitly authorized service. Protect against unauthenticated relay allocation, cross-peer mixups, queue exhaustion, slow clients, and metadata leakage.

**Verdict: EXPERIMENTAL** as an optional TCP relay adapter. Implement only after an operator/consent model and a local relay prototype demonstrate a genuinely new UDP-blocked scenario.

Sources: [RFC 9110 CONNECT](https://www.rfc-editor.org/rfc/rfc9110.html), [RFC 8441 WebSocket over HTTP/2](https://www.rfc-editor.org/rfc/rfc8441.html), [RFC 9220 WebSocket over HTTP/3](https://www.rfc-editor.org/rfc/rfc9220.html), [go-libp2p v0.50.0 transports](https://github.com/libp2p/go-libp2p/blob/v0.50.0/defaults.go).

### 4.6 WebTransport

**Principle.** WebTransport provides multiplexed streams and datagrams over HTTP/3/QUIC. It is a client-to-server transport with web-compatible session semantics.

**Already in PRNL.** The pinned libp2p dependency contains a WebTransport transport and quic-go webtransport-go v0.13.0 is in the module graph indirectly. PRNL does not configure WebTransport listen addresses or include it in its current candidate/coordination path.

**Missing / proposed.** If needed for an application/client-server service, add it through a reviewed libp2p transport or a Data Plane adapter. It is not a TCP fallback and should not be placed into the Connectivity Core solely to gain another protocol label. At the research date the IETF WebTransport-over-HTTP/3 work remains an Internet-Draft, not a published RFC.

**Connectivity gain and limits.** Can interoperate with compatible HTTP/3/WebTransport services and multiplex sessions, but still depends on UDP/QUIC reachability between the client and server. It does not help where UDP is blocked. A public service can relay data but then it is a server-backed path.

**Coordinator, compatibility, costs.** Requires an endpoint/session service and PRNL identity binding. Linux/Windows Go support is plausible; Android can use the shared Go stack, subject to platform validation. The present indirect library version is pinned with quic-go; changing it requires coordinated dependency review. QUIC connection/resource budgets and server admission control remain mandatory.

**Verdict: DEFER** as a NAT traversal mechanism; consider only for a separately justified application/server protocol.

Sources: [WebTransport HTTP/3 draft](https://datatracker.ietf.org/doc/draft-ietf-webtrans-http3/), [webtransport-go v0.13.0](https://github.com/quic-go/webtransport-go/releases), [quic-go protocol suite](https://quic-go.net/docs/).

### 4.7 PCP Proxy, upstream PCP, and cascaded port mapping

**Principle.** PCP lets a client request finite address/port mappings from a PCP server. RFC 7648 defines a PCP Proxy that forwards requests toward an upstream PCP server. PCP MAP and PCP PEER are distinct operations with their own semantics; a PCP Proxy is an operator-deployed component, not something a client can invent at the edge.

**Already in PRNL.** PRNL implements bounded PCP v2 ANNOUNCE/MAP for active IPv4 TCP/UDP listeners, alongside NAT-PMP and UPnP. Mapping is finite, tied to active listeners, ownership-checked where applicable, and reported as unverified until independent reachability evidence exists. PCP PEER, IPv6 pinholes, PCP Proxy discovery/configuration, and provider coordination are absent.

**Missing / proposed.** No new probing. If an explicitly administered deployment supplies a PCP Proxy, a future implementation could add a configured upstream server endpoint and route mappings through the existing manager, with exact authorization, short finite lease, per-listener nonce, renewal/delete, address-scope checks, cancellation, and independent reachability verification. Determine how cascaded mapping composes before requesting it. Do not automatically discover a provider service outside the local authorized gateway.

**Connectivity gain.** Could expose a mapping through an upstream NAT/CGNAT when the provider has deployed and provisioned a PCP Proxy for that subscriber. It adds no broad capability when only the customer router supports PCP.

**Coordinator / two NATs.** No peer coordinator is needed for mapping, but each relevant NAT layer must accept mapping or expose a proxy arrangement. Two NAT layers are only traversed if every blocking layer is controlled. Relay may still be needed when the mapping is filtered or unreachable.

**Compatibility, cost, risk.** Existing standard-library PCP code avoids a new dependency. Provider support and policy are unknown. Mapping an unintended interface or accepting a misleading public endpoint creates exposure; retain opt-in policy and existing finite lease/resource checks. Complexity is moderate and deployment utility is highly conditional.

**Verdict: DEFER** until there is a specific, authorized deployment with an upstream PCP endpoint. No general-purpose implementation is justified.

Sources: [RFC 6887 PCP](https://www.rfc-editor.org/rfc/rfc6887.html), [RFC 7648 PCP Proxy](https://www.rfc-editor.org/rfc/rfc7648.html), [RFC 6886 NAT-PMP](https://www.rfc-editor.org/rfc/rfc6886.html), [PRNL PCP research](pcp-and-nat-behavior-research.md).

### 4.8 MASQUE CONNECT-UDP and CONNECT-IP

**Principle.** CONNECT-UDP proxies UDP flows over HTTP Extended CONNECT; the standard permits HTTP/2 or HTTP/3. CONNECT-IP similarly tunnels IP packets over HTTP/1.1 Upgrade, HTTP/2, or HTTP/3. A client connects to a MASQUE proxy; the proxy performs forwarding. It is a proxy tunnel, not a direct peer NAT traversal protocol.

**Already in PRNL.** No MASQUE client/proxy is used. quic-go masque-go v0.6.0 is not a current PRNL dependency. The project already has bounded libp2p relay paths and has a separate Data Plane requirement for future system-level traffic.

**Missing / proposed.** For Connectivity Core, a narrow CONNECT-UDP-over-H2 adapter could be evaluated only if a TCP-reachable authorized MASQUE proxy exists and an accessible destination or PRNL relay service is defined. The reviewed quic-go masque-go v0.6.0 implements HTTP/3 CONNECT-UDP and therefore requires the client-to-proxy QUIC/UDP path; it does not supply the HTTP/2/TCP fallback. A separate HTTP/2 MASQUE implementation and server would need independent API, maintenance, licensing, and interop review. CONNECT-IP belongs primarily to a separately authorized Data Plane/VPN design because it requires IP routing, address assignment, MTU, DNS, and possibly privileged platform work.

**Connectivity gain.** H2 CONNECT-UDP can carry UDP from a client to a proxy over TCP/TLS where the client network permits HTTP/2, but the proxy must then reach the target. If the target is itself behind a restrictive NAT, the proxy alone cannot open it; both peers can instead maintain outbound sessions to an explicitly configured forwarding service. CONNECT-IP offers a broad tunnel to a proxy but does not make the destination reachable by magic.

**Coordinator / relay / both NATs.** An authorized proxy is mandatory; for two restrictive NATs the practical form is a session relay to which both peers dial out. This is still relay infrastructure. No central mandatory service is required if operators or consenting reachable peers provide optional relays.

**Compatibility, dependencies, and cost.** RFC behavior is cross-platform at the protocol level. quic-go masque-go is MIT and has client/proxy implementations but the reviewed package is HTTP/3-specific. Its v0.6.0 release tracks quic-go v0.63.0 rather than PRNL's v0.62.0 pin; its Go 1.25 minimum is below PRNL's Go 1.26 baseline, but dependency/API compatibility is still not drop-in. connect-ip-go is also an optional Go module and its documented use cases are VPN/site-to-site. High bandwidth and egress cost, proxy abuse, DNS rebinding/target authorization, amplification, request quotas, and IP metadata are key risks.

**Verdict: DEFER** for Core. Keep CONNECT-UDP-over-H2 as an **EXPERIMENTAL** local proxy POC only if UDP-blocked/TCP-allowed access is an explicit target. Defer CONNECT-IP to the separately reviewed Data Plane; it is not authorized here.

Sources: [RFC 9298 CONNECT-UDP](https://www.rfc-editor.org/rfc/rfc9298.html), [RFC 9484 CONNECT-IP](https://www.rfc-editor.org/rfc/rfc9484.html), [quic-go masque-go](https://github.com/quic-go/masque-go), [masque-go v0.6.0 API](https://pkg.go.dev/github.com/quic-go/masque-go%40v0.6.0), [quic-go CONNECT-UDP documentation](https://quic-go.net/docs/connect-udp/), [connect-ip-go](https://github.com/quic-go/connect-ip-go).

### 4.9 TURN, including TURN over TCP/TLS

**Principle.** A client allocates a relay address at a TURN server and sends peer traffic through it. TURN can use different client-to-server transports. RFC 6062 adds TCP allocations; RFC 8656's client-to-TURN transport choice must not be confused with the transport used from relay server to peer. A TCP/TLS client connection to a TURN server does not by itself prove that the allocation forwards peer traffic over TCP.

**Already in PRNL.** Circuit Relay v2 provides the current libp2p relay fallback and AutoRelay reservation policy. Pion TURN v4.0.2 is indirect but unused in PRNL application logic. No PRNL TURN service or TURN credentials/policy are configured.

**Missing / proposed.** If a distinct relay interop target exists, first identify the exact TURN mode and server capability, allocation protocol, authentication, credential lifetime, quota, and cross-platform client support. Keep PRNL Peer ID authentication end-to-end inside the relay path. Do not add long-lived shared TURN secrets or assume TCP client transport implies TCP peer allocation.

**Connectivity gain.** A TURN service can bridge peers when direct ICE fails and the service can communicate with each participant. A relay reachable via TCP/TLS may work on UDP-restricted client networks if the service and allocation mode support it. It does not improve direct connectivity.

**Coordinator / two NATs.** Requires signaling/rendezvous and a publicly reachable TURN server or equivalent relay. Both restrictive NATs can connect through it if outbound service access is allowed. Costs include relay bandwidth and allocation operations.

**Verdict: EXPERIMENTAL** only as an optional, measured relay adapter. Existing Circuit Relay v2 remains the default baseline; do not add TURN until a specific interoperability gap is demonstrated.

Sources: [RFC 8656 TURN](https://www.rfc-editor.org/rfc/rfc8656.html), [RFC 6062 TURN TCP allocations](https://www.rfc-editor.org/rfc/rfc6062.html), [Pion TURN](https://github.com/pion/turn).

### 4.10 Tailscale DERP and other HTTPS relay patterns

**Principle.** DERP is an encrypted relay path over TCP/TLS commonly reachable on port 443. Nodes make outbound connections to relay infrastructure, and a control/signaling layer helps select paths. The relay forwards end-to-end encrypted data; its control/identity model is specific to Tailscale.

**Already in PRNL.** PRNL has libp2p Circuit Relay v2, AutoRelay and relay recovery. It has no DERP protocol implementation, Tailscale control plane, or DERP service.

**Missing / proposed.** Treat DERP as an architectural case study, not a drop-in. A PRNL TCP relay would need its own authorization protocol, service identity, relay admission, resource policies, privacy labels, availability and maintenance. Existing Peer ID authentication must remain end-to-end. An optional community/operator relay pool can avoid a mandatory central service but still requires reachable operators.

**Connectivity gain.** Can provide a stable path where outbound TCP/443 works but UDP fails. The improvement is relay availability, not direct reachability. It can support two restrictive NATs when both can reach the relay.

**Verdict: EXPERIMENTAL** for the generic HTTPS/WSS relay design; **DEFER** copying DERP wire/control semantics absent an explicit interoperability requirement.

Sources: [Tailscale device connectivity](https://tailscale.com/docs/reference/device-connectivity), [Tailscale DERP servers](https://tailscale.com/docs/reference/derp-servers), [Tailscale firewall ports](https://tailscale.com/docs/reference/faq/firewall-ports), [DERP source](https://github.com/tailscale/tailscale/blob/main/derp/derp.go).

### 4.11 PCP PEER, UPnP IGD v1/v2, and NAT-PMP

**Principle.** UPnP IGD and NAT-PMP request mappings on a local gateway. PCP MAP requests a mapping; PCP PEER has peer-specific mapping/filtering semantics defined by PCP. These protocols configure a device that already offers the service; they cannot force a remote provider network to expose it.

**Already in PRNL.** Finite UPnP IGD, NAT-PMP, and PCP MAP lifecycles are present as detailed in the current mapping report. PRNL avoids UPnP firewall-control operations and does not declare a returned mapping reachable without independent evidence.

**Missing / proposed.** No generic additional support is recommended. Assess PCP PEER only against a known, authorized gateway and RFC semantics; do not infer that it improves public inbound reachability. UPnP IGD v2 compatibility must be verified through the existing bounded adapter rather than broadened to arbitrary services. Cascaded mappings need a mapping at every translation layer.

**Connectivity gain / verdict.** Can help only where the relevant gateway supports and permits mapping. For cascaded NAT, the first local mapping alone is insufficient. **DEFER** further protocol expansion until a target deployment documents support. Do not use mapping as a replacement for Relay.

Sources: [RFC 6887](https://www.rfc-editor.org/rfc/rfc6887.html), [RFC 6886](https://www.rfc-editor.org/rfc/rfc6886.html), [UPnP IGD specifications](https://openconnectivity.org/developer/specifications/upnp-resources/upnp/).

### 4.12 Native SCTP and SCTP over UDP

**Principle.** Native SCTP is a transport protocol with multistreaming and multihoming. SCTP over UDP encapsulates it for NAT traversal compatibility, but encapsulation still depends on UDP reachability and does not create a public mapping.

**Already in PRNL.** No SCTP transport is used by Connectivity Core. WebRTC Data Channels commonly use SCTP over DTLS/UDP, which remains a UDP path and is an application/transport layer separate from libp2p streams.

**Missing / proposed.** A native SCTP adapter would need a portable stack, framing, security integration, identity binding, candidate exchange, congestion and resource management, and a platform socket strategy. SCTP-over-UDP would still need the same address gathering/hole punching as QUIC/UDP.

**Compatibility and dependencies.** Kernel SCTP availability varies by OS, kernel, firewall and provider. usrsctp is a portable user-space option under BSD-3-Clause, but adding it requires C/FFI or a wrapper and does not solve NAT policy. On Android, native build and packaging add cost.

**Connectivity gain / verdict.** SCTP can add multistreaming semantics, not a broad new NAT path; SCTP/UDP cannot bypass UDP blocks. **REJECT** as a connectivity feature for current Core; reconsider only for a concrete protocol interop requirement.

Sources: [RFC 9260 SCTP](https://www.rfc-editor.org/rfc/rfc9260.html), [RFC 6951 SCTP over UDP](https://www.rfc-editor.org/rfc/rfc6951.html), [usrsctp](https://github.com/sctplab/usrsctp).

### 4.13 DCCP and UDP-Lite

**Principle.** DCCP provides congestion-controlled datagrams; DCCP over UDP encapsulates DCCP in UDP. UDP-Lite allows partial checksum coverage and uses a distinct IP protocol number.

**Already in PRNL / missing.** None is used. There is no current PRNL adapter, broad host-platform support, NAT behavior evidence, or need for partial checksum datagrams in the Connectivity Core.

**Connectivity gain.** DCCP/UDP still requires UDP and a viable mapping. Native DCCP and UDP-Lite are uncommon across consumer NATs and firewalls and may be blocked by protocol-number filtering. They do not solve restrictive NAT or UDP denial.

**Verdict: REJECT** as a traversal strategy. Do not add a specialized transport without an application protocol requirement and measured middlebox support.

Sources: [RFC 4340 DCCP](https://www.rfc-editor.org/rfc/rfc4340.html), [RFC 6773 DCCP over UDP](https://www.rfc-editor.org/rfc/rfc6773.html), [RFC 3828 UDP-Lite](https://www.rfc-editor.org/rfc/rfc3828.html).

### 4.14 HIP and ICE-HIP

**Principle.** Host Identity Protocol separates endpoint identity from IP locators and can use ICE-like NAT traversal extensions. This provides an alternate host-identity architecture, not a way around filtering.

**Already in PRNL.** PRNL already separates stable Peer ID from network addresses using libp2p identity, authenticated connections and expiring address hints.

**Missing / proposed.** A HIP integration would bring a second identity, key/certificate model, naming, rendezvous, transport, and lifecycle. Mapping HIP identities to PRNL Peer IDs would need a signed binding and downgrade-safe validation. Existing libp2p path semantics already solve the identity/locator separation need.

**Connectivity gain / verdict.** HIP/ICE-HIP can still depend on UDP and compatible NAT mappings. It creates no new path class that PRNL lacks. **REJECT** as a Core transport; retain the identity/locator design principle already present.

Source: [RFC 9028 ICE-HIP](https://www.rfc-editor.org/rfc/rfc9028.html).

### 4.15 MPTCP

**Principle.** MPTCP establishes multiple TCP subflows for one connection and can fall back to ordinary TCP when middleboxes do not support MPTCP. It can improve continuity or use multiple interfaces after a working TCP path exists.

**Already in PRNL.** PRNL supports normal TCP and QUIC connections but has no MPTCP socket mode or multipath connection coordinator.

**Missing / proposed.** OS/kernel/library support, endpoint negotiation, listener configuration, identity integration, and path telemetry would be needed. An MPTCP SYN to a peer behind a restrictive NAT is still an unsolicited inbound TCP connection and may be blocked. MPTCP does not replace ICE, relay, or rendezvous.

**Connectivity gain / verdict.** Possible resilience or throughput after initial reachability, not a new initial connectivity scenario. **DEFER** until PRNL has a measured multi-interface TCP continuity requirement.

Source: [RFC 8684 MPTCP](https://www.rfc-editor.org/rfc/rfc8684.html).

### 4.16 IPv6 and transition mechanisms

**Principle.** Native global IPv6 can enable direct reachability when both peers have routable addresses and their firewalls permit traffic. Transition technologies translate or tunnel between address families; they do not imply inbound permission.

**Already in PRNL.** The Core supports IPv4 and IPv6 TCP/QUIC listen addresses and validates public address scope. A usable global IPv6 route is a direct path distinct from IPv4 NAT traversal.

**Missing / proposed.** Continue improving address-family selection and evidence as part of normal recovery. Do not deploy 6to4, NAT64 traversal hacks, or protocol tunnels as generic connectivity methods. NAT64 is primarily IPv6-client-to-IPv4-server translation; it does not create a generally dialable inbound IPv4 endpoint. Deprecated 6to4 should not be used as a new architecture.

**Connectivity gain / verdict.** Native IPv6 is a genuine new path only where both networks and firewalls permit it; it is already within the Core's supported address families. **IMPLEMENT** only bounded family selection/diagnostics when the previous adaptive stage accepts it; **DEFER** transition tunnels pending a specific deployment need.

Sources: [RFC 6146 NAT64](https://www.rfc-editor.org/rfc/rfc6146.html), [RFC 7526 deprecating 6to4](https://www.rfc-editor.org/rfc/rfc7526.html), [PRNL IPv6 direct research](ipv6-direct-research.md).

### 4.17 Tor onion services

**Principle.** An onion service and its client create outbound circuits into the Tor network. Introduction points and a rendezvous point connect the circuits without either participant accepting an inbound public socket. A v3 onion service can therefore be reachable when both endpoints are behind NAT, subject to both being able to reach Tor relays/bridges.

**Already in PRNL.** No Tor/Arti client, onion naming, circuit, or service integration exists. PRNL's identity and Peer ID authentication remain separate from an onion address.

**Missing / proposed.** A research adapter would need to obtain an onion endpoint through an explicitly permitted bootstrap/signaling mechanism, dial it through an embedded Tor/Arti API or managed local Tor process, then run the existing PRNL Peer ID authentication over the resulting stream. Onion service keys must be bound to the intended PRNL identity with a signed record; relay metadata, circuit renewal, shutdown, cancellation, and diagnostics need explicit design. Do not let onion identity replace PRNL identity.

**Connectivity gain.** A real alternative when both peers can make outbound Tor connections but cannot accept inbound connections and no ordinary public endpoint is available. It is not direct in the physical-network sense: Tor relays carry traffic. It may be blocked where Tor is prohibited; bridges or pluggable transports require further authorized infrastructure.

**Coordinator / relay / two NATs.** Tor's distributed directory/introduction/rendezvous/relay system is mandatory infrastructure, though no single PRNL coordinator is required. Both restrictive NATs can work if outbound Tor circuits are available. If both have no allowed egress path at all, Tor cannot help.

**Compatibility, dependencies, cost.** Tor's mature C implementation is BSD-3-Clause; Arti is a Rust implementation with MIT/Apache-2.0 licensing, but embedded onion-service API maturity must be checked against exact release. A Tor sidecar introduces process management, platform packaging, CPU/RAM/bandwidth, clock and directory state, bridge/port policy, privacy, and support burden. Linux/Windows possible; Android integration is materially harder. End-to-end PRNL authentication and encryption remain required.

**Verdict: EXPERIMENTAL** as an optional alternative overlay, not a default transport. A local-only prototype must establish identity binding and lifecycle before any deployment design.

Sources: [Tor onion services overview](https://community.torproject.org/onion-services/overview/index.html), [Tor rendezvous specification](https://spec.torproject.org/rend-spec/rendezvous-protocol.html), [Tor project source/license](https://github.com/torproject/community/blob/main/LICENSE), [Arti](https://gitlab.torproject.org/tpo/core/arti), [Tor device connectivity and bridges](https://community.torproject.org/relay/setup/bridge/).

### 4.18 I2P destinations and tunnels

**Principle.** I2P routers establish outbound tunnels through an overlay network. A destination publishes inbound tunnel leases through the network database; a caller sends through its outbound tunnel toward the destination's inbound tunnel. An application can expose a local TCP service through a configured I2P server tunnel and connect to it through a local client tunnel. Both endpoint applications avoid accepting ordinary public inbound sockets.

**Already in PRNL.** No I2P router, SAM/I2CP client, destination, or adapter exists. As with Tor, PRNL Peer ID remains the identity authority; an I2P destination key would need a signed binding to the expected Peer ID.

**Missing / proposed.** A future prototype could connect through an explicitly configured local i2pd client tunnel or an I2P client API and then run the common PRNL Peer ID authentication over that stream. It must bind the destination to the PRNL identity, respect tunnel startup/readiness, cap tunnel/session resources, and integrate cancellation into the one Core lifecycle. It must not infer a service authorization from a known I2P destination.

**Connectivity gain.** Provides an independent overlay path when ordinary inbound connections fail but both participants can reach the I2P network. It remains relayed through multiple I2P routers, not a direct network path. It is not a general public Internet proxy and may be unavailable where I2P bootstrap/peer traffic is blocked.

**Coordinator / relay / two NATs.** No central PRNL coordinator is necessary, but the I2P overlay, network database, and tunnels are mandatory third-party infrastructure. Both restrictive NATs can communicate if their outbound I2P router connections work. No allowed outbound route means no I2P path.

**Compatibility, dependencies, cost.** The C++ i2pd project has a BSD-3-Clause license and publishes Linux/Windows builds; a separate i2pd-android project exists. A bundled sidecar or embedded library requires native build/packaging, local API hardening, router state, CPU/RAM/bandwidth, readiness, shutdown and update policy. The Java I2P router is another implementation but adds a JVM. This is a substantially larger operational surface than adding a libp2p transport.

**Limits and risks.** Tunnels have setup latency, multi-hop throughput cost, peer-selection/availability dependence, and privacy/anonymity risks. I2P overlay identity is not PRNL identity. Hidden-service destination material is sensitive and must not enter logs, Registry, docs, or Graphify. An adapter must not silently route arbitrary local-user traffic through I2P.

**Verdict: EXPERIMENTAL** as a separate optional overlay adapter; compare its fit and operational cost with Tor before implementation. It is not a replacement for existing Relay v2.

Sources: [I2P tunnel routing](https://www.i2p.net/en/docs/overview/tunnel-routing/), [I2PTunnel API](https://www.i2p.net/en/docs/api/i2ptunnel/), [i2pd 2.61.0 release history](https://github.com/PurpleI2P/i2pd/releases), [i2pd Android project](https://github.com/PurpleI2P/i2pd-android), [i2pd source and license](https://github.com/PurpleI2P/i2pd).

### 4.19 Peer-assisted forwarding through an existing participant

**Principle.** An already reachable PRNL peer offers a bounded forwarding circuit or reverse-dial service. Both endpoints establish outbound authenticated sessions to that peer, which forwards only the authorized pair's traffic. This differs from exchanging an address hint: forwarding is transit and must have separate consent.

**Already in PRNL.** PRNL has peer-assisted Genesis for exchanging fresh candidate observations and libp2p Circuit Relay v2 for relayed connections. It explicitly keeps route claims from granting transit authorization. Existing relay policies and resource manager boundaries apply.

**Missing / proposed.** No generic peer may become a relay automatically. A future peer-assisted relay feature needs explicit per-peer service permission, an authenticated admission token scoped to source/destination/duration/bytes, relay eligibility and reachability criteria, quotas, rate limits, fairness, abuse controls, encrypted end-to-end data, and bounded draining. Never let a registry route claim or capability advertisement grant service consent. Keep public Relay v2 as an independent fallback.

**Connectivity gain.** Can help peers behind two restrictive NATs if both can reach the same consenting public/reachable participant. It can broaden availability without a single central provider when several operators volunteer relays. It increases load and trust exposure at the forwarding peer, though end-to-end encryption can keep payload content private.

**Coordinator / relay / two NATs.** A rendezvous path is needed to find and authorize a common relay; the chosen peer is a relay, not just a coordinator. Both restrictive NATs can connect if each can establish outbound sessions to it. No relay peer means no path.

**Compatibility and verdict.** Can use existing libp2p Relay v2 where its policy is sufficient; custom forwarding needs no new transport library but substantial admission/lifecycle/security work. Cross-platform is possible through the Core. **DEFER** custom forwarding until service consent, capacity, and abuse policy are separately accepted. Continue using existing Circuit Relay v2 under current policy.

Sources: [libp2p Circuit Relay v2 specification](https://github.com/libp2p/specs/blob/master/relay/circuit-v2.md), [PRNL relay policy](circuit-relay.md), [PRNL peer-assisted Genesis](peer-assisted-genesis.md).

## 5. Comparison matrix

| Mechanism | What R2 already has | New scenario or actual gain | Coordinator / public infrastructure | Two restrictive NATs | Verdict |
| --- | --- | --- | --- | --- | --- |
| TCP simultaneous open | TCP listener, TCP security, libp2p DCUtR support and reuseport path; custom assisted plan QUIC-only | Possible direct TCP when UDP is blocked and both NATs accept crossed TCP mappings | Rendezvous helps timing; relay remains fallback | Sometimes, not guaranteed | **IMPLEMENT**, narrowly and test-first |
| Full ICE / WebRTC | Authenticated observations and DCUtR; WebRTC constructor is in dependency but not configured | Checklist, peer-reflexive candidates, Trickle ICE, ICE-TCP, TURN interoperability | Signaling required; TURN for failed direct checks | Sometimes direct; otherwise TURN/relay | **EXPERIMENTAL** |
| Peer-reflexive discovery | Unverified observations, TTL/provenance, authenticated Control | Learns address that differs from signaled mapping during checks | Signaling/check path; relay on failure | Only when check crosses or relay exists | **IMPLEMENT** only through owned ICE/current observation path |
| Adaptive checks/waiting | Bounded Recovery, DCUtR, candidate TTLs and relay | Better selection and timing; does not create reachability | Coordinator improves synchronization | No new path by itself | **IMPLEMENT** under prior accepted policy scope |
| WSS / HTTPS relay | Relay v2 exists; no PRNL WSS relay | Outbound TCP/TLS fallback when UDP is denied | Public or consenting reachable relay required | Yes, if both reach relay | **EXPERIMENTAL** |
| HTTP CONNECT proxy | No generic configured proxy adapter | TCP access to reachable destination through explicit proxy policy | Authorized proxy required | Only if proxy can reach/relay for both | **DEFER / EXPERIMENTAL** |
| WebTransport | Library transport exists but not configured | WebTransport service interoperability over QUIC | Server endpoint; server may relay | Only if UDP path or server service available | **DEFER** for NAT traversal |
| PCP Proxy/upstream PCP | PCP MAP, NAT-PMP, UPnP local mapping | Mapping through upstream NAT only with provider deployment | Provider PCP Proxy; no peer coordinator | Only if every NAT layer cooperates | **DEFER** |
| MASQUE CONNECT-UDP | None; no MASQUE dependency | UDP through an H2/TCP MASQUE proxy; H3 uses UDP already | Authorized proxy, often relay | With a separate reachable relay service | **DEFER**, local POC only if required |
| MASQUE CONNECT-IP | None | IP tunnel for Data Plane/VPN use | Proxy/server required | As a tunnel to server, not direct | **DEFER** to separate Data Plane scope |
| TURN TCP allocations | Circuit Relay v2, no TURN server | Interop relay path with compatible TURN server/mode | TURN service and signaling | Yes when service available | **EXPERIMENTAL** |
| DERP-style relay | Circuit Relay v2 | TCP/443 relay reachability in managed networks | Relay fleet/control policy | Yes, if both can dial relay | **EXPERIMENTAL** generic form |
| PCP PEER / expanded mapping | PCP MAP, NAT-PMP, UPnP | Conditional gateway-specific map/filter behavior | Gateway/provider support | Only if all layers support it | **DEFER** |
| SCTP / SCTP-UDP | No SCTP adapter; WebRTC may use SCTP/UDP | Application multistreaming, not NAT bypass | Same coordinator as UDP; relay as needed | No better than UDP path | **REJECT** for connectivity |
| DCCP / DCCP-UDP / UDP-Lite | None | Specialized datagram semantics | No generic coordinator solution | No | **REJECT** |
| HIP / ICE-HIP | Peer ID already separates identity and locator | Alternate identity architecture only | HIP rendezvous/ICE infrastructure | No new guarantee | **REJECT** |
| MPTCP | TCP path exists | Multi-interface resilience after a TCP connection exists | No NAT bypass; relay may still be needed | No initial path gain | **DEFER** |
| Native IPv6 | IPv4/IPv6 TCP and QUIC listeners | Direct path when global IPv6 and firewall permit | No coordinator beyond existing discovery | Can help if both have permitted IPv6 | **IMPLEMENT** bounded policy only |
| Tor onion service | None | Outbound-only overlay path through Tor when ordinary paths fail | Tor network mandatory; no one PRNL coordinator | Yes if both can reach Tor | **EXPERIMENTAL** |
| I2P destination/tunnel | None | Independent outbound-only overlay path through I2P when ordinary paths fail | I2P routers and network database mandatory | Yes if both can reach I2P | **EXPERIMENTAL** |
| Peer-assisted forwarding | Candidate exchange and Relay v2 | Optional community/operator relay without central mandatory service | A consenting reachable peer relays | Yes if both can reach it | **DEFER** custom service |

### Platform, dependency, resource, and maturity view

The resource ratings below are qualitative engineering estimates, not measurements. “High relay cost” means that forwarding sustained user traffic dominates the service's bandwidth and operating cost; no benchmark or price estimate was run.

| Mechanism | Linux / Windows | Android | New dependency and license | Integration / resource / security profile | Maturity |
| --- | --- | --- | --- | --- | --- |
| TCP simultaneous open | Shared Go/libp2p path; native socket/firewall validation required on both | Go networking is feasible; not verified | None for first extension; existing go-libp2p MIT | Low-to-medium code if reusing DCUtR; low CPU/RAM; timing, mapping and filter variance | Standardized, library implemented; Internet success is topology-dependent |
| Full ICE / WebRTC | Pion Go is the lowest-friction cross-platform option; libdatachannel requires native builds | Pion likely feasible through Go; C++ requires Android NDK/package | Pion MIT (current PRNL indirect pins are older); libdatachannel MPL-2.0 plus native dependencies | High cross-component/session-state cost; moderate CPU/RAM; candidate privacy and pair fan-out | ICE/WebRTC standards mature; PRNL integration unproven |
| Peer-reflexive candidates | Same as ICE or current PRNL observation path | Same as selected implementation | No new dependency if using current authenticated observations; Pion ICE MIT for full ICE | Low-to-medium if existing path; strict update and pair limits required | Mature ICE feature; usefulness depends on changing mappings/check timing |
| Adaptive checks/waiting | Shared Go state machine | Shared Go state machine | No new dependency | Medium concurrency/lifecycle risk; low expected resource use if budgets are enforced | Policy pattern established; PRNL-specific gains unmeasured |
| WSS / HTTPS relay | Go standard library/libp2p, native TLS and proxy behavior still tested per OS | Go client is feasible; background relay process constraints vary | No client library required; optional server source needs its own license review | Medium implementation; high network/egress cost when relaying; admission and abuse risk | Mature underlying protocols; PRNL relay design absent |
| HTTP CONNECT proxy | Go HTTP APIs; platform proxy configuration varies | Go APIs available; device policy varies | Standard library for client; proxy is operator-provided | Medium; external service/credentials and allowlists; never silently bypass policy | Mature protocol; endpoint permissions are deployment-specific |
| WebTransport | Existing Go/libp2p packages; QUIC/UDP still needed | Shared Go may work; not validated | webtransport-go MIT, indirect v0.13.0 | Low-to-medium if libp2p path; UDP and session limits remain | Active draft implementation, not an RFC-standardized UDP fallback |
| PCP Proxy/upstream mapping | Existing PCP client can be extended; gateway behavior is OS/network-facing | Go code portable, router APIs still network-specific | Standard-library PCP logic; no new library | Medium code, low traffic; provider configuration and accidental exposure risk | RFC-defined but deployment support conditional |
| MASQUE CONNECT-UDP | quic-go based H3 implementation; H2/TCP needs another implementation | Go possible; no native system tunnel needed for UDP proxy | masque-go MIT v0.6.0 is H3; H2 library not selected | Medium/high; H3 needs UDP, H2 proxy egress can be costly; target authorization critical | RFC 9298 mature, implementation modes vary |
| MASQUE CONNECT-IP | Platform routing adapter needed | Requires platform VPN/TUN integration | connect-ip-go MIT, optional | High; IP forwarding, MTU, DNS, routing loops, and elevated setup concerns | RFC 9484 mature; belongs to future Data Plane |
| TURN TCP allocation | Pion Go or another TURN implementation; exact server mode tested | Go implementation likely portable | Pion TURN MIT; current PRNL pin v4.0.2 indirect; stable v5.1.3 reviewed | Medium/high; relay bandwidth, credentials, quotas, server operations | TURN mature; TCP allocation support is not universal |
| DERP-style relay | Go client/server can be portable | Go client possible; service deployment required | Tailscale DERP BSD-3-Clause as source reference, not a drop-in | High service operations and bandwidth; privacy/availability and abuse controls | Deployed pattern; PRNL protocol compatibility absent |
| UPnP / NAT-PMP / PCP expansion | Existing PRNL mapping manager covers local gateway path | Go code portable, gateway availability varies | Existing implementation; no new dep proposed | Low/mod; only authorized gateways, finite mappings; no broad traffic overhead | Protocols mature; provider support not guaranteed |
| SCTP / SCTP-UDP | Native stack varies; usrsctp offers portable C implementation | Native packaging/NDK cost | usrsctp BSD-3-Clause; WebRTC stack may already bundle SCTP | High; kernel/FFI lifecycle and no NAT gain; transport-specific attack surface | SCTP mature; irrelevant to blocked-UDP reachability |
| DCCP / UDP-Lite | OS/NAT/firewall support uncommon | No practical common Android stack assumed | No selected maintained dependency | High integration relative to no connectivity gain; protocol-number filtering risk | Standards exist, broad deployment absent |
| HIP / ICE-HIP | Dedicated identity/locator stack needed | Unclear native support and library ecosystem | No selected dependency; likely substantial independent protocol stack | Very high identity, security, discovery and platform cost | Standardized but not mainstream consumer NAT path |
| MPTCP | OS/kernel support differs; deployment requires tests | OS support varies and is not assumed | No selected dependency; kernel/socket API review | Medium; multipath can add buffers/paths but no initial reachability | Useful after TCP connection exists; not a NAT traversal mechanism |
| Native IPv6 | Existing PRNL support; firewall/runtime validation | Shared Go support; device firewall policy varies | None | Low-to-medium selection/diagnostics; ordinary connection resource profile | Mature direct route when globally addressed and permitted |
| Tor onion | Tor C sidecar or Arti; process/cert/runtime tests on Linux and Windows | More packaging and mobile lifecycle work | Tor BSD-3-Clause; Arti MIT OR Apache-2.0 | High; multiple overlay hops, CPU/RAM/bandwidth, latency and privacy complexity | Mature overlay; PRNL adapter absent |
| I2P | i2pd C++ or Java router; native lifecycle differs | Separate i2pd Android project, not a drop-in library | i2pd BSD-3-Clause | High; tunnels, router state, native IPC and overlay traffic | Established overlay; PRNL adapter absent |
| Peer-assisted relay | Existing Relay v2 path; shared Go core | Shared Go transport possible | Existing libp2p relay; no new transport dependency | High policy/abuse/fairness cost; high bandwidth for volunteer peers | Existing relay primitive mature; expanded transit policy absent |

## 6. New-scenario matrix

| Network condition | R2 today | Candidate addition | What would actually change | Remaining requirement |
| --- | --- | --- | --- | --- |
| UDP blocked; outbound TCP to arbitrary public hosts allowed | Direct QUIC fails; ordinary TCP dial may still work if destination is reachable | TCP simultaneous open; optional WSS relay | Direct TCP may succeed in compatible NATs; WSS adds relay fallback | Peer timing and NAT/firewall behavior, or a relay host |
| UDP blocked; only approved HTTPS proxy/host allowed | No generic proxy relay | Authorized HTTP CONNECT/WSS relay | A path through the permitted service becomes possible | Proxy/service owner must permit it; relay costs and consent |
| Both peers behind restrictive NAT; UDP blocked | Direct path unlikely; Relay v2 only if available/reachable | TCP relay, TURN TCP allocation, Tor/I2P overlay, or consenting peer relay | Outbound-only sessions can meet at an intermediary | A shared reachable intermediary is mandatory |
| Double NAT / CGNAT, local router mapping succeeds | Local mapping may only affect first NAT; relay/direct otherwise | Upstream PCP Proxy if ISP supports it | Mapping could cross another layer | Provider support, authorization, and each NAT layer cooperation |
| Network changes during candidate exchange | Existing generation invalidation and Recovery | Trickle ICE / ICE restart | Incremental candidate updates may keep useful attempts alive | One owner must cancel stale checks and revalidate updates |
| A peer has a globally reachable IPv6 address while IPv4 is restricted | Existing IPv6 direct path may work | Better address-family scheduling | Faster use of a real direct route | Remote firewall must permit; both ends need usable IPv6 |
| Existing peers can connect to a common participant | Peer-assisted Genesis hints; Circuit Relay v2 as configured | Explicit peer relay service or relay pool | More operator-provided relay choices | Per-service consent and strict resource/admission policy |
| No permitted egress, no mapping, no public IPv6, no relay/proxy | No path | None of these transports helps | No meaningful change | At least one allowed path or a reachable third party is fundamental |

The matrix does not classify any endpoint as “symmetric NAT” or “cone NAT” without evidence. NAT behavior can differ by protocol, destination, mapping lifetime, and network generation.

## 7. Library and implementation inventory

Versions are factual research references, not a proposal to upgrade. Exact artifacts, transitive licenses, notices, Go version constraints, build tags, and runtime ownership must be reviewed before a separate implementation is authorized.

| Project / version reference | Language and license | Relevance and compatibility note |
| --- | --- | --- |
| [go-libp2p v0.50.0](https://github.com/libp2p/go-libp2p/tree/v0.50.0), MIT | Go | Current PRNL pin; TCP, QUIC, WebSocket, WebTransport, WebRTC constructors, DCUtR and relay ecosystem. PRNL config exposes only TCP/QUIC today. |
| [quic-go v0.62.0](https://github.com/quic-go/quic-go/tree/v0.62.0), MIT | Go | Current PRNL QUIC pin. Later current releases exist, but no upgrade is in scope. |
| [Pion WebRTC v4.2.27](https://github.com/pion/webrtc/releases/tag/v4.2.27), MIT; [Pion ICE v4.4.9](https://github.com/pion/ice/releases/tag/v4.4.9), MIT; [Pion TURN v5.1.3](https://github.com/pion/turn/releases/tag/v5.1.3), MIT | Go | Current module graph has older pins: WebRTC v4.1.2, ICE v4.0.10, TURN v4.0.2. The current v5 series for WebRTC/ICE was release-candidate, not selected as a stable baseline. Moving from TURN v4 to v5 also requires reviewing the paired ICE/WebRTC module matrix. |
| [libdatachannel v0.24.6 release](https://github.com/paullouisageneau/libdatachannel/releases), MPL-2.0 since v0.18 | C++17 with C API | WebRTC, ICE, SCTP, WebSocket; ICE-TCP added in v0.24.0. CMake, TLS backend, libjuice/libnice, usrsctp, packaging and ABI increase Linux/Windows/Android cost. |
| [webtransport-go v0.13.0](https://github.com/quic-go/webtransport-go/releases), MIT | Go | Present indirectly in PRNL module graph; HTTP/3/QUIC only. Not a UDP-blocked fallback. |
| [masque-go v0.6.0](https://github.com/quic-go/masque-go/releases), MIT | Go | Optional HTTP/3 CONNECT-UDP client and proxy; tracks quic-go v0.63.0 instead of PRNL's v0.62.0. Its Go 1.25 floor is below PRNL Go 1.26, but the dependency/API combination is not drop-in. No H2/TCP implementation shown by this project. |
| [connect-ip-go](https://github.com/quic-go/connect-ip-go), MIT | Go | HTTP/3 CONNECT-IP client/proxy for IP tunneling and VPN-like use cases; Data Plane scope, not Core NAT traversal. |
| [usrsctp v0.9.5.0](https://github.com/sctplab/usrsctp), BSD-3-Clause | C | Portable user-space SCTP stack; does not provide NAT traversal and adds native build/FFI obligations. Confirm release/status before any use. |
| [Tor 0.4.9.18](https://forum.torproject.org/t/security-release-0-4-9-18/22725), BSD-3-Clause; [Arti 2.9.0](https://forum.torproject.org/t/arti-2-9-0-released/22705), MIT OR Apache-2.0 | C / Rust | Independent onion overlay choices. Exact embedded client and onion-service API maturity, license notices, target packaging, process model, and Windows/Android support need separate review. |
| [i2pd 2.61.0](https://github.com/PurpleI2P/i2pd/releases), BSD-3-Clause | C++ | Independent I2P overlay router; Linux/Windows and separate Android project. Requires router or tunnel API, native packaging, local IPC security, and identity binding. |
| [Tailscale DERP source](https://github.com/tailscale/tailscale/blob/main/derp/derp.go), BSD-3-Clause | Go | Reference for TCP/TLS relay design; protocol/control plane is not a PRNL drop-in. |

Pion's precise prospective package releases and transitive license inventory should be resolved again at implementation time. This report does not claim that merely being indirect in the current Go module graph authorizes imports or satisfies notice obligations.

## 8. Modular transport architecture options

### Option A — Extend libp2p transports (preferred first)

Keep the existing Host, Peer ID, Control, Registry, Recovery, resource manager, and Relay v2 owners. Enable or extend only a transport whose libp2p security and address lifecycle integrate cleanly. TCP and native WebRTC are the first candidates to inspect. The existing libp2p connection manager remains the source of live authenticated connections.

**Advantages:** smallest identity and lifecycle delta; existing multiaddress, peerstore, security upgrade, stream muxer, dial backoff, diagnostics, resource manager, and relay integration remain available.

**Limits:** not all external protocols fit the libp2p transport interface; the current Core has transport assumptions around TCP/QUIC that still need an explicit migration. Enabling all default transports indiscriminately would increase attack surface and advertised addresses.

### Option B — External authenticated transport adapters

Use an adapter for paths that are naturally outside the Host (for example, Tor, an HTTP relay, or a platform-provided proxy). The adapter must return a byte/session channel to a single Core-owned authenticated peer handshake. It may not declare a peer connected merely because the relay or proxy authenticated. After PRNL Peer ID authentication, the common Core lifecycle owns consent, connection status, diagnostics, cancellation, and resource accounting.

**Advantages:** accommodates protocols that cannot reasonably be represented as libp2p transports and allows optional provider implementations.

**Limits:** mapping an external session into Control, Ping, stream APIs, registry state, and shutdown is nontrivial. It risks creating a second connection abstraction and duplicating authentication or recovery. Sidecar process lifecycle and cross-platform packaging can be costly.

### Option C — Common transport/session abstraction layer

Define one internal connection-attempt arbiter and adapter contract. Existing libp2p is adapter/provider one; future adapters submit bounded, typed candidate sets and return transport sessions. The arbiter owns per-peer deadline, attempt budget, priority, cancellation, deduplication, trust state, relay retention, successful identity binding, and Recovery wakeups. Each adapter owns only protocol-specific dialing and resource closure.

**Advantages:** one adaptive strategy can compare Direct TCP, QUIC, ICE, WSS/relay, MASQUE, or Tor without parallel Recovery loops. It makes transport status and proof level explicit.

**Limits:** this is a significant architectural refactor and should not be done speculatively. A premature generic API could flatten important differences between direct, proxied, relayed, and unverified paths.

### Recommended contract properties

1. An attempt receives a context, expected Peer ID, current network/socket generation, bounded candidate set, policy/consent capability, and one shared budget.
2. It returns a candidate session with explicit path class (direct, relayed, proxied, overlay), transport, endpoint provenance, service identity, and close function. It does not change live-neighbor state.
3. A shared authenticated handshake proves the expected PRNL Peer ID and binds transport/session transcript. The Core alone marks a live connection and updates Registry/Recovery facts.
4. Every adapter obeys deadlines, byte/concurrency limits, cancellation, no-secret diagnostics, and platform lifecycle rules. Relay/transit requires separate service consent and never follows from a route claim.
5. Recovery remains a single worker per existing Core/profile. Adapters do not create hosts or independent retry loops.
6. User payload remains end-to-end protected where a third party forwards it. Relay service identity is separately verified and service authorization is revocable.

The abstraction should be introduced only alongside a concrete accepted adapter and tests. Until then, use existing libp2p ownership and keep external designs as experiments.

## 9. Bounded local proof-of-concept plan

These are proposals for a future authorized stage; none was run in this research checkpoint. Use the existing research harness and production Automation CLI/IPC Invite flow for local connections. Keep all profiles temporary and disk-backed, reuse existing Go caches, and never run external probes.

| PoC | Bounded question | Setup and success evidence | Resource / safety boundary |
| --- | --- | --- | --- |
| TCP DCUtR baseline | Can the existing pinned libp2p TCP simultaneous-open path establish authenticated Direct TCP in a deterministic local topology, and can the production coordinator carry fresh TCP candidates? | Local multi-profile Core instances, one relay-assisted coordination path, expected Peer ID, confirmed Direct TCP, Control and Ping; compare current QUIC and TCP code paths | Local loopback only; few nodes, one attempt budget, no synthetic external addresses, no WAN |
| WebRTC transport availability | Can pinned libp2p WebRTC be configured without duplicate Host/Recovery and can its connection show normal Peer ID/security/Control state? | Local profiles and existing Automation CLI; inspect transport and connection diagnostics | No external signaling or public STUN/TURN; do not add dependency or change production files during research |
| Pion ICE comparison | Does full ICE discover/nominate useful pairs beyond libp2p DCUtR in a fully local deterministic network? | Throwaway isolated worktree/prototype, pinned experimental dependency set, in-process test ICE peers, authenticated PRNL identity binding | No general network sockets beyond loopback; fixed candidate-pair count, bytes, deadlines, and cancellation; not a production implementation |
| Local TURN behavior | Does the selected candidate library actually support the required TCP/TLS client and relay allocation modes? | Test-only local TURN server with explicit mode matrix; verify allocation transport and actual forwarding path | No external TURN credentials or public service; test-owned process and temp state only |
| HTTPS/WSS relay | Can two local PRNL peers reach one local relay over a TCP/TLS session and preserve Peer ID authentication and Relay classification? | Test-local relay service, production CLI invite flow, assert both sessions and end-to-end peer authentication | Per-session/byte caps, no proxy bypass; test-owned process; no public listener |
| MASQUE H2/H3 | Does the exact candidate implementation use H2/TCP or H3/UDP, and can the server safely constrain targets? | Local H2 and H3 proxy fixtures, fixed target allowlist, endpoint/session assertions | No public proxies, no arbitrary target dialing, no tunnel-to-system route; distinguish proxy from peer directness |
| PCP Proxy simulation | Can the existing manager safely request an upstream mapping through a configured fake proxy? | Fake local PCP server/proxy fixtures for error, expiry, renewal, cancellation, and upstream identity | Never call production gateway discovery; no actual mapping packets |
| Tor/I2P adapter lifecycle | Can an overlay stream be bound to PRNL Peer ID and closed/restarted cleanly? | Deterministic fake stream adapter first; later an isolated local Tor/I2P test network if approved | No public overlay network in the first PoC; no user identity state; do not build a parallel recovery worker |
| Peer-assisted relay consent | Can an existing relay service enforce destination, expiry, bytes, concurrency, and revocation? | In-process local peers and test-only relay policy fixture | No production transit service; no route claim grants consent |

Any future local test change requires the relevant targeted Race Detector, lifecycle and resource-limit checks, Graphify refresh, and Linux/Windows cross-build at the appropriate stage gate. Physical Windows runtime must be reported separately from cross-compilation.

## 10. Proposed NAT.1–NAT.8 implementation sequence

This ordering is a recommendation, not an authorization to begin implementation.

1. **NAT.1 — Baseline and contracts.** Freeze the R2 path classification, source freshness and resource budgets. Add a test matrix for the currently implemented TCP/QUIC/Relay behavior. Agree on adapter/session proof semantics before any interface change.
2. **NAT.2 — TCP simultaneous-open coverage.** Validate pinned go-libp2p DCUtR and reuseport on Linux and Windows. If the custom peer-assisted coordinator is the limiting layer, add bounded TCP candidate coordination through the existing authenticated pathway. Keep Relay in place.
3. **NAT.3 — Unified adaptive attempt policy.** Implement the previously researched per-peer selector, event-driven waiting, budget arbitration and path-quality feedback within the single Recovery owner. Reject stale generation/candidates and maintain an independent fallback.
4. **NAT.4 — Full ICE local experiment.** Compare native libp2p WebRTC with a standalone Pion ICE/WebRTC adapter; measure candidate behavior in local fixtures only. Accept production work only if it adds a scenario not already covered and passes identity/lifecycle/limit gates.
5. **NAT.5 — Optional TCP relay proof.** Prototype an authorized WSS/HTTPS relay and establish actual outbound-TCP-only local network-policy fixtures. Specify relay consent, service authentication, quotas, abuse handling, and end-to-end PRNL authentication before production design.
6. **NAT.6 — Relay choice and peer assistance.** Evaluate optional Relay v2/consenting peer relay pools. Keep transit consent separate from Genesis, route hints, and capability declarations. Define fair usage, admission, draining, and abuse response.
7. **NAT.7 — Deployment-specific proxy and mapping.** Consider PCP Proxy, H2 MASQUE, TURN-TCP, or CONNECT only after a documented authorized deployment requires them and its server/client modes are verified. Do not probe for provider support.
8. **NAT.8 — Controlled field validation and platform gate.** Only after separate authorization: consented manual tests on known networks, exact build IDs, transport/path diagnostics, finite attempt budgets, privacy review, Linux/Windows native evidence, Android feasibility, and updated public claims. WAN tests remain separate and must be explicitly authorized.

## 11. Full prospective connection flow

The following describes a possible final design after separate acceptance and implementation. It is not current behavior.

1. **Load identity and start the one Core.** Start the existing profile Host with its persistent PRNL key. Start the existing Control, DHT/Registry, one Recovery worker, resource manager and consent policy. Do not create another Host for an alternate transport.
2. **Discover entry points.** Use bootstrap peers only as hints. Find peers through current DHT/routing discovery, signed invites, Registry recovery, or an explicit rendezvous service. Validate all received metadata as bounded, unverified, expiring hints.
3. **Establish a first authenticated path if one exists.** Prefer ordinary outbound QUIC/TCP to a known peer. If no direct path is available, retain or establish the existing authorized libp2p relay connection. Authenticate expected Peer ID, Control and Ping before reporting a live neighbor.
4. **Exchange fresh candidates and evidence.** Through the authenticated path, exchange only permitted fresh host, IPv4/IPv6, mapped, observed, peer-assisted, TCP/QUIC, and—if accepted—ICE candidates. Bind every update to peer identity, network generation, socket generation, signature/transcript, sequence, expiry, and consent. Do not turn an observation into public reachability proof.
5. **Build one per-peer attempt plan.** The common arbiter scores compatible current candidates and selects a small bounded batch: permitted IPv6 direct, ordinary QUIC, TCP, coordinated simultaneous-open, and optionally ICE pairs. Each attempt gets one deadline and resource slot. Keep Relay usable in parallel as fallback.
6. **Run coordinated checks.** If DCUtR or ICE signaling is available, synchronize only the agreed checks. ICE can add peer-reflexive candidates and trickle updates; PRNL accepts these only through the authenticated session and current generation. Cancel stale or losing checks promptly. Do not spray ports or broaden to unbounded candidate ranges.
7. **Use path-specific fallback when policy permits.** If UDP/QUIC is blocked, try validated TCP. If both direct transports fail and explicit proxy/relay policy permits it, connect outbound to a configured WSS/TURN/Relay v2/Tor/other adapter. The adapter reports a relayed/proxied/overlay path, never Direct. If no approved service is available, remain offline/retrying under bounded Recovery.
8. **Authenticate PRNL end to end.** Over any successful transport, validate the expected Peer ID with the common libp2p/PRNL security handshake and bind the handshake to the transport session. Authenticate the relay/proxy separately. Only the Core may mark the connection live, update neighbor state, enable Control, and record transport/path diagnostics.
9. **Promote only proven facts.** A successful authenticated direct connection may update live direct state; a tracer-confirmed hole-punch is a separate fact. A relay is live only after authenticated circuit/session setup. Mapping, ICE candidate, proxy status, and route claim stay as metadata until their specific proof condition is met.
10. **Recover safely.** On close, network change, service revocation, expiry, or generation mismatch, cancel the affected adapter, close only its owned resources, invalidate stale candidates, wake the one bounded Recovery worker, and retain any independent path still alive. Apply backoff and per-peer attempt budgets.

## 12. Fundamental limits and persistent risks

- No transport can connect two isolated endpoints when neither has a permitted route to the other and no public/third-party intermediary is available.
- Two restrictive NATs, CGNAT, or stateful firewalls are not overcome by changing QUIC to another UDP payload. A reachable relay, cooperating provider mapping, permitted public IPv6 route, or compatible simultaneous-open behavior is still needed.
- A public-looking address, PCP/UPnP response, ICE candidate, peer-reflexive observation, or successful outbound socket is not proof that another peer can dial it.
- TCP 443 is not universally permitted. Enterprise proxies may require authentication, host allowlists, TLS interception policies, or application approval. PRNL must not silently bypass these controls.
- Relay availability has bandwidth, latency, cost, capacity, abuse, jurisdiction, privacy, and failure-domain tradeoffs. Decentralized/peer-assisted relay changes who carries the cost; it does not eliminate the cost.
- Full ICE, TURN, HTTP relays, MASQUE and Tor add candidate/session state, credentials, server operations, and failure modes. The current single Recovery and identity lifecycle should remain the owner.
- Cross-platform API support does not establish equivalent OS firewall, socket reuse, route, process, certificate-store, or shutdown behavior. Linux and Windows remain equal gates; Android is a future feasibility question.
- Measurements must describe the exact build, topology, NAT/firewall, transport, candidate source, path, attempt budget, and sample size. Do not turn historical paper results or a local PoC into a general success percentage.
- No blind port spraying, probabilistic scan, unauthorized gateway probing, or weakened authentication/consent is acceptable as a connectivity optimization.

## 13. Overall recommendations

| Work item | Verdict | Gate |
| --- | --- | --- |
| Extend current TCP/DCUtR assisted candidate path | **IMPLEMENT** | Bounded local regression demonstrates the QUIC-only custom coordinator is the missing layer; preserve single Core and relay fallback |
| Per-peer adaptive candidate/check scheduling | **IMPLEMENT** | Separate implementation authorization, one attempt arbiter, explicit budget, targeted race/lifecycle tests |
| Full ICE/WebRTC and peer-reflexive support | **EXPERIMENTAL** | Local comparison proves a new scenario; one owner binds identity and lifecycle |
| TCP-based optional relay (WSS/HTTPS) | **EXPERIMENTAL** | Explicit relay operator/consent, local TCP-only fixture, end-to-end Peer ID auth and quotas |
| TURN TCP or DERP-like relay | **EXPERIMENTAL** | Specific interop requirement, exact server mode and dependency verified |
| H2 MASQUE CONNECT-UDP | **EXPERIMENTAL** only as local proxy experiment; otherwise **DEFER** | Authorized H2 proxy and reachable target/relay; measured value beyond WSS relay |
| CONNECT-IP | **DEFER** | Separate Data Plane/VPN authorization, platform routing and MTU/DNS design |
| PCP Proxy/upstream PCP | **DEFER** | Documented provider deployment and explicit endpoint; no discovery scan |
| PCP PEER expansion | **DEFER** | Known gateway semantics plus test evidence of new reachability |
| Tor onion adapter | **EXPERIMENTAL** | Local identity-binding/lifecycle prototype and accepted operational policy |
| I2P destination adapter | **EXPERIMENTAL** | Compare with Tor locally; require destination-to-Peer-ID binding and native lifecycle plan |
| Custom peer-assisted relay | **DEFER** | Separate transit-consent, admission, quota, fairness and abuse policy |
| SCTP, DCCP, UDP-Lite, HIP as traversal methods | **REJECT** | They do not add a reachable path class for current requirements |
| MPTCP | **DEFER** | Concrete multi-interface continuity requirement after reachability exists |
| IPv6 transition tunnels | **DEFER** | Specific network deployment need; native IPv6 selection is preferred |

## 14. Source index

### Standards and research

- [RFC 5382 — NAT Behavioral Requirements for TCP](https://www.rfc-editor.org/rfc/rfc5382.html)
- [RFC 6544 — TCP Candidates with ICE](https://www.rfc-editor.org/rfc/rfc6544.html)
- [RFC 8445 — ICE](https://www.rfc-editor.org/rfc/rfc8445.html)
- [RFC 8838 — Trickle ICE](https://www.rfc-editor.org/rfc/rfc8838.html)
- [RFC 8831 — WebRTC Data Channels](https://www.rfc-editor.org/rfc/rfc8831.html)
- [RFC 8835 — Transports for WebRTC](https://www.rfc-editor.org/rfc/rfc8835.html)
- [RFC 8656 — TURN](https://www.rfc-editor.org/rfc/rfc8656.html)
- [RFC 6062 — TURN Extensions for TCP Allocations](https://www.rfc-editor.org/rfc/rfc6062.html)
- [RFC 9298 — Proxying UDP in HTTP](https://www.rfc-editor.org/rfc/rfc9298.html)
- [RFC 9484 — Proxying IP in HTTP](https://www.rfc-editor.org/rfc/rfc9484.html)
- [RFC 7648 — PCP Proxy](https://www.rfc-editor.org/rfc/rfc7648.html)
- [RFC 9260 — SCTP](https://www.rfc-editor.org/rfc/rfc9260.html)
- [RFC 6951 — SCTP over UDP](https://www.rfc-editor.org/rfc/rfc6951.html)
- [RFC 4340 — DCCP](https://www.rfc-editor.org/rfc/rfc4340.html)
- [RFC 6773 — DCCP over UDP](https://www.rfc-editor.org/rfc/rfc6773.html)
- [RFC 3828 — UDP-Lite](https://www.rfc-editor.org/rfc/rfc3828.html)
- [RFC 9028 — ICE-HIP](https://www.rfc-editor.org/rfc/rfc9028.html)
- [RFC 8684 — MPTCP](https://www.rfc-editor.org/rfc/rfc8684.html)
- [RFC 6146 — NAT64](https://www.rfc-editor.org/rfc/rfc6146.html)
- [RFC 7526 — Deprecating 6to4](https://www.rfc-editor.org/rfc/rfc7526.html)
- [Ford, Srisuresh and Kegel, Peer-to-Peer Communication Across Network Address Translators, USENIX 2005](https://www.usenix.org/conference/2005-usenix-annual-technical-conference/peer-peer-communication-across-network-address)

### Current PRNL contracts and research

- [Connectivity Core Freeze r2 integration](connectivity-core-integration-r2.md)
- [Connectivity Core final validation freeze](connectivity-core-final-validation-freeze.md)
- [Advanced Adaptive NAT Traversal Research](advanced-adaptive-nat-traversal-research.md)
- [Hole punching policy](hole-punching.md)
- [Connection coordination](connection-coordination.md)
- [Automatic port mapping](automatic-port-mapping-research.md)
- [PCP and NAT behavior](pcp-and-nat-behavior-research.md)
- [Peer-assisted Genesis](peer-assisted-genesis.md)
- [Circuit Relay policy](circuit-relay.md)
- [IPv6 direct connectivity](ipv6-direct-research.md)

## 15. Change record

This document is the deliverable for a documentation-only research stage based on Connectivity Core R2. It adds no runtime dependency or production behavior. The recommendations are not implementation authorization. The local checkpoint must remain separate from main and remote refs until separately reviewed.
