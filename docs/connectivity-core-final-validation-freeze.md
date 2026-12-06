# Connectivity Core — Final Validation & Freeze

Date: 2026-12-05
Validated source base: `e3c8040f7e008ffed8c80600baa4428c6bf5906e` on `main`
Scope: final bounded architecture review and validation before future v0.6 planning. This report does not approve a public release or start v0.6.

## Decision

**Connectivity Core Freeze: READY WITH DOCUMENTED FOLLOW-UP ITEMS.** The reviewed source has the boundaries needed for a separate Multi-Transport/Data Plane design, and the required Linux validation passed. The test failure found during the first full-suite attempt was isolated to a test fixture constructing a Unix socket path longer than the platform limit; the fixture now uses a short OS temporary path and has a regression check. Production behavior was not changed.

Freeze means stabilizing the current architecture and its interfaces. It is not a security certification, proof of universal connectivity, or public-release approval. The DCUtR integration-test instability and the release gates in [Known Issues](known-issues.md) remain open. v0.6 work still requires joint architecture review and a separate task.

## Evidence classes

### User-reported physical field tests

The user reports these successful outcomes on physical machines:

| Participants / network | Reported outcome | Details not supplied |
|---|---|---|
| Arch Linux ↔ PRNL Ubuntu, Mexico ↔ Russia | WAN connection succeeded in both initiation directions | Exact build/revision, transport, IP family, Direct/Relay path, NAT type, endpoint, RTT, and invitation flow |
| Windows ↔ PRNL Ubuntu | WAN connection succeeded in both directions | Exact build/revision and all path details listed above |
| Participant using mobile Internet | Connection succeeded | Carrier, topology, transport, path type, and NAT behavior |
| Another physical computer at a different home using Totalplay | Connection succeeded | Exact path, transport, NAT behavior, and build revision |
| Real-network P2P Chat | Worked | Exact pair, transport/path, message/ACK trace, and build revision |

These are attributed user reports, not experiments performed in this task. They establish successful examples only. They do not establish that all cases used Direct connectivity, that each path traversed NAT, that every transport was used, or that the software works with arbitrary NAT/CGNAT. No extra WAN, SSH, VPS, or STUN experiment was performed for this final checkpoint.

### User-reported automated Windows compatibility checks

The user-provided task context reports prior automated confirmation of Windows UPnP gateway discovery, two temporary mapping creations, local TCP connectivity, Control/Ping/bidirectional Chat ACK, identity/settings/Peer Registry persistence, profile discovery with incomplete profiles, Windows profile deletion while retaining an exclusive identity lock, self-invite rejection, and cancellation of concurrent gateway probes. This is retained as user-reported prior evidence; it was not rerun or independently inspected as a Windows test log in this task.

### Automated checks run in this task

All commands used the existing persistent Go caches. Go compilation/tests were serialized with `-p 1`, `GOMAXPROCS=1`, disk-backed `TMPDIR`/`GOTMPDIR=/var/tmp`, and bounded Go memory. No cache was copied or cleared.

