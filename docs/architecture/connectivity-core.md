# Connectivity Core Architecture (final review after v0.5.17)

This document keeps the v0.5.15 subsystem map as a historical baseline and records later accepted lifecycle, clock, invitation, and platform changes. It is an internal architecture review, not a security certification and not a claim that every network path works on every NAT.

## Ownership and boundaries

```mermaid
flowchart LR
  subgraph Core[Connectivity Core — internal/node]
    Host[Single libp2p Host and identity]
    Discovery[DHT, Routing Discovery, optional LAN discovery]
    Registry[Peer Registry, live Neighbor Registry, route candidates]
    Recovery[Single bounded Recovery worker]
    State[Reachability, Relay, STUN, candidate state]
    Host --> Discovery
    Host --> Registry
    Registry --> Recovery
    State --> Registry
  end
  Control[Control Protocol and coordination]
  Invite[Signed invitation workflows]
  Chat[One-to-one Chat stream]
  Core --- Control
  Core --- Invite
  Core --- Chat
  Local[Profile-local IPC and Automation CLI] --> Core
  TUI[Bubble Tea TUI] --> Core
```

The profile's existing persistent libp2p identity owns one Host, its transports, listeners, peerstore, DHT and network services. `internal/node` is the lifecycle and policy boundary. Configuration and identity loading are in separate packages. TUI and Automation CLI consume the same Core; neither owns network policy. Profile-local IPC is local-only (Unix Domain Socket on Linux, Named Pipe on Windows), scoped to a named profile and its running Core.

Connectivity metadata is deliberately split into three kinds of state:

1. The persistent Peer Registry stores bounded hints and prior observations.
2. The live Neighbor Registry reflects authenticated current libp2p connections.
3. Next-Hop route candidates describe possible Control Plane paths; they do not establish a connection, authorize transit, or forward application traffic.

Unknown or received addresses remain unverified until libp2p authenticates a dial to the expected Peer ID. Listening, observed, mapped, advertised and confirmed-reachable addresses are separate facts. Relay reservations, Relay role/policy, reachability and live relayed connections are also separate.

## Subsystem map

