# HANDOFF

**Updated:** 2026-12-15 (America/Mexico_City)

## Current state

NAT.8.2 Connectivity Grand Challenge is accepted as **MEASURED / PARTIALLY VALIDATED WITH KNOWN LIMITATIONS**. Accepted evidence checkpoint: `75d5ba3149c5ab708996f976c90c3aef66d4c33c` on `feature/nat-8-2-grand-challenge`; expected main baseline: `78219d53f6b05fd6c482f8f3955433d2a0c355fe`. The user authorized feature publication, fast-forward integration from `/home/sly/PRNL Connect`, and ordinary main push. Check live Git refs for final integration state; this file is not a substitute for them.

## Evidence and invariants

- Frozen manifest: 45 rows; SHA-256 `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`. It is immutable and unchanged. Do not change denominator, scenario weights, network conditions, or success definitions.
- Standard laboratory Core source `da1150b471b1ade21f27bfd286e372e7a7404d57`; standard WAN source `179ca64b2ec0633d29734d372eaeea1595d8ae7a`. No production Go source changed. Do not rerun completed Go/WAN/Race/vet/build gates without a concrete reason.
- L2 independent IX: 6/6 authenticated Direct QUIC; no-observer controls: 6 timeouts before candidate/dial. L3: 12 profile-specific timeouts. L4 nested and inner-PCP limitations; shared CGNAT unsupported. L5 mixed. L6/L7 reached a pre-target Invite-v7 coordinator freshness boundary. L8 ADM/APDM and no-route outcomes remain separate. L9 repeatability, endurance, Recovery and recorder evidence retain their row-level limits.
- WAN Arch↔Ubuntu passed Direct QUIC in both orientations with proof, Control and bidirectional Ping/Chat; Recovery passed Arch→Ubuntu only. This was NAT-to-public, not private-to-private. No individual predictor causality or aggregate traversal rate is claimed.
- Preserve historical baselines separately. Do not convert setup failure, INCONCLUSIVE, NOT RUN, or UNSUPPORTED to target connectivity failure.
- Temporary 3 GiB task disk exception has been removed; standard 5 GiB floor and RAM/swap/PSI/OOM guards are restored. No task-owned process was left running. Preserve user `.vscode/`, historical worktrees/evidence, caches, Freeze tags and Data Plane refs.

## Validation already completed

- `python3 -B -m unittest lab.test_lab lab.test_asymmetric_search lab.test_pcp_gateway_fixture lab.test_predictive_nat_models scripts.test_research_harness` — **256 passed, 1 existing skip**.
- Manifest hash/row-count, JSON/JSONL parsing and unique record IDs, production Go source comparison, and `git diff --check` passed for the accepted checkpoint. Reuse the recorded results; do not rerun Grand Challenge, WAN, full Go suite, Race, vet, or platform builds for documentation-only changes.
- Detailed row evidence and limits: [`docs/reports/nat-8-2-connectivity-grand-challenge.md`](docs/reports/nat-8-2-connectivity-grand-challenge.md), summary JSON, immutable manifest, and JSONL ledger.

## Integration and next stage

The current authorization permits only NAT.8.2 feature publication, fast-forward merge into main, ordinary push, and final Graphify refresh. Preserve the full required NAT.8.3 scope in [`docs/roadmap.md`](docs/roadmap.md); NAT.8.3, NAT.8.4, release, and Freeze R3 are not authorized by this task. Do not alter the manifest or experimental results.
