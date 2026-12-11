# PRNL Connect Handoff

## Current task — Research-driven NAT/LAB roadmap checkpoint

**Objective:** preserve NAT.6.1 integration limits, formalize research-first NAT method selection and fixed-baseline comparison, add the NAT Problem Knowledge Base, then begin authorized NAT.6.2 in a separate feature worktree.

**Current main/base:** `main` and `origin/main` were verified at `df2763a68271e94eb5068a02eecb70b9c0627db1`. NAT.6.1 feature branch was pushed at the same SHA and fast-forward integrated. No tags or Data Plane refs were changed. Main worktree was clean immediately after integration.

**NAT.6.1 evidence to preserve:** targeted STUN/Core tests, Race Detector, vet, and Linux/Windows builds passed; broad `internal/node` suite was manually stopped after five minutes without output; physical Windows runtime was not run; isolated lab runs preceded final socket-scoped PRNL pending hardening. See [`docs/reports/nat-6-1-shared-socket-dispatcher.md`](docs/reports/nat-6-1-shared-socket-dispatcher.md). Do not convert incomplete validation into PASS or FAIL.

**Documentation checkpoint:** update AGENTS and the Laboratory-First workflow to require RFC, peer-reviewed, and pinned implementation research for new NAT methods; establish a fixed relevant lab baseline and compare unchanged scenario composition/weights; preserve separate accounting for cold Genesis, STUN, coordinator, Relay-assisted Direct, and final Relayed outcomes. Add `docs/NAT_PROBLEM_KNOWLEDGE_BASE.md`, update LAB.4/5 and NAT.7.1/7.2, and record Grand Challenge's preliminary 60–80% authenticated-Direct target as aspirational against a predeclared matrix. Do not alter test composition or weights.

**Invariants:** do not weaken authentication, consent, endpoint validation, freshness, budgets, resource bounds, or Backward Connectivity Compatibility. Pion ICE is not PRNL authentication; keep libp2p Peer ID and Invite proof. Unsupported NAT models remain `UNSUPPORTED`.

**Next action:** finish docs/Graphify as one separate documentation checkpoint, then branch/worktree NAT.6.2 from the resulting updated main. NAT.6.3, WAN, push/merge of NAT.6.2, and Data Plane work are outside scope.
