# v0.5.14 Connectivity Core Final Validation

**Status:** validation candidate; not a production release.

**Application code revision validated:** `81a38ff48ea3364f83c32d9e7aa984da638eb87b` (`v0.5.13.6` NAT Behavior Profiling).

**Validation branch:** `feature/connectivity-final-validation`.

**Date:** 2026-12-02.

This stage validates the existing Connectivity Core. It made no runtime-code or dependency changes. The accepted v0.5.13.6 checkpoint was fast-forwarded to `main` and pushed before this branch was created; this v0.5.14 validation work itself remains local and must not be merged, pushed, or released without a separate decision.

## Evidence labels

`PASS` means the named automated check or controlled run succeeded. `FAIL` means it failed. `INCONCLUSIVE` means the observation does not establish the claimed behavior. `NOT TESTED` means no evidence was collected. Historical observations are labeled with their source stage and are not current-runtime evidence. Integration tests use controlled local libp2p nodes; they do not establish WAN/NAT behavior.

The full Go suite passed at the code revision above. Unit and integration cells below refer to that suite and the focused tests named in each row. Current local-runtime evidence was limited to the Automation CLI profile and shutdown smoke tests and the controlled Arch↔Pornaul VM run. A test being present in the suite does not imply the corresponding real-network mechanism was exercised in WAN.

## Connectivity validation matrix

