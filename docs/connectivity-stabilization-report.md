# v0.5.12 Connectivity Stabilization & System Stress Report

**Status:** local stabilization candidate; awaiting user review. This is not a release declaration.
**Branch:** `feature/real-network-stabilization`
**Source baseline:** v0.5.11.10.2, `1f3e14bda95f532ca8df9dfb9e24c0600b4be547`
**Application version string:** remains v0.5.11.10.2; no release version was assigned.

## Summary

The complete Go suite, `go vet`, targeted Race Detector runs, and Linux amd64 and Windows amd64 builds passed. The existing Relay recovery stress test completed ten warm-up plus fifty measured circuit-expiry cycles. No reproducible production defect was found in this pass; the only code change adds resource sampling to that existing stress test. No network defaults, protocols, dependencies, user profiles, or persistent data were changed.

This does **not** establish that the networking core is fully stable. The previously documented intermittent DCUtR integration-test startup failure remains unresolved and release-blocking. This pass had one successful full-suite run and does not establish DCUtR reliability over repeated CI runs. New WAN tests were not performed. The five manual WAN scenarios below are recorded from the user's report and are not represented as tests run by this pass.

The follow-up v0.5.12.1 WAN investigation and its subsequent continuation are documented in [wan-connectivity-stabilization-report.md](wan-connectivity-stabilization-report.md). The user confirmed that the previously unknown peers were their old test profiles and authorized continuing controlled experiments across Arch, Pornaul VM, and VPS2. Those experiments observed automatic Recovery, direct QUIC, and successful Ping for the tested peers. They did not establish WAN DCUtR, Relay fallback, Distributed STUN, or general NAT traversal. Two targeted source defects were fixed and covered by focused tests; the patched source was only run on Arch, while VM and VPS2 retained the previous binary.

## Test environment and method

- Linux Arch environment; Go test/build parallelism was limited to one with `GOMAXPROCS=1`, `GOMEMLIMIT=450MiB`, and `-p 1`.
- Existing persistent Go build and module caches were reused. No duplicate cache was created or cleared.
- Before resource-intensive work, `/` had 31 GiB free and `/tmp` had about 3.5 GiB free. Available RAM varied from roughly 0.8 to 1.2 GiB during the run; swap was already heavily occupied by the desktop environment. Checks were run sequentially.
- Network integration and stress tests in the original v0.5.12 pass used loopback addresses and isolated test keys/registries. The later v0.5.12.1 WAN attempt is separate; it used SSH only for research-machine management and PRNL's finite mappings for its own active listeners. It changed no firewall, router configuration, system service, or unrelated mapping.
- Tests that save profiles/configuration use `t.TempDir()` and/or a test-owned `XDG_CONFIG_HOME`; identity and Registry integration fixtures use test-owned temporary paths. The local process resource probe used temporary identity and Registry paths and removed its own directory on exit.
- Timed expiry was accelerated using the existing test configuration (`CircuitDuration=3s`) and the production recovery path. Timestamp/TTL tests use controlled timestamps. No multi-minute idle wait or production default change was introduced.

## User-reported manual WAN checks

The user reported completing these scenarios with Arch Linux, Pornaul VM, and VPS2. They are recorded as user-reported evidence only; the current pass did not reconnect to those machines or inspect their logs.

| Mechanism / scenario | Conditions and expected behavior | Reported result and evidence | Status |
|---|---|---|---|
| Bootstrap outage | Stop the original Bootstrap; participants with other reachable peers should stay connected or recover through an alternative. | User reports the network remained recoverable without the original Bootstrap. No current-run logs were collected. | PASS |
| Peer restart without Bootstrap | Restart an ordinary participant while the original Bootstrap is unavailable; persisted identity/history and another reachable participant should permit recovery. | User reports successful restart/recovery. No current-run logs were collected. | PASS |
| Simultaneous brief participant restarts | Briefly restart participants concurrently while retaining another entry point; each should rejoin with its existing identity. | User reports all participants returned. No current-run logs were collected. | PASS |
| Bootstrap return | Restore the original Bootstrap after an outage; it should rejoin without displacing already-working peer connections. | User reports successful return. No current-run logs were collected. | PASS |
| Cold Join through an ordinary peer | Create a fresh identity with no saved registry and join through a reachable ordinary participant, without the original Bootstrap. | User reports the new identity joined successfully. The report is limited to those machines, build, addresses, and network conditions. | PASS |
| General NAT/CGNAT behavior | Repeat across varied NAT mapping/filtering and CGNAT types. | The above observations do not characterize NAT types or guarantee general traversal. No additional WAN trial was run. | NOT TESTED |

