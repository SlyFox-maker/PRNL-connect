# Advanced Invite v2

Advanced Invite v2 is a signed, short-lived envelope of public IP multiaddress candidates for the existing libp2p dial and Recovery path. It supplements the standard v1 Connect URI. It is not a transport, a reachability guarantee, a credential, or an Interactive Invite/Answer session.

## URI and envelope

```text
prnlconnect://invite/v2/<unpadded-base64url-canonical-json>
```

The decoded JSON contains:

| Field | Meaning |
|---|---|
| `schema` | Wire schema version, currently `2`. |
| `network_id` | Fixed Pornaul network identifier (`pornaul-main`). |
| `peer_id`, `public_key` | Issuing libp2p identity and its public key encoded with libp2p key serialization, then base64url. |
| `app_version`, `protocols`, `transports`, `capabilities`, `proxy_protocols` | Signed compatibility claims. They are informational until authenticated connection and Control Protocol exchange. |
| `session_id` | 128 random bits, used to identify this envelope. It is not a bearer credential or a one-use session token. |
| `issued_at_unix_ms`, `expires_at_unix_ms` | Signed issue time and expiry. The envelope lifetime is at most 10 minutes. |
| `network_epoch` | Opaque issuer-side network generation. Values from different nodes are not comparable. |
| `candidates` | At most 16 individually timestamped address hints and their provenance. |
| `signature` | Base64url libp2p identity signature over the domain-separated payload. |

Each candidate has a full multiaddress ending in the issuer's `/p2p/<peer-id>`, `transport`, `family`, `source`, `claim`, signed observation/expiry timestamps, and optional issuer `network_epoch` and shared-UDP `socket_generation`. Candidate lifetime is bounded by the invitation and by a 24-hour maximum age. The current collector applies shorter limits for observations and relay reservations.

## Canonical serialization and signature

The signature input is the UTF-8 byte string `PRNL CONNECT Advanced Invite v2\0` followed by `encoding/json.Marshal` of the fixed `advancedInvitePayload` Go struct in declared field order. The payload excludes `signature`; string metadata lists must be sorted, unique, and bounded. Candidates are ordered by claim priority (`confirmed`, `mapped`, `relay`, `observed`, `historical`), then observation time descending, then multiaddress ascending. The full envelope is serialized by `json.Marshal` in the declared `AdvancedInvite` field order and encoded as unpadded base64url. The parser rejects unknown JSON fields, trailing JSON, non-canonical JSON bytes, unsupported schema/network identifiers, and oversized URI or payload before accepting it.

The receiver decodes the included key using libp2p APIs, derives the Peer ID from that key, compares it to the claimed Peer ID, and verifies the domain-separated signature. This establishes that the corresponding identity signed the envelope. It does not prove the endpoint is current or reachable. Every dial still goes through libp2p and must authenticate the expected Peer ID.

## Candidates, provenance, and trust

The collector reads only the local node's own state. It does not copy a remote peer's active connection endpoint and label it as the issuer's address. A candidate can come from:

| Source | Claim | Interpretation |
|---|---|---|
| `listener` | `observed-unverified` | A literal public IP listener address; binding a socket proves no inbound reachability. |
| `autonat` | `confirmed-for-address` | A recent current-generation AutoNAT v2 per-address positive result. The claim remains sender-signed metadata and may be vantage/time specific. |
| `identify` | `observed-unverified` | A fresh global-looking address observed by a connected Identify peer, for the relevant transport/socket. It may map differently toward the recipient. |
| `distributed-stun` | `observed-unverified` | A recent observation on the currently active shared UDP socket. STUN observation does not establish inbound reachability. |
| `port-mapping` | `mapped-unverified` | A finite mapping for an active listener; gateway acceptance alone is not an external reachability test. |
| `relay-reservation` | `active-relay-unverified` | A currently confirmed public Relay reservation path, with a short invite candidate TTL. |
| `authenticated-history` | `historical-authenticated` | Reserved in the schema allowlist for a recent endpoint belonging to the issuer. The current collector does not emit this source. |

Only literal public IPv4/IPv6 TCP, QUIC v1, and supported public Relay paths are accepted. Private LAN, loopback, unspecified, link-local, multicast, Docker/internal, documentation, and unsupported addresses are rejected. No DNS names or arbitrary private-network dials are enabled by a signed invite. There is no LAN-sharing mode in this stage.

The collector ranks current positive per-address AutoNAT evidence, finite mappings, Relay paths, and observed candidates while retaining bounded transport/family diversity. Invalid, stale-generation, expired, wrong-socket, diagnostic, or duplicate candidates are omitted. If the final encoded URI would exceed 8 KiB, the lowest-ranked candidates are removed until it fits; no candidates means a specific creation error rather than an invented endpoint.

### Prior NAT-PMP report caveat

