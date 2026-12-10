# NAT.5 — HTTPS/WSS Relay

**Status:** IMPLEMENTED / PARTIALLY VALIDATED. The work is on `feature/nat-5-https-wss-relay`, based on main checkpoint `3cec88b816ea2c46872331691fb4a6d5dada7128`. It is not merged or published. NAT.6 has not started.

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
- WSS is opt-in by listener and certificate configuration. No standard listener or STUN default changed.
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
