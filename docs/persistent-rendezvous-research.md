# Persistent Rendezvous Research — v0.5.11.6

**Status:** local implementation and tests; WAN retesting against the shared `pornaul-main` DHT is blocked because automatic discovery and dialing cannot be restricted to the authorized A/B/C peers. This work does not claim general NAT/CGNAT recovery.

## Finding

PRNL already has Kademlia peer routing and provider discovery. The missing piece was Recovery's use of those facilities: it dialed persisted registry addresses but did not ask the DHT for updated addresses by a previously known Peer ID. The v0.5.11.6 change uses the existing `FindPeer` API after an ordinary recovery dial fails, then feeds bounded, policy-approved hints to the existing Recovery worker.

This is a bounded **persistent rendezvous behavior**, not an implementation of the separate libp2p Rendezvous protocol. No custom DHT record, protocol, signed-record format, datastore, or central service was added.

## Existing mechanisms audited

- Dependencies remain `go-libp2p v0.50.0` and `go-libp2p-kad-dht v0.43.0`. PRNL's DHT uses the `/pornaul` protocol prefix with `ModeAutoServer`; the existing discovery namespace remains `pornaul-v0.2`.
- `RoutingDiscovery.Advertise` and `FindPeers` provide namespace-based provider discovery. PRNL advertises while its routing table is usable, repeats before the returned advertisement expires, and discovers providers on its existing bounded loop. Provider discovery finds peers advertising a namespace; it is not a general signed peer-record database.
- Kademlia `FindPeer` performs standard peer routing. A responder can include the requested peer if it has that peer in its Peerstore, even when the target is not itself a DHT server. The v0.43.0 implementation returns `ErrNotFound` unless the lookup tried the target or the target is/recently was connected. A returned `AddrInfo`, or a Peerstore address visible after the query, is only a dial hint. The connection still has to authenticate the target Peer ID.
- Provider records have a 48-hour default validity; the default provider multiaddress cache TTL is 24 hours. PRNL's namespace advertisement returns its own TTL and the app re-advertises at half that interval. The DHT provider datastore is not a durable address database across process restarts.
- libp2p Identify exchanges signed Peer Records. The pinned implementation verifies that the envelope key maps to the authenticated remote Peer ID before consuming the record into the Peerstore. This protects record origin, not endpoint reachability. Kademlia's normal peer-routing response is not a general propagation channel for those signed envelopes.
- The local registry persists bounded peer history. Before this change, Recovery did not call `FindPeer` for a historical peer with unusable old addresses, and it did not retain fresh routing hints independently from authenticated state. Thus a reachable DHT could know an updated endpoint while the existing Recovery path never asked for it.