| Area | Unit | Integration | Local runtime | WAN |
|---|---|---|---|---|
| Persistent identity and profile isolation | PASS — `TestIndependentProfilesAndLockRelease` | PASS — startup/profile tests | PASS — separate fresh Arch/VM profiles; identity stable through VM restart | PASS — same Peer IDs before/after restart; no profile collision observed |
| Bootstrap and DHT Discovery | PASS — core/config tests | PASS — node discovery suite | NOT TESTED in this run | NOT TESTED — the validation joined through invitation candidates, not DHT |
| Dynamic Bootstrap / ordinary entry points | PASS — `TestDynamicBootstrapKeepsIdentityAndConnection` | PASS — cold-join and entry-point tests | NOT TESTED in this run | NOT TESTED |
| Persistent Rendezvous / Peer Registry | PASS — registry and routing-hint tests | PASS — `TestDistributedEntryPointRecoveryAfterOriginalBootstrapStops`, `TestRecoveryRefreshesChangedEndpointThroughDHTPeerRouting` | PASS — saved profile and endpoint state restored on daemon restart | PASS — saved authenticated endpoint reconnected after VM restart; the exact selected address was not retained in the report |
| Cold Join | PASS — validation and identity checks | PASS — `TestColdJoinThroughOrdinaryPeerAfterBootstrapStops`, `TestColdJoinThroughRelayCircuitWithoutOwnReservation` | NOT TESTED separately | INCONCLUSIVE — invitation join was tested, but not the independent DHT cold-join path |
| Direct TCP | PASS — transport and candidate policy coverage | PASS — local TCP connection tests | NOT TESTED separately | NOT TESTED — selected path was QUIC |
| Direct QUIC | PASS — socket and candidate tests | PASS — coordination, invite, and recovery integrations | PASS — daemon reported active QUIC listener | PASS — authenticated Direct IPv4 QUIC, Control state ready, bidirectional Ping |
| IPv4 | PASS — address validation | PASS — direct transport integrations | PASS | PASS — selected WAN path was IPv4 |
| IPv6 | PASS — special/mapped address validation | PASS — `TestIPv6DirectEntryPointOverTCPAndQUIC`, subject to host IPv6 support | NOT TESTED separately | NOT TESTED |
| AutoNAT v1/v2 and per-address reachability | PASS — manager/event/validation tests | PASS — `TestReachabilityControlPropagationAndShutdown` | PASS — diagnostic state remained Unknown when no proof existed | INCONCLUSIVE — global and per-family reachability remained Unknown; no inbound proof was obtained |
| Circuit Relay v2 | PASS — relay policy/admission tests | PASS — `TestCircuitRelayControlWithoutDirectConnection` | NOT TESTED | NOT TESTED in this two-node run; VPS2 and a third relay peer were not used |
| AutoRelay and relay fallback | PASS — alternative and refusal cases | PASS — `TestAutoRelayReservationsSurviveOneRelayFailure`, `TestAutoRelayConsidersAlternativeAfterReservationRefusal` | NOT TESTED | NOT TESTED |
| DCUtR / direct upgrade | PASS — tracer and failure-preservation tests | PASS — `TestLocalDCUtRUpgradeThroughRelay`, `TestLocalQUICDCUtRUpgradeThroughRelay`, `TestLocalDCUtRFailurePreservesRelay` | NOT TESTED | NOT TESTED; known intermittent DCUtR integration setup issue remains a release blocker |
| Connection Coordination | PASS — candidate validation and result accounting | PASS — `TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure` | NOT TESTED | NOT TESTED in this run; historical WAN success is documented in the v0.5.8/v0.5.9 reports only |
| Distributed STUN | PASS — `TestNodeSharesQUICSocketForSTUNAndChangesPolicy` and related tests | PASS — local Binding and provider behavior tests | NOT TESTED | NOT TESTED — distributed STUN was disabled in this run |
| Peer-Assisted Endpoint Discovery | PASS — authenticated-peer, shared-socket, and reason-code tests | PASS — peer observation integrations | PASS — diagnostics exposed source/counters | INCONCLUSIVE — counters stayed at zero; no peer-assisted request/rejection was triggered, and Identify observations remained unconfirmed |
| External STUN fallback | PASS — catalog, ordering, hard-deny, budget, and socket tests | PASS — bounded fallback integration coverage | PASS — diagnostic counters recorded one request per profile | PASS for this limited path — one external-derived invite candidate per side; requests did not increase after authentication. Exact provider was not recorded, so no provider-specific result is claimed |
| UPnP | PASS — fake-gateway lifecycle/ownership tests | PASS — manager lifecycle tests | NOT TESTED | NOT TESTED — port mapping was disabled |
| NAT-PMP | PASS — finite lease/renewal/delete tests | PASS — manager lifecycle tests | NOT TESTED | NOT TESTED — port mapping was disabled |
| PCP | PASS — fake PCP protocol and lifecycle tests | PASS — manager integration tests | NOT TESTED | NOT TESTED — port mapping was disabled; older capability probes do not establish a working MAP |
| Network Change Recovery | PASS — debounce, route and generation tests | PASS — recovery wake-up tests | NOT TESTED | NOT TESTED — this run tested process restart, not an interface/route change |
| Long-Term Recovery | PASS — `TestLongTermRecoveryUsesBoundedHistoricalDirectEndpoint` | PASS — recovery and bounded-backoff suite | PASS for daemon restart path | INCONCLUSIVE — reconnect succeeded after one short process outage; multi-hour and repeated outage behavior was not tested |
| Interactive Invite v1 | PASS — protocol compatibility tests | PASS — invite workflow suite | NOT TESTED separately | NOT TESTED — current run used the v2 two-step workflow |
| Interactive Invite v2 | PASS — round-trip, cancellation, bounds, and replay tests | PASS — `TestInteractiveInviteV2ConnectsAfterTwoManualExchanges` | PASS — Automation CLI file import/export and session workflow | PASS — one Invite and one Accept file; Direct QUIC, Control, and Ping succeeded |
| Candidate update and freshness | PASS — `TestInteractiveCandidateFreshnessRequiresResidualAttemptWindow`, `TestInteractiveV2StaleInviteRefreshesCandidatesWithoutNewSession`, `TestCandidateFreshnessUsesOriginalExpiryAndGeneration` | PASS — stale/update integration coverage | PASS — original 120 s candidate TTL became stale; no artificial refresh observed | INCONCLUSIVE — candidates were not refreshed in this WAN session; the existing connection remained active after their expiry |
| NAT Behavior Profiling | PASS — classification bounds, expiry, and generation tests | PASS — diagnostics/profile tests | PASS — `nat-profile --json` diagnostics available | INCONCLUSIVE — reachability stayed Unknown; passive observations did not classify mapping/filtering |
| mDNS LAN Discovery | PASS — expiry and scope policy tests | PASS — `TestExpiredLANHintIsRemovedBeforeRecoveryDial` and LAN tests | NOT TESTED | NOT TESTED — separate networks |
| Automation CLI / IPC | PASS — protocol, profile scope, and limits | PASS — `TestDaemonIPCStartsOneProfileAndStopsCleanlyWithoutPTY` | PASS — daemon start/status/import/connect/diagnostics/stop used without PTY | PASS — used for both ends of the WAN experiment |
| Graceful shutdown / lock release | PASS — identity and IPC shutdown tests | PASS — handler cancellation/join tests | PASS — both daemons stopped; local socket disappeared | PASS — VM process stopped and restarted; no test process/socket remained after cleanup |
| Relay/resource leak resistance | PASS — bounded admission tests | PASS — `TestRecoveryDialsCircuitWithoutOwnReservation` includes 10 warm-up and 50 measured 3-second circuit-expiry/recovery cycles and resource samples | NOT TESTED separately | NOT TESTED — no WAN Relay circuits were used |
| Control Protocol security and state | PASS — message bounds, identity binding, validation tests | PASS — multi-node Control synchronization tests | PASS — Control ready at revision 2 | PASS — Control state became ready after invitation and after recovery |

