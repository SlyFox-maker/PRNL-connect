# NAT.2.1 — Adaptive Candidate Evaluation & Ranking

## Status and scope

This local implementation checkpoint is based on `9016afbfabbd8921594d2f70cc9665f7c4d89851` on `feature/nat-2-1-candidate-ranking`. It changes only shared Connectivity Core Recovery ranking and its tests. It does not add a transport, a wire format, a candidate store, a Recovery worker, or a connectivity policy that increases dial attempts. It does not start NAT.2.2 or a later stage.

The implementation reuses NAT.1's bounded peer connectivity evidence in the existing NAT behavior profiler. It does not create a second history store. For a Recovery peer, ranking considers only evidence that is:

- For that exact Peer ID.
- A fresh authenticated connection-path success classified as Direct.
- Within the existing evidence TTL and current network generation; socket-bound evidence must also match the current socket generation.
- An exact match for a currently available candidate's normalized remote endpoint, transport, and address family.

The existing `priority` and `lastAttempt` ordering remains ahead of the new evidence. Only candidates with equal priority and equal attempt-time ordering reach the new tie-breaks: a usable Direct path precedes a Relay-only option, then fresh exact-path evidence ranks higher; outbound direction and known socket provenance add weight, and newer qualifying evidence wins the evidence tie. No candidate is removed or permanently blacklisted. A stale, failed, Relay, unauthenticated, wrong-peer, wrong-endpoint, wrong-transport, or wrong-family observation supplies no Direct-path score. Recovery retains its existing bounded backoff and dial behavior.

NAT.1 does not attribute generic Recovery failures to a particular endpoint. NAT.2.1 therefore does not pretend that a peer-level failure identifies which of several addresses failed. Endpoint-specific negative scoring remains out of scope.

## Laboratory coverage and warm-state gap

The existing PRNL Lab does **not** currently exercise the new ranking using a warm Recovery state. Its Core topology runner (`lab.cli run`) creates a new isolated namespace topology and temporary profiles for each invocation, then removes the task-owned run root. Its `local-v3` harness starts temporary Cores for clean Interactive Invite flows and stops them at the end. The `existing` harness mode is explicitly read-only: it verifies an already-active authenticated connection and runs Ping/Chat without restarting a Core. None of these modes creates a prior authenticated Direct path, disconnects that peer while retaining a multi-candidate Recovery set, captures Recovery dial-attempt order and selected endpoint, and measures restoration time.

The cold-state matrix below is useful as a connectivity and policy regression smoke check, but it does **not** demonstrate that Recovery used historical Direct evidence. Cold profiles have no matching prior authenticated path, and an Invite dialer observation is not a Recovery candidate selection trace. No warm-state experiment was run because the current supported lab scenarios cannot provide that evidence without adding a new fixture/instrumentation path; a one-off script would bypass the mandated harness and produce incomplete attempt-order evidence.

The following is a mandatory NAT.2.5 validation scenario, not work performed in NAT.2.1:

1. In one isolated task-owned run, establish a real authenticated Direct connection. Keep the same Core processes and task-owned profiles alive while retaining the bounded peer-path history in its current runtime owner.
2. Make at least two valid candidates available for the target peer, including the previously successful Direct endpoint and a distinct alternative. Trigger the ordinary Recovery lifecycle after the connection is lost; do not inject a fake success or bypass authentication/consent.
3. For each binary, start from an equivalent clean task-owned topology/profile state, perform the same authenticated Direct preconditioning, then trigger Recovery while retaining that run's warm state. Use identical topology, seed, start order, and disconnect trigger; clean up and reset task-owned NAT/profile state between paired runs. Include independent repetitions and a cold-state control.
4. Record a sanitized Recovery trace of ordered candidate/endpoint attempts, the selected/connected endpoint, authenticated Peer ID proof, Direct/Relay outcome, and monotonic time to restored connectivity. The trace must redact Peer IDs and full addresses while retaining stable per-run labels for comparing candidates.
5. Repeat with stale evidence and after network/socket generation changes. Confirm stale evidence loses its preference, other candidates remain eligible after failure, Relay fallback remains available, and cleanup completes.

NAT.2.5 must mark this scenario **NOT_RUN/UNSUPPORTED** until the harness can safely retain warm task-owned state, trigger Recovery through supported production lifecycle paths, and emit this bounded sanitized trace. It must not use `existing` mode as a substitute because that mode does not restart or induce Recovery.

## Cold Core matrix — baseline and after

One bounded run per topology was compared with the same seed (`20261208`), topology parameters, and isolated lab runner. Baseline lab binary SHA-256: `09232db57803561db0f384cb42f75e6776537c4859096320d9d408ae907f8530`. Candidate-ranking lab binary SHA-256: `6652ff8ba6cf0087d17d3b7b6d96f723dd24a60b82d6a60341c107f98d5ec821`, built from the `9016afbf` source base plus the NAT.2.1 working-tree changes. Each completed run reported task-owned cleanup PASS. Reported times are the two Invite-direction connection times for that individual run; they are not Recovery times or statistical estimates.