## Functional coverage matrix

`PASS` below means the named local automated scenario ran successfully in this pass unless explicitly marked user-reported. It is not a claim of external reachability.

### Core and platform behavior

| Mechanism / scenario | Conditions and expected behavior | Actual result and evidence | Status |
|---|---|---|---|
| Persistent identity and authenticated Peer ID | Restart/load a profile; the same key must yield the same Peer ID, and different profiles must not share identity. | `internal/identity` and `internal/node` identity/recovery tests passed, including `TestIndependentProfilesAndLockRelease` and `TestRecoveryUsesAlternativeAndPersistsIdentity`. | PASS |
| Profile isolation and OS identity lock | Concurrent acquisition of one identity must fail; independent profiles must remain distinct; process lock must release on close. | Identity/profile tests passed under full suite and Race Detector; profile paths are test-owned. Windows locking behavior was cross-compiled but not executed on Windows. | PASS |
| Startup Wizard and saved startup configuration | Validate saved profile/invitation selection and automatic peer ports without mutating production settings. | `cmd/pornaul` startup tests and TUI wizard/config tests passed with test-owned config directories. | PASS |
| Graceful node shutdown | Stop workers, listeners, streams, and node resources without retaining live sockets. | Node start/close tests and the 60-cycle stress test's explicit shutdown passed; stress sample after shutdown had zero sockets/connections/streams and two process goroutines. | PASS |
| TCP and QUIC listener startup; OS-assigned peer ports | Start active listeners and report actual ports, with no port collision between peers. | `TestStartListenAndClose`, `TestAutomaticTCPPortsDoNotConflict`, listener diagnostics, TCP/QUIC integration, and process probe passed. | PASS |
| Saved UDP/QUIC port preference across restart | Restart the same profile and reuse its prior UDP port where available; retain identity if it is unavailable. | `TestAssignedPeerQUICPortCanBeReusedAfterRestart`, config persistence tests, and Recovery fallback tests passed. | PASS |
| IPv4 and IPv6 local operation | Exercise IPv4-only/dual-stack listeners, local IPv6 connections, and IPv4 fallback. | IPv4/IPv6 loopback and fallback tests passed. The environment had no IPv6 default route; public IPv6 is not established. | PASS |
| Headless process mode | Start and stop without TUI; expose actual listener and status. | Headless CLI process probe started, held listeners, accepted one loopback peer, and stopped. | PASS |
| Linux amd64 build | Build a static Linux executable with CGO disabled. | Build succeeded; `file` identified a statically linked ELF x86-64 executable, 40,003,671 bytes. Temporary output was removed. | PASS |
| Windows amd64 build | Cross-compile a console executable without CGO. | Build succeeded; `file` identified a PE32+ Windows console x86-64 executable, 40,146,944 bytes. No physical Windows runtime test was performed. | PASS |
| Physical Windows runtime and terminal behavior | Run the executable on Windows 10/11 and verify console input, clipboard, profiles, and shutdown. | No Windows machine was used in this pass. | NOT TESTED |

### Discovery, Control Plane, Registry, and routing candidates