## Current WAN experiment: Arch ↔ Pornaul VM

The two ends used newly created, isolated task profiles and identities. No registry, observations, or active neighbors were imported. VPS2 was not used. Both nodes had Relay and port mapping disabled, Distributed STUN disabled, external STUN auto fallback enabled, and Russian providers explicitly denied. TCP and QUIC listeners were available; the established path was Direct IPv4 QUIC.

The exchange used one Invite file and one Accept file. No manual `connect`, `ping`, candidate-update file, PTY, clipboard, or shell-level URI splitting was needed to establish the session. The invite candidate source was reported as `external-stun`, IPv4 QUIC, unverified, with socket generation 1. The exact provider and exact winning runtime multiaddress were not retained, so neither is inferred here.

Before the restart, Control was ready at revision 2. Ping succeeded in both directions (Arch→VM 257.69 ms; VM→Arch 346.28 ms). The external STUN request counter reached one on each process and did not increase after authentication. AutoNAT stayed Unknown; an observed endpoint was not treated as proof of inbound reachability. Peer-Assisted request/rejection counters remained zero. Consequently, this run does not establish why the earlier `peer-assisted-response-rejected` event occurred.

The VM daemon was stopped through its local Automation API for approximately eight seconds, then restarted with the same named profile and no invite or manual dial. Its Peer ID and saved QUIC port (`44168`) were unchanged. Arch's running QUIC port was `56546`. Both sides reported Recovery reconnecting as `direct · quic-v1` at approximately 10:45 local time. The VM snapshot did not retain a DHT address-lookup timestamp; the Recovery strategy and active connection identify the recovery as direct, consistent with its saved authenticated endpoint/Peerstore. The precise address selected by the dialer was not exposed in the retained report and is not asserted. Post-restart Ping succeeded (Arch→VM 284.65 ms; VM→Arch 706.76 ms); Control remained at revision 2. The new VM process sent zero external STUN requests during recovery; Arch remained at one. No Relay or mapping was used.

This establishes one invitation-based Direct QUIC connection and one short saved-state process-restart recovery between these two specific hosts. It does not establish generic NAT/CGNAT traversal, public reachability, reliability over long outages, or a successful AutoNAT verdict.

## Candidate freshness assessment

The signed candidate TTL remains 120 seconds. A direct attempt requires at least 65 seconds of remaining freshness to cover the bounded 60-second connectivity-check window plus 5 seconds of safety margin. This leaves at most 55 seconds for manual transfer and processing, often less. The WAN session's initial candidates later expired (remaining TTL `0s`) after more than four minutes; the established connection continued and the timestamps were not extended.

No safe TTL change is justified. Lowering the residual freshness requirement could let a candidate expire during a check; increasing TTL or refreshing timestamps without a new signed measurement would weaken the freshness model. Preserve the current checks and obtain a fresh signed update/new invitation when needed. Automatic refresh without an authenticated shared signaling path still requires a separate out-of-band exchange.

## Reliability and security review

