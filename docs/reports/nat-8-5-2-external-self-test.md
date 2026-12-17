# NAT.8.5.2 — External Self-Test and Autonomous WAN Diagnostics

**Status:** IMPLEMENTED / PARTIALLY VALIDATED WITH KNOWN LIMITATIONS  
**Worktree:** `/home/sly/PRNL Connect-connectivity-lab`  
**Branch:** `feature/connectivity-lab`  
**Base checkpoint:** `bbd456cd36df2adf5314b9e129b5a4d132013a33`  
**WAN peer / Ubuntu / physical Windows:** NOT RUN. No user Core, profile, or active connection was used by this development validation.

## Result

The existing **S → Full Connectivity Test** now orders checks as local Core and separate local v7 transport/Recovery controls, NAT discovery, External Self-Test, Path Stability, then the existing Relay, signed Relay-candidate eligibility, DCUtR, and remaining prerequisite-dependent checks. The test retains cancellation, joined workers, partial reports, sanitized Details/ZIP, per-stage progress, and final cleanup before reporting completion.

When the running profile permits External STUN, External Self-Test runs ordinary production Invite v7 in both Invite orientations using a fresh pair of disposable production Cores for each direction. The Cores have distinct ephemeral identities, independent hosts/sockets, random TCP/QUIC ports, private temporary registry paths, no copied entry points/contacts, and Relay disabled. They use the running profile's existing STUN, External STUN, and port-mapping policy; manual External STUN is invoked only by the explicit Full Test action. If External STUN is disabled, the stage returns `NOT RUN` without starting those Cores. All temporary workers, hosts, sockets, mappings, and registry files are closed before the orientation returns.

The path-attribution gate requires an authenticated expected peer and local session-proof completion on both sides, application checks, Direct on both sides, and an exact match between both active remote endpoints and currently fresh signed globally routable candidates of the corresponding transport. It records direction, source/provenance, remaining candidate freshness at path open, owner generation data where the candidate carries it, ICE/planner events, and STUN-to-ICE mapping comparisons. A private, loopback, Relay, stale, mismatched-generation, wrong-port, or unverified fallback cannot satisfy this gate.

Even if this gate matches on both directions, the two temporary peers run on the same device. NAT hairpinning or another host-local route cannot be excluded without an independent observer. Therefore this implementation always reports same-device external reachability as `UNKNOWN`, never WAN `PASS`. The separate external-path test is a bounded diagnostic control, not a substitute for an approved two-device WAN test.

## Evidence and Path Reuse

The running Core's NAT Inspector is read-only with respect to active peer sessions. It observes an already-running Inspector job without canceling it. The External Self-Test writes only to the sanitized, bounded report. It does not import temporary identities, signed candidate snapshots, ICE credentials, session proofs, mappings, or live connections into the running profile, peer registry, Recovery hints, or Genesis planner.

Existing v7 Fast Path requires its normal authenticated contact route and Invite/session checks. Existing Recovery keeps its own bounded peer-scoped candidate sources. The source audit found no general production cache API through which Connectivity Lab can transfer data from a closed temporary socket into the active profile. No planner priority or connectivity policy was changed.

Potential future Path Reuse is limited by provenance:

| Observation | Scope of current evidence | Safe reuse status |
|---|---|---|
| Transport success/failure | Temporary identity, socket, same-host topology, and exact observed path. | Report-only. Cannot predict the user's path or be treated as a persistent success/failure. |
| STUN/ICE mapping comparison | Same owner's socket and network generation at the actual path-open time. | Short-lived consistency evidence only; not a NAT-type or target-mapping classification. |
| Mapping stability/lifetime | No independent time-separated destination flow is run. | UNKNOWN; no reusable stability/lifetime fact. |
| Predictor applicability | Actual signed candidate provenance, planner-selected model, abstention, and attempt counters, when present. | Diagnostic only; not a training sample or causal utility result. |
| ICE | Gathered candidate source/freshness, checks, nomination, and generation where reported. | Session-scoped credentials/candidates expire and are discarded. |
| Freshness/generations | Each owner's signed snapshot and local candidate TTL at path-open time. | Owner-local; no cross-owner generation equivalence and no reuse after close/change. Signed v7 reports generation, not a private socket ID. |