| Mechanism / scenario | Conditions and expected behavior | Actual result and evidence | Status |
|---|---|---|---|
| Kademlia DHT and Routing Discovery | Local participants should find each other through the existing Pornaul DHT/discovery namespace. | `TestThreeNodesDiscoverPingAndRemainConnectedWithoutBootstrap` and related discovery/entry-point integrations passed. | PASS |
| Dynamic Bootstrap and roles | Bootstrap remains an entry-point role; disabling it should preserve identity and existing peer connection. | `TestDynamicBootstrapKeepsIdentityAndConnection`, invalid-role/concurrent role tests, and DHT role policy tests passed. | PASS |
| Control Protocol exchange and revision | Authenticated peers exchange valid state and update revisions; requests stay bounded. | Control package tests and multi-node Control State integration tests passed. | PASS |
| Malformed and oversized Control messages | Reject invalid JSON, oversized payloads, invalid peer IDs, invalid multiaddresses, and oversized hint lists. | `TestRejectsInvalidAndOversizeMessages`, `TestExchangeBoundsAndIncarnationRevisions`, and state validation tests passed. | PASS |
| Peer Registry persistence and migration | Persist bounded peer state, survive restart, preserve corrupt files, and keep identity/address timestamps separate. | Registry persistence, migration, corruption, expiry, and autosave tests passed. | PASS |
| Peerstore restoration and address trust | Restore only valid/fresh hints; do not convert indirect, stale, private, or mismatched addresses into confirmed active paths. | Recovery address provenance/age tests and Peerstore restoration integrations passed. | PASS |
| State propagation and indirect peer discovery | Learn bounded hints through authenticated peers while keeping them unverified. | `TestStatePropagationAndIndirectPeer`, indirect hint and entry-point recovery tests passed. | PASS |
| Next-Hop Routing candidates and route safety | Keep direct neighbors separate from candidates; expire stale routes and reject loops/overlong paths. | Registry route-alternative/safety and route-status tests passed. Candidates remain Control Plane metadata; no user-traffic forwarding is implemented. | PASS |
| Global peer-scale gossip/load | Exercise a large public DHT population or high-volume state propagation. | Only bounded local multi-node and unit cases ran; no public DHT load test was performed. | NOT TESTED |

### Connectivity mechanisms

