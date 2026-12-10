# NAT.5 — HTTPS/WSS Relay

**Status:** IMPLEMENTED / PARTIALLY VALIDATED. The work is on `feature/nat-5-https-wss-relay`, based on main checkpoint `3cec88b816ea2c46872331691fb4a6d5dada7128`. It is not merged or published. NAT.6 has not started.

The original NAT.5 record below describes its initial WebPKI-only checkpoint. The current autonomous identity model and validation in **NAT.5.1** supersede earlier statements requiring manual certificates or a public hostname.

## Scope and implementation

NAT.5 adds optional TLS/WSS listening to the existing libp2p Host, allowing that Host's existing Circuit Relay v2 service and Coordination v2 endpoint to be reached over outbound WSS. It does not add a custom HTTPS relay, a second Host, a separate Recovery worker, a new dependency, or a new relay wire protocol. Existing TCP, QUIC, WebTransport, WebRTC, Relay v2, and Recovery paths remain available.

When the operator configures a secure WebSocket listener, startup requires a certificate and private-key path. The leaf certificate must be in its validity period and cover every configured SNI name. Certificate and key file sizes are bounded; POSIX private-key files with group/world access are rejected. The listener uses TLS 1.2 or newer. Clients use libp2p's normal WebSocket TLS validation against system trust roots, then the normal libp2p handshake authenticates the expected Peer ID. Tests reject a mismatched SNI and Peer ID. There is no insecure TLS switch, client certificate bypass, automatic ACME client, or custom CA trust flag. The certificate is loaded at startup; renewal requires a Core restart. Ordinary Invite users do not enter relay URLs, ports, or certificates. The relay operator remains responsible for certificate provisioning and service operation.

When WSS is enabled, the Host uses the pinned go-libp2p v0.50.0 WebSocket constructor with server TLS and explicitly registers the pinned TCP, QUIC, WebTransport, and WebRTC constructors as well. Targeted tests authenticate and Ping over WSS, TCP, and QUIC from a WSS-enabled Host. WSS circuit addresses classify as Relay v2; a direct WSS address is not mislabeled as a target Invite TCP candidate.

The initial Invite v4 integration run was inconclusive: the WSS coordinator transport authenticated, but the signed v4 entry did not contain any usable coordinator candidate. Source review identified the cause: coordinator collection, dialing, and v4 coordinator-entry validation admitted QUIC and Relay only. The v3 candidate validator was correctly narrower, but v4 coordinator entries reused it. The correction permits WSS only in the signed v4 coordinator-underlay state, bound to the coordinator Peer ID, public literal endpoint, current network generation, and existing listener provenance. Invite v3 and v4 target candidate validation are unchanged. This finding and its invariant are recorded as [`PRNL-REG-NAT5-WSS-COORD-001`](../REGRESSION_KNOWLEDGE_BASE.md).

No new discovery protocol was added. WSS coordinator endpoints are carried by the existing signed Invite v4 coordinator-entry flow. Existing authenticated Relay-role peers continue to be offered through the existing Registry/AutoRelay path; libp2p still verifies the Relay protocol and reservation. If no bootstrap, coordinator, DHT result, or authenticated peer supplies a WSS endpoint, an unknown WSS Relay cannot be discovered. A WSS coordinator underlay does not prove or complete the target session: target authentication and session proof remain required, and target connections remain Relay v2 paths.

## Security and operations

- TLS certificate-chain and hostname validation remain enabled; no `InsecureSkipVerify` path was added.
- TLS certificate validation and libp2p Peer ID authentication are separate checks; both must pass.
- Signed Invite v4 coordinator authorization, consent, freshness, candidate provenance, deadlines, attempt budgets, and Relay resource caps remain in force.
- At the initial NAT.5 checkpoint WSS was opt-in and required operator certificate paths. NAT.5.1 now includes secure WSS in the standard listener defaults and removes the manual-certificate requirement for Peer-ID-bound identity mode.
- Certificate/key file paths may be saved with the named profile; key material is never read into or written by profile persistence.
- POSIX key permissions are checked. Windows builds are covered, but Windows ACL enforcement and physical Windows runtime were not validated.
- The existing Relay v2 caps and admission behavior apply. WSS adds no independent admission or queue system.
- The TLS certificate must be trusted by client system roots. Lab-only ephemeral trust was injected solely into isolated task-owned Core processes; it is not a production option.
- Certificate rotation requires restart. Automated provisioning/reload, generic HTTPS CONNECT/proxy support, and public relay-pool operations are outside this stage.

