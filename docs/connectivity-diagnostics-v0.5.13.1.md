# Connectivity Diagnostics, Bugfix & WAN Validation (v0.5.13.1)

## Scope and status

This report covers the code changes and the controlled WAN checks performed on Arch Linux (A), Pornaul VM (B), and VPS2 (C). It does not claim NAT traversal for arbitrary NATs, nor does it treat a successful direct connection as proof of DCUtR.

Research source baseline: `bc25ded880e2675d511221d20e0d625bd778afc4`.
Connectivity fixes: `de1e0c1981dd78205d5c75f2eb8e4058f5eb5565` (`fix: rank recovery addresses and classify DCUtR setup failures`).
Dependency set was unchanged; go-libp2p remains v0.50.0.

## Findings and changes

### Recovery address ranking and registry

Recovery previously appended recent successful addresses before the current registry list, then truncated to the fixed per-peer budget. A full set of recent historical endpoints could therefore crowd newer usable endpoints out. Registry updates also mixed relay circuit paths into the direct-address list and retained only a limited prefix of incoming addresses.

The fix validates before selection, deterministically ranks recent authenticated successful endpoints, reserves room for current alternatives, and selects a bounded subset with address/transport diversity. Relay circuit hints are kept separately with their own short TTL; a relay-only state no longer erases still-fresh direct addresses. Candidate count limits remain unchanged.

Regression coverage was added for input order, capped address lists, address diversity, and relay-hint retention/expiry. The WAN evidence supports the intended behavior: the current A↔B endpoint appeared as a live Direct connection, and a cold A restart used the saved B registry endpoint while C was offline. DHT was not shown to be the source of that recovery.

### DCUtR diagnostics

The libp2p event tracer now distinguishes direct-dial success/failure, coordination completion, synchronized DCUtR attempt start, protocol/setup error, candidate unavailable, and confirmed DCUtR success. An ordinary Direct connection is recorded explicitly as unconfirmed by DCUtR. This makes pre-attempt setup errors visible without labeling them as failed punches.

This is observability and classification, not a fix for the previously intermittent DCUtR integration-test setup issue. The known release blocker remains open; see [DCUtR test stabilization](dcutr-test-stabilization.md).

## Local verification

All checks below were completed before the WAN run against commit `de1e0c1`, using the existing persistent Go caches and serial/limited parallelism. They were not rerun after the WAN experiments because source code did not change.

| Check | Result |
|---|---|
| Targeted registry, recovery, and DCUtR tests | PASS |
| Repeated isolated DCUtR regression tests (`-count=3`) | PASS; this does not clear the older intermittent full-suite failure |
| Targeted Race Detector tests for changed node/TUI packages | PASS |
| Full `go test ./...` | PASS |
| `go vet ./...` | PASS |
| Linux amd64 build | PASS |
| Windows amd64 cross-build | PASS |
| `git diff --check` | PASS |

Build settings used the existing module/build caches, `-p 1`, `GOMAXPROCS=1`, and a bounded Go memory limit. No dependency or cache copy was added.

## WAN build identity

All three binaries were built from commit `de1e0c1981dd78205d5c75f2eb8e4058f5eb5565` with the same dependency graph and Linux amd64 target. The local Arch toolchain was Go `1.27.3-X:nodwarf5`; remote builds used Go `1.27.4`. The binary hashes therefore differ by machine/toolchain and are recorded separately.

| Machine | Binary SHA-256 | Build result |
|---|---|---|
| Arch A | `27651d2acf35749fb602a048534435967fa0d62a9a844c874dc7a1a61463df95` | PASS |
| Pornaul VM B | `4b995cca92980f8ec92bcf2dfbc45dd5f8837e6e1630d1c54f84b525ff53175b` | PASS |
| VPS2 C | `4b995cca92980f8ec92bcf2dfbc45dd5f8837e6e1630d1c54f84b525ff53175b` | PASS |

The remote binaries were byte-identical. No user identity or profile data was bundled in the binaries.

## WAN test matrix