| Mechanism / scenario | Conditions and expected behavior | Actual result and evidence | Status |
|---|---|---|---|
| Direct TCP and QUIC | Connect authenticated local peers over each implemented transport and exchange Ping/Control. | TCP/QUIC startup, cold join, coordination, and direct connectivity integration tests passed. | PASS |
| TCP/QUIC fallback | Provide one unusable transport address and one usable alternate; normal libp2p dialing should fall back. | `TestConnectFallsBackAcrossTransportAddressesFromOneInvitation` and IPv4 fallback test passed. | PASS |
| Universal Connect URI | Round-trip supported transports/relay endpoints; reject malformed, mismatched, oversized, private, or unsupported addresses. | `internal/config/connect_uri_test.go` suite passed, including count/size and address-scope rejection. | PASS |
| AutoNAT v1/v2 and reachability state | Unknown remains Unknown without inbound evidence; IPv4/IPv6 results and freshness remain independent. | Reachability event/state propagation and expiry tests passed. No current-run public dial-back test was performed. | PASS |
| AutoNAT WAN/public reachability | Confirm inbound TCP/UDP dial-back from independent public networks. | No WAN request or external dial-back test was run. | NOT TESTED |
| Distributed STUN local Binding | Exchange request/response through the shared QUIC socket, observe endpoint as unverified, enforce rate limits. | STUN service/node integration and rate-limit tests passed. | PASS |
| Automatic STUN provider discovery in WAN | Confirm public provider activation, remote observations, and failover between WAN peers. | No new WAN test was run; prior documented local behavior is not WAN proof. | NOT TESTED |
| Circuit Relay v2 and Control/Ping over circuits | Use an authenticated relay circuit and preserve correct connection classification. | Relay-only/local diagnostic tests, Control/Ping, AutoRelay reservation renewal, and circuit recovery tests passed. | PASS |
| Relay admission/resource limits | Exceed reservation/circuit limits, reject new work, release permits, and preserve allowed circuits. | Relay admission bounds, concurrent circuit, expiry/release/readmission, and alternative Relay tests passed. No process-wide exhaustion campaign was run. | PASS |
| WAN Relay reservations and fallback | Obtain real reservations and reconnect across independent NATs after relay/provider loss. | Not exercised during this pass. | NOT TESTED |
| DCUtR / Hole Punching | Establish a relayed local link, observe a tracer-confirmed upgrade, and retain relay fallback on failure. | The full suite's local TCP/QUIC DCUtR cases passed once; targeted failure-preserves-relay case also passed under Race Detector. This does not clear the previously documented intermittent zero-attempt/setup failure. | PASS |
| DCUtR reliability across repeated full-suite runs | Determine whether the known intermittent startup failure is fixed and reproducible. | One full suite passed. Prior intermittent failures remain unexplained; repeated CI reliability was not established. | NOT TESTED |
| Connection Coordination and automatic Recovery coordination | Use a bounded connected coordinator and signed candidates; direct QUIC succeeds locally without a manual command. | Three-peer coordination, concurrent-session deduplication, automatic Recovery coordination, coordinator ranking/fallback tests passed. The earlier documented CLI process test is not repeated here. | PASS |
| Adaptive NAT Keepalive | Verify native transport keepalive configuration without adding a duplicate application ping loop. | Existing `docs/adaptive-nat-keepalive-research.md` and pinned libp2p configuration were reviewed; no app-level keepalive implementation exists. Packet cadence was not traced in this pass. | NOT TESTED |
| Automatic Port Mapping policy and lifecycle | Fake gateways should grant only finite mappings for active listeners, handle generation changes, and remove only owned mappings. | UPnP/NAT-PMP fake-gateway and manager lifecycle tests passed. The loopback process probe had no eligible mapping listener. | PASS |
| Real router mapping behavior | Send real finite mapping requests and validate gateway-specific behavior. | No router/gateway request was made; no permanent mapping was created. | NOT TESTED |
| Network Change Detection | Feed controlled route/interface/address changes and ensure generation invalidation wakes existing recovery without tearing down live connections. | Debounce, generation, virtual interface, long-pause, and recovery-wake tests passed. | PASS |
| Actual OS network handoff/migration | Change Wi-Fi/VPN/interface/route during a live WAN connection and observe migration. | No OS network settings were changed and no real network handoff was performed. | NOT TESTED |
| IPv6 public connectivity | Connect across independent public IPv6 networks. | Only local IPv6 listener/connectivity and address-policy tests ran; no IPv6 default route was available. | NOT TESTED |

### Recovery and TUI

| Mechanism / scenario | Conditions and expected behavior | Actual result and evidence | Status |
|---|---|---|---|
| Smart Recovery backoff, jitter, and bounded concurrency | Repeated failures should use capped exponential delay, honor libp2p dial backoff, and bound simultaneous dials. | Backoff boundary, dial semaphore, black-hole deferral, new-address cooldown, and coordinator rejection delay tests passed. | PASS |
| Persistent Direct Recovery and identity | Restart a peer with persisted identity/Registry and recover a previously authenticated peer. | Persisted direct connection, selected endpoint, identity, and shutdown autosave integration tests passed. | PASS |
| Persistent Rendezvous / DHT refresh | Refresh an expired or changed endpoint through an available DHT peer with bounded lookup cadence. | `persistent_rendezvous_test.go` coverage for DHT refresh, cooldown, freshness, and alternative entry point passed. | PASS |
| Distributed Entry Points | Recover through an ordinary peer after the original entry peer stops. | Local integration and user-reported WAN checks passed; scope of WAN evidence is limited to the reported machines. | PASS |
| Long-Term Recovery and stale endpoints | Keep identity history but do not dial expired addresses; use bounded DHT refresh for eligible peers. | Timestamp boundary, stale hint, six-day historical endpoint, and bounded rotation tests passed. | PASS |
| Cold Join | Fresh identity/empty Registry joins through any supplied supported entry peer, including Relay where available. | Ordinary peer, no-entry-then-alternative, identity mismatch, TCP/QUIC, and circuit cold-join tests passed. | PASS |
| Bootstrap/coordinator/relay disappearance and return | Stop a helper and use an alternative path; retain established connections where possible. | Local alternative coordinator/relay and no-bootstrap tests passed. Five additional scenarios are user-reported WAN PASS above; no new WAN event was induced here. | PASS |
| Full permanent partition/no reachable peer | Recovery should report no usable entry and remain bounded until new hints arrive. | No-entry waiting and bounded retry logic tests passed. A long-duration all-paths-down process soak was not run. | PASS |
| Overview, Peers, Routes, DHT, Events, Settings | Render correct local Snapshot distinctions, roles, events, candidates, and active connections. | TUI package suite passed; Snapshot, address trust, event history bound, and role control tests passed. | PASS |
| Keyboard navigation and responsive layout | Navigate tabs/lists, resize, preserve selection, and keep command mode separate. | Keyboard/model, layout/resize, selected-peer persistence, and wizard input tests passed. | PASS |
| Topology history, animation, pause, and timers | History defaults off; one timer chain advances visible animation; pause freezes and resume restores phase. | Topology tests passed for filtering, fade, marker movement with a fixed Snapshot, one-tick lifecycle, pause/resume, and hiding inactive peers. A prior v0.5.11.10.2 multi-process PTY run recorded visible marker movement. | PASS |
| Topology process resource comparison | Compare resident resource use with active animated Topology versus ordinary TUI. | The current short process probe measured Headless and TUI Overview. PTY automation did not reliably verify tab selection for the resource window; no Topology RSS/CPU value is claimed. | NOT TESTED |
| Connect Link create/parse/import | Create bounded invitations from supported confirmed endpoints; preserve manually supplied endpoints as Unverified. | URI round-trip, wizard import, TUI manual invitation, and endpoint validation tests passed. | PASS |

