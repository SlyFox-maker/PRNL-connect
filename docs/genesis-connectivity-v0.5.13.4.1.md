# v0.5.13.4.1 — Genesis Connectivity & External STUN Fallback

Status: research candidate. Limited WAN acceptance passed on the named test paths. Do not generalize these results to NAT/CGNAT or treat a STUN response alone as proof of reachability.

## Goal and boundary

Genesis Connectivity addresses the case where two new PRNL profiles have no saved Registry, observations, connected peers, public entry point, or Relay. External STUN is an optional last-resort way to learn the endpoint observed by a STUN server. It is not a signaling service, Relay, reachability proof, or guarantee that another peer can dial the endpoint.

The policy is **PRNL first, external fallback last, then return to PRNL mechanisms after an authenticated connection**. There is no required external service.

## Candidate source order

The existing Advanced Invite v2 collector now evaluates sources in this order:

1. Public literal listeners (still `observed-unverified`) and fresh per-address AutoNAT v2 results.
2. Current finite port mappings, fresh Identify observations, Distributed PRNL STUN observations, and confirmed Relay reservations.
3. Fresh observations requested from a small deterministic set of already-connected Direct peers over the authenticated Control Protocol.
4. External STUN, only if the eligible internal candidate set remains empty and the profile has explicitly enabled Auto fallback.

Loopback, private, link-local, wildcard, historical, expired, wrong-generation, wrong-socket, and unsupported-transport addresses do not become public invite candidates. A nonempty address list is not automatically considered sufficient; each candidate still passes the existing transport, scope, freshness, socket, and Invite validation.

When an invite is created, the network core emits `invite-candidates-selected` with the actual signed source values. Peer-assisted requests, responses, failures, Identify observations, Distributed STUN observations, and external results have separate events. Candidate collection does not turn any observation into confirmed reachability.

## External STUN implementation

The implementation reuses the existing Pion STUN service and calls its bounded `Probe` method on the same shared UDP packet socket used by libp2p QUIC. It does not open a second UDP socket or reader. The request contains only the standard Binding Request and transaction ID; there is no PRNL software attribute, Peer ID, identity material, Control State, Registry data, invite data, credentials, or user traffic.

The existing Pion service matches the response transaction and checks that the response came from the selected provider endpoint before decoding XOR-MAPPED-ADDRESS. The candidate collector then checks the mapped address, family, public-address policy, current network generation, current shared socket generation, and freshness. An accepted observation remains local, expires after two minutes, is marked `observed · unverified`, and is only shared if the user creates an invite containing that candidate. It is not copied into Peer Registry, DHT, Control State, or State Propagation.

The manager has one in-flight operation, a maximum of eight UDP probes per pass, a bounded overall timeout, a per-provider timeout, a global retry cooldown, per-provider cooldown after failure, network-change cancellation/invalidation, and cancellation on a newly authenticated libp2p connection. It probes providers sequentially and stops probing a local address family once it has a fresh mapped endpoint for that family. It does not run a heartbeat or a background retry worker. After a connection, invitation collection tries Identify and peer-assisted observations first; sufficient PRNL candidates suppress further external requests.

IPv4 and IPv6 are evaluated on the corresponding shared QUIC sockets independently. If no compatible shared UDP socket exists, external STUN is unavailable; it does not create a substitute socket.

## Provider policy and evidence

Modes:

- `disabled`: no external STUN requests. This is the default for new and legacy profiles.
- `auto`: explicitly opted-in fallback when invite collection has no eligible internal candidates.
- `manual`: no automatic fallback; a user can request one bounded probe with `stun external`.