| Check | Result |
|---|---|
| Focused long-path regression: `TMPDIR=/var/tmp GOTMPDIR=/var/tmp GOMAXPROCS=1 GOMEMLIMIT=800MiB go test -p 1 ./cmd/pornaul -run '^TestInteractiveInviteV3AutomationCLIAndIPCWorkflow$' -count=1` | PASS |
| Full Go suite: `TMPDIR=/var/tmp GOTMPDIR=/var/tmp GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 -count=1 -timeout 900s ./...` | PASS; `internal/node` completed in 271.785s |
| Vet: `TMPDIR=/var/tmp GOTMPDIR=/var/tmp GOMAXPROCS=1 GOMEMLIMIT=1200MiB go vet -p 1 ./...` | PASS; no diagnostics |
| Race: `TMPDIR=/var/tmp GOTMPDIR=/var/tmp GOMAXPROCS=1 GOMEMLIMIT=1400MiB go test -race -p 1 -count=1 -timeout 480s ./internal/chat ./internal/control ./internal/coordination ./internal/identity ./internal/invite ./internal/localapi ./internal/portmapping` | PASS |
| Concurrent Core lifecycle/recovery Race subset: `TMPDIR=/var/tmp GOTMPDIR=/var/tmp GOMAXPROCS=1 GOMEMLIMIT=1400MiB go test -race -p 1 -count=1 -timeout 600s -run '^(TestStartListenAndClose|TestControlRemoteStateLifecyclePreservesRegistryAcrossDisconnect|TestInteractiveV3ObservationIdentityConcurrentInitialization|TestRecoveryDefersCoordinationForLibp2pBackoffAndUDPBlackHole|TestNetworkChangeMonitorDebouncesAddressAndRouteChanges|TestNetworkChangeMonitorReportsIPv4AndIPv6RoutesIndependently|TestReachabilityManagerConcurrentSnapshots|TestReachabilityControlPropagationAndShutdown|TestAutoRelayReservationsSurviveOneRelayFailure|TestAutoRelayConsidersAlternativeAfterReservationRefusal|TestRecoveryDialsCircuitWithoutOwnReservation|TestDiscoveryMetadataConcurrentSnapshotAndShutdown|TestInteractiveCheckCancelsRecoveryDialForSamePeer|TestRelayAdmissionBoundsConcurrentCircuits)$' ./internal/node` | PASS |
| Research harness: `python -B scripts/test_research_harness.py` | PASS: 25 tests, one skipped because the Windows environment-isolation check applies only on Windows |
| First full-suite attempt | FAIL only in the local CLI/IPC test because `t.TempDir()` plus the profile suffix exceeded the Unix socket path limit. Corrected the test fixture to use `os.MkdirTemp("", "p-")` and cleanup; focused test and complete suite then passed. No production IPC limits or behavior were changed. |

Linux and Windows amd64 builds, PE/ELF metadata, SHA-256, VCS revision and final artifact sizes are recorded below after the final local checkpoint build.

## Bounded architecture review

This review checked the listed lifecycle and trust boundaries against current source, existing regressions, and the historical subsystem map in [Connectivity Core Architecture](architecture/connectivity-core.md). It is not a line-by-line formal security audit.