## Stress test results

### Circuit recovery: 60 total expiry/recovery cycles

`TestRecoveryDialsCircuitWithoutOwnReservation` ran with one Relay, one reservation-holding peer, and one outgoing peer. The Relay used `MaxReservations=1`, `MaxCircuits=3`, and a **3-second test circuit duration**. Hole Punching was disabled. The client had no local reservation. Ten cycles warmed the system; fifty following cycles were measured. Each expired circuit had to be replaced through Recovery, followed by a successful libp2p Ping. The Relay had to retain one reservation and at most one active circuit throughout.

| Checkpoint | Goroutines | Heap alloc / in-use / heap sys | FD / socket FD | Connections / streams | Registry peers / neighbors / routes | Recovery candidates | Relay reservations / circuits |
|---|---:|---:|---:|---:|---:|---:|---:|
| After 10 warm-up cycles | 229 | 5.39 / 8.65 / 15.30 MiB | 13 / 7 | 6 / 14 | 6 / 6 / 6 | 6 | 1 / 1 |
| 10 / 50 measured | 229 | 6.13 / 8.11 / 15.30 MiB | 13 / 7 | 6 / 14 | 6 / 6 / 6 | 6 | 1 / 1 |
| 20 / 50 | 229 | 6.29 / 8.23 / 15.24 MiB | 13 / 7 | 6 / 14 | 6 / 6 / 6 | 6 | 1 / 1 |
| 30 / 50 | 232 | 3.71 / 7.24 / 15.27 MiB | 13 / 7 | 6 / 14 | 6 / 6 / 6 | 6 | 1 / 1 |
| 40 / 50 | 229 | 4.43 / 7.92 / 15.24 MiB | 13 / 7 | 6 / 14 | 6 / 6 / 6 | 6 | 1 / 1 |
| 50 / 50 | 229 | 4.52 / 7.52 / 15.27 MiB | 13 / 7 | 6 / 14 | 6 / 6 / 6 | 6 | 1 / 1 |
| After explicit closure of all 3 nodes and GC | 2 | 2.72 / 6.46 / 16.09 MiB | 6 / 0 | 0 / 0 | 0 / 0 / 0 | 0 | 0 / 0 |

The measured 50 cycles completed in about 150 seconds; the test, including warm-up and setup, passed in 185.64 seconds. The observed goroutine count varied by at most +3 during the measured interval and returned to two after explicit node shutdown. FD, socket, connection, stream, Registry, candidate, reservation, and circuit values were stable at checkpoints. This is evidence against accumulation in this specific local Relay recovery path, not a general proof of zero leaks under arbitrary workloads.