| Subsystem | Responsibility and main implementation | Dependencies / limits | Validation evidence |
|---|---|---|---|
| Persistent identity and profile lock | `internal/identity`, `internal/config`; load the profile key and prevent concurrent use | Platform lock implementations for Linux and Windows; identity is profile-local | Unit and profile-lock tests; restart persistence covered by recorded manual runs |
| Startup and network configuration | `internal/config`, `cmd/pornaul`; parse CLI, wizard settings, network invite file and profile persistence | Portable network file carries entry-point hints, not secrets or an identity | Config and wizard tests; existing profiles remain the compatibility baseline |
| libp2p Host and transports | `internal/node/node.go`; one host owns TCP/QUIC, security, peerstore and Ping | Uses pinned go-libp2p; observed network behavior remains environment-dependent | Local TCP/QUIC integration tests and selected WAN evidence |
| Bootstrap entry points | `internal/config`, `internal/node`; configured bootstrap is a connection hint | Not a coordinator or authority; loss of one hint need not close existing peer connections | Local multi-peer tests; cannot provide first entry when no reachable address exists |
| DHT and Routing Discovery | `internal/node`, `internal/config/network.go`; Kademlia and libp2p Routing Discovery | Pornaul prefix `/pornaul`; rendezvous namespace `pornaul-v0.2`; AutoServer is independent of role labels. Raw DHT-only peer metadata is process-local, capped at 256 peers/10 minutes/8 addresses per peer and never creates Registry state by itself | Local discovery and bounded lifecycle tests; small-network and public WAN behavior is not universal |
| LAN Discovery | `internal/node/lan_discovery.go`; optional mDNS discovery | Link-local scope; does not traverse routers | Local tests; limited to a shared LAN/mDNS domain |
| Peer Registry | `internal/node/registry.go`, `registry_persistence.go`; bounded per-identity peer metadata and dial hints | Remote claims remain untrusted; restored addresses are hints, not live links | Persistence, validation and restart tests; expiry/history policy applies |
| Live Neighbor Registry | `internal/node/registry.go`, callbacks in `node.go`; authenticated active connection facts | A peer is connected only while libp2p reports its connection | Local connect/disconnect and restart integration tests |
| Next-Hop Routing metadata | `internal/node/propagation.go`, `registry.go`; bounded advertised route candidates | Current runtime does not implement general multi-hop forwarding; route claim is not transit permission | Local state propagation and routing tests only |
| Control Protocol | `internal/control`; peer state, bounded synchronization and direct endpoint-observation request | `/pornaul/control/1.0.0`, secured libp2p streams; 16 KiB messages, 5-second deadline | Unit and multi-node stream tests; remote state claims are never reachability proof |
| Recovery | `internal/node/recovery.go`, `recovery_policy.go`; the single cancellable reconnect worker | Per-peer retries, bounded parallel dials, expiry and native libp2p backoff are retained | Unit/integration coverage including a 50-cycle relay-expiry regression; long simultaneous isolation is not proven |
| Persistent Rendezvous and Cold Join | Recovery/DHT entry-point selection in `internal/node`; saved and peer-assisted hints can seed later attempts | No guarantee when every known address is stale or unavailable | Local tests and bounded prior WAN restarts; no universal cold-join guarantee |
| AutoNAT and Reachability | `internal/node/reachability*.go`; global and per-address state with expiry and provenance, including Identify and target-specific peer-assisted observations | Observer Peer ID, transport, socket/network generation and local receipt freshness are retained; observations remain unconfirmed and are not ICE peer-reflexive candidates | Unit and local multi-peer tests; freshness is not proof of inbound reachability |
| Circuit Relay v2 and AutoRelay | `internal/node/relay*.go`; relay client/service policy, reservations and bounded admission | Auto/Enabled/Disabled policy; resource limits; a candidate is not a reservation | Local Relay-only tests and selected WAN paths; broad WAN service readiness remains incomplete |
| DCUtR / Hole Punching | `internal/node/hole_punch.go`; stock libp2p hole-punch service and tracer events; stable outcomes also appear in local per-peer NAT evidence | Ordinary Direct dial, coordinated attempt and tracer-confirmed DCUtR success remain distinct; no new hole-punch protocol or behavior is added | Targeted tracer distinction and Interactive v3 Direct/Relay regressions; WAN DCUtR evidence remains incomplete |
| Connection Coordination | `internal/coordination`, `internal/node/coordination.go`; authenticated coordinator forwards signed endpoint offers | Short-lived, bounded direct QUIC coordination; no central coordinator; candidate claims still need authenticated dial | Multi-node local tests and selected WAN coordination runs; freshness may require manual exchange |
| Distributed STUN | `internal/stunservice`, `internal/node/stun_state.go`; optional minimal binding on shared libp2p UDP sockets | Local observation only; no inbound reachability proof; bounded request policy | Local binding tests and prior scoped manual checks; not a replacement for AutoNAT |
| Peer-Assisted Endpoint Discovery | `internal/control`, `internal/node/peer_addresses.go`; asks an already-connected Direct peer for its view of this connection | Limited peer count, concurrency, cooldown, freshness and replay window; result is unverified | Unit and local integration tests; one recorded rejection reason remains unresolved |
| External STUN | `internal/node/external_stun.go`; policy-gated final candidate fallback | Internal evidence has priority; no PRNL metadata is sent; Russian providers require separate permission and are last | Provider research and local policy tests; provider response does not validate inbound connectivity |
| UPnP, NAT-PMP and PCP | `internal/portmapping`; finite mappings only for active listeners, renewal/deletion and network-generation invalidation | Does not modify firewall; accepted mapping is not reachability proof; real PCP support is insufficiently validated | Protocol/unit tests; gateway runtime evidence is partial and PCP remains open |
| NAT Behavior Profiler and Peer Connectivity Evidence | `internal/node/nat_profile.go`; bounded local NAT samples plus per-peer authenticated paths, attempt categories and DCUtR results | 128 evidence records total, 8 per peer, 8 in the snapshot, 30-minute TTL; socket/network generations stale old evidence. Freshness does not mean an active path. No Control, DHT, Registry, or log propagation | Targeted peer-isolation, authentication, expiry, generation, eviction, concurrency, cleanup, Direct/Relay and DCUtR tests; not a selector or definitive NAT classification |
| Advanced and Interactive Invites | `internal/invite`, `internal/node/*invite*`; signed bounded connection candidates, explicit consent and local monotonic session deadlines after strict validation | Candidate claims are unverified; session and candidate expiry are separate; Interactive v1/v2 wire compatibility is retained; Interactive v3 proof and replay state are session-scoped | Unit and production CLI/IPC local integrations; selected WAN evidence exists for named network pairs only |
| Profile-local Control API and Automation CLI | `internal/localapi`, `cmd/pornaul/local_control.go`; JSON IPC for the existing profile Core | Local endpoints only; bounded messages, timeout, concurrency and rate; no second Core for a running profile | IPC and daemon lifecycle tests; Windows Named Pipe native runtime is not implied by cross-build |
| P2P Chat | `internal/chat`; one-to-one bounded UTF-8 message/ACK stream on the existing Host | Not a general Data Plane; bounded volatile history, no offline queue or persistence; no transit forwarding | Unit/local tests; user reports successful real-network Chat, but exact peer path and binary revision were not recorded |
| TUI and Windows launcher | `internal/tui`, `cmd/prnl-launcher`; snapshots/events and shared renderer | UI contains no network policy; Windows terminal behavior varies by host | Linux renderer tests and saved snapshots; user reports physical Windows↔Ubuntu WAN and Chat success, but this final validation did not run Windows natively or verify the complete Windows lifecycle |

