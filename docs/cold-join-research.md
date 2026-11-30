# Cold Join — v0.5.11.9

**Status:** local implementation audit and loopback integration coverage. No WAN, NAT, CGNAT, real gateway, or public-peer experiment was run.

## Summary

Cold Join reuses the existing startup and network core. The new peer needs a fresh identity and at least one supplied usable entry point. That entry point can be any reachable ordinary Pornaul peer; it does not need the Bootstrap role or the original Bootstrap to remain online. The authenticated connection then supplies Control Protocol state, a DHT routing path, and the existing Discovery and Recovery mechanisms. A portable invitation is a bounded hint, not a reachability assertion.

No separate Cold Join manager, protocol, DHT, persistent store, or coordinator was added. The same Recovery worker remains responsible for configured addresses, alternatives, retries, and backoff.

## Existing flow audited

1. The Startup Wizard can import a portable `network.json` invitation or accept a full entry-point multiaddress. CLI startup supports `-bootstrap-peer` and `-network-config`; repeated entry points are held in `Options.EntryPoints`.
2. `network.json` accepts up to 32 full peer multiaddresses in the existing `pornaul-main` namespace. It excludes identity material, credentials, profile paths, diagnostic settings, and local registry history. Loopback, wildcard, and link-local endpoints are not portable. Private LAN endpoints remain valid for intentionally LAN-scoped invitations.
3. Startup validates the embedded Peer ID, rejects the local identity, records each endpoint as configuration provenance, and restores only eligible addresses to libp2p Peerstore. Import does not mark any endpoint connected or reachable.
4. One cancellable Recovery worker tries eligible entry points with bounded concurrency and per-peer backoff. A failed candidate does not prevent another candidate from being tried. libp2p authenticates the remote identity against the requested Peer ID.
5. After a successful Recovery dial, the core invokes the existing DHT bootstrap operation. A connection notification queues the existing Control State fetch and synchronization. Routing Discovery and Recovery continue using the connected peer and subsequently learned candidates.
6. Authenticated Control exchange and DHT peer/provider routing may add bounded, source-labeled hints. These are not trusted as reachability proof. Only a current authenticated connection creates a live neighbor. The registry and identity persistence remain per profile.

`Bootstrap` remains a local startup declaration. Every node uses the same DHT mode and Control/Discovery protocols. An ordinary node can be the first entry for a new participant if its provided path works.

## Confirmed defect and correction

Portable invitation validation and `usableRecordAddresses` previously treated a literal IP plus a nonzero UDP port as usable even when the multiaddress had no transport protocol supported by this build. A bare `/udp/<port>` is not QUIC and cannot be dialed by PRNL's current TCP/QUIC libp2p host. This could make an invalid first candidate appear valid and fail later during Recovery.

Validation and Recovery candidate selection now require TCP or QUIC v1. Circuit relay entry addresses remain eligible when their relay hop uses one of those supported transports. The portable-entry-point filter applies the same validation rather than exporting an unsupported bare UDP hint.

No reachability, Peer ID, address-scope, provenance, or retry rules were relaxed.

## Entry methods and limitations

| Entry method | Cold Join use | Validation / limitation |
| --- | --- | --- |
| Startup Wizard multiaddress | One explicit ordinary peer | Must be a full multiaddress with `/p2p/<peer-id>` and a supported transport. |
| `network.json` | Up to 32 entry alternatives | Strict schema, network/protocol compatibility, file size, endpoint count, duplicate, transport, scope, and Peer ID checks. Each endpoint is still only a hint. |
| CLI `-bootstrap-peer` | One entry point | The flag name is historical; the remote peer need not have a Bootstrap role. |
| CLI `-network-config` | Portable set of entry points | Imported through the same configuration validation and existing Recovery path. |
| TUI `network import` / `connect` | Runtime addition to Recovery | Import wakes the same worker; `connect` is an explicit user dial. Neither is a new protocol. |
| TCP / QUIC v1 | Supported direct transports | Authenticated target Peer ID and successful libp2p negotiation are required. IPv6 behavior remains subject to local routes and firewall policy. |
| Relay circuit multiaddress | A joining peer may dial through a usable relay path | The relay must already be reachable and accept the circuit. An arbitrary private peer is not an entry point without a direct or relay path. |

