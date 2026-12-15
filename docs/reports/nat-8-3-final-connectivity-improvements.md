# NAT.8.3 — Final Connectivity Improvements & Pre-Freeze Validation

**Status:** IN PROGRESS. The stage is not closed.
**Base main:** `1a771c2112dd745d982978d8a3e4817db3d69eaf`
**Current branch:** `feature/nat-8-3-final-improvements`
**Current production checkpoint:** `de22b915d5d90af6f5d414e94013b668ac77079e`
**Current standard Linux amd64 binary:** SHA-256 `c23f5c310f4783d7bd0c0ccaceee35f667ab8e815462b5cc1729e437150d30f7`, `vcs.modified=false`.

## Baseline and evidence policy

The immutable NAT.8.2 manifest remains byte-identical: SHA-256 `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`, 45 rows. Existing NAT.8.2 results are historical controls, not rewritten or reweighted. The separate [NAT.8.3 manifest](nat-8-3-validation-manifest.json) freezes four remaining mapping-expiry and Recovery checks; earlier NAT.8.3 work is explicitly marked exploratory/diagnostic in the [sanitized JSONL ledger](nat-8-3-experiment-ledger.jsonl).

The tests are external-network-disabled and use isolated Linux NAT approximations. A Linux conntrack result is not evidence for all consumer routers or CGNAT. WAN results from earlier stages are NAT-to-public; they do not prove private-to-private traversal.

## Confirmed corrections

1. **Coordinator freshness:** checkpoint `0f16f7c` added a separately coordinator-signed, session/generation/entry-bound v7 candidate freshness supplement while preserving v4 wire semantics. V7 advertises coordination only when a signed current candidate exists.
2. **Warm proof admission:** `0f16f7c` separated the v4/v7 bounded per-peer proof token bucket from the legacy v3 policy without weakening authentication or replay checks.
3. **Harness evidence:** `bcfd8a8` corrected final result projection after teardown; `e58d72b` fixed v7 session-correlated coordinator-grant attribution in sanitized diagnostics.
4. **Signed-core freshness regression:** `de22b91` fixed a second confirmed defect. When a coordinator candidate expired between v4 core signing and v7 snapshot creation, the old snapshot helper removed the coordinator entry, mutating the signed v4 core and causing `interactive v4 signature is invalid`. The replacement preserves the signed entry set and zeros only freshness whose signed attestation or local monotonic deadline is no longer valid. The RED test failed with one coordinator entry removed; focused regressions pass. See `PRNL-REG-NAT83-V7-SIGNED-COORD-001` in the Regression Knowledge Base.

## Completed validation to date

| Cohort | Result | What is established | Boundary |
|---|---|---|---|
| Immediate warm v7, both Invite directions, source `0f16f7c` | PASS | Consecutive authenticated Direct QUIC sessions, proof and Control/Ping/Chat | Predictor causality was not observed; unchanged by `de22b91` |
| Matched EIM/EIF Direct, coordinator configured vs peer-only, source `0f16f7c` | Both PASS | Authenticated Direct QUIC and applications in both runs; warm Direct after coordinator removal passed | Coordinator run had no grant event and same-profile peer-only also passed; no added utility claim; mapping attribution remains incomplete |
| Kernel-NAPT approximate coordinator Direct vs peer-only, source `0f16f7c` | Both TIMEOUT | Coordinator grant was authorized and received; 2 candidates, 5 attempts, no ICE nomination; matched peer-only also timed out | Linux fixture only; no target application; not a production defect or real-router conclusion |
| Kernel-NAPT approximate coordinator Relay fallback, source `0f16f7c` | PASS | Authenticated TCP Relay, proof, Control/Ping/Chat; tracer-confirmed DCUtR failure retained Relay | Relayed only; not Direct or Hole Punching |
| WSS coordinator underlay before/after `de22b91`, seed `826020` | Before: Invite creation failed. After: PASS | After fix, authenticated WSS underlay packet evidence and authenticated target WSS Relay path; proof and Control/Ping/Chat passed | `coordinator_grant_flow=NOT_OBSERVED`; no Direct/DCUtR evidence. WSS-underlay direct coordination is not proven by this Relay path. |
| Frozen L5 250 ms mapping / 2 s delayed Accept, both orientations, source `de22b91` | TIMEOUT / TIMEOUT | 2 candidates and 5 attempts each; packet capture passed; cleanup passed | No ICE nomination; per-peer mapping attribution INCONCLUSIVE; applies to isolated Linux fixture only |
| Frozen current-v7 NAT Recovery, both orientations, source `de22b91` | TIMEOUT / TIMEOUT | Both sessions had authenticated Direct QUIC before trigger; 3 failed Recovery events each; cleanup passed | No replacement cycle; post-Recovery apps skipped. A→B pre-trigger apps passed; B→A pre-trigger app readiness not explicitly captured. Not a confirmed Core defect. |
| Cold default v7 WAN A→B, source `de22b91` | Partial PASS | Authenticated Direct QUIC, initiator proof verified locally, bidirectional Ping/Chat delivered | Responder reports response sent / remote receipt unknown. B full status exceeded the IPC response limit; B Control-state attribution and cleanup were not yet captured. NAT-to-public only. |

Exact sanitized run references and hashes are in the JSONL ledger. The pre-fix WSS run is retained as the failing outcome; it is not reclassified as a network failure.

## Targeted regression validation

`env GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/node -run '^TestInteractiveV7(CoordinatorSnapshotKeepsExpiredSignedEntries|WSSCoordinatorFreshnessPreservesInviteSignature)$' -count=1` — PASS after the source fix; the expired-signed-entry test was first observed RED (`got 1 want 2`).

`env GOMAXPROCS=1 GOMEMLIMIT=900MiB go test -p 1 ./cmd/pornaul -run 'TestAutomationCommandParsingAndTimeoutBounds|TestStatusCLIUsesBoundedSummaryWhenFullSnapshotExceedsIPCSize|TestConnectionsAutomationCommandShowsNegotiatedSecurityProtocol' -count=1` — PASS for the bounded status fallback and authenticated Control-state projection. The new diagnostic source delta still needs an exact-checkpoint build and WAN confirmation.

The post-fix WSS laboratory run used the exact standard binary built from `de22b91`, with no build tags and `vcs.modified=false`. WSS packet evidence, process health and cleanup passed. `git diff --check` passed before the corrective commit.

## Remaining work

- Finish source/evidence audit of signed capability symmetry, candidate eligibility, strategy execution, common deadlines/budgets, fallback, cancellation and Recovery for every mechanism in the original inventory. Reuse exact unchanged-source evidence; leave causality `UNKNOWN` without session/attempt attribution.
- Keep heterogeneous ADM/APDM and nested/PCP outcomes separate from setup failures and approximate-kernel limits. Do not repeat the 90 ICE-only or 19 Core v5 matrices.
- Confirm the bounded status projection and per-connection Control cache on a clean exact-checkpoint binary, then finish current-v7 Arch↔Ubuntu cold checks in both orientations, warm Fast Path, and Recovery where the session permits. Distinguish NAT-to-public from private-to-private.
- After production sources stabilize, run required full Go suite, vet, targeted Race, Linux/Windows amd64 builds, relevant Python checks, final representative lab gates, JSON/JSONL/privacy/diff checks and Graphify freshness.
- Prepare the operator manual-validation checklist. Physical Windows runtime and user-operated network tests remain `NOT RUN` until the operator performs them.

No aggregate Grand Challenge percentage is calculated from these mixed historical and targeted cohorts.