| Area | Current contract / audit result | Remaining boundary |
|---|---|---|
| Host lifecycle and identity | One persistent profile identity owns one libp2p Host. Startup validates identity and configured hints; shutdown cancels the Core context, waits for owned workers, then closes discovery/services/mappings/Host. Profile locks prevent two Cores using one identity. | Process crash behavior is covered by OS-backed lock implementations and tests; no new crash-injection experiment was run. |
| Profiles and startup | Profile settings and registry remain profile-local; Startup enumerates persisted profiles without creating incomplete data. Profile choice does not create a second Host for a running profile. | Windows filesystem behavior still requires exact-build native lifecycle validation. |
| Windows profile deletion | Unix detaches the selected directory under a held lock then removes it. Windows removes contents while holding the lock because an open lock prevents directory rename; it retains only the lock file/container, which is not selectable without profile settings. Path containment, symlink rejection, active-lock refusal and neighbor preservation are represented in source/tests. | Windows-specific implementation was reviewed and cross-built, not executed on Windows in this task. A stale empty lock container may remain by design. |
| DHT and discovery | libp2p Kademlia `ModeAutoServer` follows its reachability policy independently of Bootstrap role. DHT discoveries, persistent Peer Registry hints and authenticated live Neighbor state are separate bounded data. | No reachable entry path means initial discovery cannot be guaranteed; small networks may retain Unknown reachability. |
| Control Protocol | `/pornaul/control/1.0.0` runs over authenticated libp2p streams with bounded JSON/deadlines; remote identity is tied to the stream. Remote State lifecycle is bounded to authenticated active peers; offline Registry metadata remains separate. | Remote declarations and observations are not proof of public reachability. |
| Recovery and address policy | One cancellable Recovery worker applies per-peer state/backoff and bounded concurrency while retaining libp2p dial ranking/backoff. Fresh/validated addresses are dial hints; address policy distinguishes provenance and local/virtual ranges. Connection state is established only from actual authenticated libp2p connections. | Long total isolation and recovery with every prior path unavailable remain unproven and cannot be guaranteed. |
| Network changes and shared sockets | Network generation changes invalidate stale external observations, sessions and mappings as appropriate; shared QUIC socket provenance is tracked for candidate policy. | Real-world interface churn, suspend/resume, and some multi-interface combinations remain follow-up validation. |
| AutoNAT and reachability | AutoNAT v1 service and v2 are enabled through libp2p; the Reachability Manager consumes native events and confirmed address results. Identify observations remain unverified candidates. Bootstrap role or outbound success does not imply inbound accessibility. | AutoNAT depends on available service peers; Unknown is a valid outcome. The user field matrix does not provide per-address AutoNAT detail. |
| Port mapping | PCP/NAT-PMP/UPnP are integrated with bounded finite leases, ownership checks, refresh and cleanup. Gateway discovery uses the OS-selected route and normalized IPs; diagnostics expose protocol-specific failure reasons. No firewall/router configuration is edited by PRNL. | Real PCP-capable gateway support is not established. Router behavior and mapping do not prove inbound reachability. |
| Relay and admission | Stock Circuit Relay v2/AutoRelay are used; relay role policy, reservations, service readiness and actual relayed connections remain distinct. Resource limits and admission are bounded; clients can try alternatives. | Relay availability depends on reachable candidates and relay capacity; broad WAN behavior is not certified. |
| Hole Punching | Stock libp2p DCUtR and tracer events distinguish a confirmed hole-punch result from an ordinary direct connection; Relay remains a fallback. | Intermittent DCUtR integration test instability remains KI-01 and blocks public reliability claims. User field success does not identify whether DCUtR was used. |
| Candidate collection and coordination | Candidates carry source/freshness/socket/network-generation context and are validated before use. Coordination uses signed, bounded offers; coordinator does not assert target reachability. Invite candidates remain hints and require an authenticated dial to the expected Peer ID. | Some long-lived manual invitation flows need signed updates/out-of-band handoff. The historical `peer-assisted-response-rejected` cause is unresolved. |
| STUN | Distributed STUN uses existing sockets; External STUN is a last-resort, policy-gated candidate source, sequential and bounded under a shared cap. Russian providers require separate permission and remain denied by default. A response is an observation, not proof of reachability. | External services and local observations cannot guarantee a hole punch. No provider was queried during this task. |
| Clock resilience and invites | Validated local session deadlines use monotonic elapsed time where implemented. Interactive Invite v1/v2 compatibility and v3 session/proof/replay checks are preserved; signed values are not re-dated. Noise-first preference does not relax TLS or QUIC verification. | TLS/QUIC certificate validity, persisted freshness and several protocol expiries still depend on wall clock; changed-clock and suspend/resume behavior are not established. |
| TUI, Automation CLI and IPC | TUI consumes Core snapshots/events. Automation commands use the running profile's local IPC, not a second Core. Linux uses a private Unix socket; Windows uses a user-restricted Named Pipe. Messages/deadlines/concurrency/rates are bounded. | This task tested Linux runtime only. User-reported Windows connectivity is not a substitute for exact Windows profile/IPC/stop/persistence tests. |
| P2P Chat | Chat uses the existing authenticated Host with bounded payload, history, rate and stream limits; ACK comes from the peer application. No durable history, offline queue, transit forwarding or generic user Data Plane exists. | User reports real-network Chat success, but no path/build/trace details were supplied. WAN bulk throughput remains unmeasured. |
| Core/Data Plane boundary | Identity, discovery, routing metadata, Control, invite/coordination and bounded Chat are separate from any future per-hop data transport. Route candidates do not forward traffic. | Xray/VLESS, Exit/Transit, multi-hop forwarding, VPN, aggregation and egress selection are not implemented and are out of scope. |

