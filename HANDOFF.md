# HANDOFF

## Active task — NAT.8.5.3 bounded Connectivity Lab closure

**Updated:** 2026-12-17. Worktree `/home/sly/PRNL Connect-connectivity-lab`; branch `feature/connectivity-lab`. Base `b16fb38548f4eedb8271d200f6bcfb35c848c980`; local implementation checkpoint `4b8a7ef70c015c5ec0795e099276f7f4f950403f`. Local and remote main both remain `1a771c2112dd745d982978d8a3e4817db3d69eaf`. No push, merge, Freeze, or worktree cleanup.

**Objective:** finish the bounded NAT.8.5.3 follow-up for the operator-reported Windows → Android USB tether → Beeline test; separate local listener self-connection, STUN-mapped self-connection, same-socket hairpin evidence, and independent WAN reachability. Correct confirmed candidate-classification and Full Test completion issues without changing planner policy, security, freshness, budgets, or NAT behavior.

**User-supplied evidence:** source reported as `bbe38c3`, not independently verified from raw files. Both Invite orientations passed authenticated same-device Direct QUIC, local proof, Control and bidirectional Ping/Chat; attribution was `listener` on both sides. Zero active mappings, gateway unavailable, hairpin UNKNOWN, four IPv4/zero IPv6 policy-eligible candidates per peer, ICE gathered four but did not nominate and counters were unavailable, predictors unused, independent WAN NOT RUN. STUN counters were 24 provider-probe attempts plus four ICE-gather reservations. Exact endpoints/interfaces, per-Core counters, packets and synchronized peer traces were not provided. Do not infer Android/Beeline NAT/filtering or WAN reachability.

**Confirmed findings and changes:**

- A `listener` source is a local Host listen address accepted by endpoint candidate policy. It is unverified and does not prove packet egress/reachability. Same-device Direct cannot distinguish local routing from hairpin without separate packet evidence.
- `matchedSignedDirectPath` now reports explicit ambiguity when one active remote tuple matches multiple signed provenances/paths. This is diagnostic attribution only; the normal planner is unchanged.
- Pinned IPv4 address classification omitted some IANA special-purpose ranges. Added explicit IPv4 host-candidate exclusions and regression cases for private/shared CGN, loopback, link-local, documentation, benchmarking, multicast/reserved and special-use ranges. This is a confirmed classifier defect, not established as the cause of the supplied Windows candidate counts. Public-address policy eligibility is not reachability.
- Full Test now waits at most 2.1 seconds for a same-socket/generation hairpin result attributable to its own newly started NAT Inspector run. An in-process `StartedByCaller` marker distinguishes a created run from a joined run and is omitted from JSON/IPC. Existing checks, other Inspector runs, cancellation, timeout, and generation changes are handled without extra probes or extended deadlines.
- A true STUN-only External Self execution is feasible with a test-only source allowlist on disposable peers before Invite/Accept signing. It was NOT RUN; a post-hoc attribution filter cannot prevent listener fallback. No production planner override was added.

**Validation on the current working tree:**

- `env GOMAXPROCS=1 GOMEMLIMIT=500MiB go test -p 1 ./internal/netpolicy -count=1` — PASS.
- `env GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/node -run '^TestNATInspectorFullModeRespectsDisabledPolicyAndCanCancel$' -count=1` — PASS; creator-vs-joiner ownership and JSON omission.
- `env GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/connectivitylab -run '^(TestExternalPathAttributionRejectsLocalPrivateOrMismatchedPath|TestFullTestWaitsForItsOwnBoundedHairpinCheck|TestFullTestDoesNotWaitForPreexistingHairpinCheck|TestFullTestHairpinWaitIsBounded|TestFullTestRecognizesHairpinCheckCompletedBeforeSnapshot|TestFullTestDoesNotWaitForAnotherInspectorsHairpinCheck|TestFullTestHairpinWaitHonorsCancellation)$' -count=1` — PASS.
- After adding the multiple-active-path ambiguity case, `env GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/connectivitylab -run '^TestExternalPathAttributionRejectsLocalPrivateOrMismatchedPath$' -count=1` and `env GOMAXPROCS=1 GOMEMLIMIT=700MiB go vet -p 1 ./internal/connectivitylab` — PASS.
- `env GOMAXPROCS=1 GOMEMLIMIT=700MiB go vet -p 1 ./internal/node ./internal/connectivitylab ./internal/netpolicy` — PASS.
- Standard CGO-disabled Linux amd64 and Windows amd64 builds — PASS on the final source delta, sequential and task-owned outputs. Hashes: Linux `655d3209f0492cb19a48010c21d4cfbae1797f98fa85421933a49d8e68307397`; Windows `93b335136e087cb5830b90ae18ec42fb4d450541aca5623b3cff2ba6b68e7174`. Go build info: revision `b16fb38548f4eedb8271d200f6bcfb35c848c980`, `vcs.modified=true`. Scratch binaries were verified and removed.
- Earlier Assisted WAN/no-dial targeted tests, TUI tests, rootless lab preflight and targeted Race remain as recorded in the report; no new WAN/lab Core experiment was run here. Full Go suite and full `go vet ./...` were not rerun. The operator supplied a physical Windows run; this task did not replay it or collect native packet evidence.
- `gofmt`, targeted `go vet` for affected packages, and `git diff --check` pass. Graphify 0.9.53 check/build/freshness PASS for the final closure content: 433 inputs, 7,394 nodes, 308 aggregated communities, CURRENT.

**Resources:** standard 5 GiB disk guard retained. Last observed disk free 7.1 GiB, MemAvailable about 2.2 GiB, free swap about 5.3 GiB; memory PSI was low at the end of sequential package tests/builds. OOM counter observed as 1 with no attributable task event; no user processes were stopped. Build artifacts and only their empty task-owned directories were removed; Go caches and unrelated files remain untouched.

**Next:** no further implementation action until operator direction. The bounded continuation is complete; retain full suite/WAN/physical replay as unrun. Do not push, merge, start NAT.8.5.4, or begin Freeze R3.

Detailed source/evidence findings and references: [`docs/reports/nat-8-5-3-assisted-wan-cold-join.md`](docs/reports/nat-8-5-3-assisted-wan-cold-join.md). Related confirmed invariants/regressions are in [`docs/REGRESSION_KNOWLEDGE_BASE.md`](docs/REGRESSION_KNOWLEDGE_BASE.md).