The earlier v0.5.13.1 WAN report says the application showed a NAT-PMP mapping for the Pornaul VM to its public IPv4 endpoint. The available report does not contain a router-side trace or an independent inbound packet test. The v0.5.13.2 analysis therefore treats that as an application-reported mapping only; whether the gateway forwarded packets to an active listener remains unconfirmed. A mapping result is not emitted as `confirmed-for-address` by this feature.

## Freshness and import

The receiver verifies the whole envelope and then uses only candidates whose signed expiry is still in the future. Import keeps the original observation and expiry times, source, claim, transport, family, network epoch, and socket generation in the local Registry; it never resets candidate age to import time. The temporary Peerstore TTL is no longer than the candidate expiry, invitation expiry, or libp2p temporary-address bound. The hint is indirect and unverified until the existing libp2p connection authenticates.

An identical repeated import does not renew Registry freshness. The session ID is not yet a global replay cache and ordinary v2 links are reusable until expiry. A one-time Invite/Answer state machine and final replay policy are explicitly deferred to a later stage. Existing Recovery and libp2p dial backoff remain in force; no extra worker, raw socket dialer, DHT record, Control State gossip, or unbounded attempt loop is introduced.

## Use

In the running TUI command mode (`:`):

```text
invite            # standard v1 link from currently confirmed entry points
invite v1         # same as above
invite v2         # signed Advanced Invite v2, copied to the system clipboard
connect <link>    # v1 is processed as before; v2 opens a review before import/dial
```

The v2 review shows the full Peer ID, fresh candidate count, family/transport diversity, sources, claim types, observed/mapped/Relay counts, and expiry. The user must accept with `Y` or Enter; `N` or Escape cancels. The full signed URI is redacted from the TUI command history. In the Startup Wizard, choose Peer Node, paste the v2 URI, review the signature and candidate summary, and confirm startup. The explicit CLI option accepts either URI version:

```sh
./pornaul -bootstrap-peer 'prnlconnect://invite/v2/…' -headless
```

`-bootstrap-peer` is a user-supplied explicit action and starts the existing bounded Recovery process after the node starts. `network.json`, full multiaddresses, and `prnlconnect://invite/v1/...` retain their prior behavior and format.

## Verification status

The canonical encoder/parser, signature and key binding, v1 compatibility, expiry, address scope, CLI configuration, TUI review, Wizard confirmation, Registry freshness persistence, and local candidate collector passed automated tests. On source commit `e9568b550723681a51a1dd1c1dded69c2f97f9af`, the following checks passed before WAN experiments:

- Focused Invite/config/TUI/node tests, the full `go test -p 1 -count=1 -timeout 600s ./...` suite, and targeted `go test -race -p 1` checks for Invite/config/TUI/node.
- `go vet -p 1 ./...`.
- Linux amd64 and Windows amd64 cross-builds with `CGO_ENABLED=0`, `-p 1`, `-buildvcs=false`, and `-trimpath`; the Windows binary imported only the OS-provided `kernel32.dll`.
- `git diff --check` passed on the final documentation diff after the WAN-results update.

The WAN binaries were separately built from this same source commit on each machine, with each machine's pre-existing Go/module caches. Build command: `GOMAXPROCS=1 GOMEMLIMIT=450MiB go build -p 1 -buildvcs=false -trimpath -o <task-owned-path> ./cmd/pornaul`; remote builds additionally set `GOPROXY=off`. Arch used `go1.27.3-X:nodwarf5`; VM and VPS2 used `go1.27.4`. Their differing Arch toolchain explains its distinct binary hash; the two remote binaries were byte-identical. No identity or profile data was embedded in a binary.

All three WAN runs used task-owned temporary XDG config roots and named profiles (`wan-a`, `wan-a2`, `wan-a3`, `wan-b`, `wan-c`); existing user profiles and identities were not used or modified. The temporary profiles, invitation files, wrapper scripts and test binaries were removed after the run. The real Arch Wayland clipboard was used for A's invitation; VM and VPS2 have no desktop clipboard, so temporary task-owned `wl-copy`/`wl-paste` adapters were used only to capture the TUI-generated links there. The receiving-node checks used the actual CLI `-bootstrap-peer` import path.

## WAN matrix and limits

The following results are observations from a small, controlled three-machine experiment. The public VPS2 acted as C. Arch (A) was behind its normal upstream NAT; VM (B) was behind the network that reported NAT-PMP mappings. No firewall or router setting was changed, and no port mapping was configured manually. Candidate IPs, full Peer IDs, and raw signed links are intentionally omitted here.

