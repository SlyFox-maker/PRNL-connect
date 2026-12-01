# Autonomous Recovery Research — v0.5.13

**Status:** architecture review only. The recommendation is to deepen the current bounded Recovery path, not to add another worker or make every known peer a permanent dial target.

## Existing mechanisms to reuse

PRNL already has a single cancellable worker in `internal/node/recovery.go`. Its candidate path uses locally authenticated last-successful addresses, fresh Control/registry addresses, routing hints, bounded DHT `FindPeer` refresh, normal libp2p dialing, and Connection Coordination after a direct failure when an eligible coordinator is already connected. The worker has a four-connection cap, an eight-address per-peer cap, a finite attempt timeout and per-peer retry/backoff. `internal/node/recovery_policy.go` ranks recent success and provenance. The pinned libp2p swarm has its own per-peer/address backoff, including `ErrDialBackoff` and UDP black-hole suppression `ErrDialRefusedBlackHole`; application logic must not clear or bypass them. See the pinned [swarm dial code](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/net/swarm/swarm_dial.go).

The current design also persists bounded peer identities/addresses, queries the existing DHT for new addresses, consumes fresh authenticated neighbor hints, detects local network-generation changes, maintains finite NAT mappings where enabled by the research build, and keeps UDP socket generations with candidate data. These are complementary parts of the same recovery lifecycle. See [Persistent Recovery](persistent-recovery-research.md), [Smart Recovery](smart-recovery-research.md), [Persistent Rendezvous](persistent-rendezvous-research.md), [Distributed Entry Points](distributed-entry-points-research.md), [Long-Term Recovery](long-term-recovery-research.md), [Cold Join](cold-join-research.md), [Network Change Detection](network-change-detection-research.md), and [Adaptive NAT Keepalive](adaptive-nat-keepalive-research.md).

## Recovery state machine proposal

Use one per-node controller and one per-peer state record within the existing worker:

`connected → suspect/disconnected → waiting-for-eligible-retry → attempting-ranked-paths → connected | waiting-for-new-information | unavailable`.

- **Connected:** a live authenticated direct or relay neighbor exists. Store the exact successful peer, remote multiaddress, transport, connection type, timestamp, and local network/socket generation. This does not mean the remote endpoint is permanent.
- **Suspect/disconnected:** triggered by libp2p disconnect or network change. Do not close other working connections. Coalesce duplicate disconnects and address-change triggers.
- **Waiting:** respect application per-peer backoff and native libp2p dial backoff. A material new authenticated hint may advance one retry under existing cooldown rules; repeated same hints do not reset backoff.
- **Attempting:** one worker chooses a bounded candidate set and executes sequentially or with a small explicit concurrency limit. Track direct, relay, and coordination separately. One peer cannot consume all global recovery slots.
- **Connected:** only an authenticated libp2p connection changes live Neighbor/route state. A saved address, DHT record, invite, Identify observation, relay declaration or successful STUN response alone never does.
- **Waiting for new information / unavailable:** after all current bounded attempts fail, retain peer identity/history, show the latest typed reason and next retry, and wait for a newly authenticated hint, DHT refresh window, manual invite, network change, or timer. Do not busy-loop when all information is stale.

### Candidate ordering

At attempt time, deduplicate and rank from most direct evidence to least:

1. Current live connection is retained; no new dial required.
2. Recent locally authenticated successful endpoint with same current network/socket generation and transport.
3. Current AutoNAT-confirmed address for the exact family/transport, if present and still within its TTL.
4. Fresh, authenticated current registry endpoint / active relay path, with direct/relay category kept explicit.
5. Fresh observed or mapped endpoint from a known source, marked unverified and used only under current scope policy.
6. Fresh DHT/neighbor routing hint after normal identity check.
7. Historical endpoint only if policy allows a bounded final attempt; label it historical and respect address-level native backoff.

Within a rank preserve useful diversity: IPv4/IPv6, TCP/QUIC and direct/relay. Never make one global “best address” decision independent of the actual target and transport. Avoid endless attempts to all Registry peers: prioritize known neighbor/entry-point relationships, activity and successful history; leave cold, stale identities for rate-limited DHT refresh.

### Strategy ladder

