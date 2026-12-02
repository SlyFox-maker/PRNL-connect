# v0.5.13.6 — NAT Behavior Profiling

Status: local research candidate; not merged, pushed, or released.

## Baseline and scope

The stage starts from accepted v0.5.13.5 checkpoint `6fd86bb1853fd6bebc90c65f90041d955ee2e9dd`, which is the local and remote `main` baseline. Work is isolated on `feature/nat-behavior-profiling`.

The profiler reuses existing observations from Identify, peer-assisted discovery, Distributed STUN, External STUN, AutoNAT, finite port mappings, direct libp2p connections, the current candidate snapshots, and network/socket generations. It adds no Go dependency, listener, protocol message, independent network stack, persistence, or probe worker. `nat-profile` is read-only and is served only through the existing profile-local IPC.

The profile is process-local. It is not written to user configuration, peer Registry, DHT, Control State, state propagation, invite payloads, or public diagnostics. The local IPC diagnostics are still sensitive to the operator's local address information and should be handled as local diagnostics.

## Evidence model

The report separates evidence from inference:

- **Mapped endpoint observation:** an existing protocol reported an address/port as seen by a particular remote endpoint. It is not proof of inbound reachability and does not mean another peer can reuse it.
- **Mapping behavior:** classified only from a comparable matrix on the same transport socket and socket generation, within the current network generation and a ten-minute evidence window. The classifier requires destination IP/port comparisons; a single STUN response is insufficient. Labels are marked low confidence because these passive sources do not implement a controlled RFC 5780 test.
- **Filtering behavior:** remains `unknown`. Passive success observations do not reveal whether packets from alternate source addresses or ports would be admitted. No extra filtering probes are sent.
- **Endpoint stability:** repeated observations for the same exact destination can show `stable-for-repeated-targets` or `changed`. Without a repeated destination, stability is `unknown`. A repeated-target change suppresses mapping classification so temporal churn is not mislabeled as destination-dependent behavior.
- **Asymmetric accessibility:** remains `unknown`. Inbound and outbound direct successes are reported as separate counts, but this node cannot observe failed attempts at the other endpoint or infer a pairwise directional matrix.
- **Reachability:** IPv4/IPv6 AutoNAT status, source, timestamp, freshness, and confirmed-address counts are displayed separately. Identify/STUN observations and router mappings remain unverified candidates; a listening address, successful outbound connection, Bootstrap role, or mapping is not promoted to public reachability.

Mapping evidence is bounded to 128 samples per running node. Current classification excludes future-dated, older-than-ten-minute, or previous-network-generation samples. Those samples remain visible as historical entries with their source, target, mapped endpoint, time, and generation. The peer-assisted failure history keeps 32 recent entries and fixed reason-code counters. The profiler itself is not persisted across restart.

## Candidate freshness and selection

Automation JSON reports candidate source, original observation/expiry, local network generation where known, socket identity/generation, remaining time, and a conservative decision. The signed candidate expiry remains authoritative:

- An expired candidate is marked `refresh_before_use`.
- A locally known candidate from an older network generation is marked `refresh_before_use`.
- A later mapping observation can recommend refresh when the same socket and destination lineage shows that the mapped endpoint changed after candidate creation.
- A remote candidate's generation belongs to the remote participant and is not compared to the local generation. It remains usable only until its original signed expiry.
- Older candidate schemas without generation metadata remain bounded by their original TTL; profiling does not fabricate a generation.

Candidate ordering for Advanced Invite uses a successful authenticated inbound-direct IP family only as a tie-break after the existing candidate source trust rank. It does not upgrade candidate provenance, reachability, or TTL. Recovery continues to use its existing explicit-entry-point, fresh authenticated state, successful endpoint, bounded hint, libp2p backoff, and UDP black-hole policies. NAT classifications that are unknown or low-confidence do not disable direct, relay, or Recovery paths. Existing reachability observation updates continue to refresh coordination candidates and wake the single Recovery worker where that code path already does so.

## Peer-Assisted rejection diagnostics

Previously, `refreshPeerAssistedObservations` emitted a generic `peer-assisted-response-rejected` event after a boolean validation failure. That event did not retain which validation failed, so the historical rejection cannot be diagnosed retroactively.

