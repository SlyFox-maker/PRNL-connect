# Smart Recovery Research (v0.5.11.2)

## Scope and evidence boundary

This stage improves only recovery of known peers and selection of already connected coordinators. It does not introduce a new discovery service, transport, NAT traversal protocol, router mapping, or persistent rendezvous service. The recovery worker remains the only automatic dial scheduler.

Previous user-reported WAN runs on v0.5.10 confirmed recovery and direct QUIC paths for the tested Arch, Windows, and VPS participants, including several short outages. The reports also describe failures after longer outages and cold joins. They do not isolate the cause of those failures, and they do not generalize to other NATs or CGNATs. No new WAN run was performed for v0.5.11.2, so the changes below are locally tested only.

## Existing PRNL and libp2p behavior

- `internal/node/recovery.go` already owns one cancellable worker, a per-peer retry state, an exponential delay from 2 seconds to 2 minutes with jitter, a 4-peer connection cap, an 8-address recovery cap, and bounded dial/coordination timeouts. Registry, Control State, DHT, reachability, and STUN updates signal a buffered wake channel; they do not start another worker.
- The persistent Peer Registry separates direct authenticated state from indirect hints and retains recent successful endpoints. `usableRecordAddresses` validates peer-bound multiaddresses and caps their age. Direct and relayed live neighbors remain separate from saved dial hints.
- Before this change, candidates were selected in the order of the saved history, but libp2p's swarm ranker could reorder the Peerstore addresses without using that history. The application did not record the address set used for the preceding recovery attempt. A new endpoint could wake Recovery, but an unexpired per-peer retry deadline still blocked the attempt.
- Coordinator candidates were filtered to connected peers with the advertised coordination capability/protocol and per-target negative-cache entries, then sorted only by Peer ID. A coordinator that had returned `coordinator is not connected to target` is already suppressed with bounded exponential cooldown, but the protocol cannot inspect another connected peer's complete topology without asking it.
- Source inspection of the pinned [go-libp2p v0.50.0 swarm dial code](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/net/swarm/swarm_dial.go) confirms a separate peer/address dial backoff (5-second base, quadratic growth, capped at 5 minutes), typed `ErrDialBackoff`, and UDP black-hole suppression via `ErrDialRefusedBlackHole`. The library's default ranker also applies transport ordering and parallel-dial delays. Recovery must not clear these protections or create a competing dial loop.

## Changes in v0.5.11.2

### Endpoint provenance and order

- Recent authenticated successful endpoints are given a small head start by a libp2p `WithDialRanker` wrapper. The wrapper starts from `swarm.DefaultDialRanker` and applies a bounded timing preference only when the registry has one unambiguous recent successful owner for that exact endpoint. The base ranking schedule remains its input, though the preference can adjust candidate order. The bias expires with the existing successful-address lifetime. It is not reachability evidence and libp2p still authenticates the resulting connection.
- Automatic recovery accepts explicit manual/configuration endpoints, recent authenticated successes, fresh target-authenticated LAN hints, and publicly routable IP candidates. Documentation-only and other non-public ranges are rejected using the existing multiaddr public-address classifier. Indirect DNS hints are not auto-dialed because their resolved scope cannot be validated from the saved name; explicit configuration or prior authenticated success remains usable. A third-party DHT/gossip private hint alone is not enough to initiate a private-network dial. Stale direct state does not authorize a new private hint. Link-local, wildcard, and multicast endpoints remain excluded.
- A user-invoked `Connect`/`Ping` may use currently known addresses for that selected peer. A temporary allowlist of up to eight peer/address pairs permits non-public candidates only for the lifetime of that dial; the entries are removed on return and are not promoted in the registry or subsequent automatic Recovery policy.
- Opt-in `-relay-diagnostic` or `-stun-diagnostic` allows localhost endpoints and private candidates only when they fall within a current non-container interface prefix. A prefix match permits one candidate dial; it does not label the peer as sharing the LAN or as reachable. Container interface prefixes are specifically not used to authorize an address.
- Explicitly configured LAN paths and previously successful LAN endpoints remain usable. This avoids a blanket RFC1918 ban while avoiding reliance on matching subnet or matching public IP as proof.