1. Try a fresh recent-success direct address using the normal libp2p dialer.
2. If a new usable address is present, try it once under its source-specific policy.
3. Ask existing DHT `FindPeer` after its cooldown when addresses are missing/stale; returned addresses remain hints and the destination Peer ID must authenticate.
4. If direct attempts fail and an eligible connected coordinator reaches both peers, use current Connection Coordination; otherwise record coordinator ineligibility and continue without hammering it.
5. Try fresh public relay candidates/reservations through standard AutoRelay/Circuit Relay paths; an outgoing relay dial does not require the local peer to have a reservation.
6. If already relayed and libp2p conditions permit, allow standard DCUtR to upgrade. Do not force it or claim success absent tracer success.
7. If an optional accepted Interactive Invite provides fresh candidates, feed them to the same bounded candidate/Recovery path.
8. If no usable address, relay, coordinator or external invite exists, expose “waiting for a reachable entry point or fresh address”; retries cannot create missing information.

Keep an authenticated relay path while probing a direct path. Preserve existing streams. A route/connection switch for new streams is a routing policy decision and does not imply migration of already-established streams.

## Persisted versus ephemeral state

Persist only what can help restart without overstating it:

- Peer ID, version/protocol metadata, source and first/last-seen time.
- Exact endpoints that succeeded in an authenticated libp2p connection, transport, success time and outcome; address scope can change later.
- Bounded source-labelled routing hints and their original observation timestamps; forwarding a hint must not renew its age.
- Last selected strategy and sanitized outcome class if useful for prioritization.
- A local profile identity and config already managed by the existing profile system.

Do not persist as “confirmed” remote reachability: Identify observations, third-party claims, a mapping announcement, stale relay reservation, remote NAT type, local generation from a different process, or a successful outbound-only connection. Do not persist secrets, invitation payloads, remote user history or a globally inferred topology. On startup restore addresses only as unverified dial hints and let normal checks refresh them.

An opaque local network epoch can invalidate this process' own endpoint observations. It cannot be compared between machines; a remote epoch is an issuer's change marker only. Do not use an epoch mismatch to trust or reject a cryptographic peer identity.

## Required scenarios and boundaries

| # | Scenario | Candidate information and plausible route | Expected boundary / evidence needed |
|---|---|---|---|
| 1 | One participant restarts; the other stays online | Identity and last-success endpoint; online peer may accept direct dial, or reconnect via a reachable entry/relay and exchange current state. | Direct succeeds only if address/mapping remains usable or fresh coordination exists. Record exact path; no assumption that port persists. |
| 2 | Both participants briefly offline | Saved endpoints and mappings may still exist; once one is online, direct dial, DHT, reachable entry point or relay may recover. | If all paths/mappings expire, saved addresses become stale. Test multiple outage durations. |
| 3 | NAT mappings disappear | New mapping observations, AutoNAT, current entry point, coordinator, invite or relay. | Old external ports are not proof of current mapping; direct may be impossible until candidate exchange. |
| 4 | One external port changes | Network-generation signal, fresh Identify/STUN/AutoNAT or mapper state, signed current Control state, DHT refresh. | Old candidate must expire; other peer needs a path to receive the update. |
| 5 | Both external ports change | Both sides need new mapping/observation and a shared rendezvous path, relay or external Invite/Answer. | Without such channel, neither side necessarily knows the other's new port. |
| 6 | One external IP changes | Existing connection may break; local Network Change Detection invalidates old observations and wakes the existing worker. | Remote side needs updated candidate via a live path, DHT, relay or invite. A local interface snapshot alone is not Internet proof. |
| 7 | Both external IPs change | Same as #6 on both sides; use a reachable entry point, distributed peer, relay or explicit out-of-band exchange. | If all saved routes are stale and no one is reachable, automatic recovery cannot work. |
| 8 | One participant switches networks | Local network generation invalidates old endpoint and socket generation; fresh listeners/mapping/evidence update candidate state. | Existing shared socket might survive but does not guarantee mapping migration; peer needs updated path. |
| 9 | Both switch networks | Each side refreshes local information; an existing entry peer, relay, DHT, or external exchange must communicate changed paths. | Simultaneous change with no signal may strand both peers. |
| 10 | One participant has usable global IPv6 | Direct IPv6 may avoid IPv4 NAT when route and ingress firewall allow it; retain IPv4/Relay alternatives. | Global IPv6 address and outbound route do not prove inbound reachability. Test Arch↔VPS2 independently. |
| 11 | Both are behind CGNAT | Direct simultaneous-open may work for compatible mapping/filtering; Relay or provider mapping can supply fallback. | “CGNAT” alone is insufficient classification. ISP PCP or port filtering may make direct impossible; no universal bypass. |
| 12 | No third participants, but an external channel exists | Interactive Invite/Answer exchanges current signed candidate hints; the endpoints attempt direct checks, possibly fallback to an explicitly listed relay. | This removes dependency on a live PRNL coordinator, not on external signaling. Invitation delivery and freshness matter. |
| 13 | No external channel | Use existing direct path, saved live peer, DHT, known entry point, or relay. | With all endpoints offline and stale, no source exists to learn changed addresses. This is a fundamental information/routing boundary. |
| 14 | All previous endpoints stale | Query existing DHT via a reachable peer; accept only bounded hints; refresh from signed Control/Identify after authenticated connection. | DHT lookup itself requires reachable DHT peers. Otherwise request a new invite/entry point. |
| 15 | Original Bootstrap is offline, ordinary peer remains available | Dial saved ordinary peer or learn its fresh address through current DHT/state; any reachable peer can be an entry point. | The ordinary peer must have a current address/path; Bootstrap role is not privileged. |
| 16 | Previously connected pair is both offline and all known entry points disappear | Try locally retained candidates only within a finite stale-address policy; wait for out-of-band invite or another reachable peer. | No retry strategy can reconstruct unknown new IP/port or establish a route through a closed NAT without an available signal/path. |

