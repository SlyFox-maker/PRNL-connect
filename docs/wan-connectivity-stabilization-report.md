# v0.5.12.1 Real WAN Integration & Connectivity Stabilization

**Status:** WAN investigation continued with the user's confirmation that previously unknown DHT peers belong to their own older test profiles. Controlled active experiments targeted only the three authorized machines. This is an investigation candidate, not a release.
**Branch:** `feature/real-network-stabilization`
**Baseline runtime:** v0.5.11.10.2, source commit `1f3e14bda95f532ca8df9dfb9e24c0600b4be547`.
**Source under test on Arch:** local working-tree build containing the fixes described below. The VM and VPS2 continued to use the existing v0.5.11.10.2 binary; no source transfer or remote build was performed.
**Research date:** 2026-11-30.

## Scope and safety

The three controlled nodes were Arch Linux, the Pornaul VM behind NAT, and public VPS2. The existing network and profiles were used. After the initial run exposed old profile peers, the user confirmed those identities were theirs and explicitly authorized continuing tests among the three controlled machines. Normal DHT discovery and background Recovery to those old profiles were allowed; targeted diagnostics were kept to the controlled nodes. No allowlist, private DHT, or alternate Network ID was introduced.

SSH was used only to inspect and control the two research machines and their task-owned PRNL processes. The test traffic itself used PRNL transports. No firewall, router, route, system service, UPnP setting, or unrelated mapping was changed. No additional port was opened. The task binaries and profiles remained outside the repository.

## Controlled nodes and runtime

| Node | Runtime and endpoint observations | Resulting connection observations |
|---|---|---|
| Arch | Linux amd64, task-owned profile `wan-arch`; local source build SHA-256 `9aaae4c7b5710d3c624a5582bda89d4c76ead0908396735f855e0b4b9b394e8e`. Saved UDP listeners were reused on ports 55399 and 56025; TCP listeners used OS-assigned ports. | Reused the profile's Peer ID after restart, recovered connections automatically, and completed libp2p Ping to the VM. An active direct QUIC connection to the VM was observed. No WAN DCUtR success event was observed.
| Pornaul VM | Linux amd64, existing v0.5.11.10.2 binary SHA-256 `042fd035d4760265af92701c3e8ec60ba8e0a844e01de58330951f742f4585fa`; profile `wan-vm`. The application reported NAT-PMP mappings for active TCP and UDP listeners to the VM's public IPv4 endpoint. The VM had no global IPv6 interface. No gateway trace or independent inbound probe was captured, so the mapping's actual forwarding/reachability remains unconfirmed. | Outbound TCP to VPS2 succeeded. Later logs showed authenticated connections to Arch and VPS2. The exact inbound reachability of each mapped transport was not independently probed.
| VPS2 | Linux amd64, same existing v0.5.11.10.2 binary/hash as the VM; profile `wan-vps2-bootstrap`; public TCP/UDP listener on port 4001. | After restart, connected automatically to Arch and the VM and exchanged Control State. This confirms entry-point/recovery behavior for these machines, not general reachability.

The remote binary hash is identical on VM and VPS2, but differs from Arch's local build. Therefore the source fixes below were runtime-tested only on Arch interacting with the old protocol-compatible binaries; they were not deployed to or tested as a three-node same-build WAN release.

At sampled process checkpoints, Arch used about 39 MiB RSS and 14 threads; VM about 33 MiB and 7 threads; VPS2 about 32 MiB and 7 threads. Socket descriptor counts were small and stable in the samples. Go goroutine counts for the external processes were unavailable, so no goroutine-leak conclusion is claimed. Initial free space was about 31 GiB on Arch, 118 GiB on the VM, and 8.2 GiB on VPS2. The existing Go caches were reused; no duplicate cache was created or cleared.

## Experiments

Each row records the hypothesis, conditions, observation, and bounded conclusion.

