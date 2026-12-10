# PRNL Connect Handoff

## Current task — NAT.6.0 Cold Genesis Root Cause Investigation

**Objective/result:** investigate the Level 2 cold NAT↔NAT Direct timeout using PRNL Core, raw UDP and standalone Pion ICE. Research is complete; no production defect is confirmed and no production source or dependency changed. The evidence and implementation recommendations are in [`docs/reports/nat-6-0-cold-genesis-root-cause.md`](docs/reports/nat-6-0-cold-genesis-root-cause.md).

**Branch/worktree/base:** `feature/nat-6-0-cold-genesis-investigation`, `/home/sly/PRNL Connect-nat60`, based on main `36fc4c86a0c72120f24dc3c19c10e31650b524f8`. One local documentation checkpoint is being finalized; do not publish or merge.

**Confirmed evidence:** in two separate clean Level 2 Linux NAPT runs (seed `20261213`), fresh same-socket STUN observations did not always match the external mapping for the peer destination. Packets to the advertised endpoints reached virtual WAN interfaces but were not delivered to the Core LAN sockets. PRNL v4 timed out in both Invite directions before authentication/proof; each Core made three bounded native connection rounds. Raw UDP sent 20 packets per peer and received none in two controls. One standalone Pion ICE run reported a direct srflx pair and bidirectional payload without TURN, but A-side packet capture was incomplete; the reason for its contrast is unresolved. The Linux nftables/conntrack NAT model is approximate. No production fix is justified.

**Validation:** lab preflight PASS; namespace isolation and cleanup PASS; `git diff --check` PASS; Graphify 0.9.53 CURRENT after final documentation refresh (5,225 nodes, 14,128 edges, 239 communities, 342 scoped inputs). No external network, WAN, SSH, TCP, full Go suite, vet, Race, or cross-build. The lab binary used production code revision `36fc4c86a0c72120f24dc3c19c10e31650b524f8`, lab tag, SHA-256 `cfc1c18f1dc78cd0c7963914d4106d079ff1c1ec2426511697daa5bd2134f8cc`; `vcs.modified=true` was caused by this task's documentation edit. Full report records exact commands and limits.

**Task-owned state:** all experimental namespaces and Core processes stopped; namespace cleanup PASS. Temporary captures, helper scripts and binaries have been removed. Sanitized JSON summaries/CLI traces remain in `/var/tmp/prnl-nat60-evidence`. No profile, identity, user process, persistent cache, or system setting was modified.

**Invariants/exclusions:** no authentication/candidate-policy changes, production implementation, NAT.7, Data Plane, WAN/SSH, external probes, merge, or push. Pion is a feasibility control only; raw UDP is not authenticated PRNL success. Regression Knowledge Base is unchanged because no product defect was confirmed.

**Completion:** the evidence, source review, bounded experiments, documentation, artifact cleanup, and freshness checks are complete. Commit the current documentation as one local NAT.6.0 checkpoint, report its SHA, and stop. Do not begin NAT.6 implementation.

See [`PROJECT_CONTEXT.md`](PROJECT_CONTEXT.md), [`ROADMAP.md`](ROADMAP.md), [`docs/REGRESSION_KNOWLEDGE_BASE.md`](docs/REGRESSION_KNOWLEDGE_BASE.md), and [`docs/roadmap.md`](docs/roadmap.md) for canonical architecture, preserved invariants and future gates.
