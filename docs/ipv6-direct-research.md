# v0.5.11.4 — IPv6 Direct

## Scope and evidence boundary

This stage audits and hardens the existing IPv4/IPv6 paths. It does not add a transport, a second address-discovery system, a custom Happy Eyeballs implementation, NAT64/6to4 support, router mapping, or a new Recovery worker. A global-unicast IPv6 address or selected OS route is not proof that an unsolicited inbound connection can reach the process. Only a current AutoNAT result for the relevant address, or an authenticated live connection, is reachability evidence.

The local automated IPv6 tests use loopback TCP and QUIC. In this execution environment `/proc/net/if_inet6` showed only `::1` on loopback and `/proc/net/ipv6_route` had no IPv6 default route. `ip -6` could not query netlink in the sandbox (`Operation not permitted`). Therefore public IPv6, remote IPv6, provider firewall behavior, and WAN fallback have not been tested here.

## Existing implementation audit

| Area | Existing behavior and result |
| --- | --- |
| Default listeners | `internal/config.defaultListenAddresses` configures IPv4 and IPv6 TCP plus QUIC. Ordinary nodes use OS-assigned port `0`; Bootstrap startup uses `4001`. Explicit repeated `-listen` arguments are retained. An IPv4-only configuration remains valid. |
| Active listeners and ports | Configured, active, and advertised addresses remain separate in Snapshot. `ApplyPreferredUDPListenAddresses` restores QUIC ports by address family; the existing regression test covers IPv6. This stage did not change persistence. |
| Transports and host | go-libp2p `v0.50.0` provides TCP and QUIC; the module pins quic-go `v0.62.0`. `StartWithOptions` passes IPv4/IPv6 multiaddresses to the same host. No identity, DHT, Control Protocol, or role is tied to an address family. |
| DHT, entry points, and Control | DHT and Control Protocol operate over authenticated libp2p connections. A normal Peer can be an entry point when its actual address is usable; the Bootstrap role is not a reachability signal. The new integration tests start an ordinary IPv6 peer and join it over both TCP and QUIC. |
| Reachability | Reachability Manager keeps global AutoNAT v1 state, IPv4 v2 observations, IPv6 v2 observations, and per-address status separate. Listening addresses and Identify observations remain unconfirmed. A negative result for one family does not set the other family. |
| Identify and candidates | Identify observations are candidate hints, bound to source, age, socket generation, and Network Generation. They do not prove that the same endpoint is reachable from a different peer. Coordination authenticates the peer and validates its candidate before dialing. |
| Recovery and address selection | Recovery preserves authenticated endpoint history and the libp2p dial backoff/black-hole protections. Its ranker wraps the pinned libp2p default rather than replacing it. Existing successful endpoint preference is bounded. |
| Network changes | The existing monitor snapshots local interfaces and OS-selected IPv4/IPv6 routes. A changed IPv6 host address or prefix advances the existing Network Generation; old AutoNAT/Identify/STUN/coordination evidence becomes stale for current decisions, while history is retained. It does not recreate the host or listeners. |
| Address ordering and display | Peer addresses have a stable deterministic sort. Active connection multiaddresses are shown separately from unverified hints. Details now expose the active transport and path address family. |

The older [v0.5.6 connectivity report](connectivity-research.md) accurately records that its Arch and VPS samples lacked an IPv6 default route. Its statement that ordinary defaults were TCP-only was true for that historical binary; current defaults include TCP and QUIC for both IP families.

## Confirmed address-policy defect and correction

Coordination's IPv6 candidate validator previously used `netip.Addr.IsGlobalUnicast()` without applying libp2p's public-address classifier to IPv6. Go's [`netip.Addr.IsGlobalUnicast`](https://pkg.go.dev/net/netip#Addr.IsGlobalUnicast) includes unique-local IPv6 and does not mean globally reachable. The pinned `go-multiaddr` v0.16.1 classifier excludes `2001:db8::/32`, but does not include later documentation space `3fff::/20` and treats some other special-purpose ranges as public. As a result, some non-host IPv6 ranges could pass candidate validation.

The audit also found a separate family-specific regression in `publicIPFamily`: its IPv4 branch accidentally called the IPv6-only policy helper. Consequently, AutoNAT v2 IPv4 results were ignored when building the per-family Snapshot. The branch now applies IPv4 validation, while IPv6 applies the strict IPv6 policy. This was a real code defect, not merely a stale test fixture.

The new shared `internal/netpolicy` package keeps that policy in one place:

