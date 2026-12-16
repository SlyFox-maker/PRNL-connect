# HANDOFF

**Updated:** 2026-12-16 (America/Mexico_City)

## Active task

NAT.8.3 — Final Improvements & Closure Direction. Worktree `/home/sly/PRNL Connect-nat83`; branch `feature/nat-8-3-final-improvements`; latest committed production checkpoint `3d60c9e609fadf4ab38481f7e2505d214ad76cb4`; accepted main baseline `1a771c2112dd745d982978d8a3e4817db3d69eaf`. Do not merge, release, start NAT.8.4, or claim READY FOR OPERATOR MANUAL VALIDATION until remaining targeted checks and final gates pass.

## Objective and invariants

Finish the bounded NAT.8.3 corrective/activation scope and provide an operator checklist. Keep original NAT.8.2 manifest and denominator unchanged. Preserve zero-configuration P2P, authentication, signed provenance, explicit consent, replay protection, per-candidate freshness and generations, 90-minute v7 parent / 120-second active window, shared candidate/attempt budgets, cancellation, Direct/Relay/DCUtR/Recovery fallback, approved External STUN privacy policy, and cross-platform behavior. Do not add algorithms/transports or expand the experiment matrix.

## Completed block

- Production fix in `internal/node/interactive_v7_node.go`: default v7 responder now calls the existing bounded `prepareInteractiveV6PredictiveEvidence` only after signed Invite validation and exact Peer-ID confirmation and before signed Accept candidate snapshot. No policy, budget, freshness or security relaxation.
- Regression test `TestInteractiveV7AcceptCollectsBoundedLocalSTUNBeforeCandidateSnapshot` PASS at `3d60c9e`; wrong signer caused no observer request, confirmed signer allowed one bounded observation in signed Accept.
- Standard Linux amd64 binary built from exact clean source `3d60c9e`: SHA-256 `8fc10a0f3da60eb81ec28567313d924c026702d3033b3c096a08a9f42709c955`; `vcs.modified=false`.
- Matched post-fix H07 APDM/APDF↔EIM/APDF with independent observer, seed `770706`, both Invite orientations: authenticated Direct QUIC, proof, Control, bidirectional Ping/Chat and cleanup PASS. Both peers gathered eight fresh observations. Exact candidate-to-peer mapping correlation and causal predictor attribution remain INCONCLUSIVE/UNKNOWN. Evidence hashes are in the NAT.8.3 ledger.
- H08 post-responder-fix APDM/APDF↔APDM/APDF completed both orientations at the full 120-second bound and timed out. Existing B-side H08 Inspector trace shows `predicted-direct` scheduled with one signed candidate but finishing at 0 ms with no candidate submission, immediately after the 20-second ICE stage. Source diagnosis: the local ICE TTL timer called `expireInteractiveV5ICE`, which cleared separately fresh v7 predictions/profile eligibility; candidate/profile freshness exceeded ICE TTL. A narrow working-tree fix now expires ICE state separately and retains only still-fresh transcript-bound v7 predictions. New regression `TestInteractiveV7SignedPredictionSurvivesICECredentialExpiry` PASS. One matched H08 run in each orientation is now required; H07 is unchanged and will not be repeated.
- Earlier current-source PCP, nested PCP, WSS block and pre-fix v7 H07/H08 outcomes are in the report/ledger and remain separate. Do not repeat PCP/nested/WSS unless a concrete relevant change justifies it.

## Resource and process state

The user's NAT.8.3-only disk override is authorized (1 GiB hard reserve, 2 GiB warning, expected artifacts accounted; RAM/PSI/OOM guards unchanged). The standard 5 GiB code guard is currently restored; temporarily reapply only the task-specific disk policy for the two matched H08 runs, then restore standard policy and its focused tests. Current disk is about 4.2 GiB; memory available about 1.1 GiB, free swap about 6 GiB, memory PSI avg10 below 1, OOM count unchanged. Use sequential `GOMAXPROCS=1`, monitor during each run, stop at 1 GiB or critical PSI/OOM. Do not delete caches, worktrees, evidence or user data.

## Next action

Build a clean standard Linux amd64 binary from the corrective source checkpoint, then run exactly one matched H08 A→B and one B→A using seed `770707`, independent observer, packet capture, fresh NAT state and the original APDM/APDF conditions. Inspect whether both sides now submit their still-fresh signed candidate after ICE expiry. Keep packet-to-live-mapping and predictor causality UNKNOWN if not established. Do not repeat H07.

After H08, finish source/evidence activation audit (including all six predictors and fallthrough boundaries), update the stage report, ledger, inventory, ROADMAP, PROJECT_CONTEXT, Regression Knowledge Base and this HANDOFF; validate JSON/JSONL, frozen manifest hashes, privacy, and `git diff --check`. Remove temporary disk override, restore 5 GiB guard, then run remaining required final gates sequentially: full Go suite, vet, targeted Race, Linux and Windows amd64 builds, harness checks, current-v7 cascade review, limited authorized WAN regression only if exact Git-native deployment can be done within existing authorization/resources, and Graphify refresh. Never treat absent WSS WAN, physical Windows, or operator testing as PASS. Keep final status blocked if critical gates remain unrun.

## Exact evidence pointers

- Report: [`docs/reports/nat-8-3-final-connectivity-improvements.md`](docs/reports/nat-8-3-final-connectivity-improvements.md)
- Sanitized ledger: [`docs/reports/nat-8-3-experiment-ledger.jsonl`](docs/reports/nat-8-3-experiment-ledger.jsonl)
- NAT.8.2 frozen manifest SHA-256: `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`
- NAT.8.3 frozen manifest SHA-256: `4244a9f3c3d6d3325d1fdf696d210d949bf81d4f62f50a6684cf5d9d6962ce6c`
- Task-owned run results: `/var/tmp/n83v7-bcYcQG/`; retained captures only under task-owned `/var/tmp/prnl-lab-*`; do not expose unsanitized endpoints.