The validator now returns bounded stable reasons while preserving the security checks. Examples include:

`connection_missing`, `connection_closed`, `observer_peer_id_mismatch`, `subject_peer_id_mismatch`, `connection_not_direct`, `observed_at_missing`, `observed_at_in_future`, `observation_expired`, `observed_multiaddress_invalid`, `transport_mismatch`, `address_family_mismatch`, `connection_direction_mismatch`, `local_connection_family_mismatch`, `tcp_observation_not_on_inbound_listener`, `tcp_listener_provenance_missing`, `quic_shared_socket_provenance_missing`, and `transport_unsupported`.

Failures before local validation are categorized as control-response reasons such as request/identity mismatch, stale timestamp, unsupported transport, invalid endpoint, request rate limit, missing authenticated direct connection, stream failure, or timeout. Events carry the stable category and a sanitized underlying error when available. Peer ID authentication, direct-connection requirement, timestamp/TTL checks, transport/family checks, and TCP listener/shared-QUIC-socket provenance are unchanged; no check is weakened.

The exact cause of the earlier manual `peer-assisted-response-rejected` observation remains unknown because the old event did not record its reason. New WAN evidence must capture `connection_detail`/NAT profile failure counters to establish a cause.

## Local API

Read-only command:

```sh
./pornaul nat-profile --profile <profile> --json
./pornaul diagnostics --profile <profile> --json
```

The first returns the local `NATBehaviorProfile`; the second includes it under `nat_profile` alongside the existing Snapshot and candidate diagnostics. Neither command sends network traffic. No public host listener was added.

## Implementation and local validation

The profiler is implemented in `internal/node/nat_profile.go`. Existing reachability, STUN, external STUN, direct connection, peer-assisted validation, and candidate code attach provenance that was previously missing, including the probe target endpoint and local socket/network generations. `cmd/pornaul` exposes the summary through existing IPC.

Focused tests cover conservative mapping classification, endpoint changes over time, sample age and network-generation invalidation, candidate expiry/generation decisions, bounded history, stable peer-assisted reason codes, candidate ranking tie-break behavior, and JSON/IPC exposure. Final test, Race Detector, vet, and build results are recorded below after the stage gate runs.

## WAN evidence and limits

One bounded bidirectional run was performed on 2026-12-02 between Arch Linux in Mexico and the authorized Pornaul VM in Russia. Each side used a new, isolated temporary profile and identity under task-owned temporary configuration directories. Neither profile imported a prior invite, peer registry, or saved observation. Both daemons were controlled through the profile-local Automation CLI. VPS2 was not used.

The experiment kept distributed STUN in its existing automatic policy and external STUN in `auto`, with Russian providers not enabled and no custom provider list. Relay Service and router port mapping were explicitly disabled. TCP and UDP listeners used OS-assigned ports. No firewall, route, adapter, router, or system-service setting was changed. The task-owned profiles used independent UDP sockets and were stopped cleanly after the run.

Both nodes remained AutoNAT `unknown` for IPv4 and IPv6, with zero confirmed public addresses. Distributed STUN stayed standby because per-address reachability was not confirmed and no usable internal provider was known. Port mapping was disabled and there were no relay reservations. Each invitation carried an IPv4 QUIC candidate whose source was `external-stun` and whose claim remained `observed-unverified`; no candidate was treated as proof of reachability. The Arch snapshot recorded Cloudflare as an external provider. At the final snapshots, cumulative external request counters were 4 on Arch and 5 on the VM. Those counters span both directions and refresh attempts, so they cannot be apportioned precisely by scenario. The captured policies had no custom providers and did not enable Russian providers. External observations had expired by the final snapshot. Since neither direction authenticated, the post-authentication rule to cancel fallback requests could not be exercised.

### Direction A — Arch initiated

Arch created an Interactive Invite v2; the VM accepted it. The out-of-band sequence required six file deliveries: Invite, Accept, and four signed candidate-update deliveries (the latter included sequence refreshes as the original signed candidate TTL elapsed). Candidate sequences advanced monotonically. Expired candidates were refreshed through signed updates; no timestamp or candidate expiry was extended in place.