| Scenario | Result |
|---|---|
| Public entry invitation, C → A | **PASS for authenticated connection and Ping; PARTIAL for path attribution.** C's TUI generated a v2 invitation with two IPv4 candidates: AutoNAT v2 TCP (`confirmed-for-address`) and Identify QUIC (`observed-unverified`). A's clean `wan-a3` profile imported it through CLI `-bootstrap-peer`; logs showed C connected and Ping succeeded (about 177 ms), with Control State received. The active connection's exact candidate/transport was not captured independently, so this does not prove which candidate won. |
| Public entry invitation, C → B | **NOT TESTED.** |
| NAT-side issuer, B → A | **PASS for an authenticated direct QUIC path.** B's TUI-generated v2 link contained two fresh candidates: AutoNAT v2 IPv4/TCP (`confirmed-for-address`) and Identify IPv4/QUIC (`observed-unverified`). A's clean `wan-a2` profile imported it with CLI `-bootstrap-peer`. Peers Details showed `Direct · QUIC · IPv4`, one direct and zero relayed links, and the active `/udp/.../quic-v1` endpoint matched B's Identify candidate; Ping and Control State revision 6 succeeded (observed RTT about 275 ms). B showed IPv4 Public from AutoNAT v2. |
| Reverse direction, A → B | **PASS for an authenticated direct TCP path.** A generated a v2 link after connecting to C; it contained one IPv4/TCP Identify candidate marked `observed-unverified` (1,350-byte URI). B's clean `wan-b` profile imported it headlessly. B logged the authenticated A connection, Control State revision 4, and successful Ping (about 273 ms). On B, the active TCP socket's remote endpoint matched the candidate in A's invitation. |
| C stopped; A ↔ B with clean profiles | **NOT TESTED.** The experiment did not stop C while a controlled A–B session was active. |
| IPv6 A ↔ C and fallback | **NOT TESTED.** These invitations and successful paths used IPv4 candidates. |
| Existing Relay reservation candidate | **NOT TESTED.** No Relay candidate was included in the tested v2 links; the successful A–B path was Direct. |
| v1 versus v2 candidate/URI/path comparison | **NOT TESTED over WAN.** V1 compatibility is covered by automated tests; no WAN v1 control trial was run. |

### Build and resource record

All builds came from source commit `e9568b550723681a51a1dd1c1dded69c2f97f9af` with the same `go.mod`/`go.sum` and native Linux amd64 target. No dependency was downloaded during the remote builds (`GOPROXY=off`).

| Machine | Go toolchain | Binary size | SHA-256 |
|---|---:|---:|---|
| Arch | `go1.27.3-X:nodwarf5` | 40,325,866 bytes | `42a9a236cc62025db621c0b1845793daa333f636d8322b5d524fa6deab5f22fc` |
| Pornaul VM | `go1.27.4` | 39,502,817 bytes | `1e7664a6fe2c6ebf054445fa8ed80df93ed28f4e9a80144d33c80ab3b5b56e86` |
| VPS2 | `go1.27.4` | 39,502,817 bytes | `1e7664a6fe2c6ebf054445fa8ed80df93ed28f4e9a80144d33c80ab3b5b56e86` |

Build preflight found at least 31 GiB free on Arch, 117 GiB on the VM, and 8.1 GiB on VPS2; the remote build on VPS2 used `GOMAXPROCS=1`, `GOMEMLIMIT=450MiB`, and `-p 1`. No extra Go cache was created. All task-owned app processes were stopped and all task-owned build/test artifacts and temporary profiles were removed. The persistent Go caches and unrelated application processes were left untouched.

The VM application's log reported active finite NAT-PMP TCP and UDP mappings. The successful direct QUIC endpoint corresponded to the address advertised by Identify in B's invitation; no router-side trace was collected, so the exact gateway behavior is not independently proven. C reached AutoNAT v2 `Public` during the run. No result here establishes general reachability for other routers or NAT/CGNAT types.

The network uses the existing shared `pornaul-main` DHT. As expected, participating profiles learned historical test peers, and the UI showed background Recovery/coordination failures for some of those peers. No directed manual test was issued to an uncontrolled peer. The noise limited the clean observation window; no isolation network, allowlist, or new network ID was introduced.

The fixed `pornaul-main` network is unchanged. This run did not evaluate automatic STUN/Relay activation, WAN DCUtR, IPv6 paths, PCP, NAT behavior profiling, cold join after stopping C, or a v1-versus-v2 WAN comparison. The intermittent DCUtR integration-test instability remains an open release blocker. An invitation still needs an out-of-band delivery mechanism and cannot make an unreachable path reachable. These results prove only the specific tested paths and are not general NAT/CGNAT evidence.

## Interactive Invite/Answer readiness

Reusable foundations are the signed envelope, persistent libp2p identity binding, candidate schema/provenance/freshness, strict public address policy, candidate collector, TUI review, and insertion into the existing Registry/Peerstore/Recovery path. Bidirectional candidate exchange is not yet implemented. The existing Connection Coordination can be reused only after a pairwise session layer authorizes and correlates its bounded checks; it is not itself an Invite/Answer exchange. A future design still needs local session state, approval/cancel/expiry transitions, target binding, replay protection, and candidate receipt-age handling. The shared QUIC socket ID/generation is issuer-local and cannot be compared to the other node's socket. Do not interpret an envelope's session ID as a secret or one-time token.
