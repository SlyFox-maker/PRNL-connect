# PRNL Connect Handoff

## NAT.6.4.1 — closed

**Disposition:** **CLOSED — IMPLEMENTED / PARTIALLY VALIDATED**, not FULL PASS. Code/test checkpoint `43dd6f4c6c01f8e861a35494590ec14304933bef` on `feature/nat-6-4-1-predictive-probabilistic`; this closure checkpoint records final disposition and follow-up ownership. WAN, public probes, and physical Windows runtime were NOT RUN. NAT.6.5 was not started.

**Evidence:** Preserve the historical synthetic packet result unchanged: N+1 2/20, EVM 1/20, PSM 8/20. Test-only Linux Invite v6 reached authenticated Direct QUIC, ICE nomination/path match, expected Peer ID, Invite proof, Control, bidirectional Ping/Chat, and cleanup for N+1 once and EVM three times on independent seeds in selected one-sided APDM/EIM profiles, across both Invite orientations. Matched v5 baseline TIMEOUT. PSM Core in a different smooth sequential allocator model and two-APDM N+1 Core TIMEOUT without nomination. These are not success rates or physical NAT evidence.

**Isolation/security:** Invite v6 and active predicted candidates compile only under `pornaul_lab && linux`; standard-build regression confirms no lab v6 command/parser/response interface. v5 wire behavior remains unchanged. Predictions are signed, session/generation-bound, explicitly unverified, and cannot substitute for libp2p authentication or Invite proof. No active predictor is enabled in standard production. Allocator class/rate and unobserved mappings remain `UNKNOWN` without attributable evidence.

**Corrected diagnostic issue:** `PRNL-REG-LAB-PREDICT-001` documents the lab sidecar regex omission of `_`, which mislabeled model attribution but did not affect packet transmission or dialing. Fix and regression test are included. NAT-PROB-017 records the bounded Core results; NAT-PROB-016 retains the earlier packet experiment.

**Validation:** Python lab suite 107 PASS; targeted lab-v6, prediction, v5, and standard-build isolation Go tests PASS; full Go suite PASS before the final CLI-only build-tagged response-version guard, with targeted standard/lab CLI tests rerun PASS after it; targeted Race and vet PASS before that guard; Windows amd64 cross-build PASS after the guard. No shared Core lifecycle changed after the full suite/Race run.

**Preserved follow-ups:** LAB.5 covers interleaved-allocation PSM, variable increments, bounded model portfolios, and two destination-dependent NATs, only with a new hypothesis. NAT.7 must evaluate confirmed N+1/EVM as additive, bounded Direct strategies after standard mechanisms; the lab-only PASS does not authorize production activation. NAT.7.2 must account for v6 predicted-candidate semantics and signed revisions/readiness. NAT.8.1 must retain independent behavior discovery, confidence/freshness and UNKNOWN boundaries. Grand Challenge must compare against matched baselines and distinguish port-match probability from authenticated Direct. Canonical details: [`docs/roadmap.md`](docs/roadmap.md).

**Graphify:** regenerated after the closure documentation changes; freshness CURRENT. Artifacts are ignored and not part of the Git checkpoint.

Detailed scenario outcomes and exact validation commands are in [`docs/reports/nat-6-4-1-predictive-probabilistic.md`](docs/reports/nat-6-4-1-predictive-probabilistic.md).
