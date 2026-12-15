# HANDOFF

**Updated:** 2026-12-15 (America/Mexico_City)

## Active task

NAT.8.2 Connectivity Grand Challenge closure on branch `feature/nat-8-2-grand-challenge`, worktree `/home/sly/PRNL Connect-nat82`. Base main is `78219d53f6b05fd6c482f8f3955433d2a0c355fe`; closure work resumed from feature source `179ca64b2ec0633d29734d372eaeea1595d8ae7a`. The main closure checkpoint `8fbbe7933cfd1c8a1fde4800f8b47e859df61f62` is pushed to the authorized feature branch. No merge, release, NAT.8.3, or Freeze R3.

## Immutable scope and invariants

- Frozen 45-row manifest checkpoint `ab3a7e6463a1b25fe2a33ef8554146774bf89882`; SHA-256 `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`. It was not edited.
- Use current default Invite v7 for primary rows. Keep old v3 baseline evidence separate. Do not alter topology, weights, denominator, Core policy, security, or network budgets; do not infer a pooled success rate.
- Authorized temporary disk exception was 3 GiB floor / warning below 4 GiB / 64 MiB artifact reserve, with all RAM/swap/PSI/OOM checks retained. It has been removed from the harness; standard 5 GiB floor is restored.
- Preserve `.vscode/`, historical worktrees, Freeze/Data Plane refs, caches, standard binaries and sanitized research evidence. No cleanup/destructive Git commands.

## Completed evidence

- Laboratory standard Core source `da1150b471b1ade21f27bfd286e372e7a7404d57`, clean standard binary SHA-256 `18fca131e2e184a826ffbc01495a076215076b0c23b153682304d7fcbbda882a`. Harness-only changes after that source do not change Go production code.
- L2 independent-IX primary cohort completed: 6/6 authenticated Direct QUIC PASS across EIM/EIM EIF, ADF and APDF, both Invite directions. Six no-observer controls timed out before candidate/dial; six `peer-ip` runs remain exploratory.
- All L0–L9 rows and bounded follow-ups are classified in [the stage report](docs/reports/nat-8-2-connectivity-grand-challenge.md), [machine summary](docs/reports/nat-8-2-grand-challenge-summary.json), and [results ledger](docs/reports/nat-8-2-grand-challenge-results.jsonl). Unsupported, setup, timeout, expected no-route and NOT RUN are kept distinct. L7 coordinator stopped before target Invite/dial on the signed-fresh-coordinator-candidate gate. L9 four-Core concurrency is NOT RUN because the unchanged guard allows only three parallel Cores. Shared CGNAT and calibrated IPv6-only models are unsupported.
- Historical native-v3 Public/Public controls: Freeze R1 4/4, Freeze R2 4/4, NAT.2 4/4. Historical NAT/Public/NAT-NAT observer comparisons are NOT_COMPARABLE because old binaries lack the required isolated observer-provider option; setup failures did not start target network attempts.
- Authorized WAN source `179ca64b2ec0633d29734d372eaeea1595d8ae7a`, native standard binaries with `vcs.modified=false`. Arch→Ubuntu and Ubuntu→Arch both passed authenticated Direct QUIC, proof, Control, bidirectional Ping/Chat. Arch→Ubuntu also passed controlled-disconnect Recovery. The result is NAT-to-public, not private-to-private; no predictor/ICE/TCP/WSS/WebRTC/Relay path was observed. Reverse orientation used three OOB values but initial candidates had not expired at Accept.
- No production Go files changed. The immediate warm same-peer proof failure is an evidence-backed candidate, not a confirmed root cause. The historical NAT.2 mixed-version 3/4 result and Freeze R2 late-retry responder-state finding were not rerun/resolved by this fixed v7 matrix.

## Current runtime and validation

- No task-owned process matched task run paths at the last `/proc` scan. Last resource sample: task temp free 7,394,885,632 bytes; MemAvailable 1,630,269,440; SwapFree 6,264,283,136; memory PSI avg10 0; OOM counter 0; max parallel Cores 3.
- Final non-packet Python harness suite: `python3 -B -m unittest lab.test_lab lab.test_asymmetric_search lab.test_pcp_gateway_fixture lab.test_predictive_nat_models scripts.test_research_harness` — **256 passed, 1 existing skip**. JSON/JSONL parsing, unique stage snapshots, manifest SHA, production Go source comparison, and `git diff --check` passed. No Go suite/WAN/build/Race rerun because production Go sources and network behavior were unchanged.
- Graphify's first closure build covered 420 files and reported CURRENT. After publishing the report, the report became a tracked Graphify input; final freshness correctly reported STALE for that one file. Rebuild after this HANDOFF update, verify CURRENT, then commit/push this documentation-only freshness correction to the same authorized feature branch. Main remains at `78219d53f6b05fd6c482f8f3955433d2a0c355fe`. Do not rerun L2–L9, WAN, Go suite, builds, or Race.

## Outcome

Target disposition: **MEASURED / PARTIALLY VALIDATED WITH KNOWN LIMITATIONS**. Detailed evidence and NAT.8.3 backlog are in the linked report. The next action is documentation/integrity validation and checkpoint publication, not another experiment.
