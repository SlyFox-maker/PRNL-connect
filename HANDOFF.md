# PRNL Connect Handoff

## NAT.6.4.1 — extended predictive-method coverage

**Status:** Research coverage block complete; **PARTIALLY VALIDATED**. This local checkpoint contains passive NAT-profile evidence and offline/isolated packet research. No active predictor, Invite v6, or authenticated predicted-candidate Core Direct was integrated or validated.

**Branch/worktree:** `feature/nat-6-4-1-predictive-probabilistic`, `/home/sly/PRNL Connect-nat641`, based on `6721982c387905c904c1546e59e20a51d4fbe4fe`. Main, Freeze refs, and Data Plane refs are untouched. WAN, SSH, public probes, push, merge, release, NAT.6.5 are out of scope. No task-owned processes remain.

**Findings:** Offline models cover sequential N+1, variable increments, port preservation, the source EVM/PSM equations, Birthday/set-intersection bounds, adaptive rate shifts, mapping freshness, asymmetric assumptions, and fixed-budget combinations. The bounded synthetic packet batch used APDM/APDF↔EIM/EIF with independent observer IP and 20 fixed seeds per method: bidirectional UDP marker delivery was N+1 2/20, EVM 1/20, PSM 8/20. These fixed synthetic counts are neither statistics nor Core/real-NAT success rates. Production profile code records only low-confidence local-vs-mapped port evidence; allocation sequence remains UNKNOWN and `PredictionEligible=false` because passive observations do not identify all mapping events or concurrent allocations. No method showed enough general, attributable benefit for active candidate selection.

**Validation:** Focused `internal/node` NAT profile tests passed; 9 offline model tests passed; isolated lab preflight/calibration passed (16 packet vectors including 60 predictor pairs). Full Go suite, Race, vet, platform builds, authenticated Core Direct, WAN, public probes, and physical Windows were NOT RUN. Exact commands and scope are in [`docs/reports/nat-6-4-1-predictive-probabilistic.md`](docs/reports/nat-6-4-1-predictive-probabilistic.md).

**Invariants:** Keep Invite v5 candidate binding, authentication, consent, freshness, proof, budgets, cancellation, and Relay behavior. Predicted endpoints are untrusted hypotheses and must never be labeled observed/reachable. Future authenticated candidate revision is a separate protocol/lifecycle question; a signature alone does not establish mapping validity.

**Completion:** This checkpoint updates the NAT Problem Knowledge Base, both roadmap views, PROJECT_CONTEXT, laboratory README, stage report, and Graphify. No further experiment or production predictor is pending in this stage. Keep NAT.6.4.1 partially validated; do not begin NAT.6.5.