| Experiment | Hypothesis and conditions | Observations | Result |
|---|---|---|---|
| Existing-profile startup and identity | Restarting the Arch profile without explicit CLI flags should load its saved identity and UDP ports. | The normal no-argument startup loaded `wan-arch`, kept its Peer ID, reused UDP ports 55399 and 56025, and assigned TCP ports through the existing OS port-0 path. | **PASS** for this profile and run. No profile or identity was recreated. |
| Bootstrap/entry-point outage and return | A participant should recover through another saved/reachable peer if the original entry point is unavailable, and the entry point should rejoin without manual `connect`. | With VPS2 unavailable, Arch restarted and recovered an authenticated direct connection to the still-running VM in approximately 6–13 seconds over the observed short cycles; Ping then succeeded. When VPS2 returned, it reconnected to Arch and VM in approximately 5.5 seconds and exchanged Control State. | **PASS** for tested machines and saved registry. The observed recovery was through known peers; this does not establish DCUtR, Relay, or universal cold-start behavior. |
| Direct QUIC after Recovery | Authenticated peers should be able to maintain a direct transport path after recovery. | Arch's active connection to VM was reported as direct QUIC; Ping succeeded at roughly 262 ms in the latest observation. A second sample was in the 256–273 ms range. These are round-trip measurements. | **PASS** for a direct QUIC path under these conditions. It is not evidence that a NAT mapping was punched or that DCUtR succeeded. |
| Connection Coordination | A third participant should coordinate the two NAT-side peers and produce a usable candidate/path. | Logs contained `coordinator is not connected to target` and candidate rejection diagnostics. No controlled coordination session was positively identified in this run. | **NOT TESTED / INCONCLUSIVE** as a successful coordination workflow. Background coordinator errors are not by themselves proof of a product defect because peers can be disconnected when a candidate is evaluated. |
| AutoNAT v1 and v2 | Global and per-address reachability should be reported independently. | Logs on the VM and VPS2 included global AutoNAT v1 `public`. IPv4 AutoNAT v2 `public` was observed on VM/VPS2 in earlier captured windows, while IPv6 remained unknown; Arch's later snapshot also showed unknown per-family status. Results changed to stale/unknown after long-running intervals. | **PASS** for receipt of positive AutoNAT reports; **NOT TESTED** as a complete, stable per-address WAN validation. A global result is not proof that every listener is externally reachable. |
| Distributed STUN | A node with a confirmed public UDP endpoint should make STUN service and participant observations visible. | STUN remained `standby` in the captured session. No controlled STUN provider registration or WAN Binding exchange was recorded. | **NOT TESTED**; no evidence of a successful WAN STUN path and no conclusive activation defect from these observations. |
| Relay and reservation | If direct connectivity is unavailable, a functioning Relay should provide a reservation and a fallback path. | Auto Relay reported eligibility/readiness reasons, including waiting for a connected authenticated peer; reservations, circuits, and advertised relay paths remained zero in captured snapshots. No controlled Relay fallback was demonstrated. | **NOT TESTED**. No claim that Relay is broken or that a direct path will always exist. |
| DCUtR / Hole Punching | A relayed connection should upgrade to Direct and emit a tracer-confirmed DCUtR success. | The WAN run had zero observed DCUtR attempts/successes/failures in the captured snapshots. No WAN DCUtR success event was seen. | **NOT TESTED**. The previously known intermittent DCUtR integration-test instability remains a release blocker. |
| IPv6 and fallback | All three nodes should have viable IPv6 paths where global routing exists, otherwise use IPv4. | Arch and VPS2 had global IPv6 interfaces; VM had no global IPv6 interface. A discovered remote IPv6 dial could fail with `network is unreachable` on a node without a usable route. | IPv6 three-node scenario **BLOCKED** by the VM's lack of global IPv6/route. IPv4 fallback worked for the observed connections. |
| Address ordering and Network Inspector | The primary displayed endpoint should remain stable and prefer active/confirmed endpoints over incidental local candidates. | Active connection details showed usable paths, but Peer details still contained multiple loopback, Docker, and LAN candidates. A long enough repeated TUI observation to establish stable ordering was not completed. | **NOT TESTED** for temporal stability; keep the address-prioritization concern open. Do not interpret an observed or private address as public reachability. |
| Asymmetric latency | Coordination should tolerate materially different one-way delays. | Only RTT samples were collected; no synchronized one-way measurement or controlled asymmetric delay was introduced. | **NOT TESTED**. No network shaping was used. |
| Recovery concurrency and process resources | Repeated WAN recovery should remain bounded and should not leak workers. | Process RSS, threads, and socket descriptor samples were small and stable; no pprof/goroutine profile was available for these external processes. | **PARTIAL**. No observed resource growth in samples, but WAN goroutine stability was not established. The prior local 50-cycle Relay test remains separate evidence. |

The earlier safety stop is superseded by the user's later clarification. Old test-profile peers were confirmed by the user as their own; they were not manually probed. Their ordinary background discovery/recovery does not invalidate the controlled three-node experiments, but the shared DHT means the topology is not isolated.

