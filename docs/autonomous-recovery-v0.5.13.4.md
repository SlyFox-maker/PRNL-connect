# v0.5.13.4 — Autonomous Recovery Improvements

## Scope

This stage improves the existing Recovery controller and endpoint evidence lifecycle. It does not add a second Recovery worker, libp2p host, DHT namespace, signaling service, or transport stack. The pinned libp2p dialer remains responsible for transport ranking and native backoff. Circuit Relay, DCUtR, finite port mapping, Discovery, Peer Registry, Control Protocol, and the current invitation flows remain the existing mechanisms.

## Changes

### Recovery scheduling

The existing single worker now orders eligible peers using a bounded evidence class and fair retry age:

1. Explicit manual/configured entry points.
2. Fresh authenticated peer state.
3. Endpoints that succeeded in an authenticated connection within the successful-address lifetime.
4. Fresh routing/relay hints.
5. Historical candidates, which remain eligible under the existing age and address policies.

Within a class, peers never attempted or least recently attempted are selected first; success time, observation time, connection time, last-seen time, and Peer ID provide deterministic tie breakers. This prevents a large set of old test identities from winning every retry while keeping old identities eligible for later bounded attempts. The existing four live-peer limit, eight endpoint limit, address/record TTLs, DHT lookup batch and cooldown, operation timeout, and per-peer exponential backoff remain in force.

The Recovery worker continues to observe `swarm.ErrDialBackoff` and `swarm.ErrDialRefusedBlackHole`. It does not clear native backoff or start a competing coordinated attempt when libp2p explicitly suppresses a dial. Failure classes now distinguish native backoff, UDP black-hole suppression, missing endpoints, stale endpoints, local recovery-policy rejection, cancelled/timed-out attempts, coordinator unavailability, DHT refresh unavailability, and general dial failures. Overview and peer details show the class. A successful authenticated recovery emits its selected strategy and transport; a live connection clears the stale failure state.

### Endpoint history

The existing Registry already retains a bounded exact multiaddress and timestamp when an authenticated **Direct** connection succeeds. The transport and family are encoded in that multiaddress. It remains a historical dial hint, not proof that a mapping or endpoint is still valid. Recovery uses it only within the existing 24-hour successful-endpoint lifetime, validates the address and expected Peer ID, and still dials through libp2p. Existing registry JSON remains backward-compatible; no extra persistent schema was necessary. Fresh state addresses and successful history share the fixed per-peer candidate budget so stale successes cannot crowd out all current addresses.

Short-lived Identify and peer-assisted observations remain process-local. They are tagged by source, family/transport, local network generation, and, for QUIC, shared socket ID/generation. Network changes invalidate their candidate status without deleting the stable peer identity or long-term Registry record. Observations are not marked confirmed and are not stored as successful endpoints until a real authenticated connection succeeds.

### Peer-assisted observations

Fresh candidates can be requested from up to three existing Direct neighbors while creating an Advanced Invite or Interactive Invite/Accept. The peer-assisted request only reports the currently observed endpoint of the requester on the authenticated connection. A regular peer with Private or Unknown reachability can serve as an observer. TCP ephemeral source ports are rejected as listener candidates; QUIC candidates must match the active shared UDP socket. Observations are short-lived, local-only, unverified hints and do not change AutoNAT, STUN, Relay eligibility, or DHT state. See [Distributed Peer-Assisted Endpoint Discovery](peer-assisted-endpoint-discovery.md) and the additive Control message in [Control Protocol](control-protocol.md).

When automatic Recovery reaches its existing coordination fallback, it refreshes peer-assisted QUIC candidates only if the direct/DHT paths failed, a compatible connected coordinator exists, and the normal candidate list is empty. This operation has the same per-peer cooldown, concurrency cap, timeout, and cancellation. There is no new background poller. It cannot help if no active Direct observer remains.

### Port mapping and network lifecycle

No new mapping mechanism was added. The existing finite UPnP/NAT-PMP mapper remains responsible for the active local listeners, lease renewal, network-generation refresh, and shutdown cleanup. Existing fake-gateway tests cover manager behavior. A gateway mapping does not prove that an upstream NAT or CGNAT preserves the same port. No firewall or router settings are changed by this stage.

### Diagnostics

Recovery errors are classified without claiming an unproven NAT cause. The TUI shows the latest failure class, a successful path/transport, and peer-specific retry detail. Repeated identical failures remain coalesced by the existing event behavior. The malformed `%!s(<nil>)` artifact is normalized by the existing error display helper.

### Confirmed WAN defect: Interactive Invite lifetime