## Final validation addendum

The current source baseline includes the accepted AUD-01, AUD-02 and KI-19 bounded-lifecycle remediations, v0.5.17 clock-resilience work, Interactive Invite v3, and the unified invitation UX. These later contracts are present in `main`; the v0.5.15 table above describes subsystem ownership and remains a useful boundary map, not the latest test record. For detailed evidence and exact current validation commands, see the [Connectivity Core final validation and freeze report](../connectivity-core-final-validation-freeze.md).

The final source review did not identify a new critical Core defect. It did find a test-fixture portability issue: a long `t.TempDir()` path exceeded the Unix-domain socket path limit in the CLI/IPC workflow test. The fixture now uses a short OS temporary directory and removes it through test cleanup; production socket behavior was not changed.

The post-checkpoint Windows changes were reviewed for profile loading/deletion, default-gateway normalization, mapping diagnostics, bounded harness readiness, and self-invite feedback. Windows profile deletion keeps the identity lock held while removing profile content because Windows cannot rename a directory containing an open lock file; the implementation leaves only the lock file/container, which is hidden from profile discovery. Current source and regression tests enforce profile containment, active-lock refusal, and preservation of neighboring profiles. The Windows-specific implementation was source-reviewed and cross-built on Linux; this task did not execute its tests on Windows.

User-reported physical tests now include successful WAN connection in both directions for Arch Linux↔PRNL Ubuntu and Windows↔PRNL Ubuntu, successful connection over mobile Internet and from a second physical computer in another home using Totalplay, and successful real-network P2P Chat. The user did not provide the tested build revision, transports, address families, exact endpoint/path, NAT types, RTT, or whether each path was Direct or Relayed. These are attributed reports, not independently reproduced results, and do not establish compatibility with arbitrary NAT/CGNAT or universal Direct connectivity. Earlier failed WAN harness outcomes remain separately documented in their stage reports.

## AUD-01 / AUD-02 remediation addendum

The original v0.5.15 freeze table is preserved as a historical architecture baseline. The later local remediation separates process-local DHT discoveries from persistent Peer Registry and live Neighbor facts. Snapshot exposes bounded aggregate discovery counts; Recovery may use only fresh, policy-approved DHT address hints, and an authenticated connection is still required before a peer is considered live. The exact retention, eviction and test evidence are in [the AUD-01 remediation report](../audit/remediation-aud-01-discovery-metadata.md).