An entry point may be offline or stale. The existing backoff and libp2p dial ranker govern retry; there is no fan-out over every address. When no source or initial path exists, Cold Join cannot discover the network. An empty profile stays in a no-candidate/awaiting state until the user supplies an entry point. This is not a network partition recovery guarantee.

## Local test evidence

New tests in `internal/node/cold_join_test.go` cover:

- A new identity with an empty registry joining an ordinary participant after the original Bootstrap stops, synchronizing Control State, restoring DHT routing, discovering and pinging another participant, retaining that direct path when the inviter stops, and recovering with the same Peer ID after restart.
- An empty profile with no candidates, then a batch containing an unavailable first Peer and a reachable alternative. Recovery must attempt the first, keep its retry bounded, and connect to the alternative.
- A local IPv6-only candidate followed by a reachable IPv4 entry, and a new profile joining an inviter over a Relay circuit without obtaining its own reservation.
- A wrong Peer ID in an invitation. The endpoint cannot become a live neighbor under the claimed identity.
- TCP-only and QUIC-only local Cold Join with Control Protocol, Ping, and reported active transport.
- Rejection of UDP-only input as an unsupported transport.

`internal/config/network_test.go` covers portable TCP, QUIC v1, relay circuit, and unsupported UDP endpoint validation. Existing tests continue to cover IPv6 direct connections, relay circuit recovery without a local reservation, network-config import/export, profile persistence, DHT discovery, Control exchange, and Recovery after Bootstrap loss.

These tests deliberately use fresh test keys, per-test registry paths, loopback addresses, and Relay Diagnostic Mode where necessary. They do not touch production profiles or use the shared public DHT.

On 2026-11-30, the following checks passed with the existing persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=600MiB`, and `-p 1`:

```sh
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -timeout 300s -run 'TestColdJoin|TestPortableEntryPoint|TestFilterPortable' ./internal/node ./internal/config
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 -timeout 360s -run 'TestColdJoin|TestPortableEntryPoint|TestFilterPortable' ./internal/node ./internal/config
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -timeout 600s ./...
GOMAXPROCS=1 GOMEMLIMIT=600MiB GOOS=linux GOARCH=amd64 go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-cold-join-check ./cmd/pornaul
GOMAXPROCS=1 GOMEMLIMIT=600MiB CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-cold-join-check.exe ./cmd/pornaul
git diff --check
```

Both target test runs and the complete Go test suite passed. The full `internal/node` package took 242.8 seconds. The Linux binary was an ELF x86-64 executable (39,822,455 bytes); the Windows binary was a PE32+ x86-64 console executable (39,896,576 bytes). Both temporary build outputs were removed. Windows cross-compilation is not a substitute for a Windows runtime test.

## Security and compatibility

- The network ID remains `pornaul-main`; there is no private network identifier, membership system, or claim of cryptographic network isolation.
- Entry points contain no private identity, credentials, JWT, full registry, or local history.
- An authenticated peer is not automatically trusted to make truthful statements about third-party addresses.
- Identify and Control observations remain address candidates only. The eventual dial must authenticate the destination identity.
- Private LAN addresses are valid only as supplied local-network hints; they are never relabeled public.
- Mapping acceptance, observed endpoints, and Bootstrap role do not prove public availability.
- Automatic Discovery can merge groups that share a reachable peer or DHT source. A common NetworkID is not a security boundary.

## WAN test plan deferred

No WAN testing is authorized for this stage. After the separately planned Animated Network Topology work, a controlled test can use three explicitly authorized machines and invitations with several current endpoints. Record the source peer, target Peer ID, address family, transport, whether the path is direct or relayed, authentication result, Control State result, DHT routing state, Discovery result, Ping RTT, retries, and whether the inviting peer was stopped. Do not infer general NAT/CGNAT support from one topology.

## Files changed

- `internal/config/network.go`: require an implemented TCP or QUIC v1 transport for portable endpoints and exports.
- `internal/config/network_test.go`: validate TCP, QUIC, relay-circuit, and bare-UDP invitation cases.
- `internal/node/recovery.go`: exclude unsupported bare UDP addresses from Recovery candidates.
- `internal/node/cold_join_test.go`: end-to-end local Cold Join scenarios.
- `cmd/pornaul/main.go`, `internal/node/node.go`: report version 0.5.11.9.
- `README.md`, `docs/network-config.md`, `CHANGELOG.md`, `ROADMAP.md`, `docs/roadmap.md`: describe Cold Join behavior and limitations.