During the WAN check, Interactive Invite creation could fail after candidate refresh. The issue timestamp was captured before `CreateAdvancedInvite()` performed its bounded peer refresh. The resulting Interactive Invite could therefore expire later than the Advanced Invite it wraps, and URI validation rejected it. The fix captures the issue time after candidate refresh. `TestInteractiveInviteMustUsePostRefreshIssueTime` verifies that the old ordering is rejected and the corrected ordering serializes successfully. On the final A/B run, Interactive Invite creation succeeded and contained one fresh, unverified candidate. Import and acceptance by a separate receiver were not tested.

## User-reported one-hour outage

The following remains a **USER-REPORTED OBSERVATION**, not a proven causal diagnosis: Arch in Mexico and a physical Windows participant in Russia had a Direct connection; both were stopped for about one hour while VPS2 stayed offline; neither recovered after both restarted, until VPS2 was started. Arch restored its local UPnP mapping on UDP port `33880` while its gateway-facing IPv4 was private (`172.24.243.6`); a later observed external UDP endpoint used port `55358`. A local gateway mapping does not establish the state of any upstream mapping. The available evidence does not prove whether mapping expiry, external port change, filtering, timing, coordinator state, or another cause prevented the initial recovery. Do not attribute the outage to one of those causes without a controlled reproduction.

## Local verification

Completed on the final source revision (`d0e7e1b`). Tests that manipulate profiles/registry use test-owned temporary paths. The tests for 5 minutes, 1 hour, 24 hours, and past the 24-hour boundary use controlled timestamps; they test application TTL/ranking policy, not physical NAT lease expiration. Existing fake-gateway mapping tests are not a substitute for a real router test.