Scenario tests should use a controlled clock for TTL/backoff, fake gateway interfaces for lease changes, and local libp2p nodes for lifecycle/cancellation. WAN tests must still run on the real named networks and cannot be replaced by simulation.

## Retry and concurrency rules

- Preserve one cancellable node-level worker. Coalesce per-peer triggers from disconnect, network change, fresh state and periodic retry.
- Keep per-peer attempt state but enforce one in-flight reconnect per peer; global dialing remains bounded. A new peer hint can trigger one eligible attempt, not reset every timer.
- Use existing exponential backoff/jitter and account for native libp2p backoff. If native returns `ErrDialBackoff`, record the next native retry budget instead of retrying every application tick.
- Treat UDP black-hole refusal distinctly from authentication failure, no address, timeout, resource admission, relay reservation refusal and target-not-connected coordinator rejection.
- Do not dial every known peer simultaneously or make every participant a Relay. Honor local Auto/Enabled/Disabled policy and resource limits.
- On success, reset that peer's application backoff but retain native library protections for other addresses.
- On shutdown, cancel pending DHT lookups, dial contexts, relay requests and timers; do not leave a separate recovery goroutine alive.

## Failure classification for the Snapshot/Event layer

Proposed bounded categories (message text can be more specific without exposing raw endpoints):

| Category | Example | Next action |
|---|---|---|
| `no_fresh_address` | no usable Peerstore/Registry candidate | wait for DHT/state/invite; do not redial stale set |
| `address_policy_rejected` | private/loopback/special-purpose candidate in production | require permitted scope/user choice; no retry against same candidate |
| `dial_backoff` | libp2p `ErrDialBackoff` | schedule after library backoff |
| `udp_blackhole` | libp2p black-hole refusal | prefer eligible TCP/Relay or wait for network change; do not clear detector |
| `transport_timeout` | dial timeout | bounded retry with backoff and candidate expiry check |
| `authentication_failed` | remote key does not match expected peer | security failure; quarantine that address for session, do not retry aggressively |
| `relay_unavailable` | no fresh provider/reservation or relay admission refused | try alternative relay with independent backoff |
| `coordinator_unavailable` | no eligible peer reaches target | select another eligible connected coordinator if any; else wait |
| `network_changed` | candidate generation expired | refresh local/remote candidate state before another attempt |
| `resource_limited` | local worker/dial capacity full | queue/coalesce rather than spawning workers |

## Acceptance gates for a future implementation task

1. Unit tests cover the 16 scenarios' state transitions with explicit expected “can/cannot know” outcomes.
2. Multi-node local tests cover source/provenance retention, not WAN traversal.
3. Race tests cover concurrent disconnect/hint/network-change events because they change shared peer state.
4. Long-running circuit recovery remains bounded and does not grow goroutines, streams or sockets.
5. Same-build WAN test distinguishes direct, relay and tracer-confirmed DCUtR; it does not count saved hints as connections.
6. At least one restart test disables the original entry point while leaving a normal peer available.
7. “No route/no fresh information” is an expected terminal/waiting status, not an endless retry loop.

## References

- Existing [Recovery Research](persistent-recovery-research.md), [Smart Recovery](smart-recovery-research.md), [Persistent Rendezvous](persistent-rendezvous-research.md), [Distributed Entry Points](distributed-entry-points-research.md), [Long-Term Recovery](long-term-recovery-research.md), [Cold Join](cold-join-research.md), [Network Change Detection](network-change-detection-research.md), and [Connection Coordination](connection-coordination.md).
- Pinned [go-libp2p v0.50.0 swarm dial implementation](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/net/swarm/swarm_dial.go) and [Kad-DHT v0.43.0 FindPeer](https://github.com/libp2p/go-libp2p-kad-dht/blob/v0.43.0/routing.go).