## Isolated laboratory evidence

The existing rootless Linux NAT lab was extended minimally with an ephemeral CA-backed WSS coordinator, selective TCP/UDP direct-peer guards, TCP service handshake counters, and sanitized packet evidence. The coordinator was a task-owned PRNL Core/Host. No host network namespace or external network was used. The Linux nftables/conntrack NAT mapping/filtering remains **APPROXIMATED**.

The first same-seed run exposed `v4_coordinator_entry_missing`. After the production correction, the relevant scenario was rerun:

```sh
python3 -B -m lab.cli run \
  --topology nat-nat --coordinator-relay --wss-relay --capture-packets \
  --invite-protocol v4 --connect-timeout 45 \
  --binary lab/artifacts/pornaul-lab \
  --commit 3cec88b816ea2c46872331691fb4a6d5dada7128 \
  --source-state working-tree --seed 20261210 \
  --results /var/tmp/prnl-nat5-wss-v4-after.jsonl
```

The lab binary SHA-256 was `104e34a734465dfb20cd3fe89e5cb14a44e323cb04e96f9e2e515ad52d021d7d`, with `vcs.revision=3cec88b816ea2c46872331691fb4a6d5dada7128` and `vcs.modified=true`; the source-state field explicitly records working-tree changes. Both Invite v4 orientations passed. The evidence records authenticated WSS connections to the coordinator from both NAT peers; packet summaries show a WSS TCP handshake on both NATs. Peer-to-peer TCP and UDP canaries were dropped in both directions, and the direct peer guards recorded runtime drops. Both participants then authenticated the expected target, completed session proof, synchronized Control, passed bidirectional Ping and Chat, and retained the target Relay v2 path. The target path was reported as **Relayed / WSS underlay**, never Direct. No TCP DCUtR Direct upgrade was observed or claimed. Temporary profiles/processes were cleaned; raw packet/address/identity data was not retained.

A matched same-seed NAT↔NAT v4 run with WSS disabled passed both Invite orientations over the existing non-WSS Relay path. Target authentication, session proof, Control, bidirectional Ping/Chat, and Relay preservation after failed DCUtR passed. The target transport was reported as TCP/Relay, not WSS. This demonstrates the existing fallback remains usable in that fixture; it does not measure a performance difference.

The full lab Python unit suite passed: `python3 -B -m unittest lab.test_lab` — 55 tests. The earlier inconclusive run is retained as regression evidence; it is not counted as a network failure.

## Go and platform validation