### Windows compatibility commits reviewed

The five commits after the previous local main (`4b452c8`, `df64f58`, `1418152`, `1152c40`, `e3c8040`) were reviewed. The gateway changes normalize Windows IPv4-mapped route addresses and make gateway/protocol discovery failures observable and bounded; harness changes add readiness deadlines, route normalization, SSH alias handling, measured SSH control latency and sanitized errors; profile changes restore saved startup settings, stabilize profile discovery and split deletion by OS; invite/TUI changes provide explicit self-invite rejection. No `go.mod` or `go.sum` change is present in this commit range. The Linux full suite and cross-builds passed; platform-specific runtime is not inferred from those results.

## Physical field result matrix

The following matrix preserves only what the user reported. Unknown cells are intentionally left unknown.

| Direction / setup | Connection | Chat | Direct or Relay | Transport / family | Candidate or invite source |
|---|---|---|---|---|---|
| Arch Linux → PRNL Ubuntu | Reported success | Real-network Chat reported successful overall | Unknown | Unknown | Unknown |
| PRNL Ubuntu → Arch Linux | Reported success | Real-network Chat reported successful overall | Unknown | Unknown | Unknown |
| Windows → PRNL Ubuntu | Reported success | Real-network Chat reported successful overall | Unknown | Unknown | Unknown |
| PRNL Ubuntu → Windows | Reported success | Real-network Chat reported successful overall | Unknown | Unknown | Unknown |
| Mobile network participant | Reported connection success | Unknown | Unknown | Unknown | Unknown |
| Separate physical computer over Totalplay | Reported connection success | Unknown | Unknown | Unknown | Unknown |

## Freeze conditions and open items

The Core is suitable to serve as the architecture baseline for a separately reviewed next-stage design because this audit found no confirmed critical source defect and the bounded local validation passed. The current freeze does not close:

- KI-01 DCUtR integration-test instability.
- KI-02/KI-05 general NAT/CGNAT and representative multi-network validation.
- KI-03 invitation candidate freshness and manual signed-update handoff.
- KI-04 long simultaneous isolation / zero-known-path rejoin.
- KI-06 historical peer-assisted rejection root cause.
- KI-07 real PCP mapping on an explicitly PCP-capable router.
- KI-08 exact current-binary Windows runtime lifecycle, despite user-reported physical Windows WAN/Chat success.
- KI-09 optional portable Windows Terminal kit on a clean host.
- KI-10 client-specific terminal clipboard behavior.
- KI-17/KI-18 test-only throughput-agent failure and unmeasured WAN throughput.
- KI-21/KI-22 changed clock and suspend/resume cases.

These items prevent broad production/reliability claims, not architecture stabilization. The exact current binary has not been run on physical Windows by this task. No public release is recommended until the applicable release blockers are resolved.

## Updated engineering policy

`AGENTS.md` now requires Cross-Platform First design: Linux and Windows are equal targets, common logic is shared, OS-specific implementations are isolated behind shared contracts, and every change assesses both platform behaviors. Relevant platform tests and architecture-checkpoint cross-builds are required; cross-compilation is not runtime evidence. The existing risk-based validation policy and resource limits remain in force.

## Graphify and final artifacts

The scoped Graphify workflow passed after the indexed source and documentation updates:

- Scope check: 259 inputs (167 Go, 89 Markdown, 3 Python), 3,966,655 bytes.
- Current graph: 3,944 nodes, 10,927 edges, 191 communities, 5,544,239 bytes.
- Interactive HTML: `/home/sly/PRNL Connect/graphify-out/graph.html`, 4,519,794 bytes.
- Freshness: `CURRENT`, all 259 input hashes match the working tree.

Final root binaries are built sequentially after the local checkpoint with `CGO_ENABLED=0`, `-p 1`, and `-trimpath`; their PE/ELF inspection, embedded VCS revision, sizes, and SHA-256 values are reported with the task completion summary. They and Graphify outputs remain ignored by Git.
