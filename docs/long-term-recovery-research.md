# Long-Term Recovery — v0.5.11.8

**Status:** local implementation and automated tests. No WAN, NAT, or CGNAT experiment was run for this stage. The shared `pornaul-main` discovery network remains unsuitable for an isolated A/B/C test because automatic discovery cannot be restricted to the authorized identities.

## Audit and confirmed gaps

Long-Term Recovery reuses the existing per-profile Peer Registry, libp2p Peerstore, Kademlia `FindPeer`, Control Protocol hints, Discovery, Coordination, Relay, Network Generation notifications, and the single cancellable Recovery worker. It does not add another Recovery manager or a new persistent store.

The audit found these persistence and freshness defects:

1. Registry load and save discarded peer records after seven days. This tied the lifetime of a known Peer ID and its local history to an endpoint freshness rule.
2. `LastSeen` represented both peer metadata and address age. Repeated indirect Control hints could move `LastSeen` forward even when the endpoint was unchanged, extending its dial eligibility.
3. Recovery did not place a historical record with no currently usable address into the cold `FindPeer` candidate set. In addition, `FindPeer` candidates were limited to records with a successful connection in the previous seven days.
4. A fixed, recent-history-only cold lookup batch could keep the same peers ahead of other retained historical identities.

These findings were confirmed by source inspection and deterministic tests. No evidence was collected about the public internet's NAT behavior in this stage.

## Changes in v0.5.11.8

- Peer Registry retains valid Peer ID history independently of endpoint age. Existing 256-peer and 1 MiB file bounds remain. Invalid address entries are dropped individually without deleting the peer record.
- `AddressesObservedAt` records when the current address list was observed. Direct Control State and explicit user configuration can refresh this timestamp. Repeating the same indirect endpoint cannot refresh it, even if peer metadata or revision is updated.
- Existing address lifetimes are unchanged: locally authenticated/general peer addresses are dial hints for at most seven days; last-successful direct endpoints remain usable for 24 hours; Control hints from an authenticated neighbor remain eligible for at most 24 hours; DHT hints remain limited to 30 minutes and Peerstore-only hints to five minutes.
- After restart, stale addresses are not made fresh. A previously authenticated direct endpoint inside the existing seven-day address policy may be tried as a historical hint. Beyond that window, the address is not dialed; the retained Peer ID may enter the bounded DHT refresh path if a routing table is available.
- Historical identities without a usable endpoint can be considered for `FindPeer`. Recovery still uses the existing single worker, per-peer five-minute DHT lookup cooldown, bounded batch of eight cold candidates, dial backoff, concurrency cap, address policy, and libp2p identity authentication. Cold candidates are ordered by oldest local lookup time first so the same first eight do not permanently starve the rest. No lookup is run if DHT routing is unavailable.
- Peer details now display the address observation time separately from the last peer metadata update.

An old registry written before `AddressesObservedAt` existed is migrated using its stored `LastSeen` value. If older software had already refreshed that value from duplicate hints, the original endpoint age cannot be reconstructed. Future repeated hints no longer refresh endpoint age.

## Address freshness policy

The times below are boundary test points, not additional configurable TTL values.

| Information | Age | Recovery treatment |
| --- | ---: | --- |
| Direct or explicit address | 10 minutes, 30 minutes, 1 hour, 24 hours | Eligible if provenance and address policy allow it. |
| Previously authenticated direct address | Several days, up to seven days | Limited historical dial hint; not labeled active or currently reachable. |
| General address beyond seven days | Weeks | Retained only as historical data; not dialed. Try bounded `FindPeer` only when DHT has a route. |
| Successful direct endpoint | Up to 24 hours | Separate authenticated dial hint. |
| Control hint from another peer | Up to 24 hours from the address observation | Unverified alternative entry point; same repeated endpoint does not renew its age. |
| DHT peer-routing/provider hint | Up to 30 minutes | Unverified candidate, subject to current address policy. |
| Peerstore-only hint | Up to five minutes | Short-lived candidate because Peerstore does not preserve provenance. |

Expired addresses and invalid address strings no longer erase a valid peer identity. DHT results remain hints: an unchanged endpoint does not receive a new TTL merely because it was returned again. Authenticated libp2p connection to the requested Peer ID is still required before the peer becomes a live neighbor.

## Recovery lifecycle and related mechanisms

The ordinary path remains: try bounded policy-approved addresses, then use the existing per-peer `FindPeer` refresh when a DHT routing table is available; new hints wake the same Recovery worker. Existing Coordination and Relay strategies remain available through their current logic. A live connection, Control synchronization, and Ping—not a registry entry—confirm recovery.