Sources: [go-libp2p-kad-dht v0.43.0 `FindPeer`](https://github.com/libp2p/go-libp2p-kad-dht/blob/v0.43.0/routing.go), [DHT `FIND_PEER` handler](https://github.com/libp2p/go-libp2p-kad-dht/blob/v0.43.0/handlers.go), [provider defaults](https://github.com/libp2p/go-libp2p-kad-dht/blob/v0.43.0/amino/defaults.go), and [go-libp2p v0.50.0 Identify signed-record validation](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/protocol/identify/id.go).

## Implemented design

1. Keep the existing Discovery namespace and DHT protocol unchanged. On a material local listening-address update, request one coalesced re-advertisement. A 15-second debounce, random delay up to 30 seconds, and minimum five-minute interval with up to 30 seconds of jitter prevent an address-update storm. Normal half-TTL refresh remains in place.
2. After normal direct recovery dialing fails, the single existing Recovery worker may query `FindPeer`. A lookup has the existing operation timeout, a five-minute per-peer cooldown, and is attempted for at most eight cold historical peers per Recovery candidate pass. In v0.5.11.8, the batch is ordered by least-recent lookup so peers beyond the first batch are not permanently starved. This is not a second scheduler.
3. Capture only addresses returned in the `FindPeer` result and addresses present in the target's libp2p Peerstore but not already represented by a current registry hint or known endpoint. Source is recorded conservatively as `dht-peer-routing` for addresses explicitly returned by peer routing, or `libp2p-peerstore` where that API does not preserve per-address provenance. Provider discovery addresses are marked `dht-provider`.
4. Each peer stores at most eight separate routing hints, each with source, receipt time, and a bounded local TTL: 30 minutes for direct DHT peer-routing/provider results, five minutes for Peerstore-only candidates whose original receipt time is unavailable. Expired hints are not dialed. Identical observations do not refresh the timestamp, so repeated stale data cannot extend itself indefinitely. Registry size and file-size limits remain unchanged.
5. Every hint passes the existing Smart Recovery address policy before persistence or dialing. Automatic Recovery continues to reject arbitrary private, loopback, virtual-interface, or otherwise disallowed destinations. The opt-in local Relay Diagnostic policy remains narrowly limited to its existing local-test addresses. Explicit/manual commands retain their existing behavior.
6. Hints remain indirect and unverified in Registry and Network Inspector. Discovery of an address never marks a peer connected or reachable. After a new hint is saved, Recovery tries the target through its ordinary authenticated libp2p dial path; only an authenticated connection updates live-neighbor state.
7. There is no custom signed record, sequence number, rollback protocol, or signature validation in this feature. The DHT response and local Peerstore do not prove who asserted an address. Peer ID mismatch in an explicit `FindPeer` result is rejected, and the eventual libp2p connection verifies the remote identity cryptographically. Standard Identify signed-record validation remains libp2p-owned.

## Alternatives considered

| Mechanism | What it provides | Decision |
| --- | --- | --- |
| Existing Kademlia `FindPeer` | Peer-ID keyed lookup through the current DHT; responder can return Peerstore addresses | Selected; it fills the missing lookup in Recovery without another protocol. Results remain unverified hints. |
| Existing provider discovery | Finds peers advertising a namespace and their known addresses | Retained for discovery/entry into the network; it does not replace a Peer-ID lookup or durable record store. |
| libp2p Rendezvous protocol | Namespace registration and query with signed peer records and TTL; requires a reachable rendezvous service/peer and has resource/spam considerations | Not added. This is a distinct protocol and would add a second discovery path before evidence shows native peer routing is insufficient. [Spec](https://github.com/libp2p/specs/blob/master/rendezvous/README.md) |
| Signed Peer Routing Records | Standard envelope, origin signature, and sequence number for a peer record | Not added to DHT storage. The current DHT does not propagate these envelopes as arbitrary durable peer records, and no custom record validator/store exists in PRNL. A signature would prove origin, not reachability. [RFC 0003](https://github.com/libp2p/specs/blob/master/RFC/0003-routing-records.md) |
| Custom DHT values or a new distributed database | Could retain versioned address records beyond Peerstore/provider lifetimes | Rejected for this stage: custom validation, anti-rollback, storage quotas, replication, and expiry would be a new subsystem. |

## Comparison with other systems

- **HyperDHT / Hyperswarm / Pear:** integrate DHT peer discovery and connection/punching, but still rely on reachable bootstrap/DHT paths; not a reason to replace libp2p here. [HyperDHT](https://github.com/holepunchto/hyperdht), [Hyperswarm](https://github.com/holepunchto/hyperswarm), [Pear documentation](https://docs.pears.com/p2p/reference/building-blocks/hyperdht/).
- **Iroh:** exposes endpoint discovery and relay information as address lookup inputs. It reinforces the value of typed, freshness-aware candidates and a relay fallback, while using a different stack. [Repository](https://github.com/n0-computer/iroh).
- **Tox / c-toxcore:** uses a UDP DHT and periodic requests/peer knowledge for friend lookup and connectivity attempts. It also depends on reachable DHT peers and cannot make a partition exchange new endpoints. [Tox specification](https://github.com/TokTok/spec/blob/master/spec.md), [DHT implementation](https://github.com/TokTok/c-toxcore/blob/master/toxcore/DHT.c).
- **Jami / OpenDHT:** documents a persistent node cache and sharing DHT knowledge through an already connected participant. This resembles PRNL's need for a surviving path, but PRNL does not adopt OpenDHT or treat third-party address claims as authenticated. [Jami network](https://docs.jami.net/user/jami-distributed-network.html), [OpenDHT](https://github.com/savoirfairelinux/opendht).
- **BitTorrent Mainline DHT:** illustrates a peer-ID lookup model with short-lived compact contact data and periodic requery; it is a bootstrapped routing overlay, not a durable identity-signed endpoint registry. [BEP 5](https://www.bittorrent.org/beps/bep_0005.html).
- **Berty:** its Go/libp2p and gomobile-based repository is relevant to keeping the core API portable, not evidence for a specific persistent-rendezvous algorithm. No mobile dependency or integration is added. [Repository](https://github.com/berty/berty).

## Failure behavior and trust boundary

- No DHT routing peers, lookup timeout, `ErrNotFound`, empty response, policy rejection, or unchanged result leaves the peer offline and records a local lookup status. Recovery's existing backoff remains authoritative.
- A lookup is not repeated for the same peer for five minutes. A new address cannot reset this lookup cooldown by being repeated. Existing address dial backoff and UDP black-hole protections are unchanged.

The v0.5.11.8 [Long-Term Recovery policy](long-term-recovery-research.md) now retains old Peer IDs separately from endpoint TTL. Its cold DHT lookup set may include identities with no currently usable address; the eight-peer batch and per-peer cooldown still apply.
- No available entry point or reachable participant means there is no source from which to learn a changed endpoint. Persistent identity alone cannot reconstruct an unknown current address. The application must report this limitation rather than claim recovery.
- Loopback and private candidates are not advertised as public endpoints. DHT/Peerstore source does not override Smart Recovery policy.
- The WAN test is **BLOCKED** for this change: `pornaul-main` is shared, Discovery/Recovery can automatically dial outside A/B/C, and the application has no allowlist mode. No unknown peer was intentionally probed.

## Validation plan and status

Automated tests cover bounded/persistent unverified hints, expiry and non-renewal of identical hints, rejection of mismatched Peer IDs and malformed addresses, changed endpoint recovery through a local three-node DHT topology, no false live-connection claim when there is no fresh source, and continued A-B Ping after the helper C stops. This verifies a local DHT path only; it is not a WAN/NAT test.

Completed checks, using the existing Go caches with `GOMAXPROCS=1`, `GOMEMLIMIT=600MiB`, `-p 1`, `GOPROXY=off`, and `GOSUMDB=off`:

- Targeted tests passed for persistent hints, expiry, the three-node endpoint-change scenario, no-source behavior, bounded refresh cooldown, cancellable discovery wake, and automatic coordination: `go test -p 1 -count=1 -run 'TestRoutingAddressHintsAreBoundedUnverifiedAndPersistent|TestExpiredRoutingHintIsNotRecoveryEligible|TestRecoveryRefreshesChangedEndpointThroughDHTPeerRouting|TestWaitDiscoveryWakeAndCancellation|TestDHTAddressRefreshWithoutFreshSourceDoesNotClaimRecovery|TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure' ./internal/node ./internal/tui`.
- Targeted Race Detector run passed with the same selection: `go test -race -p 1 -count=1 -run 'TestRoutingAddressHintsAreBoundedUnverifiedAndPersistent|TestExpiredRoutingHintIsNotRecoveryEligible|TestRecoveryRefreshesChangedEndpointThroughDHTPeerRouting|TestWaitDiscoveryWakeAndCancellation|TestDHTAddressRefreshWithoutFreshSourceDoesNotClaimRecovery|TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure' ./internal/node`.
- Full serial suite passed: `go test -p 1 -timeout 600s ./...`.
- Linux amd64 and Windows amd64 builds passed with `CGO_ENABLED=0`, `-p 1`, and `-trimpath`; both used one temporary `/tmp/prnl-v0.5.11.6-build-check` output in sequence, verified as ELF x86-64 and PE32+ x86-64, then removed. They are compile checks, not real Windows or WAN tests.
- `gofmt` and `git diff --check` passed.

The first full-suite run exposed a race in the older automatic-coordination test fixture: DHT Discovery could learn B before the test installed its intended coordinator ordering, so the assertion assumed an unsuitable coordinator had been attempted when Recovery had legitimately selected the other one. The fixture now holds automatic attempts until setup is complete and seeds a deterministic failed-coordinator result before verifying automatic Recovery through the alternative. No production coordinator ordering was changed.

Manual WAN follow-up requires an isolated, explicitly bounded test network (or a supported peer allowlist) before running automatic discovery. Validate an endpoint change with a previously known Peer ID, inspect the hint's source/age, and verify the authenticated connection separately. Do not infer all-NAT behavior from one path.

## Changed files

Implementation: `internal/node/recovery.go`, `internal/node/registry.go`, `internal/node/recovery_policy.go`, `internal/node/node.go`, `internal/node/propagation.go`, `internal/node/peer_addresses.go`, and `internal/tui/model.go`. Tests: `internal/node/persistent_rendezvous_test.go` and deterministic setup in `internal/node/coordination_test.go`. Version/documentation: `cmd/pornaul/main.go`, `README.md`, `CHANGELOG.md`, `ROADMAP.md`, `docs/roadmap.md`, and this document. No dependency versions changed.