- Full suite: `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -count=1 -timeout 600s ./...` — passed.
- Targeted Race Detector: `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 ./internal/invite ./internal/control ./internal/node -run 'Test(InteractiveInviteMustUsePostRefreshIssueTime|EndpointObservationValidationBindsIdentityTransportAndFreshness|EndpointObservationErrorCodesAreBounded|EndpointObservationRequestRateLimitAndReplay|PeerAssistedObservationProvenanceConflictsAndGeneration|PeerAssistedObservationUsesOnlyAuthenticatedDirectPeer|PeerAssistedQUICObservationRequiresCurrentSharedSocket|RecoveryCandidateRankingPrioritizesFreshEvidenceAndRotatesHistory|RecoveryFailureClassificationUsesNativeLibp2pCauses)$' -count=1` — passed.
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./...` on `d0e7e1b` — passed.
- Linux amd64 build on `d0e7e1b` — passed; temporary output SHA-256 `f2a7e4a104325b44ceceb97c86b72ee23cb1dad5ea037c76af20217973a21553`.
- Final Windows amd64 cross-build on `d0e7e1b` with `CGO_ENABLED=0`, `-p 1`, and the existing module/build caches — passed; output was a PE32+ x86-64 console executable. This verifies cross-compilation, not runtime behavior on Windows.

The WAN test binaries were built from isolated task-owned source workspaces and profiles. The two final A/B binaries used the same source commit and dependency files, but were built with different Go patch toolchains. VPS2's earlier baseline binary used the preceding code commit, so the three-machine observations are not a same-revision three-node validation.

## WAN evidence

The following results came from isolated test profiles. No normal profile, identity, firewall, router, or unrelated service was changed. A and B used source commit `d0e7e1b` and identical `go.mod`/`go.sum` hashes; the local Arch toolchain and remote VM toolchain differed by patch version. C was used for the initial entry-point/baseline phase with source commit `8045772`, then stopped. Therefore only the later A/B lifecycle checks used the final source revision on both endpoints.

| Scenario | Result | Evidence required |
| --- | --- | --- |
| A/B/C baseline | Partial | C started as a public VPS entry point. At startup its reachability was Unknown; after peer traffic, AutoNAT v1 and then v2 reported IPv4 Public while IPv6 remained Unknown. No mapping gateway was available on C. STUN remained Standby and Relay did not obtain a reservation during this short run; the precise policy gate was not isolated. B used NAT-PMP. |
| Direct A↔B connectivity | Passed | A dialed B's mapped QUIC endpoint; both registries recorded an authenticated Direct QUIC connection. This was a direct dial, not Relay or DCUtR. B logged successful Ping at approximately 260–281 ms. |
| C stopped; existing A↔B link | Partially observed | C was shut down before later A/B recovery work. No separate before/after snapshot conclusively measured preservation of an already-open connection, so this is not counted as an isolated persistence result. |
| One-sided restart | Passed for A with B available; not for B alone | With C offline and B not yet available, B could not reach its saved C entry point. After A started from its saved profile with no CLI arguments, A recovered a Direct QUIC connection to B. This demonstrates recovery through a known peer in this topology, not a general no-entry-point guarantee. |
| Both offline; staggered restart | Not run | No claim about simultaneous or staggered cold-start recovery without C. |
| Stale candidate with C offline | Not run as a controlled mutation | Old controlled DHT identities were present and normal Recovery attempted them, but no production registry was edited and no stale-address promotion experiment was isolated. |
| Address/mapping change | Partial | A's UDP listener ports remained stable during the observed run; its UPnP mapping pointed through a gateway-facing private address, so it does not prove Internet reachability. On B, UDP local/external port remained the same across restart while the mapped TCP port changed. This does not establish a general mapping persistence rule. |
| Peer-assisted observation | Partial | With C offline and A↔B Direct, A created an Interactive Invite containing one fresh QUIC/IPv4 candidate labelled `source=identify`, `claim=observed-unverified`; its age was about 8 seconds at inspection. The candidate was global-looking, but raw address and Peer IDs are intentionally omitted. The serialized provenance does not distinguish a newly refreshed peer-assisted observation from another recent Identify observation, and the headless log has no separate observation event. B had reported IPv4 Public, so this run does not establish behavior with a Private/Unknown observer. |
| Invite / new connection | Invite created; new connection not tested | No additional clean-profile receiver was available. The invite was not imported or accepted, and the candidate was not proven dialable by an uninvolved peer. Existing A↔B connectivity is not counted as invite success. |
| A/B asymmetry and delay | Not controlled | RTT was observed during Ping, but no controlled delay/asymmetry experiment was performed. |

The user's earlier one-hour outage report remains a separate user-reported observation and was not reproduced in this run. No WAN result here proves traversal for all NAT/CGNAT types, successful new-peer invitation without a public observer, or WAN DCUtR.

An inability to produce a new connection when all nodes are offline, the known entry point is unavailable, and no fresh usable candidate exists is an information/path limitation, not a retry bug. No NAT/CGNAT generalization is valid from the named machines alone.

## Manual one-hour regression procedure

The physical one-hour case cannot be accelerated by a local fake-clock test. Use the same existing profiles on A and B and keep C available only when a later fallback comparison is required.

1. Record the code commit, Go version, binary SHA-256, Peer IDs, listening TCP/UDP ports, current network generation, active Direct/Relayed path, recent successful endpoint entries, and observed endpoints on A, B, and C.
2. Confirm A↔B is currently authenticated and record the exact connection transport and remote multiaddress. Confirm Ping and Control Protocol succeed.
3. Gracefully stop A and B. Stop C as well if reproducing the reported “C unavailable” case. Do not delete or edit their existing profiles, identity keys, Registry, or saved settings.
4. Wait at least one hour with the processes stopped. Record external network changes if known, but do not modify routers, firewall, or port mappings manually.
5. Start A and B with their same saved profiles, separated by a small recorded interval, while C remains stopped. Save Recovery events, last error/class, retry times, active endpoints, and network generation. Do not treat a registry hint or peer-assisted observation as a connection.
6. If A/B remain disconnected, start C and continue recording. A newly established connection after C starts must be labelled as C-assisted unless another actual path is proven.
7. Verify a new authenticated Control exchange and Ping. Record whether the result was direct dial, coordinated QUIC, Relay, or another identified mechanism. Preserve the report if recovery remains blocked; do not claim the hourly WAN case passed without this evidence.

## Known limits and future work

- No currently usable address source or path can be reconstructed from a Peer ID alone. With all existing neighbors/entry points offline and stale mappings, Recovery must wait for a fresh address or user-supplied entry point.
- Old successful endpoint history is bounded to 24 hours and can be invalid after the local or upstream NAT changes.
- Peer-assisted observations are not endpoint-independent NAT proof and are not guaranteed to work for a new receiver.
- Connection Coordination still requires a connected peer that is connected to the target and fresh local QUIC candidates.
- DCUtR integration instability remains a public-release blocker. WAN DCUtR has to be distinguished from ordinary Direct connection.
- Automatic STUN, Automatic Relay, IPv6, long-term recovery, and AutoNAT behavior remain subject to the observed test matrix; no general reliability claim is made.
- The invite candidate produced in the WAN run was fresh and unverified, but the test did not isolate whether the bounded peer-assisted request created that exact observation; add a distinct local diagnostic event or test instrumentation before claiming that specific end-to-end WAN behavior.
- The v0.5.13.4 WAN run did not validate invite acceptance by a new receiver, and did not reproduce the user's one-hour cold-start outage.
- PCP and NAT behavior profiling may later provide additional mapping lifecycle evidence. They are not implemented here. Do not add speculative port prediction or raw packet techniques.
- A reachable entry point or relay is still needed for cases with no direct path or usable historical endpoint.