- Full tests include a bounded 50-cycle Circuit Relay recovery/resource test. It checks repeated 3-second circuit expiry, reservation retention, active-circuit bounds, Ping after each recovery, goroutine delta, heap, descriptors, sockets, connections and streams, then explicit shutdown. The test passed in the full suite; this is local integration evidence, not WAN evidence.
- Identity is profile-scoped and protected by OS locks; separate profiles were used in the WAN experiment. Restart preserved identity and the assigned UDP listener port.
- Local IPC tests cover profile isolation, concurrent listener rejection, finite shutdown, cancellation and handler joining. CLI JSON redaction tests cover invite/candidate payloads.
- Invite and candidate-update signatures, transcript/sequence checks, replay protection, candidate provenance/freshness, Control message bounds and identity binding are covered by automated tests.
- Port mapping's finite lease lifecycle, network-generation invalidation and owned-mapping deletion have fake-gateway tests. No router was queried in this validation because mapping was disabled.
- No new Go dependency was added. `go mod verify` passed; dependency files, `THIRD_PARTY_NOTICES.md`, and `LICENSES/` are unchanged from the accepted checkpoint.
- Source and Git review found no new credentials, local access files, user profile/identity, registry, or runtime state included in this stage. Research access details remain local and ignored.
- No confirmed runtime defect was found in this validation. The initial full-suite attempt had four local IPC fixture failures because an overly long `TMPDIR` pushed Unix socket paths past the platform limit. Rerunning with `TMPDIR=/tmp` (and the persistent Go cache unchanged) passed the full suite. This was a test-environment path-length issue, not an application defect.

## Checks performed

All code checks below ran on revision `81a38ff48ea3364f83c32d9e7aa984da638eb87b`. Documentation-only edits made for this report do not require rerunning them.

```sh
GOTMPDIR=/var/tmp/pn514/g TMPDIR=/tmp GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -count=1 ./...
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 -count=1 -run 'Test(NATBehavior|CandidateFreshness|PeerAssistedObservationUsesOnlyAuthenticatedDirectPeer|PeerAssistedQUICObservationRequiresCurrentSharedSocket|AdvancedInviteFamilyPreferenceIsOnlyATrustTieBreaker|RecoveryFailureClassificationUsesNativeLibp2pCauses|RecoveryDefersCoordinationForLibp2pBackoffAndUDPBlackHole|RecoveryUsesAlternativeAndPersistsIdentity|RelayAdmissionBoundsConcurrentCircuits|RelayCircuitLimitReleaseAndReadmission|ReachabilityControlPropagationAndShutdown|DistributedEntryPointRecoveryAfterOriginalBootstrapStops|AutoRelayReservationsSurviveOneRelayFailure|InteractiveV2StaleInviteRefreshesCandidatesWithoutNewSession|InteractiveCandidateFreshnessRequiresResidualAttemptWindow|InteractiveDirectFailureRetainsExistingRelayConnection|LocalDCUtRFailurePreservesRelay|LocalDCUtRUpgradeThroughRelay|LocalQUICDCUtRUpgradeThroughRelay).*' ./internal/node ./internal/control ./internal/coordination ./internal/identity ./internal/localapi ./internal/portmapping ./cmd/pornaul
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 -count=1 -run 'Test(EndpointObservationRequestRateLimitAndReplay|IndependentProfilesAndLockRelease|LocalAPIShutdownCancelsAndJoinsInFlightHandlers|ManagerClosesOwnedPCPMappingOnShutdown|DaemonIPCStartsOneProfileAndStopsCleanlyWithoutPTY)$' ./internal/control ./internal/identity ./internal/localapi ./internal/portmapping ./cmd/pornaul
GOTMPDIR=/var/tmp/pn514/g TMPDIR=/tmp GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./...
go mod verify
CGO_ENABLED=0 GOTMPDIR=/var/tmp/pn514/g TMPDIR=/tmp GOMAXPROCS=1 GOMEMLIMIT=450MiB go build -p 1 -buildvcs=false -trimpath -o dist/pornaul-v0.5.14-connectivity-final-validation-linux-amd64 ./cmd/pornaul
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOTMPDIR=/var/tmp/pn514/g TMPDIR=/tmp GOMAXPROCS=1 GOMEMLIMIT=450MiB go build -p 1 -buildvcs=false -trimpath -o dist/pornaul-v0.5.14-connectivity-final-validation-windows-amd64.exe ./cmd/pornaul
git diff --check
```