The final fresh candidate check attempted a direct IPv4 QUIC dial to the VM candidate. It failed with libp2p's `timeout: no recent network activity`. No authenticated connection was established, so Control synchronization and Ping were not available. No Relay or port-mapped path was present. This is evidence of a failed UDP/QUIC path for this pair and attempt; it does not identify whether endpoint-dependent mapping, filtering, mapping expiry, or another network condition caused the loss.

### Direction B — VM initiated

The VM created an independent Interactive Invite v2; Arch accepted it. The VM delivered a signed candidate update, which Arch accepted and used to start direct connectivity checks. This direction required three file deliveries: Invite, Accept, and the candidate update. It failed without creating a connection. Arch reported the same libp2p QUIC `no recent network activity` failure. The VM's session diagnostics reported `hole punching attempted; no active dial`. No DCUtR success was recorded, and Control synchronization and Ping could not be tested.

### What this run establishes

- An external STUN observation supplied an invitation candidate, but did not make that candidate directly reachable from the other network.
- AutoNAT correctly remained `unknown`; an observed address and successful outbound STUN request are not inbound-reachability evidence.
- Interactive Invite v2 retained its session and signed sequence while requiring candidate refresh after the original TTL elapsed.
- Fresh candidate delivery alone did not establish a direct QUIC connection in either direction.
- The profiler had insufficient destination diversity for NAT mapping classification. IPv4 UDP/QUIC had one current sample on Arch and two samples for one exact target on the VM; IPv6 and TCP had no usable samples. UDP mapping behavior, filtering behavior, and asymmetric accessibility remained `unknown`. The VM's same-target observations were consistent for that target only and did not distinguish NAT mapping classes.
- Peer-assisted observation accepted/rejected counters remained zero on both fresh profiles. The earlier `peer-assisted-response-rejected` behavior therefore was not reproduced or explained by this run.
- No WAN restart subtest was run in this bounded profiling session. WAN post-restart behavior remains unverified here; earlier stage evidence is kept separate.

The proximate failure is the libp2p UDP/QUIC dial timeout/no-active-dial result. The underlying NAT behavior remains unclassified: this run did not perform an RFC 5780 filtering matrix, did not have a confirmed inbound path, and deliberately did not add probes, Relay, or port mapping. The observations do not support conclusions about all NATs, CGNAT, general DCUtR reliability, or other networks. Native Windows runtime also remains unverified. Historical Arch↔Pornaul VM results from v0.5.13.4.4 remain separate and are not counted as v0.5.13.6 evidence.

Both task-owned daemons were stopped through `daemon stop`; the unrelated pre-existing VM process was left untouched. The task-owned temporary profiles, identities, invites, candidate updates, and binaries were removed after evidence capture. No VPS2, Russian STUN, or public release action was used.

## Stage checks

Completed checks in this checkout:

- Targeted NAT profile, candidate freshness, peer-assisted reason, and invite ordering tests passed:
  `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -count=1 -run 'TestNATBehavior|TestCandidateFreshness|TestNATProfiler|TestPeerAssistedControlFailureCodes|TestPeerAssistedQUIC|TestAdvancedInviteFamilyPreference' ./internal/node`
- Local IPC/JSON profile test passed:
  `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -count=1 -run 'TestNATProfileIsAvailableThroughLocalControlAndDiagnostics' ./cmd/pornaul`
- Full suite passed with limited parallelism:
  `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./...`
  `internal/node` completed in 266.832 seconds; this includes the existing 50-measured-cycle relay recovery stress test.
- Targeted Race Detector passed:
  `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 -count=1 -run 'TestNATBehavior|TestCandidateFreshness|TestNATProfiler|TestPeerAssistedControlFailureCodes|TestPeerAssistedQUIC|TestAdvancedInviteFamilyPreference' ./internal/node`
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./...` completed with no diagnostics.
- Linux amd64 and Windows amd64 cross-builds passed with `CGO_ENABLED=0`, `-p 1`, `-buildvcs=false`, and `-trimpath`. `file` identified the Linux output as a statically linked x86-64 ELF and the Windows output as a PE32+ x86-64 console executable. Both temporary binaries were deleted after inspection. These are cross-build results, not Windows runtime validation.
- `git diff --check` passed as the final local checkpoint check.

No Windows runtime result or new WAN result is inferred from a cross-build or historical test. The stage's WAN validation remains open until the authorized Pornaul VM target is unambiguously identified.