The Control remote State cache is separate process-local data for authenticated peers that are currently connected. It has a hard limit of 256 peer entries, retains an entry while any authenticated connection remains, and removes it on the last disconnect or Core shutdown. A full cache rejects only storage for a new live entry; it does not evict an arbitrary active peer or close its connection. Offline peer metadata and same-incarnation State revision high-water remain in the separate bounded Registry. This lifecycle is implemented, tested, and accepted in the current main history; see the [AUD-02 remediation report](../audit/remediation-aud-02-control-remote-state.md). The observation identity lifecycle change is recorded in [KI-19 remediation](../audit/remediation-ki-19-observation-identity.md).

## Protocol and namespace freeze

No network protocol ID, network ID, DHT prefix, or discovery namespace changed for v0.5.15. Existing IDs are versioned wire contracts; they must not be silently repurposed.

| Contract | Identifier / version | Wire and bounds | Authentication and compatibility |
|---|---|---|---|
| Pornaul network | `pornaul-main` | Portable `network.json` schema 1, at most 64 KiB and 32 entry points | Incompatible identifiers are rejected; contains no identity or credentials |
| DHT and rendezvous | Prefix `/pornaul`; namespace `pornaul-v0.2` | libp2p Kademlia and Routing Discovery values | Keep separate from Amino/IPFS; a namespace change requires an explicit network migration decision |
| Control Protocol | `/pornaul/control/1.0.0` | JSON, 16 KiB per message, 5-second stream deadline | Secured libp2p stream; declared Peer ID is checked against the authenticated stream; optional additions must preserve old-peer behavior |
| Connection Coordination | `/pornaul/connection-coordination/1.0.0` | JSON, 16 KiB, 5-second message deadline; session offers expire in 20 seconds; bounded candidates/sessions/rates | Signed endpoint offers bind Peer IDs, target, nonce and session; the coordinator forwards, it does not assert reachability |
| Advanced Invite | `prnlconnect://invite/v2` | Canonical signed JSON payload, 8 KiB URI maximum, at most 16 candidates, 10-minute lifetime | Persistent libp2p identity signs the payload; public key must derive the stated Peer ID; candidate addresses remain claims |
| Interactive Invite v1 | `prnlconnect://session/v1/{invite,accept,confirm}` | JSON envelope, 32 KiB maximum, 10-minute session lifetime | Domain-separated signatures and transcript digests; Confirm is explicit start intent; used-session cache is in-memory |
| Interactive Invite v2 | `prnlconnect://session/v2/{invite,accept,update}` | JSON envelope, 32 KiB maximum, session up to 90 minutes, manual action deadline 20 minutes, candidate update freshness up to 20 minutes, connectivity check window 60 seconds | Signed transcript-bound monotonic candidate updates; old signed candidates are not re-dated; Invite v1 remains supported |
| Chat | `/pornaul/chat/1.0.0` | 4-byte length-prefixed JSON, 32 KiB frame, 4 KiB UTF-8 payload, 12-second stream deadline | Sender comes from authenticated stream; random message ID, bounded in-memory duplicate suppression and rate limits; no durable delivery |
| Local IPC | Protocol version `1` | Newline-framed JSON, 64 KiB, default 20-second/max 5-minute deadline, 8 concurrent requests, 120 requests/minute per profile | OS-local socket/pipe permissions and profile endpoint; never a public network listener |

For future wire changes: (1) add only optional fields or new message types when old readers can safely ignore/reject them and the security meaning is unchanged; (2) add tests with old/minimal fixtures; (3) document the exact limits and trust boundary; (4) use a new protocol/schema version for incompatible structure or changed authorization semantics; (5) do not change Network ID, DHT prefix or discovery namespace as an implementation detail. Credentials and user data must not enter DHT, peer gossip, Control State, Registry, or diagnostic snapshots.

## Data Plane integration boundary

The current Chat stream is an application-data proof between authenticated endpoints, not an arbitrary transport tunnel. Route candidates do not forward it through intermediate nodes. The Core currently has no Xray/VLESS adapter, Exit service, Transit service, generic per-hop transport negotiation, aggregation, system VPN interface, resource-based egress selector, or load balancer.

