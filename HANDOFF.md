# PRNL Connect Handoff

## Current work state — NAT.6.3 minimal Linux NAT/conntrack reproducer

**Task:** Identify why ordinary outbound UDP can reach forward/pre-SNAT/SNAT counters yet be absent on WAN and lack its expected conntrack mapping, then run only the specifically requested post-localization ICE/Invite controls.

**Worktree:** `/home/sly/PRNL Connect-nat63`; branch `feature/nat-6-3-ice-assisted-quic-genesis`; source checkpoint/base `8cb4380d402bfa4733ace324b4e7174179c9ff38`. This diagnostic block is recorded as the current branch-head checkpoint. NAT.6.3 remains open and unmerged.

**Finding:** In the existing approximate two-NAT Linux lab, fixed local UDP ports `41101/41102` plus exact one-port egress-only source-preserving SNAT reproduce a prior-inbound-dependent failure with ordinary UDP. The inbound flow's conntrack reply tuple equals the only tuple available to the reciprocal outbound flow. A controlled A–D sequence shows PASS before inbound, FAIL after inbound, and PASS without prior inbound. Linux v6.18.60 source supports tuple uniqueness/collision handling as the best explanation. The exact runtime conntrack confirmation/drop hook was not observed; this does not classify real NATs, establish a kernel bug, or explain all full-Core v5 failures. No production defect was confirmed.

**Post-localization checks:** Current fixed-port shared-socket ICE-only NAT↔NAT run passed; both agents nominated and candidate mappings matched. Full-Core v4 A→B timed out. Fixed-port v5 timed out in both orientations before nomination. Dynamic-listener v5 timed out in both orientations. Full-Core peer-flow mapping evidence was one-sided, making those stable-mapping cells inconclusive. Detailed evidence: [`docs/reports/nat-6-3-minimal-kernel-nat-reproducer.md`](docs/reports/nat-6-3-minimal-kernel-nat-reproducer.md), [`docs/reports/nat-6-3-ice-assisted-quic-genesis.md`](docs/reports/nat-6-3-ice-assisted-quic-genesis.md), and NAT-PROB-009 in [`docs/NAT_PROBLEM_KNOWLEDGE_BASE.md`](docs/NAT_PROBLEM_KNOWLEDGE_BASE.md).

**Files changed:** Test-only lab tooling (`lab/cli.py`, `lab/test_lab.py`, `lab/udp_nat_reproducer.py`, `lab/udp_nat_worker.py`) plus NAT.6.3 reports, `docs/NAT_PROBLEM_KNOWLEDGE_BASE.md`, `PROJECT_CONTEXT.md`, `docs/roadmap.md`, and this handoff. No production Core source or network policy changed.

**Validation:** `python3 -B -m unittest lab.test_lab` — PASS, 92 tests, after lab code changes. Fixed-port ICE-only and limited full-Core follow-up results are recorded in the report. `git diff --check` passed after final documentation edits. Scoped Graphify check/build/freshness passed and reports CURRENT; generated artifacts remain ignored. Exact graph statistics are in the task completion report. No WAN, full Go suite, full matrix, push, merge, or NAT.6.4 work was performed.

**Safety:** All network runs used isolated task-owned namespaces and profiles with cleanup PASS. Existing ignored lab artifact was restored and SHA-verified. Task-owned build workdirs were removed. Sanitized Core Invite JSON/JSONL evidence remains under `/var/tmp/prnl-nat63-core-results-8cb/`; older sanitized ICE-only summaries remain under `/var/tmp/prnl-nat63-minrepro-b3755/`. Existing user data, profiles, identities, Go caches, and unrelated processes were untouched.

**Stop state:** NAT.6.3 remains open. Do not repeat ICE/Invite runs without a new discriminator; NAT.6.4 has not started.
