# PCP and NAT Behavior Research — v0.5.13

**Status:** original architecture/source review preserved below. PCP support was subsequently implemented in v0.5.13.5 and bounded ANNOUNCE probes were performed on the tested Arch Linux and Pornaul VM gateway paths. See the [v0.5.13.5 PCP report](pcp-v0.5.13.5.md) for current implementation and evidence; no PCP MAP request was sent on those networks.

## Current PRNL port mapping

At the time of the initial report, the mapper lived in `internal/portmapping/` and integrated with libp2p's NATManager interface. It then probed NAT-PMP and UPnP IGD; PCP was not implemented. v0.5.13.5 subsequently added a standard-library PCP v2 adapter to this same manager. The current implementation:

- routes gateway discovery through the OS-selected IPv4 gateway;
- probes PCP ANNOUNCE, NAT-PMP, and UPnP IGD in that order, using PCP MAP only after a valid PCP v2 response;
- requests only finite leases (maximum two hours) for active PRNL IPv4 TCP and UDP listeners;
- renews and cleans up only PRNL-owned mappings, verifies an existing UPnP mapping's endpoint and description before reuse/deletion, and bounds mapping count/retries;
- discards previous address hints after a network-generation change and does not return expired mappings;
- labels successful mapping `mapped · unverified`; a gateway reply is not external reachability proof;
- uses no new PCP dependency; PCP protocol code is in `internal/portmapping/pcp.go`.

Automated mapping tests use fake gateway/listener objects; they must never send discovery or mapping traffic to a real router. See [Automatic Port Mapping Research](automatic-port-mapping-research.md) for the current research-build policy and existing manual test plan.

## UPnP, NAT-PMP and PCP comparison

| Mechanism | Current PRNL | What the protocol can do | Important boundary |
|---|---|---|---|
| **UPnP IGD** | Implemented for active IPv4 listeners with finite lease and ownership checks. | A LAN client asks an Internet Gateway Device to install/delete a port mapping. | Controls the reachable local gateway, not an unknown upstream NAT. Router support, policy and IGD version vary. A mapping result does not prove end-to-end dialability. |
| **NAT-PMP** | Implemented for IPv4, finite map/renew/delete. | A client asks its IPv4 NAT gateway for an external address and port mapping with a lifetime. | Requires a NAT-PMP gateway on the local link; it does not control a carrier NAT unless that network exposes a suitable service. |
| **PCP** | Limited PCP v2 ANNOUNCE + MAP for active IPv4 TCP/UDP listeners, gated by successful ANNOUNCE. | PCP can request temporary mapping or filtering behavior from a PCP server/NAT/firewall and supports IPv4 and IPv6-related use cases under RFC 6887. Lifetime and explicit renewal are protocol concepts. | Current PRNL support does not implement IPv6 firewall pinholes. Client support alone does not create a server. It only controls the PCP server(s) actually reachable and authorized on that path. A consumer router PCP mapping does not automatically map an ISP CGNAT. |
| **PCP Proxy** | Not implemented. | RFC 7648 describes a deployed proxy role that forwards PCP requests toward upstream PCP servers. | It is an operator/provisioning arrangement, not a feature that a client can assume exists or enable by probing arbitrary provider networks. |