All checks ran sequentially with persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=640MiB`, `GOPROXY=off`, and task-owned disk-backed temporary paths.

- Focused Invite/Node/config WSS and coordinator tests: PASS.
- Focused WSS/Relay tests after adding actual retained-transport dials: `go test -p 1 ./internal/node -run 'TestWSS|TestRelayCandidateSourceUsesAuthenticatedRoles' -count=1` — PASS.
- Targeted Race Detector for WSS Host, v4 coordinator validator, and Relay candidate source — PASS.
- Full Go suite: `go test -p 1 ./... -count=1` — PASS. `internal/node` completed in 310.887 seconds; all other packages passed.
- Full vet: `go vet -p 1 ./...` — PASS (exit status 0).
- Linux amd64 standard build — PASS; binary SHA-256 `36fbfe080a16b0e70cd73310de83be3711854129ceb577ac7e583d084b1e0af7`.
- Windows amd64 standard cross-build (`CGO_ENABLED=0`) — PASS; binary SHA-256 `0cc56609c434c28eaec30ca0fcfa808bf8168429e15d018a7709f65219c6f449`.
- Both standard build metadata reports `vcs.revision=3cec88b816ea2c46872331691fb4a6d5dada7128`, `vcs.modified=true`. They were built from this reviewed dirty feature worktree, not from an immutable final commit.
- Physical Windows runtime: **NOT RUN**.

## WAN status and limits

Public WAN WSS validation is **NOT RUN**. No authorized public WSS Relay hostname, publicly trusted certificate fixture, or separately reachable WSS endpoint was supplied for this stage. No WAN, SSH, external STUN, or external probe was run. The public-certificate path, actual managed-network egress behavior, Windows native TLS/socket behavior, and field relay capacity remain unverified.

The lab proves the current Core can reach its task-owned v4 coordinator over authenticated WSS and carry target traffic through existing Relay v2 with direct peer TCP/UDP blocked in this approximate isolated NAT model. It does not prove arbitrary networks permit WSS, that a public WSS Relay is globally discoverable, that every two-NAT topology succeeds, or that WSS is faster than the existing transports. Ordinary peers still require an existing discovery path that supplies a current coordinator/Relay candidate.

## Graphify and completion

Graphify was unavailable at task start because the managed graph output was absent. The scoped project builder was used for the final update after source and documentation changes. Final Graphify check/build/freshness results are recorded in the completion summary. NAT.5 remains **IMPLEMENTED / PARTIALLY VALIDATED** until separately authorized public WAN WSS validation and integration review. Merge and NAT.6 are not included in this checkpoint.

## NAT.5.1 — Autonomous Peer Identity-bound WSS

**Status:** IMPLEMENTED / PARTIALLY VALIDATED in the current feature worktree. This section supersedes the initial NAT.5 certificate-provisioning description above. No new Go dependency, custom crypto primitive, parallel Host, new discovery protocol, or Invite wire-schema change was introduced.

### Design

For secure WebSocket listeners without an operator certificate, PRNL now creates an ephemeral ECDSA TLS key and certificate in memory. The pinned go-libp2p TLS identity-extension API signs the ephemeral public key with the node's persistent libp2p identity. The advertised SNI is a synthetic DNS-independent label derived from the canonical Peer ID; it uses the reserved `.p2p.invalid` suffix and is not resolved through DNS. A client verifies the extension signature, certificate validity, hostname/SNI binding, and exact expected Peer ID before the unchanged libp2p secure-connection handshake independently authenticates that Peer ID. For a circuit address, the TLS identity is checked against the first-hop Relay Peer ID; target authentication remains the inner libp2p connection's responsibility.

Secure WSS listener addresses without manual cert/key flags use this identity mode. The standard listener defaults now include WSS on the same OS-assigned TCP ports as TCP. Supplying both existing certificate flags retains an optional WebPKI mode with system-root, hostname, and validity verification; the synthetic identity namespace is rejected in that mode. There is no system trust-store change, unverified fallback, TOFU, or downgrade. Mixed secure/plain WebSocket listeners are rejected.

The certificate manager rotates the ephemeral key and certificate lazily on the next TLS handshake after its bounded renewal age, without restarting Core. Certificates have a bounded validity interval and fail closed outside it. A new TLS ticket key is installed on rotation. TLS resumption uses a bounded 32-entry client cache scoped by server name, and every full or resumed handshake still runs the strict verifier; old tickets stop resuming after rotation. Go's TLS early-data flag applies to QUIC, not TCP TLS; WSS over TCP has no 0-RTT application data to replay. Tests confirm same-peer session resumption, reject reuse across peer names, re-run peer verification after resumption, and reject old tickets after rotation. The same WSS transport registration retains TCP, QUIC, WebTransport, and WebRTC.

This authenticates a WSS endpoint when reached; it does not create an endpoint, route, DNS record, public reachability, or Relay discovery. Existing Invite v4 coordinator entries, authenticated discovery/Registry, Relay v2, Coordination and Recovery supply candidates and lifecycle. Invite v3 semantics and target candidate validation are unchanged. WSS underlay does not change target classification from Relay to Direct.

### Targeted checks and isolated lab

Targeted tests cover automatic operation without DNS/CA, exact expected Peer ID, wrong Peer ID/SNI, tampered or incorrectly bound certificates, optional WebPKI hostname/trust, concurrent dials to different peers, TLS session resumption and cross-peer ticket separation, ticket invalidation on rotation, bounded clock skew/fail-closed expiry, Relay first-hop identity, shared TCP/WSS listener port, and retention of TCP/QUIC connectivity.

The isolated current↔current NAT↔NAT Invite v4 run passed both orientations using autonomous WSS. Both participants authenticated the target, completed session proof, and passed Control, bidirectional Ping and Chat; the target path remained Relay v2 over the WSS underlay. Direct TCP/UDP canaries remained blocked, packet evidence showed WSS TCP handshakes on both NATs, and cleanup passed. Post-fix connection times were 16.308 s and 16.331 s in this one fixture run; these are observations, not a performance estimate. The Linux NAT model remains **APPROXIMATED**. The first retry was inconclusive before network attempts because the harness derived SNI from Peer ID differently than Go; the harness was corrected and the successful run used the same peer identity.

Targeted local commands:

```sh
GOTMPDIR=/var/tmp/prnl-nat51-go-tmp GOMAXPROCS=1 GOMEMLIMIT=768MiB \
  go test -p 1 ./internal/node ./internal/config \
  -run 'TestWSS|TestAutomaticWSS|TestParseWSS|TestBootstrapEntryHint' -count=1
