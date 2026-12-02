# Automatic Port Mapping Research — v0.5.11.5 / v0.5.13.5

## Scope and policy

The v0.5.11.5 research build enables Automatic Port Mapping on application startup. This is a temporary research policy, not a public-release consent model. The startup wizard and headless CLI do not ask for confirmation on every run. The mode is not yet a per-profile user setting; a future public release must add explicit user control and consent before changing the default.

The network core keeps an explicit `PortMappingMode` option. Direct core callers default to `disabled`; the application configuration supplies `enabled` for this research build. This keeps router discovery out of unit tests and other embedded callers unless they explicitly opt in.

Port mapping is best effort. If the local gateway does not support a recognized protocol, rejects a finite lease, or is behind another NAT, normal PRNL operation continues through direct, Relay, or other currently available paths. An accepted mapping is only `mapped · unverified`; it does not prove public reachability. AutoNAT remains the independent source for reachability evidence.

## Audit of the existing stack

The project remains on `go-libp2p v0.50.0`. Its `libp2p.NATPortMap()` option installs the standard BasicHost `NATManager`, and BasicHost uses that manager while building its local/advertised host address list. The library implementation already understands UPnP and NAT-PMP, but the inspected v0.50.0 manager retries a rejected finite lease with lifetime `0`. That fallback conflicts with PRNL's finite-lease policy, so this stage supplies a small `basichost.NATManager` adapter instead of enabling `NATPortMap()` unchanged.

The module graph already contained the exact versions used here:

| Protocol / dependency | Current support | Use |
| --- | --- | --- |
| NAT-PMP, `github.com/jackpal/go-nat-pmp v1.0.2` | Implemented | Discover the OS-selected IPv4 gateway and request, renew, and delete finite TCP/UDP mappings. |
| UPnP IGD WAN IP/PPP services, `github.com/huin/goupnp v1.3.0` | Implemented | Bounded SSDP discovery and context-bounded mapping requests with ownership checks. |
| PCP (RFC 6887) | Limited implementation added in v0.5.13.5 | Standard-library PCP v2 ANNOUNCE/MAP adapter for active IPv4 TCP/UDP listeners, gated by ANNOUNCE; no external dependency. |

`go-netroute v0.4.0`, already present through libp2p, selects the IPv4 route and local source address used to scope gateway discovery and map only the interface that routes through that gateway. No dependency version was upgraded.

## Comparative notes

- **go-libp2p:** the BasicHost NAT manager is the right integration point because it feeds mapped endpoints into libp2p's host address lifecycle. PRNL keeps that integration but replaces the unsafe permanent-lease fallback with a finite-only manager.
- **NAT-PMP and PCP:** RFC 6886 describes temporary mappings and lifetime renewal; RFC 6887 gives PCP an explicit lifetime model and broader NAT/firewall control. PRNL uses the existing NAT-PMP library and the v0.5.13.5 standard-library PCP adapter inside the same lifecycle.
- **ZeroTier:** its protocol documentation describes UPnP/NAT-PMP mapping as one direct-connectivity mechanism alongside peer discovery and traversal. This supports keeping mappings as an optional path improvement rather than equating a mapping with a working peer path.
- **Iroh:** its public design combines address discovery, QUIC NAT traversal, network-change handling, and relay fallback. A port mapping cannot replace those mechanisms; PRNL retains its existing AutoNAT, Recovery, Relay, and DCUtR decisions.
- **Tailscale:** its connectivity design is also layered around direct paths and relay fallback, with local port mapping as one optional aid. PRNL does not copy its control-plane architecture or add a central service.

These comparisons inform integration boundaries only. No external implementation code was copied.

## Mapping policy and scope