## Confirmed source findings and changes

### Control State address-count mismatch

Control Protocol validation permits up to 64 entries in each bounded state list, while Peer Registry storage is intentionally capped at 16 addresses. Previously the Registry validated the entire list with the storage-size validator, so an otherwise valid authenticated Control State containing 17–64 addresses could be discarded in full, including roles, capabilities, and revision. This was a concrete source-level incompatibility.

The Registry now accepts the Control Protocol bound, validates every address against the authenticated Peer ID, and stores a deterministic normalized subset of at most 16 addresses. A regression test verifies that state metadata survives a 17-address state while the storage cap remains 16. After this local fix, Arch received fresh roles/revisions for both controlled remote peers. The exact address count in the earlier WAN payload was not captured, so the mismatch is a confirmed defect but is not asserted as the sole cause of every prior missing-peer display.

### Reachability freshness mismatch

PRNL previously refreshed its reachability view only on libp2p events and applied its own 30-minute freshness window. In the installed libp2p version, reachability refresh/probe state can outlive that local window, and unchanged libp2p state does not necessarily emit another change event. Consequently PRNL could age its own view to `unknown` while libp2p still had current reachability state. This mismatch was verified in source/API behavior and is covered by a focused regression test; the WAN logs also showed the symptom class (positive reports followed later by stale/unknown and Relay policy drain), but the internal libp2p state was not sampled at the exact transition, so the runtime causal link is not claimed as conclusively measured.

The worker now periodically reconciles the current libp2p reachability and per-address confirmed-address state into the manager, but only when PRNL already has evidence for the current network generation. A detected local network-generation change invalidates old evidence and requires fresh AutoNAT information; old state is not revived by polling. AutoNAT changes also wake the existing Relay policy evaluator. This preserves libp2p AutoNAT policy and does not force reachability, activate Relay, alter cooldowns, or classify Identify observations as proof.

Focused unit tests cover refresh beyond PRNL's former 30-minute event TTL and invalidation after a network-generation change. A WAN observation window longer than 30 minutes using the patched build was not run; the VM and VPS2 were not rebuilt.

## Checks performed for these source changes

Using the existing persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=450MiB`, `-p 1`, and `TMPDIR=/var/tmp`:

```sh
GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go test -p 1 ./internal/control
GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go test -p 1 ./internal/node -run 'TestLibp2pReachabilityStateRefreshAndNetworkGeneration|TestReachability|TestRegistry|TestAuthenticatedEndpointSurvivesStateReplacementAndRegistryRestart|TestStatePropagationAndIndirectPeer' -count=1
GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go test -race -p 1 ./internal/node -run 'TestLibp2pReachabilityStateRefreshAndNetworkGeneration|TestReachabilityManagerConcurrentSnapshots' -count=1
git diff --check
```

All listed Go test commands passed; `git diff --check` was also clean at the time of the last check. One static Linux amd64 build of the modified source passed and was used on Arch. The full suite, `go vet`, cross-compilation, and the 50-cycle Relay stress test were not rerun because this stage changed only the two targeted behaviors and those checks had passed in the earlier v0.5.12 stabilization pass. This report does not claim those broader checks against the current working tree.

## Remaining limitations and release blockers

- No WAN DCUtR success, Relay reservation/fallback, or Distributed STUN exchange was established in this run.
- The positive global AutoNAT v1 events did not establish all per-address endpoints as reachable. The long-lived reachability refresh fix still needs a >30-minute WAN observation with all nodes running the same patched build.
- IPv6 end-to-end was blocked by the VM's lack of a usable global IPv6 route.
- A successful controlled `coordinate` operation and asymmetric-delay behavior remain unverified.
- The cause of `coordinator is not connected to target` was not established beyond the reported missing coordinator-target live connection at evaluation time.
- Stable address ordering over time remains unverified; incidental loopback, Docker, and LAN candidates are still visible in peer details.
- External process goroutine counts were not available. No goroutine leak claim is made from RSS/thread/socket samples.
- The source fixes have not been rolled out to VM/VPS2, so the cross-machine results are not a same-build candidate validation.
- Real NAT/CGNAT behavior is represented only by these specific networks and mappings; no general NAT-type conclusion follows.
- Intermittent local DCUtR integration-test instability remains a blocker for a public release.

No merge, push, release, tag, or firewall/router change was performed. User profiles, identities, registries, and research files remain outside Git and were not removed.