The Recovery app retry state and libp2p's dial backoff are process-local. Restart permits a bounded new attempt; it does not clear either mechanism while the process is running. A repeated supervisor crash/restart loop is not tested here. The existing per-peer DHT cooldown is also process-local; this stage does not add persistent failure counters.

Persistent rendezvous remains dependent on a reachable DHT path. If no endpoint, entry point, connected participant, relay, or usable DHT route remains, the saved Peer ID cannot reveal a changed IP or NAT mapping. Manual addition of a fresh entry point remains the recovery path in a complete partition.

### UDP ports and mappings

The existing profile startup flow reuses a saved local UDP listener port when available and falls back to a new OS-selected port if that port is occupied. This is a local bind preference only. It does not preserve an external NAT mapping. Automatic port mapping remains a research-build feature using finite UPnP/NAT-PMP leases for active PRNL listeners; PCP is not implemented. A mapping does not establish public reachability, and a mapping can expire or change when the gateway/network changes. No router or firewall changes were made and no real gateway request was issued for this stage.

## Automated validation

New controlled-time tests cover address ages of 10 minutes, 30 minutes, one hour, 24 hours, the seven-day boundary, two weeks, and three weeks; separate expiry of successful endpoints; registry retention and legacy timestamp migration; preservation of identity metadata when address records are invalid; duplicate indirect hints; direct historical recovery inside and outside the existing TTL; and fair selection within the bounded cold-lookup batch.

A local integration test starts two independent libp2p nodes, saves A's authenticated state for B, ages its timestamps by six days without waiting, restarts A with the same key and registry, and verifies automatic connection and Ping. This validates local recovery using an address within the existing seven-day policy; it is not a WAN/NAT result.

Existing tests also cover DHT endpoint refresh through a connected helper, a returning peer using an authenticated-neighbor hint after the original entry point stops, and a no-result DHT lookup that does not claim recovery. See test names in `internal/node/{registry_test,recovery_test,persistent_rendezvous_test}.go`.

On 2026-11-30, the following checks passed with the persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=600MiB`, and `-p 1`:

- Targeted Registry/Recovery tests, including the new three-week-stale endpoint DHT refresh integration case.
- Targeted Race Detector run for the changed Registry/Recovery tests.
- Full `go test -p 1 -timeout 600s ./...`; the `internal/node` package completed in 225.5 seconds and all packages passed.
- Linux amd64 and Windows amd64 `go build` commands. `file` confirmed ELF x86-64 and PE32+ x86-64 output respectively; the temporary build output was removed after each check.
- `git diff --check`.

Build commands:

```sh
GOMAXPROCS=1 GOMEMLIMIT=600MiB GOOS=linux GOARCH=amd64 go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-build ./cmd/pornaul
GOMAXPROCS=1 GOMEMLIMIT=600MiB CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-build.exe ./cmd/pornaul
```

The build artifacts were temporary validation outputs, not release binaries.

## Coverage and limits

| Scenario | Evidence in this stage |
| --- | --- |
| Reuse previous identity and persisted peer history | Automated registry and restart tests. |
| Reuse a previously authenticated endpoint aged six days | Two-node local integration test with actual connection and Ping. |
| Refresh a changed endpoint through an available DHT peer | Existing local three-node integration test. |
| Recover through an alternate authenticated peer after the original entry stops | Existing local three-node integration test. |
| No usable path or DHT result | Existing bounded no-result test; no false live-neighbor state. |
| Random-order multi-peer restarts and extended outage | Not comprehensively exercised in this stage. |
| Persistent UDP port and mapping behavior across real gateway/network changes | Source-audited only here; no new WAN or gateway experiment. |
| Real NAT/CGNAT, asymmetric routes, WAN DCUtR, and relay fallback | Not tested in this stage. |

Localhost testing does not validate the address scope or mapping behavior of a real ISP router. Repeated process termination before the coalesced registry save completes can still lose the latest metadata; shutdown performs a synchronous final save.

## Files changed

- `internal/node/registry.go`: separate endpoint timestamp; preserve bounded valid peer history through age expiry; sanitize old addresses.
- `internal/node/recovery.go`: use address-specific age, admit stale identities to bounded DHT refresh, and order cold candidates by lookup age.
- `internal/node/*_test.go`: controlled-clock regression tests and local restart/connection/Ping coverage.
- `internal/tui/model.go`: show address observation time separately.
- `cmd/pornaul/main.go`, `internal/node/node.go`, `README.md`, `CHANGELOG.md`, `ROADMAP.md`, `docs/roadmap.md`: stage version and status.

## Next work

Cold Join and Animated Network Topology remain separate stages. Real-network stabilization must use an isolated, explicitly authorized peer set before automatic Discovery is allowed to dial; no public-network test should infer general NAT/CGNAT behavior from this local validation.