- In this research build, application startup selects `enabled` automatically without a per-launch prompt. The core API remains disabled unless the embedding caller explicitly opts in. Public distribution must add user settings and an explicit consent model before adopting this default.
- The application requests mappings only for active IPv4 libp2p TCP listeners and UDP listeners (including QUIC). An internal listener port of zero is never sent to a gateway; the manager reads the OS-assigned port. NAT-PMP may use suggested external port zero on its initial request so the gateway can choose a high-numbered port.
- Loopback, link-local, IPv6-only, multicast, and non-local endpoints are ignored. When multiple specific private interfaces bind the same transport/port and the target would be ambiguous, the manager skips that mapping.
- At most eight entries are managed. A single worker discovers, creates, renews, removes, and retries mappings sequentially.
- PCP v2 ANNOUNCE is probed first, followed by NAT-PMP and UPnP. PCP MAP is used only after a valid ANNOUNCE response. UPnP is accepted only when the SSDP Location IP matches the OS-selected IPv4 default gateway; a rejected mapping falls back to another detected implementation.
- UPnP refuses to replace an existing mapping unless its internal endpoint and exact `PRNL Connect` description match. Cleanup re-reads the record and deletes only that PRNL-owned tuple.
- NAT-PMP cleanup is limited to mappings created and tracked by this manager. A failed cleanup leaves only the finite lease to expire.
- No firewall rule, DMZ, UPnP firewall service, NAT-PMP/PCP firewall control, router credential, or system route is changed.

## Lifecycle

The manager asks for a two-hour lease, confirms the gateway-reported lifetime, and renews at a jittered point between one-half and five-eighths of that lifetime. NAT-PMP renewals request the gateway-assigned external port, and NAT-PMP deletion follows the protocol's zero suggested-port and zero-lifetime form. PCP uses its stable per-listener nonce, suggests the previous endpoint during renewal, honors a gateway error lifetime, and deletes with a zero-lifetime MAP request. PRNL never retries a rejected finite lease with lifetime zero. If a device ignores or rejects the finite lease, PRNL rejects the mapping; UPnP cleanup occurs only after verifying the PRNL description and exact internal endpoint. A crash may leave a bounded PCP/NAT-PMP lease until expiry.

Network Generation changes invalidate local mapped-address hints and trigger discovery again. The old finite router lease is allowed to expire rather than being deleted through a possibly changed interface. A normal listener close removes its owned mapping best-effort. On orderly shutdown PRNL checks ownership and attempts cleanup; a crash can leave a finite lease until its expiry. Backoff and jitter bound repeated discovery and mapping failures.

Only globally routable IPv4 mapped addresses are returned from the libp2p NAT manager to the host address manager. Private WAN, loopback, link-local, and shared CGNAT endpoints are never exposed as public mapped addresses. Even a global-looking mapped endpoint remains unverified until libp2p reachability evidence says otherwise. AutoNAT role, Bootstrap role, and successful outbound dialing do not prove inbound reachability.

## Diagnostics

Overview and headless startup output show mode, gateway-discovery state, the selected/available mapping protocol, current internal and external endpoints, status, expiry, and last error where known. Events record discovery, mapping activation/failure, and cleanup. Accepted mappings are labeled `mapped · unverified`; reachability is still displayed separately.

The manager contributes addresses through libp2p's `NATManager` hook. BasicHost then performs its usual host-address update, which reaches Identify and PRNL Control State through the existing address-update worker. Existing Registry provenance and Recovery policy remain in force; an address is not promoted to confirmed reachability by this integration.

## Automated validation

Unit and integration tests inject fake listeners and fake gateway implementations. They do not call the production discovery function, send SSDP/PCP/NAT-PMP packets, or create router mappings. Application configuration defaults to `enabled` for this research build, but core API tests remain disabled unless they explicitly provide a fake manager. Tests cover active TCP/UDP listener selection, mapped multiaddress construction, loopback/IPv6 exclusion, finite lease rejection, PCP MAP/renew/delete and retry lifetime, NAT-PMP renewal/deletion parameters, UPnP ownership checks, protocol fallback, refresh on Network Generation, diagnostics, and shutdown cleanup.

