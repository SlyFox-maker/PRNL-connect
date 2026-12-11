# PRNL Connect Handoff

## Current task — NAT.6.3 cold Genesis root cause

**Objective:** Explain why NAT.6.2's shared-socket ICE controller can nominate while full-Core Invite v5 has not achieved authenticated Direct NAT↔NAT. Root cause is still open; do not close NAT.6.3 while the discrepancy is unexplained.

**Branch / worktree / base:** `feature/nat-6-3-ice-assisted-quic-genesis`, `/home/sly/PRNL Connect-nat63`, diagnostic work from checkpoint `b3755b7fc4a009cbfbe8293076cb9251a46d91e6`; this coherent block is committed locally at the branch tip. No push, merge, WAN, or NAT.6.4.

**Current finding:** The controller is not yet a deterministic baseline. Concurrent fixed-port, stable-port-preserving runs include both nomination and timeout. In two controlled-first runs, the first controlled peer obtained a candidate mapping and the other side did not; however, a reverse concurrent run also failed with only one mapped side. One concurrent→controlled-first→concurrent A-controlling sequence was PASS→FAIL→PASS, but other concurrent failures prevent attributing causality to start order. The extra Core-like pre-ICE STUN probe is not established as causal. No production defect is confirmed.

**Unified evidence table:** See [NAT.6.3 report — diagnostic strategy reset](docs/reports/nat-6-3-ice-assisted-quic-genesis.md#diagnostic-strategy-reset--lifecycle-and-minimal-ice-controller). It records NAT.6.2 and full-Core controls, all relevant controller variants, pre-first-check conntrack, lifecycle comparisons, excluded conclusions, and the missing Core-side precheck snapshot.

**Key source comparison:** Both paths use a real `Node` Host, Pion v4.0.10, the shared QUIC UDP socket, and the PRNL dispatcher. Controller candidate exchange and checks use a private test directory. Core v5 adds signed v4/v5 candidate binding and policy, recipient confirmation, then starts the responder check worker before returning Accept and the initiator worker after Accept import. Prior full-Core failures used a readiness barrier, so responder-first order is not a sufficient explanation. Controller pre-check conntrack had one observer/STUN tuple and no peer-candidate tuple on either NAT; equivalent full-Core precheck conntrack was not retained.

**Bounded experiments this block:**

| Variant | Result |
|---|---|
| Core-like pre-ICE STUN observation, fixed stable map | FAIL; both probes succeeded and matched the shared socket. A matched no-extra-probe controller also failed. |
| Controlled side first, A controlling | FAIL; no nomination in 20 s; B mapping present, A absent. |
| Concurrent restore, A controlling | PASS; both mappings verified; nomination in ~602 ms. |
| Controlled side first, B controlling | FAIL; no nomination in 20 s; A mapping present, B absent. |
| Concurrent, B controlling | FAIL; no nomination; A mapping present, B absent. |

Every run used seed `20261223`, fixed local ports 41101/41102, the same test-only stable egress profile, shared sockets, no Relay, and clean namespace teardown. Each controller's pre-check snapshot showed one observer tuple per NAT and zero peer-candidate tuples. Failure-side mapping varied; treat this as unresolved controller/lab variability, not a NAT class or production cause. Do not run another full Invite v5 merely to add counters.

**Test changes:** Test-only responder-first and pre-ICE-STUN controller modes; sanitized pre-check conntrack snapshot before mapping release; corrected the responder-first CLI description/duplicate validation and added its bounded-configuration regression. The standard build selects a no-op barrier and has no lab environment interface. Test binary `/var/tmp/prnl-nat63-minrepro-b3755/pornaul-node-order.test`, SHA-256 `f1078f050ab55919c184745f0fef87eaa1ac0f120185925d549958e1fdf2edf8`; four recent controller outputs are in that task-owned directory and contain sanitized summaries only. Runs cleaned their namespaces and temporary run roots; no lab worker remains.

**Validation:** `GOMAXPROCS=1 GOMEMLIMIT=512MiB GOTMPDIR=/var/tmp/prnl-nat63-minrepro-b3755 go test -c -p 1 -tags pornaul_lab -o /var/tmp/prnl-nat63-minrepro-b3755/pornaul-node-order.test ./internal/node` — PASS; `GOMAXPROCS=1 GOMEMLIMIT=512MiB TMPDIR=/var/tmp go test -p 1 ./internal/node -run '^$' -count=1` — PASS (standard build-tag selection, no tests run); `python3 -B -m unittest lab.test_lab.ExperimentModelTests.test_ice_controller_snapshots_conntrack_before_mapping_release lab.test_lab.ExperimentModelTests.test_stable_mapping_snapshot_requires_exact_source_and_translated_port lab.test_lab.ExperimentModelTests.test_responder_first_ice_controller_requires_deferred_stable_mapping scripts.test_research_harness.HarnessHelpersTest.test_peer_flow_meter_is_counter_only_and_bound_to_two_lab_candidates scripts.test_research_harness.HarnessHelpersTest.test_v5_mapping_is_installed_only_after_both_ice_workers_reach_barrier` — PASS (5 tests); `python3 -B scripts/graphify_project.py build` and `--freshness` — CURRENT; `git diff --check` — PASS. No full suite, production build, WAN, or full Invite v5 was run this block. The four latest controller variants cleaned their namespaces successfully. No task-owned Core/lab worker remains.

**Graphify / docs:** Updated the report, this handoff, and roadmap. Graphify rebuilt once and reports CURRENT for 360 scoped inputs: 5,569 nodes, 15,116 edges, 253 communities; generated JSON/HTML remain ignored.

**Checkpoint scope:** Preserve this diagnostic block as one local checkpoint and stop. Root cause remains open. On resume, first make the minimal stable-map controller's packet/conntrack outcome deterministic using existing captures, then test one incremental Core difference for a reproducible reversible result; do not run full Invite v5 before that gate. NAT.7.2 remains **Unified Invite — Protocol Redesign & Compaction**, covering lifecycle symmetry, candidate freshness, readiness agreement, delay tolerance, message size, and cross-transport interaction; no redesign is started here.

**Temporary artifact restoration:** Restored ignored `lab/artifacts/pornaul-lab` from the task-owned backup and verified SHA-256 `3fdd6483e5ae15030ddbdccdf4763988c360312500dfae1ca646f0a8a9d6fd3d`. The newer test binary and sanitized summaries remain under `/var/tmp/prnl-nat63-minrepro-b3755/` for this open investigation. Preserve Go caches, user data, identities, and research artifacts. Do not remove any path unless ownership is confirmed as this task's.
