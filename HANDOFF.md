# HANDOFF

**Updated:** 2026-12-15 (America/Mexico_City)

## Active task

NAT.8.3 — Final Connectivity Improvements & Pre-Freeze Validation. Branch `feature/nat-8-3-final-improvements`, worktree `/home/sly/PRNL Connect-nat83`, based on accepted main `1a771c2112dd745d982978d8a3e4817db3d69eaf`. Use current default Invite v7 and the standard production Core. User authorized bounded lab work, Arch↔Ubuntu WAN validation, and ordinary pushes only to this feature branch. Main merge, NAT.8.4/Freeze R3, Data Plane and unrelated endpoints are out of scope.

## Objective and deliverables

Resolve confirmed NAT.8.2-derived integration/lifecycle defects; audit real activation through formation → signed v7 representation → decode/freshness/eligibility → scheduling → execution → outcome; improve matched failures only when evidence and safe implementation justify it. Preserve a readable NAT.8.3 before/after experiment ledger linked to the immutable NAT.8.2 manifest. Finish with automated validation and a verified checkpoint READY FOR OPERATOR MANUAL VALIDATION, or state concrete blockers and actual disposition. Supply the requested manual Arch/Ubuntu/physical-Windows checklist; never claim manual results before operator evidence.

## Priority questions

1. v7 coordinator capability versus fresh signed coordinator candidates and optional-mechanism availability.
2. Immediate warm Fast Path proof failures and bounded anti-abuse admission.
3. End-to-end mechanism activation/diagnostic attribution, including signed revisions and symmetric Invite/Accept.
4. Heterogeneous ADM/APDM, no-STUN, nested/PCP, mapping expiry and candidate refresh.
5. Recovery, post-Recovery app readiness, fallback and planner residual waits.
6. Previously researched WebRTC/temporary-peer or predictor approaches only for a concrete observed problem with safe matched validation.

## Baseline and invariants

- Preserve `docs/reports/nat-8-2-grand-challenge-manifest.json` byte-for-byte; expected SHA-256 `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`, 45 rows. Do not alter old results, denominator, seeds, weights, restrictions, or success definitions. New NAT.8.3 runs use separate manifest/ledger and explicit links to original row IDs.
- Baseline evidence: L2 independent IX 6/6 authenticated Direct QUIC; no-STUN 6/6 before candidates/dials; heterogeneous L3 12 timeout; nested L4 6 timeout; inner PCP 4 timeout; warm Fast Path 2 proof failures; expired mapping and NAT Recovery timeouts; current-v7 coordinator/Relay/DCUtR stopped before target connectivity; WAN Direct QUIC in both orientations was NAT-to-public only; favorable repeats 20/20; endurance 25/25; recorder cohort 24/24. Keep unsupported/setup/inconclusive/unknown separate.
- Preserve persistent Ed25519 identity, expected Peer ID auth, explicit review/consent, signed Invite/Accept/revisions, replay protection, session proof, monotonic deadlines, candidate freshness and generations, 90-minute parent Invite, 120-second active window, common bounded attempt budgets, existing authorization/resource admission, legacy compatibility, Noise-first TCP and STUN privacy. No mandatory public infrastructure, Russian STUN without explicit opt-in, mass scanning, fabricated candidates, TTL extension, weakened filtering/authentication, or unbounded work.
- Keep prior successful Direct, Relay, DCUtR, Recovery and entry-point paths additive. Do not claim private-to-private from research-server WAN or Direct from ordinary TCP/Relay evidence.

## Method and validation

Use regression-first investigation: health/setup, last successful evidence, prior fixes, relevant execution path, one falsifiable hypothesis, smallest discriminating experiment, matched baseline when comparable. Do not rerun the full NAT.8.2 matrix. Run focused regressions after each behavior change and affected matched scenarios; final production block requires full Go suite, vet, targeted Race, Linux/Windows builds, relevant Python/harness checks, representative lab, authorized bounded WAN, JSON/JSONL/privacy/diff checks, and Graphify CURRENT. Reuse unchanged evidence by exact SHA; never call it a new run.

## Initial navigation and state