For future work, keep Control Plane responsibilities (identity, discovery, role/service declarations, authorization, candidate exchange, admission and session setup) separate from Data Plane byte transport. Define a narrow per-next-hop transport-session interface owned by the Core, then register transport adapters behind it; do not put user payloads or credentials into Control messages. Bind every hop to an authenticated Peer ID and an explicit local/remote service grant, bound setup and lifetime/resources, and preserve application end-to-end protection across relays. A route or advertised Exit capability must never imply consent or actual service readiness. Resource-based egress selection should consume the separate Resource Reachability Cache and Quality Monitor designs, not overload the Peer Registry. These recommendations are architectural only; none of the planned adapters or services is implemented here.

## Validation scope

See [Connectivity Core final validation and freeze](../connectivity-core-final-validation-freeze.md), the historical [v0.5.15 freeze baseline](../connectivity-core-freeze-v0.5.15.md), and [Known Issues](../known-issues.md). Automated local validation and user-reported physical field results are reported separately. The user-reported Windows field success is not a substitute for a native Windows test of the exact current binary, named-pipe IPC, profile lock and deletion, terminal input, orderly stop, and persistence. Broad NAT/CGNAT behavior, WAN DCUtR, and universal cold join are not established.

## NAT evidence and current compatibility record

The integrated Core includes NAT.1 peer-specific connectivity evidence and NAT.2 candidate ranking, bounded scheduling, deadline-aware timing, network-generation invalidation, and integration fixes. These mechanisms reuse the existing Host, libp2p scheduler, Registry, Recovery, Coordination, and Relay lifecycle. Candidate observation is not proof of reachability; only the expected authenticated Peer ID and live connection establish an active path. See the individual NAT reports and [`../../PROJECT_CONTEXT.md`](../../PROJECT_CONTEXT.md).

Internal PRNL STUN remains Auto. Standard user builds default External STUN to bounded Auto fallback when current eligible internal candidates are insufficient. External probing stops when enough internal observations exist; users may disable it. Russian providers remain excluded unless explicitly opted in. An external provider can observe the source public IP/UDP endpoint and request timing; the Binding request contains no Peer ID or PRNL application payload. External mapped endpoints remain unverified observations, not reachability proof.

The mixed-version NAT.2 Direct-only WAN matrix is 3/4. NAT.2 Ubuntu Invite → Freeze R2 Arch failed to establish an authenticated connection; Relay was disabled in that matrix. A separate repeated case showed a legacy Freeze R2 responder-state overwrite after a late retry even though signed proof had succeeded. These are mandatory NAT.8.2 inputs. Freeze R2 and its tag are unchanged. The matrix is not a full compatibility pass, and no Relay revalidation was done during final integration. Current checkpoint is engineering work, not a public production release.

## NAT.3 architecture checkpoint

NAT.3 final validation is prepared on `feature/nat-3-distributed-coordination` at code/test checkpoint `83db4e76a222f5fc32a9e03c4a204b8e591bc6af`; it is not merged. Interactive Invite v4/Accept v4 and Coordination v2 are additive. v1–v3 and Coordination v1 retain their existing contracts without automatic downgrade. The unpinned `invite v4` flow and universal `connect <URL>` dispatch preserve explicit consent and full-Peer-ID confirmation in TUI and Automation CLI/IPC, reusing the existing Host, Recovery owner, CandidateManager and peer-specific evidence. A targeted real-Core/Host test now verifies two-signed-coordinator failover and bounded all-unavailable cleanup. On WAN, both v4 roles lacked an independent coordinator/Relay endpoint and did not complete target proof; v3 mixed-version results were one successful and one unsuccessful Invite direction for each NAT.2 and Freeze R2 pair. The successful Freeze R2→NAT.3 v3 path verified Direct QUIC, initiator proof, Control readiness, bidirectional Ping/Chat and Recovery. These are finite two-device observations, not universal NAT evidence. The detailed matrix and limits are in [`../reports/nat-3-final-integration-wan-validation.md`](../reports/nat-3-final-integration-wan-validation.md); the complete A–L disposition is in [`../nat-3-distributed-coordination-plan.md`](../nat-3-distributed-coordination-plan.md). NAT.4 remains not started and the branch is not merged.
