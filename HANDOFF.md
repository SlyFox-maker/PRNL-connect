# PRNL Connect Handoff

## NAT.6.6 — Integration & WAN Validation

**Status:** Audit and targeted validation complete; report disposition is **IMPLEMENTED / VALIDATED WITH KNOWN LIMITATIONS**. No production defect was established and no production source changed.

**Branch/worktree:** `feature/nat-6-6-integration-wan-validation`, `/home/sly/PRNL Connect-nat66`. Base and production source: `d06990dd87dedeb5e81527bc4a9fd475b0b3bcb6`. Local checkpoint remains to be committed. No push/merge.

**Reused exact unchanged evidence:** Integration Gate production checkpoint `e3cbc1d5d723318a967b40157a30b9564da086a4`: standard Invite v6 both WAN orientations, Direct QUIC/authentication/proof/Control/Ping/Chat, delayed Accept, one Recovery; full Go suite, vet, targeted Race and Linux/Windows builds. WAN is NAT↔Public and did not activate ICE or N+1/EVM.

**New targeted results:** Standard binary SHA-256 `b1d4de3fb62316d4d3833f0166c81e5c1ec833c401abbf7fbe87c04078606922`, embedded revision d069 and `vcs.modified=false`. Existing isolated `udp-unavailable` v5 coordinator/Relay topology: Invite A→B passed authenticated Relay→Direct TCP/DCUtR; inverse B→A DCUtR failed and authenticated Relayed TCP was retained. Both directions passed proof, Control/Ping/Chat and cleanup. Coordinator grant was NOT_RUN in the direct-upgrade direction and PASS in the Relay direction. NAT is a Linux conntrack approximation; this is one matched direction pair, not general NAT/WAN proof. Lab preflight passed and external network was disabled.

Ten focused tests passed: six v6/v5 fallback, transcript, freshness, generation and Relay-retention tests; three budget/cancellation tests; one shared ICE dispatcher cancellation/cleanup test. Full suite/vet/Race/cross-build/WAN were not repeated because production source did not change. Commands and matrix are in `docs/reports/nat-6-6-integration-wan-validation.md`. No WebRTC, WSS, predictive NAT↔NAT, or universal transport cascade claim. NAT.7 cascade remains future work; WebRTC blocker work remains in existing NAT.7.1/LAB.6/LAB.7 ownership.

**Documentation:** report, canonical mechanism inventory/index, ROADMAP, PROJECT_CONTEXT and HANDOFF updated. Regression KB unchanged because no product defect was confirmed. Graphify 0.9.53 rebuilt once and freshness is CURRENT over 391 inputs; `git diff --check` and JSON parse pass.

**Cleanup/next:** task-owned standard binary, run summaries, and detached build worktree are removed after recording sanitized results. Main worktree and its untracked `.vscode/` are untouched. Freeze tags and Data Plane refs unchanged. Commit one clean local checkpoint; do not push, merge, start LAB.4, NAT.7, or other new stages without separate authorization.
