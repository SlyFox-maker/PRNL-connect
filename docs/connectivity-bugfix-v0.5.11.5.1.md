# Connectivity Bugfix v0.5.11.5.1

**Status:** source audit and local regression checks; WAN retest blocked by the shared-network peer scope. No merge, push, or release is part of this work.

This document records the investigation of the v0.5.11.5 WAN findings. It distinguishes confirmed code defects from expected libp2p behavior and from questions the available observations cannot settle.

## Scope and safety boundary

The investigation covered the port-mapping lifecycle, initial network-generation handling, coordinator rejection cache, recovery candidate state, connection-close notifications, AutoNAT state semantics, and the available WAN observations. It did not alter the NetworkID, add network membership controls, scan addresses, or initiate new WAN diagnostics.

The configured DHT uses the shared NetworkID `pornaul-main`. As required, the authorized runtime scope is machines A, B, and C only. The current runtime automatically discovers and can dial peers from that shared DHT; there is no supported CLI setting that confines Discovery and Recovery to an allowlist of those three identities. Further WAN runs would therefore risk initiating diagnostics against unknown participants. Those runs are marked **BLOCKED**; no unknown peer was intentionally probed for this task.

## Findings

### Connection closure

The prior WAN report recorded an authenticated TCP connection and successful Ping before the connection later closed. The earlier run did not capture the connection count, stream count, or close timing at the event, so it does not establish whether the event came from the remote endpoint, a transport, a resource policy, or a network interruption.

Source inspection found no application path that intentionally closes an individual production peer connection during ordinary recovery. The application closes a peer connection only through overall host shutdown; the local route-probe connection is separately scoped. The default libp2p connection manager and resource manager remain enabled. A disconnect notification exposes the connection and statistics but not the transport's close cause. The implementation therefore adds only available context—transport, direction, age, active stream count, and limited status—and labels the cause unavailable. It does not claim to diagnose the WAN close or attribute it to NAT, Recovery, keepalive, or a resource manager.

**Result:** no root cause for the historical TCP close was established. A future controlled run needs event timestamps and connection diagnostics from both endpoints at the time of closure.

### AutoNAT and reachability

The current host enables AutoNAT v2 and the standard bounded AutoNAT v1 service. In the previously recorded three-node run, VPS C reported global `public`, while family-specific evidence was still `unknown`; participant A reported global `private` and no confirmed family-specific public address. A successful outbound dial, a finite router mapping, or an Identify observation is not inbound-reachability proof. Per-address `Unknown` is correct when no current positive or negative check for that address has completed. Small networks may not provide enough independent AutoNAT dial-back observations for every address family.

No reachability threshold was changed, and no bootstrap, STUN, or relay role is used to force a public result. The existing logs do not establish an AutoNAT integration defect in v0.5.11.5.1.

### Coordinator rejection and recovery

The existing coordinator negative cache suppressed repeated target/coordinator pairs with bounded backoff. A confirmed gap was that it did not reconsider a rejected pair when the target's material dial information changed. This could leave a previously unsuitable coordinator suppressed after the target learned a new address.

The cache now fingerprints the target record's revision, incarnation, provenance, confidence, connection history, declared addresses, and recent successful addresses. A material change can schedule a bounded re-evaluation. Identical repeated DHT hints do not change the fingerprint; repeated changes cannot bypass the 45-second per-pair recheck cooldown; prior failure history is retained. No recovery worker, concurrency cap, address policy, or libp2p backoff is bypassed. Registry records and offline peers are not deleted.

This fixes stale negative-cache behavior in source. It does not guarantee that a coordinator is connected to the target, and the shared-DHT WAN behavior was not retested.

### Port mapping lifecycle

Two lifecycle issues were confirmed in source:

1. The node created the port-mapping manager with a detached background context. Node cancellation therefore did not directly cancel its worker; cleanup depended on a later explicit manager close.
2. The first network-monitor sample is a baseline, not a network transition. It nevertheless called `Refresh`, which could clear a mapping established during host startup and trigger an unnecessary second gateway request.

The manager now uses the node lifecycle context. Cancellation reaches its worker, which stops notification and best-effort removes only its own tracked finite leases. The initial network sample now sets the baseline generation and refreshes candidates without invalidating mappings. A later actual generation change continues to invalidate stale mapped-address hints and initiate rediscovery. Finite leases retain their configured upper bound and are allowed to expire after a network-generation change; an abrupt process exit can likewise leave a finite lease until its expiry.