- IPv6 public candidates must be ordinary global unicast within `2000::/3`; mapped, private, link-local, multicast, unspecified, documentation, special-purpose, 6to4, and NAT64 literals are rejected.
- The special-purpose list follows the IANA registry last audited on 2025-10-09. It includes `2001::/23`, `2001:db8::/32`, `2002::/16`, `3fff::/20`, `5f00::/16`, and the listed transition/service ranges. It is a local policy table, not a claim that every assigned address is globally reachable. Review it when the [IANA IPv6 Special-Purpose Address Registry](https://www.iana.org/assignments/iana-ipv6-special-registry) changes.
- `IsPublicMultiaddr` preserves libp2p's existing IPv4 and DNS decisions and adds the stricter IPv6 literal check. The check is used for AutoNAT public-address declarations, STUN candidates, propagated public hints, candidate admission, Recovery's unverified public hints, and address-type display.
- IPv4-mapped IPv6 is labelled `IPv4-mapped` in observations and normalized with `netip.Addr.Unmap` for local family classification. It is not accepted as an IPv6 coordination candidate.
- Same-LAN ULA candidates are allowed only when the candidate falls inside a currently observed ULA prefix on an eligible local interface and the source is not STUN/Relay. This preserves useful local IPv6 paths without allowing arbitrary private-network dials. Link-local addresses remain excluded from exchanged candidates because their interface zone is local to the sender and cannot be assumed valid on another peer.

This classification is not reachability proof. Temporary/privacy addresses from [RFC 8981](https://www.rfc-editor.org/rfc/rfc8981.html) are not identified by guessing from their bits. They follow the existing short candidate TTL and Network Generation invalidation; PRNL does not change OS privacy-address policy. A temporary GUA still needs AutoNAT or a live authenticated path before being called reachable.

## Dual-stack dialing

The pinned [go-libp2p v0.50.0 dial ranker](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/net/swarm/dial_ranker.go) already implements a Happy-Eyeballs-style schedule for IPv6/IPv4 QUIC and TCP. For public QUIC it starts with the lowest-port IPv6 endpoint and schedules IPv4 after 250 ms; local address groups use a shorter 30 ms delay. It dials family alternatives without waiting for a full address timeout. PRNL retains this behavior, existing recent-success preference, per-address dial backoff, and UDP black-hole suppression.

This is compatible with the address-selection goals of [RFC 6724](https://www.rfc-editor.org/rfc/rfc6724.html) and the concurrency/fallback model in [RFC 8305](https://www.rfc-editor.org/rfc/rfc8305.html). No second scheduler is added. IPv4-only users are unaffected; IPv6-only users need a shared path to an IPv6 listener; an IPv4-only peer and IPv6-only peer cannot connect directly without a shared transport/address family or a usable relay path.

## Comparative architecture notes

The earlier [v0.5.6 report](connectivity-research.md), [WAN research](real-network-testing.md), and [Smart Recovery research](smart-recovery-research.md) already compare Tailscale, Iroh, HyperDHT/Hyperswarm, Tox, ZeroTier, Jami/OpenDHT, and ICE. The relevant design lessons remain:

- Endpoint discovery and an observed mapping are dial hints, not proof of inbound reachability.
- Mature systems keep several candidate paths and a relay fallback, and prefer a live direct path when it is confirmed. The correct path depends on both endpoint address families, firewall policy, NAT behavior, and available intermediaries.
- Network-change handling should invalidate old candidates and refresh them under bounded retry, without destroying a live connection or launching competing retry loops.
- Temporary IPv6 addresses and changing prefixes require expiry and refresh; the application should not try to override OS address-selection policy.

PRNL keeps those distinctions in libp2p AutoNAT, Identify, AutoRelay/Relay, DCUtR, the existing Connection Coordination protocol, Network Generation, and Recovery. No code from another project was copied, and no dependency or license requirement changed.

## Changes and validation

Implemented in this stage:

- Reject special-use IPv6 from candidates and public claims using shared `internal/netpolicy` logic.
- Permit local ULA coordination only when it matches a locally observed ULA prefix.
- Classify IPv4-mapped observations and normalize them for local family display.
- Show selected IPv4 and IPv6 OS routes independently in Overview/headless output; route selection is explicitly not Internet reachability.
- Show active Direct/Relayed transport and the path IP family in participant details.
- Add IPv6-only TCP/QUIC entry-point tests, IPv4-only and dual-stack wildcard listener tests, IPv4 fallback after a failed IPv6 dial candidate, and address-policy tests.

The first full test run exposed the IPv4 classification regression above and tests that used TEST-NET `198.51.100.0/24` as if it were a public Identify observation. The code was fixed and those observation fixtures were changed to globally assigned literals. These fixtures do not cause any connection attempt or imply that the test addresses are reachable.

Final automated verification, using the existing Go caches with serial compilation:

```sh
GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./...
```

Result: all packages passed (`cmd/pornaul`, `internal/config`, `internal/control`, `internal/coordination`, `internal/identity`, `internal/netpolicy`, `internal/node`, `internal/stunservice`, and `internal/tui`). The IPv6 loopback TCP/QUIC entry-point tests ran successfully in this environment; they validate local transport only.

Targeted race verification for the changed policy, reachability, coordination, and network-change code:

```sh
GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -race -p 1 \
  -run 'TestIPv6|TestIPv4FallbackAfterUnavailableIPv6Candidate|TestIPv4OnlyAndDualStackListeners|TestNetworkChangeMonitorReportsIPv4AndIPv6RoutesIndependently|TestNetworkMonitorExposesOnlyObservedLocalULAPrefixes|TestRecoveryRankerKeepsNativeIPv6ToIPv4FallbackSchedule|TestReachabilityUnknownIndependentFamiliesAndExpiry|TestReachabilityManagerConcurrentSnapshots|TestIPv6ReachabilityRejectsMappedAndSpecialRanges|TestPublicMultiaddrCombinesLibp2pAndIPv6Policy|TestCandidate|TestValidateCandidate' \
  ./internal/netpolicy ./internal/control ./internal/coordination ./internal/node
```

Result: all selected tests passed under the race detector. No new dependency was added.

Cross-build checks passed sequentially with `CGO_ENABLED=0`, `-p 1`, and the existing Go cache:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=700MiB \
  go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-v0.5.11.4-check ./cmd/pornaul
file /tmp/prnl-v0.5.11.4-check

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=700MiB \
  go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-v0.5.11.4-check ./cmd/pornaul
file /tmp/prnl-v0.5.11.4-check
```

`file` identified the Linux output as a statically linked x86-64 ELF and the Windows output as an x86-64 PE32+ console executable. This is compile-format verification only, not runtime testing on Windows. The single temporary output was removed after checking.

## Manual WAN test plan

Run only where an actual IPv6 default route exists. These inspection commands do not change networking:

**Arch Linux / VPS:**

```sh
ip -6 address show scope global
ip -6 route show default
ip -6 route get 2606:4700:4700::1111
ss -lntup
```

**Windows PowerShell:**

```powershell
Get-NetIPAddress -AddressFamily IPv6 | Format-Table InterfaceAlias,IPAddress,PrefixLength,AddressState
Get-NetRoute -AddressFamily IPv6 -DestinationPrefix "::/0" | Format-Table InterfaceAlias,NextHop,RouteMetric
Get-NetTCPConnection -State Listen | Format-Table LocalAddress,LocalPort
Get-NetUDPEndpoint | Format-Table LocalAddress,LocalPort
```

1. Start an ordinary peer, not a Bootstrap-role node, with IPv6 TCP and QUIC listeners. Preserve its existing profile and identity:

   ```sh
   ./pornaul -profile ipv6-entry -listen /ip6/::/tcp/0 -listen /ip6/::/udp/0/quic-v1 -headless
   ```

2. Record Peer ID and actual active IPv6 addresses/ports. An address must be a concrete current GUA, not `::`, ULA, link-local, or an Identify observation alone. Check the separate IPv6 Reachability status; if AutoNAT cannot confirm the address, record it as unverified.
3. From a second physical network, join using a current peer multiaddress, for example:

   ```sh
   ./pornaul -profile ipv6-client -bootstrap-peer '/ip6/2001:db8:1234::5/tcp/41001/p2p/<PEER_ID>' -headless
   ```

   Replace the documentation example with the address shown by the running node. The example itself is deliberately not dialable.
4. Confirm the actual `Direct · TCP · IPv6` or `Direct · QUIC · IPv6` path in Peers details, then verify Control State, Discovery, and Ping. If the connection is `Relayed`, this run did not demonstrate IPv6 direct connectivity.
5. Restart the participant with the same profile and verify Peer ID and saved IPv6 UDP port. Record whether the active endpoint and Network Generation changed. Do not infer that the local UDP port proves the external mapping stayed the same.
6. With both IPv4 and IPv6 paths available, observe direct connection selection; then repeat when IPv6 has no route and confirm IPv4 fallback. Do not change firewall or route settings to force a result. Record a firewall-blocked IPv6 result as a limitation, not as lack of IPv6 addressing.
7. Test IPv6-only and IPv4-only participants separately. They need a common address family or an available Relay; the application does not synthesize a cross-family direct path.

Do not claim IPv6 NAT traversal, firewall bypass, or universal dual-stack behavior from loopback tests. No router/firewall change, UPnP, NAT-PMP, PCP, NAT64, 6to4, VPN, or external public-IP service is required or enabled by these instructions.