No real router or WAN test was performed for v0.5.11.5. Compilation and tests are not evidence of UPnP/NAT-PMP support on a particular gateway, inbound reachability, NAT traversal, or CGNAT bypass.

## Manual WAN test plan

The application performs finite mapping requests automatically in this research build, without asking on each launch. Run these checks only on a network and gateway you are authorized to administer. Keep firewall and router settings unchanged. Use a test PRNL profile and capture the initial gateway mapping table if the router UI exposes it.

1. On Linux or Windows, start a research build with the Startup Wizard or `-headless`. Confirm Overview reports `enabled` and that only the active PRNL TCP/UDP ports are attempted.
2. Inspect `diagnostics --json` for `snapshot.PortMapping.protocol_capabilities`. A supported gateway may report PCP, NAT-PMP, or UPnP; PCP ANNOUNCE success still does not prove MAP support or inbound reachability. Absence/rejection of a protocol leaves normal PRNL operation running.
3. Compare the router mapping table before and after. Verify the target address is the machine's current LAN IP, the mapped ports match active PRNL listeners, and the lease expires within two hours.
4. Independently test mapped reachability from a peer outside the LAN. Do not infer reachability from the router's success response or from an observed endpoint.
5. Restart PRNL with the same profile and verify lease renewal. Then stop it normally and confirm PRNL's own mappings are removed when supported. For an abrupt stop, wait for the finite lease to expire.
6. Change the host's network and confirm the old address stops being advertised locally, the new interface/gateway is re-evaluated, and recovery continues using existing paths while mappings refresh.
7. Repeat with mapping unsupported and, where available, behind double NAT/CGNAT. Confirm mapping failure is non-fatal and Relay/other existing paths remain usable.

Do not interpret one successful gateway or WAN scenario as evidence for all NAT types.

## Sources

- [go-libp2p v0.50.0 `NATPortMap` option](https://github.com/libp2p/go-libp2p/blob/v0.50.0/options.go)
- [go-libp2p v0.50.0 NAT manager implementation](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/net/nat/nat.go)
- [RFC 6886 — NAT-PMP](https://datatracker.ietf.org/doc/html/rfc6886)
- [RFC 6887 — PCP](https://datatracker.ietf.org/doc/html/rfc6887)
- [ZeroTier protocol documentation](https://docs.zerotier.com/protocol/)
- [Iroh connectivity recovery](https://www.iroh.computer/blog/healing-connections)
- [Iroh 0.98 NAT traversal and relay notes](https://www.iroh.computer/blog/iroh-0-98-0-getting-back-to-traversing-nats)
- [Tailscale device connectivity](https://tailscale.com/docs/reference/device-connectivity)
- Existing PRNL research: [Connectivity Research](connectivity-research.md), [Real Network Testing](real-network-testing.md), [Network Change Detection](network-change-detection-research.md), and [IPv6 Direct](ipv6-direct-research.md).

## Changed files

- `internal/portmapping/`: finite-lease gateway manager, PCP/NAT-PMP/UPnP adapters, and fake-gateway tests.
- `internal/node/node.go`, `internal/node/portmapping.go`, `internal/node/reachability_worker.go`: libp2p integration, Snapshot, events, and Network Generation refresh.
- `internal/config/config.go`, `cmd/pornaul/main.go`: temporary research default and version `0.5.11.5`.
- `internal/tui/model.go`, `internal/tui/model_test.go`: Overview diagnostics and display coverage.
- `go.mod`, `THIRD_PARTY_NOTICES.md`: direct use of already resolved gateway and route dependencies.
- `README.md`, `CHANGELOG.md`, `ROADMAP.md`, `docs/roadmap.md`, and this document: policy, current support, and remaining WAN validation.

For v0.5.13.5 PCP implementation details and the current Arch/Pornaul VM gateway probe results, see [PCP Support](pcp-v0.5.13.5.md).