| Isolated topology | Baseline | NAT.2.1 | Evidence and limits |
|---|---|---|---|
| Public ↔ Public | PASS, Direct QUIC, 48/70 ms | PASS, Direct QUIC, 40/56 ms | Both Invite initiators passed proof, Control, Ping, Chat, cleanup. Actual dialers were B/A in both runs. |
| NAT ↔ Public (A behind NAT) | PASS, Direct QUIC, 40/70 ms | PASS, Direct QUIC, 40/57 ms | Both Invite directions passed application checks and cleanup; actual dialer A in both directions. |
| Public ↔ NAT (B behind NAT) | PASS, Direct QUIC, 50/70 ms | PASS, Direct QUIC, 38/56 ms | Both Invite directions passed application checks and cleanup; actual dialer B in both directions. |
| NAT ↔ NAT | TIMEOUT | TIMEOUT | nftables/conntrack mapping and filtering fidelity is **APPROXIMATED**. Cleanup passed. |
| Single NAT ↔ Double NAT | TIMEOUT | TIMEOUT | Kernel model remains approximate. Cleanup passed. |
| Single NAT ↔ Double NAT, static forward on A | PASS, Direct QUIC, 49/72 ms | PASS, Direct QUIC, 42/54 ms | Authenticated proof, Control, Ping, Chat and cleanup passed; actual dialer B in both directions. |
| Single NAT ↔ Double NAT, static forward on B | PASS, Direct QUIC, 48/71 ms | PASS, Direct QUIC, 40/57 ms | Authenticated proof, Control, Ping, Chat and cleanup passed; actual dialer A in both directions. |
| No-route negative control | Kernel route lookup `NO_ROUTE`; Core TIMEOUT | Kernel route lookup `NO_ROUTE`; Core TIMEOUT | Route absence was independently verified. Core did not return a typed `NO_ROUTE` result; cleanup passed. |

The elapsed-time changes in this small cold-state sample are not evidence of a ranking benefit: the scenarios do not contain prior Recovery evidence, there is one run per topology and the measured path is Interactive Invite. No aggregate success-rate or latency claim is made.

## Coordinator/Relay fixture stability

The three-Core NAT↔NAT coordinator/Relay fixture timed out on both the baseline and NAT.2.1 runs with the same sanitized failure fingerprint (`v3_connectivity_timeout`); application checks were skipped and cleanup passed. In the earlier LAB.3.2 report, the corresponding fixture had passed over QUIC Relay while DCUtR failed and Relay was preserved. The difference indicates that this fixture is unstable across runs/checkpoints; it does not identify candidate ranking as the cause. The targeted `InteractiveV3DirectBudgetFallsBackToRelay` and `InteractiveDirectFailureRetainsExistingRelayConnection` regressions passed. Relay fixture diagnosis or repair is explicitly outside NAT.2.1.

## Tests and validation

Completed checks:

- `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -count=1 -run 'TestRecovery(PathRank|CandidateRanking|SuccessfulEndpointHistory)|TestPeerConnectivity' ./internal/node` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 -count=1 -run 'TestRecovery(PathRank|CandidateRanking)|TestPeerConnectivityConcurrentUpdatesAndCleanup' ./internal/node` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -count=1 -run 'Test(RecoveryPathRankRequiresFreshPeerSpecificAuthenticatedEndpoint|RecoveryCandidateRankingUsesFreshPathWithoutBreakingFairnessOrRelayFallback|RecoveryCandidateRankingPrioritizesFreshEvidenceAndRotatesHistory|RecoveryUnavailableReasonSeparatesUnknownStaleAndPolicyRejected|RecoverySuccessfulEndpointHistoryUsesBoundedAge|InteractiveV3DirectBudgetFallsBackToRelay|InteractiveV3NetworkGenerationInvalidatesLocalCandidateSnapshot|InteractiveDirectFailureRetainsExistingRelayConnection|InteractiveCandidateFreshnessRequiresResidualAttemptWindow|InteractiveV3RepeatedCandidateUpdateCannotRenewExpiredObservation|PeerConnectivityConcurrentUpdatesAndCleanup)$' ./internal/node` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -count=1 -run '^TestRecoveryUsesAlternativeAndPersistsIdentity$' ./internal/node` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=600MiB go vet -p 1 ./internal/node` — PASS, no diagnostics.
- `GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off CGO_ENABLED=0 go build -p 1 -o /var/tmp/prnl-nat21-results/build/pornaul-linux-amd64 ./cmd/pornaul` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -o /var/tmp/prnl-nat21-results/build/pornaul-windows-amd64.exe ./cmd/pornaul` — PASS.
- Baseline/after isolated cold Core matrix described above; task-owned namespace/profile cleanup — PASS for completed runs.
- No external network, WAN, SSH, external STUN, gateway, or public probe was run.

The full `go test ./...` suite and physical Windows runtime were **NOT RUN**. Cross-builds are compile evidence only. The lab result is local Linux evidence and does not establish behavior on real NATs or Windows. NAT.2.1 does not change dependencies or production connectivity policy.

## Conclusion

NAT.2.1 adds a bounded, peer-specific preference for a fresh authenticated Direct endpoint while preserving existing source confidence, retry fairness, candidate eligibility, backoff, and Relay fallback. Targeted unit/concurrency tests support these invariants. The cold lab matrix found no observed Interactive Invite regressions, but it does not yet prove the ranking improves warm Recovery. That evidence is mandatory in NAT.2.5 under the matrix above. The coordinator/Relay fixture's timeout remains an unresolved lab-fixture stability observation, not an attributed NAT.2.1 regression.