GOTMPDIR=/var/tmp/prnl-nat51-go-tmp GOMAXPROCS=1 GOMEMLIMIT=768MiB \
  go test -race -p 1 ./internal/node -run 'TestAutomaticWSS' -count=1
python3 -B -m unittest lab.test_lab
```

The targeted Go and Python checks passed; the Python laboratory suite contains 57 tests. Paired Invite v4 lab outcomes and observed timings are recorded above. Both paths were authenticated WSS underlays with the target classified Relayed, and direct upgrade was not confirmed. No Direct-connectivity claim is made.

The final lab used `--topology nat-nat --coordinator-relay --wss-relay --capture-packets --invite-protocol v4 --seed 20261210`, with the laboratory binary built from the working tree based at `e1fee42713d4734ac133eb9a4a774ada748e205e`. Binary SHA-256: `f7031ce4093ae363cba920040cf9b162132cbbd7b96fd11bf3fdd2aa1e9c67b8`. The result recorded two PASS orientations and cleanup, WSS TCP handshakes from both NAT sides, and blocked direct TCP/UDP canaries. The NAT topology remains approximate.

Final local major-checkpoint validation on the current source tree:

| Check | Result |
|---|---|
| `go test -p 1 ./... -count=1` | PASS after the shared-listener fix; all Go packages, including `internal/node` (311.984 s) |
| `go vet -p 1 ./...` | PASS after the shared-listener fix |
| `go test -race -p 1 ./internal/node -run 'TestAutomaticWSS' -count=1` | PASS after the shared-listener fix |
| `go test -p 1 ./internal/node -run 'TestWSS|TestAutomaticWSS' -count=1` | PASS |
| `go test -p 1 ./internal/node -run 'TestAutomaticWSSSharesTCPListenerPort|TestAutomaticWSSPeerIdentityTLSWithoutDNSOrCA' -count=1` | PASS after the shared-listener fix |
| `python3 -B -m unittest lab.test_lab` | PASS; 57 tests |
| Linux amd64 standard build, `CGO_ENABLED=0` | PASS; SHA-256 `a9d1ad3d65fed346d9cc4359de3edcb8af8f4420b8693a1edaad413155d3f793` |
| Windows amd64 standard cross-build, `CGO_ENABLED=0` | PASS; SHA-256 `69584d01f0e26e90210e0d6f2ed82ba0154f56b8b788292b4a2c5ab44f90b79d` |

The local and cross-build binaries report `vcs.revision=e1fee42713d4734ac133eb9a4a774ada748e` and `vcs.modified=true`; they include the tested working tree and are temporary validation outputs, not committed or published artifacts. The lab binary was rebuilt after the shared-listener fix. An initial full-suite run found stale expectations for the WSS default addresses, and a later run found the option count assertion after enabling TCP sharing; both were updated. The final full suite and other listed checks pass.

### Remaining gates

- WAN validation is **NOT RUN** for this implementation checkpoint. These source changes have not been authorized for publication to the feature branch, so the Git-native remote build workflow cannot build this exact tree on Pornaul. The earlier `e1fee427...` remote build would test the old implementation and is not evidence for NAT.5.1.
- A shared TCP/WSS listener omission was reproduced and fixed as `PRNL-REG-NAT5-WSS-LISTENER-001`. Its targeted production-path regression and post-fix isolated WSS Relay run pass.
- Physical Windows runtime is **NOT RUN**. Windows native networking, clock behavior and ACL-specific operation remain unverified.
- Autonomous trust does not solve reachability. Without an existing reachable entry point/Relay candidate, WSS cannot bootstrap itself. Some networks block outbound TCP/WebSocket paths. Rotation is applied on a later TLS handshake; already-established connections are not re-authenticated by rotation.
- No public-WAN conclusion, measured performance claim, or real-router NAT equivalence is inferred.

All local NAT.5.1 gates listed above pass. NAT.5 remains **IMPLEMENTED / PARTIALLY VALIDATED** pending an authorized Git-native WAN run of this exact checkpoint; physical Windows runtime also remains untested. Merge and NAT.6 are not included.

Graphify was rebuilt after the NAT.5.1 implementation and documentation changes; final freshness is **CURRENT**.