System disk/RAM/swap were recorded before resource-intensive work, during the full suite, and after cleanup. The stress test itself samples after warm-up and during measured checkpoints, then after explicit shutdown; it does not capture a separate per-process heap/FD sample before starting the first node. The final process sample matches the test process after all node-owned sockets and workers were stopped.

The shell reported about 5.96 seconds user CPU and 2.09 seconds system CPU for the isolated test invocation (about 4% of one core over the wall interval). During the full suite, spot samples of the `node.test` RSS were 24–39 MiB; these are samples, not a peak-RSS profile.

### CLI resource smoke sample

One static Linux binary was used for a short, loopback-only two-process smoke probe. It used explicit temporary identities, `-relay-mode disabled`, `-stun-mode disabled`, and loopback TCP/QUIC listeners. Loopback is ineligible for Automatic Port Mapping; no gateway discovery or mapping was requested. The sample period was 3–5 seconds per mode, so these are startup/window observations, not a benchmark.

| Mode and window | Sampled RSS mean / window max | FD / socket FD | Threads | CPU sample |
|---|---:|---:|---:|---:|
| Headless, no peer (run A) | 19.2 / 19.3 MiB | 8 / 2 | 13 | 0.36% |
| Headless, one authenticated local peer (run A) | 21.2 MiB mean | 8 / 2 | 13 | 0.21% |
| TUI Overview, one authenticated local peer (run A) | 25.4 / 25.5 MiB | 11 / 2 | 14 | 0.21% |
| Headless, no peer (run B) | 19.7 / 19.7 MiB | 8 / 2 | 13 | 0.71% |
| Headless, one authenticated local peer (run B) | 19.7 / 21.7 MiB | 8 / 2 | 13 | 0.00% |
| TUI Overview, one authenticated local peer (run B) | 17.1 / 17.5 MiB | 11 / 2 | 15 | 0.21% |

Short-window RSS varied between runs and is not sufficient to conclude the TUI has lower or higher steady-state heap/RSS than Headless. Runtime heap/goroutine mode comparisons were not available from the external process probe. Topology-specific process resource sampling remains **NOT TESTED**; unit and prior PTY evidence verifies the animation tick and visible motion, but not its RSS/CPU overhead.

## Security and robustness audit

| Area | Conditions and expected behavior | Actual result and evidence | Status |
|---|---|---|---|
| Identity mismatch / forged Peer ID | Reject a remote state or dial result that does not authenticate as the claimed Peer ID. | Control validation and cold-join mismatch tests passed. | PASS |
| Address spoofing and provenance | Keep authenticated, observed, indirect, historical, and Unverified endpoints distinct; do not promote private/loopback hints to public. | Address policy, reachability, export filtering, Connect URI, and Registry provenance tests passed. | PASS |
| Malformed and oversized input | Reject invalid JSON, large Control payloads, candidate floods, invalid IDs, malformed or oversized Connect Links. | Control, coordination, and config input-boundary tests passed. | PASS |
| Replay and freshness | Reject stale state revisions/offers; enforce nonce/session TTL and endpoint expiry. | Incarnation/revision, signature/session binding, coordination expiry, Registry TTL, and routing hint expiry tests passed. | PASS |
| Rate and concurrency limits | Bound STUN source rates, active coordination sessions, Recovery dials, Relay admissions, and Registry size. | Per-source STUN rate tests, duplicate coordination session tests, Recovery semaphore tests, Relay concurrent admission tests, and Registry bounds passed. | PASS |
| Context cancellation and worker shutdown | Cancel blocked discovery/recovery/coordination and close owned streams/circuits. | Cancellation tests plus the 60-cycle explicit shutdown/resource sample passed. | PASS |
| Private keys and credentials in repository/output | Do not track access files or emit private key material in logs/errors/export. | Tracked-path and content scans found no research-access files, identity-key paths, private-key blocks, or common token markers; source inspection found no obvious private-key serialization in log/UI/error paths. Identity tests use temporary keys. | PASS |
| Automatic mappings in tests | Do not contact real gateways or leave mappings from automated tests. | Gateway behavior is tested through fake adapters; the CLI process probe listened only on loopback, which is filtered as ineligible. No actual router request was made. | PASS |
| Fuzzing and long-duration hostile-input soak | Fuzz arbitrary multi-protocol streams and run an extended hostile message/dial soak. | Not run in this pass. | NOT TESTED |