## Android USB tethering and research limits

Official AOSP documentation describes USB tethering, IPv4 NAT/DHCP, and IPv6 SLAAC as platform capabilities. AOSP also documents hardware tethering offload that may carry IPv4/IPv6 flows without the application processor. None of this identifies the actual handset/OEM configuration, Windows USB adapter state, carrier session, upstream CGN, mapping/filtering, or IPv6 reachability. Beeline's official USB tethering instructions describe enabling USB modem mode and note tariff availability; they do not specify this subscriber's NAT/CGN, mapping lifetime, filtering, or UDP reachability. No Beeline network property is inferred.

The existing rootless Linux namespace/nftables harness can model supported generic mapping/filtering policies, nested NAT, selected expiry/hairpin and unavailable-family fixtures. It is not an Android tethering module, hardware-offload, modem, carrier-network, or Beeline emulator. `python3 -B -m lab.cli preflight` verifies the available rootless tooling and isolation capability only; it does not establish Android/mobile-network fidelity.

References: [AOSP Tethering](https://source.android.com/docs/core/ota/modular-system/tethering?hl=en), [AOSP tethering offload](https://source.android.com/docs/core/data/tethering-offload?hl=en), [RFC 4787](https://datatracker.ietf.org/doc/html/rfc4787), [RFC 7857](https://datatracker.ietf.org/doc/html/rfc7857), [RFC 6888](https://datatracker.ietf.org/doc/html/rfc6888), [RFC 6598](https://datatracker.ietf.org/doc/html/rfc6598), [RFC 8489](https://datatracker.ietf.org/doc/html/rfc8489), and [Beeline USB tethering guidance](https://tyumen.beeline.ru/customers/support/mobile/mobilniy-internet/kak-razdat-mobilnyj-internet/).

For a later authorized Windows → Android USB tether → mobile-network test, correlate the two peers' sanitized reports by exact binary/source revision and synchronized event time. Record the active Windows USB adapter, IPv4/IPv6 availability and routes, each owner's network/socket generations, signed candidate source/freshness, actual dial direction, and whether the actual remote path matches the signed tuple. If authorized, a bounded Windows USB-adapter packet capture can establish whether packets leave that interface and whether replies return; it cannot observe Android hardware offload or carrier-internal translation. Running the same Windows host, binary, and procedure on a second available network is the smallest path comparison. No phone root, firewall changes, public IP, or router configuration are required.

## Validation

Validation is being recorded for the exact final local checkpoint below. External STUN itself was not triggered during development validation, because that would contact a public provider from this machine; the implementation only uses providers through the active profile's existing policy when a user explicitly starts Full Test. No external peer, Ubuntu research server, WAN scenario, or NAT matrix was used.

| Check | Result |
|---|---|
| `git diff --check` | PASS on current working tree; rerun after final documentation and Graphify update |
| `python3 -B -m lab.cli preflight` | PASS — rootless namespace VERIFIED, external network unavailable inside lab, host network namespace unchanged, OOM count 0; no NAT experiment run |
| Targeted `internal/connectivitylab` + `internal/tui` tests | PASS: selected lifecycle, attribution, privacy, stage order, progress and warning tests; full package suites also PASS |
| Targeted Race | PASS: temporary-Core cancellation/cleanup, local authenticated v7 and Recovery progress, recorder/cancel and TUI cancellation lifecycle |
| Full Go suite | PASS: `env GOMAXPROCS=1 GOMEMLIMIT=850MiB go test -p 1 ./... -count=1`; `internal/connectivitylab` 121.825 s, `internal/node` 347.816 s |
| Go vet | PASS: `env GOMAXPROCS=1 GOMEMLIMIT=850MiB go vet -p 1 ./...` |
| Platform builds | PASS on clean source checkpoint `22a0f74cd0561f006041ee47e406d56ad03764d7`; standard tag-free Linux amd64 build and Windows amd64 cross-build |
| Graphify check/build/freshness | PASS; 430 inputs, graph 7,316 nodes / 303 communities, freshness CURRENT |
| Standard binaries | PASS; preserved at the durable task-owned paths below; both embed the exact source SHA and `vcs.modified=false` |

Exact focused commands:

```text
env GOMAXPROCS=1 GOMEMLIMIT=850MiB go test -p 1 ./internal/connectivitylab ./internal/tui -run '^(TestFullConnectivityStagesAreUniqueAndFollowExecutionPhases|TestSignedExternalCandidateEvidenceRequiresFreshMatchingGeneration|TestExternalPathAttributionRejectsLocalPrivateOrMismatchedPath|TestExternalSTUNEvidenceUsesPathOpenTimeAndOwnerGeneration|TestExternalSelfSameDeviceEvidenceCannotBecomeWANPass|TestDisabledExternalPolicySkipsWithoutStartingExternalSelfTest|TestCanceledExternalOrientationRemovesItsTemporaryDirectory|TestTemporaryExternalSTUNRequestCountIsAggregated|TestFinalCleanupProgressFollowsOwnedRecorderStop|TestPreCanceledFullTestDoesNotStartRecorderOrNATInspector|TestConnectivityLabStagesRemainMachineReadableAndSanitized|TestExternalSelfScopeIsPreservedAndExplainsItsLimit|TestConnectivityLabDoesNotShowCompleteBeforeFinalReport|TestConnectivityLabWarnsAboutExternalSTUNScopeAndRequests)$' -count=1 — PASS
env GOMAXPROCS=1 GOMEMLIMIT=850MiB go test -p 1 ./internal/connectivitylab -run '^TestLocalInviteTransportProofApplicationAndRecovery$' -count=1 — PASS
env GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/connectivitylab -run '^TestCanceledExternalOrientationAfterCoreStartupCleansTemporaryCores$' -count=1 — PASS; External STUN and port mapping disabled in this fixture
env GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 ./internal/connectivitylab ./internal/tui -run '^(TestCanceledExternalOrientationAfterCoreStartupCleansTemporaryCores|TestCanceledExternalOrientationRemovesItsTemporaryDirectory|TestTemporaryExternalSTUNRequestCountIsAggregated|TestLocalInviteTransportProofApplicationAndRecovery|TestFinalCleanupProgressFollowsOwnedRecorderStop|TestPreCanceledFullTestDoesNotStartRecorderOrNATInspector|TestCancelAfterLocalSnapshotStopsBeforeActiveDiscoveryAndClosesOwnedRecording|TestCancellationDuringLocalSetupCleansTemporaryState|TestCanceledLocalSetupRemovesTemporaryState|TestCanceledLabDoesNotCancelExistingNATInspectorRun|TestConnectivityLabCancelAndDetailsKeys)$' -count=1 — PASS
env GOMAXPROCS=1 GOMEMLIMIT=850MiB go test -p 1 ./internal/connectivitylab ./internal/tui -count=1 — PASS
```

## Operator binaries

Both standard binaries were built sequentially from the clean local source commit `22a0f74cd0561f006041ee47e406d56ad03764d7` with `CGO_ENABLED=0`, `-trimpath`, and Go build VCS metadata enabled. `go version -m` confirms the full `vcs.revision` and `vcs.modified=false` on each file. Linux is ELF x86-64, mode `0755`; Windows is PE32+ AMD64, mode `0644` on this Linux filesystem (cross-build only).

| Target | Path | SHA-256 |
|---|---|---|
| Linux amd64 | `/home/sly/Pornaul-connectivity-lab-operator-binaries/22a0f74cd0561f006041ee47e406d56ad03764d7/pornaul` | `7bb660af35718b529e3b308c7c4563ef95fd2c742d783b8473526aaea20ae179` |
| Windows amd64 | `/home/sly/Pornaul-connectivity-lab-operator-binaries/22a0f74cd0561f006041ee47e406d56ad03764d7/pornaul.exe` | `bf1510d3472d8b29e2d5ac56577f5b61646b87d7630774b8973767408d762ffc` |

Launch the Linux build with the absolute path above (or `./pornaul` from its directory); launch the Windows build as `pornaul.exe`. In the TUI, open Connectivity Lab and press `S` for Full Connectivity Test. The Windows file is only cross-compiled and has not been run on a physical Windows host.

## Remaining limits

- Same-device External Self-Test cannot prove that traffic crossed an external NAT or general WAN reachability. Its successful authenticated same-host route is `UNKNOWN` for WAN scope.
- No independent target observer is included. Hairpin success/failure does not classify external reachability.
- Mapping lifetime and destination-dependent mapping need independent, time-separated target flows; the path stage does not measure them.
- A signed v7 envelope exposes owner socket/network generations where available, not a private socket ID that would prove physical socket equality across the remote peer.
- External checks remain unavailable when the user's existing External STUN policy is disabled. Failures/timeouts remain non-classifying regarding NAT, firewall, Android, or carrier.
- Android and Beeline behavior, physical Windows runtime, WAN, and private-to-private reachability remain unmeasured.

## Operator evidence follow-up — physical Arch report

**Evidence source:** operator-provided summary of a physical Arch Full Connectivity Test (7 seconds). The individual report/ZIP and per-orientation session JSON were not supplied in this follow-up, so the reported values are preserved as user-reported evidence and cannot be independently re-parsed.

### Reported facts and scope

- The active profile reported a hairpin observation and three active port mappings. Those are observations from that running Core; they are not automatically facts about either disposable Core's socket or path.
- The disposable External Self-Test reported four fresh external observations. In one Invite orientation, authenticated Direct QUIC opened on both sides with the actual remote endpoints matching fresh signed external-STUN candidates; session proof, Control, and bidirectional Ping/Chat were reported PASS.
- The opposite Invite orientation did not establish the same reported endpoint/path confirmation. Each orientation uses two newly created temporary Cores with new identities, sockets, and random ports, so it is not a reversal over the same mappings or candidate snapshots. Candidate filtering, per-side ICE/profile readiness, actual dial scheduling, and path behavior can therefore differ. The summary does not include the per-side planner decision, strategy trace, signed snapshot details, or actual path for the unsuccessful orientation; its precise cause remains UNKNOWN.
- The successful public-candidate self-connection proves that those two temporary peers completed the authenticated application path and that the observed remote endpoints matched the signed public endpoint set. Because both processes ran on one physical Arch host, this does not prove packets crossed an external NAT. The active profile's separate `hairpin observed` result is not the same measurement as the disposable pair's path. Independent WAN reachability remains **NOT RUN**; it requires a consenting peer or observer on a different network.

### ICE lifecycle and the reported `expired` / `0/0`

The current v7 path gathers ICE on the existing shared QUIC UDP socket, checks current network/socket generation and endpoint policy, and includes any eligible gathered candidate in the signed v7 snapshot before signing. The responder performs its own bounded preparation before signing Accept. The peer must then supply usable ICE credentials and a fresh signed profile/candidates. The planner requires a confirmed target, a live local engine/credentials, remote credentials, current profile/candidate deadlines and matching active generations. A candidate appearing in a signed snapshot by itself does not satisfy those ICE prerequisites. If the planner selects ICE, `interactive-ice` appears in the per-session strategy trace; if prerequisites fail, ICE is omitted and the existing Direct/fallback plan continues.

The old report's `expired · v4 fallback` string was not a reliable statement that ICE TTL elapsed at planner start. `runInteractiveV4Checks` always called generic ICE cleanup when its worker completed, and that cleanup used the same `expired` label as the actual ICE-credential timer. The physical test finished in 7 seconds while newly created temporary Core ICE credentials have a 60-second maximum TTL; under this lifecycle the terminal label is consistent with ordinary worker cleanup, not observed TTL expiry. The summary alone still cannot establish whether ICE was scheduled before cleanup.

The old `checks sent/received=0/0` is also inconclusive. The Core records candidate-pair counters only when Pion returns a successful nomination; failed ICE runs may leave default zero values without counters marked available. Conversely, a planner skip occurs before Pion and sends no connectivity checks. The summary omitted both the planner decision/skip reason and the strategy trace, so it cannot distinguish those cases. RFC 8445 describes checks as STUN request/response transactions over candidate pairs after gathering and exchange; candidates are not evidence that checks were dispatched ([RFC 8445](https://www.rfc-editor.org/info/rfc8445/)).

The reported `STUN/ICE comparisons=0/0` likewise means no eligible comparison pair was counted, not that a mapping mismatch was found. Comparison requires fresh external observations and available ICE parameters/candidates on the same owner socket and network generation at the measured time. Four external observations and zero eligible ICE pairs can coexist.

### STUN operation count and observation reuse

At the old source, `ExternalSTUN.Requests` aggregated the temporary Cores' operation counters across both orientations: each provider `Probe` call/target incremented the counter once, and each policy-approved ICE gathering reservation incremented it once before Pion gathering. Thus the reported 25 was not a packet-capture count of 25 UDP datagrams and cannot establish duplicate wire traffic. Each orientation intentionally has independent Core/socket state; provider target de-duplication is within an operation, while repeated observations from distinct temporary sockets are not duplicates of the same socket evidence. The old aggregate discarded the category breakdown, so the exact historical split is unavailable.

The running Core's own STUN observations are not copied into the temporary Cores. They can already be reused by the standard Advanced Invite collector as a last-resort signed candidate when eligible local and peer-assisted candidates are absent, subject to fresh observed status, age, socket generation, and network generation checks. Temporary Core observations remain report-only and are discarded at cleanup; no freshness is extended.

### Corrective diagnostic changes

- Finished Connectivity Lab elapsed time now stops at `FinishedAt`, matching the final-duration line.
- Ordinary ICE engine cleanup after Genesis is now shown as `cleared · v4 fallback`; the `expired` state is retained for the actual credential-expiry path.
- Session diagnostics now retain the planner's ICE `scheduled`/`skipped` decision and bounded skip reason. External Self details include those fields and the executed-strategy trace for each side.
- ICE counts render as unavailable unless the Core marked their counters available; genuine available counts retain their values.
- External STUN activity is split into provider probe attempts and ICE gathering reservations. The legacy aggregate counter remains for compatibility. Reports identify these as operation counters, not datagram counts.
- No connectivity policy, candidate freshness, retry/deadline budget, transport order, or security rule changed. No production network defect is established by the supplied summary.

Targeted validation for these changes is recorded in the final checkpoint/HANDOFF. No WAN, physical-network experiment, NAT matrix, or full Go suite was repeated. The supplied run's orientation-specific planner reason remains UNKNOWN because its individual technical report was not available.

### Corrective patch validation record

Completed targeted local tests:

```text
env GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 ./internal/connectivitylab ./internal/tui -run '^(TestTemporaryExternalSTUNRequestCountIsAggregated|TestICECounterSummaryDoesNotPresentUnavailableCountersAsZero|TestExternalSessionDetailsPreserveICEPlannerAndDispatchEvidence|TestConnectivityLabElapsedStopsAtFinishedAt)$' -count=1 — PASS
env GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 ./internal/node -run '^(TestExternalSTUNTotalProbeBudgetIsBounded|TestExternalSTUNSnapshotSeparatesICEGatherReservationFromProviderProbe|TestInteractiveV5ExpiryClearsCredentialsAndClosesICEEngine|TestInteractiveV5NetworkGenerationChangeClearsICEState|TestInteractiveV5ICEPlannerReportsPrerequisiteSkipReason|TestInteractiveV7SignedPredictionSurvivesICECredentialExpiry|TestInteractivePlanner|TestInteractiveICEPlanDiagnosticSeparatesSchedulingFromPrerequisiteSkips|TestInteractiveGenesisPlanPublishesExactICESkipReason|TestInteractiveSessionICEObservabilityIsSanitized)$' -count=1 — PASS
env GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -race -p 1 ./internal/node -run '^(TestInteractiveGenesisPlanPublishesExactICESkipReason|TestInteractiveICEPlanDiagnosticSeparatesSchedulingFromPrerequisiteSkips|TestInteractiveV5ExpiryClearsCredentialsAndClosesICEEngine|TestInteractiveV5NetworkGenerationChangeClearsICEState|TestInteractiveV7SignedPredictionSurvivesICECredentialExpiry|TestExternalSTUNSnapshotSeparatesICEGatherReservationFromProviderProbe)$' -count=1 — PASS
python3 -B scripts/graphify_project.py --check — PASS (430 eligible inputs, 8,518,029 bytes)
python3 -B scripts/graphify_project.py build — PASS (7,337 nodes, 311 communities)
python3 -B scripts/graphify_project.py --freshness — CURRENT
git diff --check — PASS
```

### Standard operator build record

Production-source checkpoint: `bbe38c335fd70a951fba6e882218f42f57cbd914`. Both standard tag-free builds were run sequentially with `CGO_ENABLED=0`, `-trimpath`, `-p 1`, `GOMAXPROCS=1`, `GOMEMLIMIT=600MiB`, and a task-owned `GOTMPDIR`; both embed the exact revision and `vcs.modified=false`.

```text
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=600MiB GOTMPDIR=/var/tmp/prnl-connectivity-lab-bbe38c3 go build -trimpath -p 1 -o /home/sly/Pornaul-connectivity-lab-operator-binaries/bbe38c335fd70a951fba6e882218f42f57cbd914/pornaul ./cmd/pornaul — PASS
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=600MiB GOTMPDIR=/var/tmp/prnl-connectivity-lab-bbe38c3 go build -trimpath -p 1 -o /home/sly/Pornaul-connectivity-lab-operator-binaries/bbe38c335fd70a951fba6e882218f42f57cbd914/pornaul.exe ./cmd/pornaul — PASS
```

| Target | Artifact | Verification |
|---|---|---|
| Linux amd64 | `/home/sly/Pornaul-connectivity-lab-operator-binaries/bbe38c335fd70a951fba6e882218f42f57cbd914/pornaul` | ELF x86-64, mode `0755`, 47,455,942 bytes; SHA-256 `46822085d9bc13d396aed75e9481885f305a640ee7ae8a48013ea3c009c46575`; `GOOS=linux`, `GOARCH=amd64`, `CGO_ENABLED=0`, exact `vcs.revision`, `vcs.modified=false`. |
| Windows amd64 | `/home/sly/Pornaul-connectivity-lab-operator-binaries/bbe38c335fd70a951fba6e882218f42f57cbd914/pornaul.exe` | PE32+ x86-64 console, mode `0644` on Linux, 47,831,552 bytes; SHA-256 `baab8654b947a2cac7743bc084abc4f2274df42f5c3e94d42091728b2e2ccb7b`; `GOOS=windows`, `GOARCH=amd64`, `CGO_ENABLED=0`, exact `vcs.revision`, `vcs.modified=false`. Cross-build only; physical Windows runtime is NOT RUN. |

At the final build check, disk free was 6.6 GiB, available RAM 1.4 GiB, free swap 3.1 GiB, and memory PSI `avg10=5.06`; builds were sequential and completed without changing system settings. The task-owned temporary build directory is removed after artifact verification; the two verified operator binaries are preserved. No full suite, WAN, provider request, or NAT matrix was run.
