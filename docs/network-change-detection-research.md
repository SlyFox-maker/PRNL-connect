# Network Change Detection (v0.5.11.3)

## Scope and evidence boundary

This stage adds local network-change detection to the existing node lifecycle. It does not implement a new traversal protocol, router mapping, listener rebind, QUIC migration, public endpoint service, or extra Recovery worker. Automated validation is local to this checkout. No WAN experiment was performed for v0.5.11.3, so it makes no claim about recovery across arbitrary Wi-Fi, mobile, NAT, or CGNAT networks.

The monitor describes local interface and OS route-selection state only. A selected local route does not prove Internet access; a missing selected route does not prove that no Internet path exists. Listening addresses, observed external endpoints, AutoNAT evidence, STUN observations, and authenticated active connections remain separate facts.

## Existing mechanisms reviewed

| Component | Existing behavior | Limitation relevant to a network change |
| --- | --- | --- |
| PRNL Reachability worker | Consumes libp2p's global `EvtLocalReachabilityChanged`, per-address `EvtHostReachableAddrsChanged`, local-address updates, and Identify observations. It publishes reachability through Control State and refreshes STUN and coordination decisions. | It had no independent signal that the local interface or selected route changed. Previously confirmed results could remain current until their ordinary expiry or a later library event. |
| go-libp2p v0.50.0 address manager | Recomputes host addresses on a 5-second ticker and in response to listener, AutoNAT reachability, and AutoRelay events. It emits `EvtLocalAddressesUpdated` only when the effective address set changes. See the pinned [address manager](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/host/basic/addrs_manager.go). | This is an advertised-address refresh, not a general OS route-change notification. A wildcard listener can stay bound while its usable interface/source route changes. |
| go-libp2p QUIC reuse | Reuses its packet connection for listening and dialing, supporting source-port reuse needed by QUIC and hole punching. See [QUIC reuse connection manager](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/quicreuse/connmgr.go). | Retaining the socket is not proof that a NAT mapping or old path remains usable after a route change. The application does not close/rebind it in this stage. |
| AutoNAT v1/v2 | PRNL consumes v1 global and v2 per-address results. The AutoNAT v1 client periodically probes public advertised addresses; a new public address can prompt a probe. The v2 result is scoped to an address. AutoRelay follows libp2p reachability events. | Neither an Identify observation nor an outbound success proves incoming reachability. Events do not carry a PRNL Network Generation; only evidence processed after the generation change can be accepted as current by PRNL. |
| Identify / coordination | Identify observations are stored as unconfirmed, socket-bound candidates. Coordination already filters by source, age, transport, socket generation, and policy. | An observation made under an old local path must not remain a current candidate merely because its TTL has not expired. |
| Recovery / dialer | PRNL has one cancellable Recovery worker, per-peer exponential backoff and jitter, a bounded concurrency limit, and peer-specific wakeups. go-libp2p separately applies address-level dial backoff and UDP black-hole suppression. | A route event should wake/re-evaluate existing work without creating a competing retry loop or clearing libp2p protections. |
| quic-go v0.62.0 / QUIC RFC | QUIC supports path migration in the protocol ([RFC 9000, Section 9](https://www.rfc-editor.org/rfc/rfc9000.html#section-9)); quic-go exposes `Conn.AddPath` in its [pinned connection API](https://github.com/quic-go/quic-go/blob/v0.62.0/connection.go). | API/protocol support is not the same as integration. PRNL uses libp2p's QUIC transport and does not receive a quic-go connection to call `AddPath`; the pinned API also rejects server-initiated migration and can reject migration when the peer disables it. PRNL therefore relies on ordinary connection survival or bounded Recovery, not an asserted automatic migration. |

## Related P2P designs

The earlier [real-network research](real-network-testing.md), [persistent recovery research](persistent-recovery-research.md), and [Smart Recovery research](smart-recovery-research.md) already compare Tailscale, HyperDHT/Hyperswarm/Pear, Iroh, ZeroTier, Tox, Berty, Jami/OpenDHT, and ICE. The relevant lessons for this stage are:

- Tailscale's [`net/netmon`](https://github.com/tailscale/tailscale/tree/main/net/netmon) provides a dedicated cross-platform network monitor backed by platform-specific mechanisms. It is a useful operational reference, but adding Tailscale code or a new dependency is unnecessary for this bounded cross-platform baseline.
- Swarm and DHT implementations such as HyperDHT/Hyperswarm treat discovered endpoints as inputs to connection attempts; discovery alone does not guarantee a live path. Iroh and Jami similarly keep peer address/discovery state distinct from active connectivity. PRNL retains that distinction in its registry, candidate manager, and Neighbor Registry.
- Tox and ICE offer more elaborate candidate, readiness, and retry state machines. They do not justify adding a second connectivity protocol or a full ICE agent to this stage. PRNL keeps libp2p DCUtR, QUIC, Relay, and its existing coordination flow.
- Berty's Go core and separate mobile bridge remain relevant to a future Android boundary, but this implementation uses only the standard Go network APIs and introduces no mobile dependency.

No external project code was copied. The implementation does not add an external service, third-party network monitor, or dependency.

## Implemented design

`internal/node/network_change.go` owns a small `networkChangeMonitor`. It owns no goroutine: the existing cancellable Reachability worker calls it on a 10-second ticker. One bounded snapshot contains interface IDs/up state, usable local IP prefixes, and OS-selected IPv4/IPv6 source routes. The source uses `net.Interfaces`/`Interface.Addrs` and a connected UDP socket to documentation-only target addresses (`192.0.2.1:9` and `[2001:db8::1]:9`) so the OS chooses a source route. UDP `DialContext` does not send a datagram, and no DNS, HTTP, STUN, or public reachability service is contacted.

The monitor excludes common loopback, tunnel, Docker/container, bridge, virtual-machine, and overlay interface names from the general interface list. If the OS-selected route uses an otherwise excluded interface, its selected source address is still included in the private snapshot so a relevant path change is not silently ignored. Neither private interface details nor raw local IPs are exposed in Events or TUI.

It requires two matching samples before accepting a changed snapshot, with a minimum two-second debounce. With the 10-second polling interval, ordinary changes are normally recognized after two samples. It reports a classified reason such as interface/address change, route change, or route loss/restoration. A process pause of at least 90 seconds with an unchanged snapshot creates an *unconfirmed recheck* generation. The event text explicitly says it may be suspend/resume or a wall-clock adjustment; it is not reported as confirmed network loss.

The first successful snapshot establishes generation 1 and is a baseline, not a change event. A confirmed change or long-pause recheck increments the local generation. Generation is local metadata and is not a Control Protocol schema change.

On a generation change the core:

1. Makes prior AutoNAT global/per-address evidence stale and withdraws old confirmed public addresses from current snapshots and Control State.
2. Retains prior Identify observations but marks them `stale · unconfirmed`; candidate refresh excludes them until a new current-generation observation arrives.
3. Marks previous STUN observations stale and lets the existing per-provider backoff reset only for the new generation. Current connected providers are reconsidered through the existing bounded STUN probe queue.
4. Refreshes listening/coordination views and wakes the existing Recovery worker. Only already-attempted peers waiting on a future app retry deadline can be accelerated, subject to the existing per-peer hint cooldown; failure counts and libp2p address-level backoff remain unchanged.
5. Requests fresh Control State from currently connected peers and sends a non-blocking wake to the existing Relay policy worker. It does not declare reachability or Relay readiness itself.

No active connection is intentionally closed. No host, DHT, identity, listener, shared UDP socket, or Peer ID is recreated. If libp2p or the operating system later reports a broken connection, the existing connection event and Recovery path decide what to do.

## Snapshot and TUI

`Snapshot.Network` is a thread-safe compact view with local state, independently selected IPv4/IPv6 OS routes, generation, last change/reason, whether that change was confirmed, monitor status, time Recovery was notified, and whether fresh AutoNAT evidence has been received for the current generation. Overview and headless status label this as a *local route view only*. A selected family route is not Internet reachability. Events distinguish a confirmed local change from an unconfirmed long-pause recheck. No addresses, credentials, or detailed interface inventory are added to diagnostics.

## Limits and open questions

- Polling can detect interface/address and OS-selected source-route changes, but cannot reliably detect every gateway, policy-routing, captive-portal, metered-network, or same-source path change. A selected source route is not a connectivity probe.
- Interface-name filtering is a bounded heuristic. An unfamiliar virtual interface can appear in the local snapshot; a selected route is kept even if its interface name is virtual.
- 10-second sampling plus two-sample debounce trades a short recovery delay for noise suppression. Long-pause recognition depends on wall-clock elapsed time because platform suspend clocks differ; a clock adjustment can be classified as a possible pause.
- Existing host address refresh may notice changed local addresses on its own 5-second cycle, but this does not guarantee that an external NAT mapping changed or that a peer observed it. AutoNAT and STUN need fresh results; Identify observations are not reachability proof.
- A fresh AutoNAT event is accepted when processed in the current generation, but libp2p event payloads do not include the PRNL generation that existed when the probe began. The current implementation cannot correlate an already queued library result to its initiating network snapshot; WAN observation is needed to determine whether an additional event barrier is warranted.
- Existing listeners are retained to preserve port, identity, and connections. This stage does not force QUIC path migration, UDP socket rebinding, or listener recreation. If an established connection cannot survive a real network move, Recovery must dial a viable current endpoint or Relay path.
- With no available peer, relay, saved usable endpoint, or direct route, Network Change Detection cannot bootstrap a new path by itself.
- Android system network callbacks are not implemented. The polling implementation is standard-library based and intended to compile on Linux and Windows; future Android work may replace the source behind the same core abstraction.
- No WAN, NAT, CGNAT, Wi-Fi/mobile switch, external-IP-change, suspend/resume, or Windows physical-machine test was run for v0.5.11.3.

## Validation

Local monitor tests use an injected deterministic snapshot source and clock; they do not alter host interfaces or routes. The TUI test checks that initial state does not invent a network-change timestamp. Core integration tests use loopback libp2p nodes only.

Completed checks on this branch:

- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 -timeout 600s ./...` — passed; `internal/node` completed in 215.780 seconds.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -race -p 1 ./internal/node ./internal/tui -run 'TestNetworkChangeMonitor|TestVirtualInterfaceNames|TestNetworkGeneration|TestReachabilityManagerConcurrentSnapshots|TestNetworkChangeWakes|TestIdentifyQUICObservationBecomesUnverifiedCoordinationHint|TestOverviewShowsUnknownNetworkGeneration' -count=1` — passed.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-network-change-check ./cmd/pornaul` — passed as Linux amd64 ELF.
- `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=700MiB go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-network-change-check ./cmd/pornaul` — passed as Windows amd64 PE32+ console executable.
- `git diff --check` — passed. The single temporary binary was overwritten by the Windows build and removed after inspection.

No real-network, NAT, CGNAT, Wi-Fi/mobile, public-IP-change, suspend/resume, or physical Windows test was run.

## Manual WAN test plan

For each run, use the same existing profile and note the Peer ID before and after. Do not change firewall, router, route, or system-service settings.

1. Start the node normally (`./pornaul -profile <profile>` on Linux or `.\PRNL-Connect.exe -profile <profile>` on Windows). Record the Overview fields and actual listening TCP/UDP ports. The profile and Peer ID must remain unchanged.
2. With a reachable peer or Relay available, disable the active Internet path using ordinary user controls, wait for the local route event, and record the generation, reason, Recovery notification, last Recovery error, and retry deadline. Restore the path without restarting Pornaul. Record the time to fresh AutoNAT/STUN evidence and authenticated reconnection.
3. Switch Wi-Fi to a mobile hotspot (and back) while the process remains running. Record whether the OS-selected source route changes, whether local UDP ports remain stable, whether Identify/STUN endpoint observations become stale and refresh, and which recovery strategy actually succeeds (`direct`, `coordinated-quic`, or `circuit-relay`).
4. Repeat with an externally changed public IP if the test network naturally assigns one. Record observed endpoints separately from AutoNAT-confirmed public endpoints. Do not treat a displayed observed address as a confirmed endpoint.
5. Suspend/resume the computer for more than 90 seconds. Verify an explicitly unconfirmed recheck event and then wait for fresh libp2p evidence. Do not interpret the recheck alone as proof that the interface was lost.
6. Repeat on Windows with the same profile. Compare recovery only under the same peer/relay availability. Without a reachable direct path, public peer, or Relay, recovery is expected to remain unavailable.

Report the delay between a physical change, monitor event, Recovery wake, and authenticated connection separately. Keep results scoped to the actual machines, OS builds, transports, and access networks used.