The ranker receives only a list of multiaddresses from libp2p, not the target Peer ID. Therefore it uses uniqueness across the bounded local registry and remains a preference only; Peer ID authentication remains decisive. The ranker does not override libp2p's dial backoff or black-hole detector.

### New endpoint during backoff

Recovery records the bounded canonical address set used by the last attempt. When a genuinely new eligible address arrives for the same peer while its application retry deadline is still in the future, Recovery advances only that peer's retry. A 15-second cooldown limits repeated accelerations from endpoint churn, and the accumulated failure count is retained. Existing libp2p per-address backoff remains in force; the application does not force a dial through it. DHT discovery and changed registry hints signal the existing buffered Recovery worker.

### Coordinator order and diagnostics

Connected coordinators are still required to advertise the coordination capability and protocol, and the candidate list remains bounded by the coordination service. Eligible peers are now ordered by:

1. A recent successful coordination with this target (within the coordination service's retained-session window).
2. A recent authenticated direct Control State from that coordinator.
3. Freshness of its local Peer Registry record.
4. Stable Peer ID order.

The known negative cache for a coordinator/target pair is retained. This is a local ranking policy; it does not claim that a coordinator currently reaches the target. A fresh request remains the only way to learn that a candidate coordinator lacks a path, after which that exact pair is temporarily suppressed.

When local QUIC coordination candidates are absent, Recovery now includes up to three bounded candidate rejection categories in its error instead of reporting only a generic no-candidate result. Existing repeated-event suppression, per-peer next-attempt status, and coordination diagnostics remain in place.

## Comparison with other P2P systems

These comparisons are architectural references, not code copied into PRNL. More detail and earlier source review are in [Persistent Recovery Research](persistent-recovery-research.md) and [Real Network Testing](real-network-testing.md).

| System | Relevant recovery pattern | PRNL implication |
| --- | --- | --- |
| [HyperDHT](https://github.com/holepunchto/hyperdht) / [Hyperswarm](https://github.com/holepunchto/hyperswarm) / [Pear](https://docs.pears.com/p2p/explanation/peer-to-peer-demystified/) | Discovery yields candidates for a bounded connection/punching procedure; relay remains an alternative. Multiple bootstrap hints avoid a single entry dependency. | Keep discovery distinct from a live connection, retain alternate entry hints, and do not replace libp2p's dialer or coordination stack. |
| [Tox spec](https://github.com/TokTok/spec/blob/master/spec.md) and [c-toxcore](https://github.com/TokTok/c-toxcore) | Explicit readiness and bounded NAT attempts, relay alternatives, and continuity across path changes; some heuristics are protocol-specific. | Reuse bounded retry and preserve existing streams. Do not add Tox's custom NAT probes or port guessing. |
| [Tailscale](https://tailscale.com/blog/how-nat-traversal-works) | Coordination updates endpoints; a relay path can remain while a direct path is attempted and preferred when established. | Prefer current locally successful endpoints and leave a working relay untouched during a new direct attempt. |
| [Iroh](https://github.com/n0-computer/iroh) | Endpoint/relay address lookup keeps address hints and relay paths distinguishable. | Keep provenance, freshness, and active connection state separate in the registry and Snapshot. |
| [ZeroTier](https://github.com/zerotier/ZeroTierOne) | Distributed participants can assist discovery, but updated peer endpoints still require a reachable control path. | A partition with no reachable peer, coordinator, Relay, or direct path cannot be fixed by backoff alone. |
| [Jami / OpenDHT](https://docs.jami.net/user/jami-distributed-network.html) | A persistent node cache and any reachable participant can help refresh peer knowledge. | Keep local durable hints, authenticate one-hop state, and do not treat third-party hints as live paths. |
| [Berty](https://github.com/berty/berty) | A Go/libp2p core can be exposed behind a separate native/mobile bridge. | Recovery remains in the TUI-independent core; no mobile dependency is introduced here. |
| [ICE RFC 8445](https://www.rfc-editor.org/rfc/rfc8445.html) | Candidate pairs are checked rather than trusted by appearance; successful checks and peer-reflexive discovery provide evidence. | PRNL's signed coordination candidates remain hints; only an authenticated libp2p connection establishes a live neighbor. This stage does not implement ICE. |

## Confirmed defects and unresolved causes

**Confirmed in code and addressed:** a new address did not bypass the application's own next-attempt deadline; libp2p's default ranker did not use the local successful-endpoint history; indirect private hints could be considered by Recovery without source-aware filtering; coordinator order ignored target-specific successful history and fresh authenticated state.

**Not established:** the exact causes of the reported multi-minute recovery, failure after roughly ten minutes offline, and failure after a long full-network outage. Possible factors include NAT mapping expiration, stale external endpoint information, unavailable coordinators/Relays, UDP black-hole suppression, per-address libp2p backoff, and transport/NAT behavior. This change records actionable causes but does not claim to isolate any historical WAN failure.

## Validation

Validation completed on this branch:

- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 -timeout 600s ./...` — passed all packages. `internal/node` completed in 213.092 seconds. An earlier full attempt exposed a regression in an existing manual-connect test; the temporary explicit-dial scope fix was applied before the passing run.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -race -p 1 ./internal/node -run 'TestManualDialAddressAllowanceIsPeerScopedAndTemporary|TestConnectUsesKnownPeerAddresses|TestRecoveryAddressPolicyUsesProvenanceAndKeepsExplicitLANPaths|TestRecoveryNewAddressExpeditesPeerBackoffOncePerCooldown|TestRecoveryDialsNewConfiguredEndpointDuringPeerBackoff|TestRecoveryRankerPrefersRecentSuccessfulEndpoint|TestCoordinatorRankingUsesRecentSuccessThenFreshAuthenticatedState|TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure' -count=1` — passed on the final source.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-v0.5.11.2-check ./cmd/pornaul` — passed on the final source. The resulting Linux x86-64 ELF was 38,600,414 bytes and was removed after inspection.
- `git diff --check` — passed after source and documentation edits.

Local integration tests exercise local libp2p nodes only; they are not WAN, NAT, or CGNAT evidence. No SSH, server, firewall, router, or system-network changes are part of this stage.

## Manual WAN comparison

Use the same physical participants, profile identities, network arrangement, and comparable binaries for each run. Keep a copy of the v0.5.10 test binary and use the v0.5.11.2 candidate separately. Start each with its existing profile (`./pornaul -headless -profile <profile>` on Linux, or `.\PRNL-Connect.exe -headless -profile <profile>` in Windows PowerShell). Do not issue manual `ping`, `connect`, or `coordinate` commands during timed recovery observations.

For each version, record local timestamps and peer IDs, direct/relayed connection type, selected/last successful strategy, endpoint source and freshness, Recovery last error and next attempt, coordination attempt/rejection counts, and which peers/coordinators were actually online. Repeat the Windows-only run after Arch is unavailable for 5, 10, 15, and 30 minutes; then repeat with VPS #2 and Pornaul stopped, and with a public VPS returning. Record when an address changes and whether that address came from a direct authenticated state, DHT hint, Identify observation, or saved success. Compare time-to-recovery and number of attempts, but report the result only for that tested setup. If there is no known reachable path, record recovery as unavailable rather than treating more retries as success.

## Limits and follow-up

- Recovery cannot restore connectivity when all saved endpoints are stale and there is no reachable peer, DHT path, coordinator, Relay, or direct route to provide current information.
- A new hint can schedule an earlier application attempt, but libp2p may still defer that address. This is intentional protection against retry storms.
- The peer registry is bounded and local; no global topology query or persistent public endpoint history is added.
- LAN hints are candidate paths, not proof. User-supplied paths, fresh authenticated peer state, and previous authenticated success remain distinct sources.
- WAN validation of v0.5.11.2 and the physical 5/10/15/30-minute comparison remain pending. The intermittent DCUtR integration-test startup instability remains an independent stabilization item.
- Network Change Detection, Persistent Rendezvous, Automatic Port Mapping, IPv6 Direct, Long-Term Recovery, Cold Join, Multi-Transport, Xray, and VPN remain outside this stage.