| Scenario | Status | Evidence and limits |
|---|---|---|
| Persistent identity and saved UDP ports | PASS | The existing profiles retained their Peer IDs and UDP listen ports across the observed restarts. Temporary CLI startup settings were restored from byte-verified backups after testing. |
| Entry point and stale invitation | PASS with a diagnosed stale setting | B initially had a saved C multiaddress paired with an obsolete C Peer ID. libp2p rejected it with `peer id mismatch` (expected saved ID, authenticated remote ID differed). A had no saved entry point. A fresh invitation using C's current Peer ID connected; no identity was replaced. |
| Direct A↔B and Ping | PASS | Peers showed a Direct connection; Ping succeeded repeatedly at roughly 260–300 ms. The active B UDP endpoint was the mapped external endpoint. This validates these particular network paths only. |
| Connection after C shutdown | PASS | An already-established A↔B Direct connection remained usable and Ping succeeded after C was stopped. |
| Cold recovery with C offline | PASS | A restarted using its existing profile and recovered B from its persisted local Peer Registry; Ping succeeded. Logs showed no DHT routing peer at the time, so this was registry-based recovery, not proof of DHT cold discovery. |
| Recovery after B restart with C offline | PASS | A reconnected to B after B restarted; identity and UDP port remained stable, and Ping resumed. |
| DHT Discovery and routing | PARTIAL | The nodes exchanged control state after connecting, but at least one snapshot reported zero DHT routing peers. These runs do not establish that DHT discovery supplied the successful A↔B path. |
| AutoNAT v1/v2 | PARTIAL | Global v1 state changed among `public`, `private`, and `unknown` on the tested nodes. IPv4 AutoNAT v2 reached `public` on C and B during active runs; IPv6 remained `unknown`. Arch's v2 reachability remained unknown in the captured run. These observations are time- and address-specific. |
| Arch↔C IPv6 direct transport | NOT TESTED | A global IPv6 address was present on Arch, but no connection was isolated and verified as IPv6 transport end-to-end. |
| Distributed STUN Auto eligibility/provider activation | INCONCLUSIVE | STUN reported standby with no per-address-confirmed public UDP candidate at startup. C later observed IPv4 `public` via AutoNAT v2, but no subsequent STUN provider activation or WAN Binding exchange was captured. No production reachability was forced. |
| Forced Circuit Relay v2 reservation and circuit | PASS (diagnostic mode) | C ran with Relay explicitly `Enabled`; A and B requested reservations with `-relay-force` and were restricted by `-relay-only C`. Both clients logged established reservations and `Relayed peer connected`; Control state synchronization and Ping succeeded at about 260–275 ms. This does not prove Auto Relay activation. |
| Relay duration recovery | PASS for repeated observed reconnects; resource-growth test NOT TESTED | During a roughly six-minute diagnostic session, relay connections closed at about 1m59s (the configured two-minute circuit duration), then reappeared and Ping succeeded again. This is consistent with a new circuit after expiry. No goroutine/resource profile or formal long-cycle stress test was taken during this WAN run. |
| Relay fallback without a live path | PARTIAL | The forced circuit recovered while C and its reservation service remained available. Production Auto policy and failover to a second relay were not tested. |
| WAN DCUtR upgrade | NOT TESTED | The relay-only diagnostic deliberately blocks direct A↔B connections and therefore cannot demonstrate an upgrade. The separate `-hole-punch-local-test` bypass is restricted to loopback and is not WAN evidence. Normal A↔B testing already had a reachable mapped path and showed no DCUtR tracer success. We did not weaken the gate or alter production reachability to manufacture a result. |
| Controlled successful Connection Coordination | NOT TESTED | Existing profiles generated some coordinator rejections for historical participants. The messages indicated that the selected coordinator was not connected to those targets; they are not evidence of a current A↔B defect. The current pair had a direct or relay path and did not need a successful coordination request in these runs. |
| Address presentation | PARTIAL | The active A↔B row showed its live Direct endpoint rather than a historical loopback/Docker hint. A complete multi-network address-change/freshness test was not performed. |

### Address mapping observations

The earlier application report for B showed a NAT-PMP mapping to the VPS public address and a stable UDP port across the tested restarts. The available record does not include an independent packet-level inbound check or gateway trace, so treat this as an application-reported mapping, not confirmation that the gateway forwarded traffic or that the endpoint was reachable. On A, the reported UPnP gateway-facing address was private and forwarded to a local virtual interface; that mapping likewise did not prove an internet-reachable public endpoint. No firewall or router configuration was changed manually. The direct A↔B path is not evidence that all NAT/CGNAT combinations can connect directly.

### Coordination messages

`coordinator is not connected to target` occurred for stale/historical Peer IDs in the existing user profiles. A coordinator can only coordinate a target it currently knows as connected; the rejection is therefore consistent with the protocol's eligibility rule. The WAN run did not establish that this rule is wrong, nor did it complete a controlled successful coordination session for the current A/B pair.

## Resource and cleanup record

After the run, available disk was approximately 31 GiB on Arch, 118 GiB on VM B, and 8.1 GiB on VPS2. Memory was available on all three systems; no new Go cache was created. All three test-owned Pornaul processes were stopped with SIGTERM and reported `Status: stopped`. The existing profile `last-run.json` and active-profile markers were restored from byte-verified task backups. Identities and `network-state.json` were left untouched.

After recording the evidence, task-created temporary binaries, logs, source trees, and backup copies were removed (about 39 MiB on Arch and 41 MiB on each remote host). Persistent Go caches and user data were excluded.

## Remaining blockers and next validation

- Keep the intermittent DCUtR integration setup failure as a release blocker until its trigger is understood and the required regression validation is stable.
- Auto STUN eligibility/provider activation and WAN Binding exchange remain unverified.
- Automatic Relay policy and alternate-relay failover remain unverified; only explicit diagnostic reservations were demonstrated here.
- No WAN DCUtR success was measured. The available `relay-only` gate intentionally prevents that test; the loopback DCUtR diagnostic is not a substitute.
- IPv6 direct transport, network-generation freshness transitions, simultaneous cold join, and a controlled successful coordination request remain unverified.
- These checks do not generalize beyond the tested ISP, gateway mappings, profiles, and time window. Real NAT/CGNAT behavior remains heterogeneous.