The repository scan is a bounded static review, not a formal security audit or fuzzing campaign.

## Commands actually run

```sh
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -count=1 -timeout 600s ./...
GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./...
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 -timeout 300s -count=1 ./internal/node -run 'TestReachabilityManagerConcurrentSnapshots|TestConcurrentSTUNPolicySnapshots|TestRelayAdmissionBoundsConcurrentCircuits|TestAutoRelayReservationsSurviveOneRelayFailure|TestRecoveryDefersCoordinationForLibp2pBackoffAndUDPBlackHole|TestCoordinatorRejectionRechecksAfterMaterialTargetHintChange|TestLocalDCUtRFailurePreservesRelay'
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 -timeout 180s -count=1 ./internal/control ./internal/coordination
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 -timeout 180s -count=1 ./internal/identity ./internal/config
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 -timeout 180s -count=1 ./internal/tui -run 'Topology|ConnectCommandImports|WizardPeerFlowAccepts|Snapshot|EventHistory|Role'
GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 -timeout 180s -count=1 ./internal/portmapping ./internal/stunservice
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=450MiB go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-v0512-resource-probe ./cmd/pornaul
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=450MiB go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-v0512-resource-probe ./cmd/pornaul
git diff --check
```

Both temporary build outputs and the process-probe identities/Registries were removed. At report time, `/` retained 31 GiB free and `/tmp` returned to about 5.8 MiB used. No Go cache was removed.

## Findings, remaining issues, and readiness

- **v0.5.12.1 source defects:** Control State allowed up to 64 addresses while Registry rejected states above its 16-address storage cap; the Registry now validates the protocol bound and stores at most 16. PRNL's event-only reachability view could expire before libp2p's retained state; a guarded periodic reconciliation and network-generation invalidation are now covered by focused tests. See the WAN report for evidence and limits.
- **Test improvement:** `TestRecoveryDialsCircuitWithoutOwnReservation` now logs runtime heap, goroutines, Linux FD/socket counts, connections, streams, Registry/route counts, Recovery candidates, and Relay reservation/circuit counts at checkpoints and after explicit shutdown. The test remains 10 warm-up plus 50 measured cycles and retains its existing assertions.
- **Known release blocker:** intermittent local DCUtR startup/setup failures from earlier runs remain unexplained. One passing run does not clear the blocker; do not weaken assertions or infer production reliability.
- **WAN evidence:** five earlier user-reported scenarios are recorded separately above. The additional v0.5.12.1 three-machine findings, confirmed code defects, and remaining unverified scenarios are documented in [wan-connectivity-stabilization-report.md](wan-connectivity-stabilization-report.md).
- **Not established:** arbitrary NAT/CGNAT traversal, real AutoNAT dial-back, WAN Relay/DCUtR, real gateway behavior, public IPv6, broad peer-scale load, physical Windows behavior, prolonged all-path outage behavior, or resource overhead of active animated Topology.
- **Data Plane readiness:** the Control Plane has broad local unit and integration coverage, including bounded Relay recovery and shutdown. It is **not declared fully stable** while the DCUtR blocker and external network coverage remain open. No Data Plane work should start from this report alone.

## Recommended manual follow-up

Use the same isolated profiles and three machines already used by the user. Record the exact binary hash, peer IDs, actual active endpoints, connection type, Ping result, Recovery strategy/error, and timestamps. Repeat the five reported scenarios only if the user wants confirmation against a new candidate hash. Keep external traffic to short functional checks; do not load-test public WAN peers. Do not classify a direct path as DCUtR unless the libp2p tracer reports DCUtR success.