These are local lifecycle changes only. No real router request was performed by the new automated regression tests, and no firewall or router configuration was changed.

### Registry and display

Recovery keeps offline peer records and address provenance; source inspection did not support deleting records as a remedy. This patch does not alter Network Inspector ordering or promote local, observed, or historical hints to confirmed public endpoints. The separate address-display investigation remains documented in [Real Network Testing](real-network-testing.md).

## Changes and regression coverage

- Bind Automatic Port Mapping to the node context and test cleanup after parent cancellation.
- Avoid re-mapping on the initial network-generation baseline using a fake gateway test; the test does not send packets to a router.
- Reconsider cached coordinator rejection after a material target-hint change while retaining a cooldown and prior failure count.
- Add disconnect event context without inventing a close reason.
- Keep AutoNAT and reachability security semantics unchanged.

The application display version is `0.5.11.5.1`. No dependency or wire-protocol change is intended.

## WAN validation status

The prior v0.5.11.5 WAN findings are recorded in [WAN Integration Testing v0.5.11.5](wan-integration-testing-v0.5.11.5.md). They are limited to those machines and conditions. For this bugfix, the following repeat runs were blocked before execution because they would interact with unapproved peers on `pornaul-main`:

- Repeat TCP/QUIC stability and disconnect-cause capture on A/B/C.
- Observe AutoNAT and external UDP endpoints on A/B/C.
- Exercise NAT-PMP lease renewal and shutdown cleanup on the live gateway.
- Exercise Recovery around coordinator loss and restart.
- Repeat coordination and address stability checks.

No PASS is claimed for those scenarios. No SSH connection, remote process, or live router mapping was started or altered during this bugfix continuation.

## Persistent Rendezvous recommendation

**Not ready to advance.** Keep current bounded registry and Recovery behavior. Before designing Persistent Rendezvous, first obtain a safe A/B/C-only test mode or run a supervised test where all peers in the shared DHT are explicitly in scope. Then capture reproducible address/connection timelines across restart and temporary coordinator loss. The current evidence is insufficient to choose persistence lifetimes or claim a need for a new rendezvous mechanism.

## Validation

Commands ran with the existing Go build and module caches, `GOMAXPROCS=1`, `-p 1`, and `GOMEMLIMIT=600MiB` because available RAM was constrained. At the start of the check, `/` had 33 GiB free and `/tmp` tmpfs had 3.5 GiB free. No cache was cleared or copied.

- Targeted regression tests passed:
  `GOPROXY=off GOSUMDB=off GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -count=1 -run 'TestCoordinatorRejectionRechecksAfterMaterialTargetHintChange|TestInitialNetworkBaselineDoesNotRecreatePortMappings|TestConnectionCloseDiagnosticReportsContextWithoutInventingCause|TestDisconnectedEventShowsConnectionContextAndUnreportedCause|TestManagerParentCancellationRemovesOwnedLiveMappings' ./internal/node ./internal/portmapping ./internal/tui`
- Targeted Race Detector checks passed with the same package and test selection using `go test -race -p 1 -count=1`.
- Exact Race Detector command:
  `GOPROXY=off GOSUMDB=off GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 -count=1 -run 'TestCoordinatorRejectionRechecksAfterMaterialTargetHintChange|TestInitialNetworkBaselineDoesNotRecreatePortMappings|TestConnectionCloseDiagnosticReportsContextWithoutInventingCause|TestDisconnectedEventShowsConnectionContextAndUnreportedCause|TestManagerParentCancellationRemovesOwnedLiveMappings' ./internal/node ./internal/portmapping ./internal/tui`
- Full serial suite passed:
  `GOPROXY=off GOSUMDB=off GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -timeout 600s ./...`
- Linux amd64 build passed:
  `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=600MiB GOPROXY=off GOSUMDB=off go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-v0.5.11.5.1-build-check ./cmd/pornaul`
- Windows amd64 cross-build passed using the same output path and flags with `GOOS=windows`. The output was verified as a PE32+ x86-64 console executable. The single temporary binary was removed after verification.
- `git diff --check` passed.
- `go mod tidy -diff` was attempted with `GOPROXY=off`. It could not finish because `go.uber.org/mock`, `golang.org/x/tools`, and a historical `golang.org/x/crypto` module version were not present in the existing module cache. No dependency was changed; network module downloads were not attempted.

WAN validation remains blocked as explained above. The local tests do not claim NAT/CGNAT reachability, mapping behavior on a real gateway, or WAN recovery.