Results: full Go suite PASS; targeted Race Detector PASS for node/network paths and separate affected control, identity, IPC, port-mapping, and CLI packages; `go vet` PASS; `go mod verify` PASS; Linux amd64 static build PASS; Windows amd64 cross-build PASS; PE inspection PASS (`PE32+`, AMD64, Console subsystem; only imported DLL is `kernel32.dll`). The Windows EXE is a Linux cross-build, not native Windows runtime validation.

Windows artifact: `dist/pornaul-v0.5.14-connectivity-final-validation-windows-amd64.exe`, 42,629,632 bytes, SHA-256 `6e4ba0a286828cea4182a5298fa301cf4940151802c82295f4d3a5df04112413`; built from `81a38ff48ea3364f83c32d9e7aa984da638eb87b` with Go 1.27.3, `CGO_ENABLED=0`, `GOOS=windows`, `GOARCH=amd64`, `-p 1`, and `-trimpath`. The task-owned Linux validation binary and temporary profiles were removed after the WAN run; the Windows EXE was preserved and is ignored by Git.

## Confirmed defects and open issues

**Confirmed defects fixed in this stage:** none. No runtime code was changed.

| Priority | Open issue | Evidence / next validation |
|---|---|---|
| P0 | DCUtR integration setup has a historically intermittent local failure and remains a public-release blocker | Local DCUtR tests passed in this suite, but prior intermittent failure is documented in [DCUtR Test Stabilization](dcutr-test-stabilization.md); repeat under controlled CI/runtime conditions without weakening assertions |
| P1 | `peer-assisted-response-rejected` has no confirmed root cause | Current WAN run triggered no peer-assisted request (counters zero); capture the structured rejection reason in a controlled three-peer run |
| P1 | AutoNAT/public reachability did not become confirmed | Current run remained Unknown; test with a controlled inbound-verifiable peer and separately report v1 global versus v2 per-address signals |
| P1 | Native Windows runtime and physical Windows↔WAN behavior are unverified | Cross-build only; run the portable binary on physical Windows and validate keyboard, IPC, profile lock, invite, direct/relay and recovery paths |
| P1 | General NAT/CGNAT behavior and WAN DCUtR are not established | Repeat with explicitly characterized networks and a third controlled public peer; do not extrapolate this two-host Direct QUIC success |
| P2 | Real UPnP/NAT-PMP/PCP router behavior remains unverified | Current run disabled mapping; prior PCP capability probes did not create a mapping |
| P2 | Long outages, network-interface changes, and broad failure/recovery behavior were not tested here | Use managed-clock tests for expiry; perform bounded manual outage/interface tests separately |
| P2 | The precise external STUN provider and exact winning invite/runtime multiaddress were not retained | Improve structured evidence capture in a separately authorized diagnostics task; do not infer these from the source label |
| P2 | Candidate refresh after expiry was not exercised over WAN | Current active connection survived candidate expiry; tests cover signed refresh and freshness, but WAN update exchange remains open |

## Manual checks still required

1. Run the preserved Windows amd64 portable EXE on Windows 10/11; validate native console input, clipboard, profile locking, startup/stop, identity persistence, Invite v2, Control and Ping.
2. Repeat Arch↔Pornaul VM tests with a controlled candidate refresh, recording structured source, provider count, candidate age, socket generation, chosen transport, and recovery strategy while redacting exact public IPs from shared reports.
3. Test Relay fallback and DCUtR with a third controlled public peer; verify Control/Ping through the circuit and after any upgrade. Keep Relay as fallback and distinguish a normal Direct connection from tracer-confirmed DCUtR.
4. Test a real route/interface change and longer outages with bounded attempts; observe saved endpoint freshness and backoff.
5. Test UPnP/NAT-PMP/PCP only on explicitly authorized gateways, with finite active-listener mappings and no manual firewall/router changes.
6. Test IPv6 on a network with verified global IPv6 reachability.

## Data Plane readiness

The Connectivity Core provides a useful foundation for a separately scoped Data Plane prototype: persistent peer identities, authenticated libp2p connections, Control synchronization, direct and relayed connection state, bounded Recovery, local diagnostics, and explicit candidate provenance. It is **not a production readiness approval**. Release blockers and unverified Windows/WAN/NAT/relay scenarios above remain. No user traffic forwarding, Exit service, Xray integration, or transport credential exchange is implemented; Data Plane work must remain a separate, explicitly authorized stage and must not reuse Control streams for user traffic.