Graphify was CURRENT at base; scoped queries located v7 `validateV7CandidateFreshness`, `validateCapabilitySetV7`, coordinator `candidates.go`, Fast Path `confirmInteractiveV7FastPath`, and `internal/node/connectivity_planner.go`. These are navigation leads; source and tests remain authoritative. Main was tracked-clean at the base except user `.vscode/`; preserve it. Base disk had about 7.3 GB free, MemAvailable about 1.4 GB, swap about 5.7 GB and memory PSI avg10 0; standard 5 GiB disk guard applies.

## Completed block: two confirmed P0 corrections

- **Coordinator freshness:** confirmed the production boundary where Coordination v2 omitted `FreshnessTTLMillis` from its v4 entry transport while Invite v7 required coordinator-authenticated fresh candidate evidence. Added an additive v7-only signed supplement bound to the v4 entry digest, session, both Peer IDs, generation and per-candidate TTL. Legacy v4 entry wire semantics remain unchanged. V7 no longer advertises/uses stale or unsigned coordinator candidates; old coordinators can still serve v4.
- **Warm proof rate limit:** source and the matched 1100 ms cooldown control support the one-second shared v3 peer limiter as the immediate v7 warm-session rejection boundary. Added a separate bounded v4/v7 per-peer token bucket matching the existing peer-session cap; v3 policy remains unchanged and proof signature/replay checks still precede token consumption.
- Added regression knowledge entries `PRNL-REG-V7-COORD-FRESHNESS-001` and `PRNL-REG-WARM-V7-PROOF-RATE-001`.
- Targeted command PASS: `env GOMAXPROCS=1 GOMEMLIMIT=900MiB go test -p 1 ./internal/invite ./internal/coordination ./internal/node -run 'TestInteractiveV7(CoordinatorFreshness|CapabilityPortfolioSemanticRoundTrip|MatchedV61SizeMatrix|ImmediateWarmFastPathConsecutiveSessions)|TestCoordinationV2(V7FreshnessSupplementPreservesLegacyEntryWire|HostFlowIssuesAndRedeemsConfirmedGrant)|TestInteractiveV4(UnpinnedConsentConnectAndProof|ProofRateBucket)' -count=1`.
- Targeted Race PASS: `env GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -race -p 1 ./internal/node -run 'TestInteractiveV4ProofRateBucket|TestInteractiveV7ImmediateWarmFastPathConsecutiveSessions|TestInteractiveV7CoordinatorFreshnessAndFailoverCoreIntegration' -count=1`.
- Local checkpoint `0f16f7c59d29faef477b1c3cf184ff87caea554d` contains the P0 code/tests. Exact standard Linux amd64 binary: SHA-256 `f99262a0f06353430aeb524fee4d9b45cfa9dc05a974aa51fa1ab66b6cfc625d`, `vcs.revision=0f16f7c59d29faef477b1c3cf184ff87caea554d`, `vcs.modified=false`.
- The first warm standard-binary runner invocation reached teardown but failed while serializing final JSON (`NameError: disk_warning`); no result ledger was produced, and no network outcome is inferred. All task Cores/namespaces were cleaned. Fixed the harness projection without changing resource thresholds and added `test_disk_warning_is_bounded_by_optional_policy_threshold`; `python3 -B -m unittest lab.test_lab -k disk_warning` PASS. Added setup incident `PRNL-OPS-LAB-RESULT-001`.
- Lab preflight PASS; external network disabled; rootless namespaces and captures available. `/home` and `/var/tmp`: 6.5 GiB free; MemAvailable ~1.9 GiB, swap free ~5.7 GiB, PSI avg10 0, OOM 0. Immutable NAT.8.2 manifest hash rechecked and unchanged: `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`.
- Immutable NAT.8.2 manifest hash rechecked and unchanged: `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`.

## Current next action

Commit the harness result-serialization correction and its regression test, then rerun the immediate warm Fast Path in both directions using exact standard production source `0f16f7c59d29faef477b1c3cf184ff87caea554d`. Preserve the failed invocation as a runner incident, not a connectivity result. Continue with bounded current-v7 coordinator Direct/Relay controls, then inspect remaining P0/P1 execution boundaries and select only discriminating matched lab rows; do not replay the full NAT.8.2 matrix.
