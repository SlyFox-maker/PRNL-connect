# PRNL Connect Handoff

## Current work — NAT.6.4 research coverage gate

**Objective:** Close the original NAT.6.4 coverage audit and determine whether coordinator-mediated fresh candidate exchange merits production implementation. Preserve accepted research and do not repeat completed coordinator cells or validated NAT profiles without a new hypothesis.

**Branch/base:** `feature/nat-6-4-adaptive-mapping`, accepted checkpoint `57b1ef410d69d68d9f2dcee79dcf98099e4630bf`; worktree `/home/sly/PRNL Connect-nat64`.

**Completed:** Audited source and existing evidence for PCP, Pion peer-reflexive/triggered checks, authenticated peer-specific observations, adaptive refresh, mapping behavior and expiry, candidate revisions, and the ICE/STUN/Coordination/Recovery lifecycle. Added a report matrix distinguishing studied, experimentally exercised, benefit confirmed, and disposition. Coordinator result: a narrowly versioned participant-signed candidate update could be designed, but the coordinator must forward it as an unverified hint; a coordinator-facing mapping cannot be assumed valid for a destination-dependent target. Current heterogeneous packet evidence shows the APDM target mapping differed, and no evidence shows an added update would expose a useful target tuple. No production change or defect is justified.

**Evidence reused, not rerun:** Existing NAT.6.4 A–H results and packet correlations at the accepted checkpoint; validated stable EIM/APDF controls and heterogeneous EIM/EIF ↔ APDM/APDF outcomes. These include grant authorized/received with bounded attempts, stable Direct, coordinator removal, and warm Recovery. Detailed records: [`docs/reports/nat-6-4-adaptive-mapping.md`](docs/reports/nat-6-4-adaptive-mapping.md), [`docs/NAT_PROBLEM_KNOWLEDGE_BASE.md`](docs/NAT_PROBLEM_KNOWLEDGE_BASE.md#nat-prob-010--coordinator-grant-does-not-repair-a-heterogeneous-peer-mapping-mismatch).

**Invariants/scope:** No production code, protocol wire change, dependency, policy, authentication, consent, candidate validation, profile, or identity changes. No WAN/SSH, no new lab experiment, no full Go suite. No NAT.6.5, NAT.7.2 implementation, push, or merge.

**Checks:** Graphify freshness was `CURRENT` before edits (366 inputs, 5,730 nodes, 15,478 edges); scoped architecture query was run, then source verified in `nat_profile.go`, Coordination v2, candidate/Invite update, port-mapping and PCP research code/docs. Documentation-only final gate: `git diff --check`, Graphify `--check`, one build, and final freshness. No Core processes are running.

**Completion:** Report the evidence-based disposition for each coverage item, update NAT-PROB-010 and this handoff, refresh Graphify once, create one local documentation checkpoint, and stop. No remote operation is authorized.