Primary sources: [NAT-PMP RFC 6886](https://datatracker.ietf.org/doc/html/rfc6886), [PCP RFC 6887](https://datatracker.ietf.org/doc/html/rfc6887), [PCP/DDNS RFC 7393](https://datatracker.ietf.org/doc/html/rfc7393), and [PCP Proxy RFC 7648](https://datatracker.ietf.org/doc/html/rfc7648). RFC 7393 is informational, not a PCP server capability guarantee. RFC 7648 describes a proxy architecture; it does not imply universal ISP deployment.

### Double NAT and CGNAT implications

In a two-layer path, a mapping on the home gateway only changes the first translation. The upstream device must either have an independently usable mapping, expose PCP to the subscriber, or provide a proxy/service that coordinates both. When any layer performs endpoint-dependent mapping/filtering or blocks unsolicited ingress, a local gateway success may still be unusable from the public Internet.

PCP can improve a particular network only when the relevant gateway(s) implement it and policy allows the request. A client cannot force a carrier to expose a PCP server, cannot infer an upstream mapping from the CPE's external address, and cannot use PCP to remove a firewall/security policy it does not control. Do not claim PCP “solves CGNAT” generically.

PCP could provide mappings for TCP and UDP listeners, and could be relevant to IPv6 firewall pinholes on capable gateways. PRNL would still need to preserve the existing rules: active listeners only; finite leases; explicit user consent for public release; ownership-safe cleanup; bounded renewal; re-evaluate after network-generation change; treat returned endpoint as unverified; confirm reachability independently through AutoNAT or an authenticated remote connection.

## NAT behavior profiling

The older labels “full cone,” “restricted cone,” “port restricted” and “symmetric” collapse distinct properties. [RFC 4787](https://datatracker.ietf.org/doc/html/rfc4787) describes UDP mapping behavior and filtering behavior as separate dimensions; [RFC 5382](https://datatracker.ietf.org/doc/html/rfc5382) describes TCP NAT behavior, and [RFC 7857](https://datatracker.ietf.org/doc/html/rfc7857) updates NAT behavioral requirements. A single broad label can be wrong when TCP and UDP differ or multiple translations are composed.

| Property | What a controlled test needs | What PRNL can infer today | Why one observation is insufficient |
|---|---|---|---|
| Endpoint-independent mapping (EIM) | Compare external endpoint for the same internal socket while sending to multiple distinct destination IP:ports. | The existing STUN and Identify observation records endpoint/source/time/socket generation, but normal operation does not run a complete classification matrix. | One mapped endpoint says nothing about how the same socket maps to a second destination. |
| Address-dependent mapping | Same internal socket to multiple ports at one destination IP, compared with another destination IP. | Not established by one STUN binding. | Must distinguish destination IP from port effects and allow for mapping expiry/change during probes. |
| Address-and-port-dependent mapping | Compare distinct destination IP and port using controlled independent observers. | Not established today. | A public STUN server alone supplies only one vantage/tuple; route or timing changes can confound results. |
| Filtering behavior | Send outbound packets to controlled sources, then have multiple authorized external endpoints attempt inbound to the mapped address/port. | AutoNAT/Identify may confirm a specific path/address, but PRNL does not classify filtering behavior completely. | Mapping and filtering are separate; success from one peer does not prove acceptance from another source. |
| Port preservation | Record internal and external ports for repeated mappings/renewals and different target tuples. | Mapping manager reports internal/external ports for its specific live lease. | Preservation for one gateway and one protocol is not a prediction guarantee or a peer's destination-specific mapping. |
| Mapping lifetime | Stop refresh and probe at known intervals, across transport and destination combinations. | Current manager knows requested/returned finite lease lifetime, not the expiry of every NAT state created by arbitrary outbound traffic. | A lease lifetime does not equal a generic UDP hole lifetime; TCP/QUIC and network idle policy differ. |
| Hairpinning | Two clients behind the same NAT communicate via each other's external mapping. | Not tested by current feature tests. | Hairpin support is optional/variable and says little about an external Internet peer. |
| Multi-layer NAT | Observe each known gateway and compare private WAN/public endpoint; instrument only authorized layers. | In Arch's reported case the home router WAN IPv4 was private and differed from the externally observed address, confirming an upstream translation exists. | Does not distinguish provider CGNAT from another upstream NAT without further authorized evidence. |

RFC 5780 describes experimental NAT behavior discovery with a STUN server that has multiple IP addresses/ports. Its classification requires those alternate server endpoints and carefully chosen probes; it cannot infer hidden layers or the behavior of every peer destination from one mapping. [RFC 8489 STUN](https://datatracker.ietf.org/doc/html/rfc8489) explains mapped-address discovery but a STUN Binding response is not itself proof that a peer can dial back. Avoid the legacy “symmetric NAT” label unless the actual RFC mapping test coverage is recorded.

### Safe profiling plan (future, not run here)

For an authorized laboratory or user-consented network only:

1. Use at least two independent controlled public observer addresses and ports, under one operator, rather than unrelated public servers whose behavior/retention is unknown.
2. Record socket identity/generation, internal listener port, external observed tuple per observer, address family, transport, exact destination tuple, time/elapsed interval, and whether probe was sent/received.
3. Use a bounded matrix of destination IP/port pairs with conservative pacing. Do not scan ranges or probe third-party targets.
4. Repeat over known mapping-age intervals only when necessary; make maximum packets/duration explicit and stop on network change.
5. Report each observed property independently with sample count/confidence and `unknown` when tests are insufficient. Never serialize a single global NAT type into public Control State or invitations by default.
6. Compare profile results against a simple baseline: direct dial, PRNL Coordination, Relay, and existing DCUtR. Keep Relay fallback available.

Profiling itself leaks a network fingerprint (provider path, port behavior, address family and stability). Keep results local by default, use a short TTL, allow clearing, and do not broadcast per-user history.

## Specific network evidence and limits

### Megacable / Arch Linux

The user's prior observation reports UPnP support on the home router, a private WAN IPv4 on that router, and a different externally observed IPv4. This confirms an upstream translation between the local gateway and public observation. It does **not** identify whether that upstream device is the ISP CGNAT, a second customer-controlled router, or another topology layer. UPnP on the first router only controls that router. The user confirmed a global IPv6 address and outbound IPv6 route; incoming IPv6 has not been independently tested. The later v0.5.13.5 PCP v2 ANNOUNCE probe received an immediate UDP connection refusal on the current OS-selected IPv4 gateway. This means no responder was available at probe time; it is not an ISP-wide conclusion.

### Sibseti / Pornaul VM

Prior user testing reports NAT-PMP mapping creation and authenticated direct QUIC to Arch. Incoming reachability of each mapped TCP and UDP endpoint was not separately proven, and the VM did not have a usable global IPv6 route. The later v0.5.13.5 probe received an 8-byte NAT-PMP version-0 unsupported-version reply to PCP v2 ANNOUNCE. No PCP MAP request was sent, so PCP lease support was not established. A NAT-PMP response only confirms the local gateway's action, not every upstream layer.

### VPS2

VPS2 was used as an available public entry point. It is a useful independent participant in future tests, but it is not an architectural requirement and its public reachability must be rechecked for each exact listener/build. Provider-level PCP conclusions are **UNKNOWN**.

No provider-wide statement is made. A public article mentioning a provider's use of CGNAT somewhere is not evidence that this subscriber's exact line uses it; an observed private WAN address in this specific test is stronger evidence of an upstream translation but still does not identify the layer owner.

## PCP implementation decision criteria (historical)

Do not add PCP solely because it is a standards-track protocol. A future proposal should first:

1. Verify support on an authorized gateway through an explicit capability query, not wide subnet probing.
2. Prototype a fake PCP gateway for ANNOUNCE/MAP, renewal, expiry, error codes, restart and network-generation tests; ensure test paths cannot emit packets to production gateway discovery.
3. Determine whether the relevant deployment exposes the PCP server at the local CPE only or through a configured proxy to the upstream NAT.
4. Define a finite lease ceiling, exact active listener scope, idempotent renewal and safe cleanup. A timeout or process crash must leave only a bounded lease that expires.
5. Check conflict with existing UPnP/NAT-PMP mappings and avoid duplicate external ports or conflicting protocols.
6. Preserve state vocabulary: requested, granted, current mapping, independently confirmed reachable, stale, expired, failed. A successful PCP MAP response is not reachability proof.
7. Add a separately authorized real-gateway test only after fake tests and user consent. Never change system firewall/router settings or create a mapping in automatic tests.

The original recommendation was to defer implementation until capability had been probed. That probe and the implementation decision are now documented in [PCP Support v0.5.13.5](pcp-v0.5.13.5.md). Real PCP MAP support remains unconfirmed on the checked networks.

## References

- [RFC 6887 — Port Control Protocol](https://datatracker.ietf.org/doc/html/rfc6887)
- [RFC 7393 — PCP and Dynamic DNS](https://datatracker.ietf.org/doc/html/rfc7393)
- [RFC 7648 — PCP Proxy](https://datatracker.ietf.org/doc/html/rfc7648)
- [RFC 6886 — NAT-PMP](https://datatracker.ietf.org/doc/html/rfc6886)
- [RFC 4787 — UDP NAT behavioral requirements](https://datatracker.ietf.org/doc/html/rfc4787)
- [RFC 5382 — TCP NAT behavioral requirements](https://datatracker.ietf.org/doc/html/rfc5382)
- [RFC 7857 — Updates to NAT behavioral requirements](https://datatracker.ietf.org/doc/html/rfc7857)
- [RFC 5780 — NAT behavior discovery using STUN](https://datatracker.ietf.org/doc/html/rfc5780)
- [RFC 8489 — Session Traversal Utilities for NAT](https://datatracker.ietf.org/doc/html/rfc8489)
- Existing implementation notes: [Automatic Port Mapping Research](automatic-port-mapping-research.md), [IPv6 Direct Research](ipv6-direct-research.md), [Connectivity Research](connectivity-research.md).