Cloudflare is one of the reviewed automatic providers; the current catalog also has Google, STUNProtocol, and three XCALLY regional endpoints. A request normally follows the configured catalog policy. For a task that authorizes only one provider, `-external-stun-only-provider host:port` restricts eligible requests to that catalogued or configured endpoint for the current run; the empty default preserves catalog behavior and the restriction is not persisted. Cloudflare documents `stun.cloudflare.com:3478/udp`; its Realtime FAQ describes STUN as free and unlimited, but PRNL still rate-limits requests and makes no availability/SLA assumption. See [Cloudflare Realtime TURN/STUN documentation](https://developers.cloudflare.com/realtime/turn/) and its [FAQ](https://developers.cloudflare.com/realtime/turn/faq/).

Google's WebRTC getting-started guide shows `stun.l.google.com:19302` as an example ICE server, but that source does not establish a general-purpose service commitment or SLA. It remains part of the reviewed automatic catalog; use `-external-stun-only-provider` when a task must limit requests to one approved endpoint. See [WebRTC: Getting started with peer connections](https://webrtc.org/getting-started/peer-connections).

Yandex's official Yandex 360 network page lists `stun.rtc.yandex.net` but identifies that host with HTTPS 443 in its per-host table; its generic UDP 3478 list does not establish that this specific STUN host accepts UDP Binding on 3478. A prior single minimal UDP probe from the Arch research host timed out. It is not a built-in provider. Russian custom endpoints require the separate `Allow Russian` permission and a `ru@host:port` tag, run after permitted international providers. `Deny Russian` is a hard override. See [Yandex 360 network settings](https://yandex.ru/support/yandex-360/business/admin/en/network-settings).

One earlier minimal local probe per candidate endpoint observed valid responses from Cloudflare and Google, while the Yandex UDP attempt timed out. Those host-local results describe only that network and time; they do not validate terms, future availability, or usefulness for another receiver's NAT. No public providers are used by automated tests.

## Configuration and commands

CLI options:

```text
-external-stun-mode disabled|auto|manual
-external-stun-provider host:port       # repeatable, maximum 8
-external-stun-only-provider host:port  # optional per-run restriction to one endpoint
-external-stun-provider ru@host:port     # classified Russian provider; separately gated
-external-stun-allow-russian
-external-stun-deny-russian             # always wins over allow
```

Examples:

```sh
# Explicitly enable last-resort automatic fallback for this profile.
./pornaul -profile genesis-a -external-stun-mode auto

# Manual-only profile; then use `stun external` from the TUI command prompt.
./pornaul -profile genesis-a -external-stun-mode manual

# Explicitly add a documented/example endpoint for evaluation; it is tried after Cloudflare.
./pornaul -profile genesis-a -external-stun-mode auto -external-stun-provider stun.l.google.com:19302

# Russian endpoints need both an explicit tagged endpoint and the separate opt-in.
./pornaul -profile research -external-stun-mode auto -external-stun-provider ru@provider.example:3478 -external-stun-allow-russian

# Hard prohibition, even if the profile also has Allow Russian enabled.
./pornaul -profile research -external-stun-deny-russian
```

The TUI Settings tab displays the mode and configured providers; Enter cycles `Disabled → Auto → Manual`, toggles Russian permission, or applies the hard deny. `stun external` performs a user-requested one-shot operation in Auto or Manual mode. The headless command loop supports `stun external`, `invite v2`, and `invite interactive`. The initial default remains Disabled, including for profiles created before this stage.

The STUN provider necessarily sees the source IP address, source UDP port, request time, and standard STUN fields. Auto mode is explicit consent to that limited disclosure. No periodic external heartbeat is sent. Denying Russian providers does not disable the international fallback policy.

## Invite and compatibility notes

The Advanced Invite v2 JSON object shape and signing method are unchanged. The signed `source` enum now additionally accepts `peer-assisted` and `external-stun`, both with `observed-unverified`. Peer-assisted candidates no longer masquerade as Identify candidates. Candidate source remains a signed claim and not proof of availability. Older v2 implementations that reject unknown source values can reject invites containing these newer candidate types; old candidate values and existing invite payloads remain unchanged.

Interactive Invite / Accept uses the same current local candidate collector. TUI invite creation, acceptance, and manual external requests run asynchronously with contexts so the dashboard remains responsive. Headless operations use the existing core API. No new worker, DHT namespace, Control Protocol message, dependency, or Data Plane component is added.

## Local verification

Automated tests use a local fake STUN responder on loopback and the libp2p shared QUIC socket. They verify a minimal Binding exchange, mapped-address validation, endpoint freshness/socket metadata, provider order, Russian hard-deny, and stopping after a usable result. Configured test providers are never sent external traffic.

On code revision `cbc29a40c7ddf8db6bbb04acfabce3aa7275ee6c` (`v0.5.13.4.1`), the following checks passed using the persistent Go caches and `-p 1`:

```sh
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -timeout 600s ./...
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -race -run 'TestExternalSTUN|TestAdvancedInviteCollectorUsesFreshIdentifyEvidenceAndInvalidatesOldGeneration|TestProbeRejectsWrongTransactionIDAndWrongResponseSource' ./internal/node ./internal/stunservice
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -race ./internal/config ./internal/tui
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -race -run TestHeadlessInteractiveCommandsUseSignedWorkflow ./cmd/pornaul
GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./...
mkdir -p .build-check-v051341
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=450MiB go build -p 1 -buildvcs=false -trimpath -o .build-check-v051341/pornaul-linux-amd64 ./cmd/pornaul
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=450MiB go build -p 1 -buildvcs=false -trimpath -o .build-check-v051341/pornaul-windows-amd64.exe ./cmd/pornaul
rm -rf .build-check-v051341
```

Linux amd64 and Windows amd64 static builds were inspected as ELF64 and PE32+ respectively; task-owned build artifacts were removed afterward. The Arch binary used the already-installed `go1.27.3-X:nodwarf5` toolchain and had SHA-256 `a516aad2efcc7187e264d401f397b003832964147393cb1a61e892057f195e9c`. The VM/VPS2 source builds used Go 1.27.4, the exact same source and dependency manifest hashes, and produced matching Linux amd64 SHA-256 `bb58c291d97de5056a0950ee5c9fe2f8900ff452062b4739cedf82e0806f6645`. No public provider is contacted by the automated suite.

These automated checks do not demonstrate gateway mapping behavior, inbound reachability, direct QUIC, DCUtR, or Genesis connectivity across WAN; those are reported separately below.

## WAN test matrix

| Scenario | Status | Result |
|---|---|---|
| A — fresh profiles, external STUN disabled, VPS2 off | **PASS, with finite NAT-PMP mapping** | Both profiles began without saved Registry/observations and no connected PRNL peer. The VM obtained a public-looking finite NAT-PMP mapping; Arch's UPnP mapping was private and did not qualify. External STUN request count stayed zero. A signed Advanced Invite with `port-mapping` candidates connected the nodes directly; Ping succeeded in both directions at about 259–268 ms. This is not a no-mapping NAT test. |
| B — fresh profiles, Auto fallback, VPS2 off | **PASS for this pair and route** | Arch had no eligible own listener/mapping candidate. It made two bounded Cloudflare Binding requests over its existing shared QUIC sockets (one IPv4, one IPv6), received `observed-unverified` endpoints, and emitted an invite whose signed candidate sources were `external-stun`. The clean VM profile started from that invite and authenticated directly to Arch; Control Protocol state arrived and Ping succeeded. The VM's own finite public NAT-PMP mapping already supplied a candidate, so it correctly made zero external STUN requests. No Relay reservation or circuit was used. |
| C — return to PRNL observations | **PASS on the tested paths** | The first post-connection invite selected `identify` and caused no new external request. After that Identify evidence expired, the next invite issued an authenticated `peer-assisted` request and response to the Direct peer and signed one `peer-assisted` candidate. No external request was started; Arch remained at two total requests, and VM remained at zero. A new VPS2 profile with External STUN disabled joined from that invite, authenticated to Arch, learned the VM through the network, and successfully Pinged both peers. VPS2 acted only as a new peer, not a coordinator or bootstrap service. |
| D — provider unavailable | **Local fake only** | Bounded timeout, cancellation, provider policy, and no-loop behavior are covered by controlled tests. No deliberate public provider outage was induced. |
| E — restart recovery with VPS2 off | **PASS, one short restart** | The VM test profile was stopped and restarted without `-bootstrap-peer`. The Peer ID was unchanged, its UDP listener port remained the same, and the local Recovery worker reconnected to the still-running Arch peer from saved state; Ping then succeeded. Its TCP listener was assigned a different ephemeral port. No external STUN request was made during recovery. This is one short restart, not a long-term recovery claim. |
| F — provider availability | **Limited evidence** | Earlier single local checks returned valid responses from Cloudflare and Google; Yandex UDP timed out. In Scenario B, Cloudflare returned valid IPv4 and IPv6 mapped endpoints from Arch. The VM made no external request because its mapping candidate was sufficient. This does not establish provider SLA or future availability. |

### Scenario B execution record

The source was `cbc29a40c7ddf8db6bbb04acfabce3aa7275ee6c` (`v0.5.13.4.1`); Arch ran the existing local static binary and the VM built the same source archive offline with its existing Go/module caches. The remote module manifests matched the local hashes and the two remote builds had identical SHA-256. The VM used Go 1.27.4; Arch used its already-installed Go 1.27.3 toolchain. No build was repeated during the network experiment. VPS2 was off for the primary A↔B Genesis and Recovery tests; it was started later only as the clean third receiver in Scenario C, with External STUN disabled and no coordinator/bootstrap role.

Both Scenario B profiles used new task-owned config roots and new profile names. The initial VM state had zero connections, zero observations, zero Recovery candidates, and no saved Registry. Arch likewise had no saved peers or Registry. Ordinary public DHT discovery later surfaced older test-profile peers; they produced separate short-lived connections and failed Recovery/coordination attempts. The target A↔B connection was attributable to the signed invite generated by A before the receiver started: its selected source list was `external-stun`, the receiver's startup dial reached A's Peer ID, and no Relay path/reservation was present. The unrelated discovered peers were not used as the target path. This test did not isolate the normal DHT from those historical participants.

Arch's UPnP mapping pointed to a private upstream address, so it did not produce an eligible invitation candidate. The Auto fallback contacted only the built-in Cloudflare provider, using the existing shared QUIC UDP socket for each available address family. The status snapshot recorded two requests/two observations and marked both `observed-unverified`, with the socket and network generation attached. The invitation used two external-STUN candidates. The VM had no selected IPv6 route, so IPv6 transport was not part of the demonstrated connection; the app did not log the exact winning remote multiaddress, so the precise successful address-family/remote endpoint is not independently evidenced. The successful path is classified Direct because it was dialed from the signed candidate, both nodes reported one active peer connection, and no Relay reservation/circuit was available. No claim is made about other NAT types.

The first automatic Ping after connection was about 262 ms; manual libp2p Ping succeeded in both directions at about 259–300 ms. Arch reported a global `public` state from AutoNAT v1 after the connection, while address-family detail remained unknown. The VM later reported IPv4 `public` via AutoNAT v2. These are libp2p observations from this run; they do not establish general AutoNAT behavior or validate the external candidate by themselves.

After connection, the second Arch invite selected `identify` and caused no additional external request. Once that observation aged past the candidate lifetime, a later invite produced separate `peer-assisted-request` and `peer-assisted-response` events for the connected Direct peer and selected `peer-assisted`. The signed invite was passed to a new VPS2 profile with External STUN disabled. It connected to Arch, received Control Protocol state, then learned and connected to the VM; Ping succeeded to both. The three-node expansion therefore did not use external STUN, an operating PRNL coordinator, or a Relay. The external cache had expired; Arch still reported only the original two requests, VM zero, and the new profile zero.

On the one VM restart, Recovery began with saved candidates, restored the same identity, retained its UDP port and reached Arch without the original invitation or an external STUN query. The TCP listener's OS-assigned port changed. This is evidence for a single profile recovery cycle only.

### Experiment notes

- **A — no external fallback:** Hypothesis: existing finite port mapping or another native candidate might be enough for two clean profiles. Conditions: isolated Arch/VM profile roots, STUN Disabled, VPS2 off, no saved peers at startup. Observation: VM obtained a finite public NAT-PMP mapping; Arch's UPnP mapping was private. The VM invite's signed sources were `port-mapping`; direct connection and Ping succeeded. **Result/cause:** this pair could create a network without external STUN because the VM mapping supplied an inbound path. It did not test two peers with unusable mappings.
- **B — external fallback:** Hypothesis: a minimal STUN observation on the existing QUIC socket can provide an invite candidate that a clean receiver can dial. Conditions: new isolated profiles, Auto on both, VPS2 off, no saved Registry. Observation: Arch had no eligible internal candidate and used Cloudflare once per available socket family; the invite selected `external-stun`. VM dialed the invite directly and authenticated. **Result/cause:** connection succeeded for this network pair; the observed endpoint was dialable from the VM at that time. The exact winning multiaddress was not exposed in headless logs, so the successful family/address is not independently captured. The VM did not need STUN because its NAT-PMP mapping already provided a candidate.
- **C — internal-source continuation:** Hypothesis: after the first connection, a direct peer can refresh endpoint evidence for a new participant without further public STUN. Conditions: A↔B remained Direct; no coordinator; external cache expired; then a fresh, isolated VPS2 profile with STUN Disabled received the invite. Observation: first invite source was `identify`; after expiry, the authenticated peer-assisted request/response was logged and the signed source became `peer-assisted`. VPS2 connected to Arch, then discovered the VM, with successful Ping to both. **Result/cause:** peer-assisted evidence was usable for this tested third peer and no external request was needed. This does not establish reachability for a different receiver/NAT mapping.
- **E — restart recovery:** Hypothesis: the VM's saved registry can restore a peer without its original invitation or public STUN. Conditions: one clean-profile VM restart while Arch remained online, same profile and identity, no `-bootstrap-peer`. Observation: same Peer ID and UDP port; Recovery connected to Arch and Ping passed; STUN request count remained zero. **Result/cause:** one recovery cycle succeeded from saved state. TCP selected a different ephemeral port; long-duration recovery remains untested.

WAN acceptance must identify both profiles' Peer IDs, which invitation path was used, the actual connection type/remote endpoint, Control Protocol state, Ping, source events, and the number of external requests. The experiment identified the intended peers and invitation source, but the headless runtime did not expose the exact winning remote multiaddress; this is recorded as an observability limitation. If an old or third PRNL participant supplied the working path and that origin cannot be ruled out, mark the scenario INCONCLUSIVE. STUN response alone is never a Genesis pass.

## Open questions and limitations

- Two peers behind endpoint-dependent/symmetric NAT may still be unable to connect using mapped endpoints alone; STUN does not coordinate signaling or relay user traffic.
- A STUN mapping can be receiver-specific and may not be usable by the other peer.
- Cloudflare availability and Google/Yandex endpoint policies may change; no provider is a required dependency.
- The generic Yandex UDP 3478 permission list does not settle the exact per-host STUN transport.
- Older invite implementations may reject the new `peer-assisted` and `external-stun` source enum values.
- WAN DCUtR, automatic Distributed STUN, automatic Relay, IPv6 ingress, broad NAT/CGNAT coverage, long-term recovery, PCP, NAT behavior profiling, and interactive connectivity effectiveness remain open. The known DCUtR instability remains a release blocker.
- No firewall, router, UPnP, NAT-PMP, PCP, or system route changes are performed by this feature.
