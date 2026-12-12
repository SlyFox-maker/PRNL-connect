# PRNL Connect Handoff

## Current work state — NAT.6.3 stable EIM reference correction

**Objective and outcome:** Independently validate a favorable EIM/APDF NAT reference before more ICE/Core trials, then test integrated NAT.6.2 ICE and full Invite v5 on that reference. The agreed stable EIM/APDF validation scope is **COMPLETE and integrated in main** at `fe788f48dd2dcf11478a136578bef037e8f1d365`. WAN, physical Windows runtime, and broader NAT generality remain unverified.

**Worktree:** `/home/sly/PRNL Connect-nat63`; branch `feature/nat-6-3-ice-assisted-quic-genesis`; base/source revision `32cc559feec980a78d25571c6e87c943e4d24d25`. The feature branch was fast-forwarded into `main` and pushed to `origin/main`; local and remote SHA match. No WAN or physical Windows runtime was performed. NAT.6.4 has not started.

**Established result:** A separate transparent test-only IPv4/UDP TUN reference implements EIM with non-port-preserving external allocation and APDF filtering. Four independent ordinary-UDP sequences passed: simultaneous, A-first, B-first, and no-prior-peer-inbound negative control. Integrated NAT.6.2 ICE nominated with A and B as controlling side. Full Invite v5 passed four cold NAT↔NAT runs on this reference: fixed listeners A→B/B→A and dynamic listeners A→B/B→A. Every v5 run recorded nomination, nominated-to-shared-socket QUIC path match, authenticated Direct QUIC, expected identity, Invite proof, Control, bidirectional Ping/Chat, and cleanup. Seeds/timings and evidence limits: [`docs/reports/nat-6-3-stable-eim-reference.md`](docs/reports/nat-6-3-stable-eim-reference.md).

**Preserved finding:** NAT-PROB-009 remains unchanged and scoped to forced one-port source-preserving Linux SNAT; it is separate from EIM and not a general NAT claim. Earlier default Linux NAPT timeouts remain historical. No production defect was confirmed.

**Validation completed:** `python3 -B -m lab.cli calibrate` — PASS, 11 packet-level vectors. `python3 -B -m lab.cli stable-eim-udp-check --seed 20261223` — PASS, four sequences, fresh state and packet captures. Targeted harness regressions — PASS, 2 tests. Integrated ICE controller — PASS with seeds 20601/20602. Full v5 — PASS with seeds 20704–20707. Python AST syntax, lab binary guard, and `git diff --check` — PASS. Final integration gates: full Go suite PASS; targeted Invite v5 Race PASS; full go vet PASS; Linux and Windows amd64 cross-builds PASS. Physical Windows runtime NOT RUN. No active task Core or lab worker remains.

**Lab-only fixes:** Correct TUN reverse tuple injection; count inbound-injected packets; allow legitimate concurrent phase-one ordering while requiring later bidirectional delivery; accept only owned, non-symlink `pornaul-lab` or `pornaul-lab-*` binaries under `lab/artifacts/`, preserving the local-observer guard. Each issue and regression coverage is described in the closure report. The first suffixed-binary Core attempt failed before topology/network activity and is classified as setup, not connectivity.

**Current task-owned artifact identity:** Lab binary SHA-256 `7dc4cf6beb4907909d7a703e231ff1892815f8e245e5349b965127c981db8d81`; embedded revision `32cc559feec980a78d25571c6e87c943e4d24d25`; build tag `pornaul_lab`; `vcs.modified=true` because lab-only worktree changes were present. Test binary SHA-256 `976b40a6e3aa12b7ff66560267bcf8ef9a88b8e9093720211ec41d4cb50148e1`. Temporary binaries were task-owned and verified; sanitized result summaries remain in `/var/tmp/prnl-nat63-*` for evidence.

**Graphify:** Scoped builder completed and freshness is **CURRENT**. Generated artifacts remain ignored under `graphify-out/`.

**Final state:** integration complete; no further experiments, NAT.6.4, release, or freeze tag were created.

**Canonical records:** [`docs/NAT_PROBLEM_KNOWLEDGE_BASE.md`](docs/NAT_PROBLEM_KNOWLEDGE_BASE.md) (NAT-MODEL-001 and unchanged NAT-PROB-009), [`docs/reports/nat-6-3-stable-eim-reference.md`](docs/reports/nat-6-3-stable-eim-reference.md), historical [`docs/reports/nat-6-3-ice-assisted-quic-genesis.md`](docs/reports/nat-6-3-ice-assisted-quic-genesis.md), and [`docs/roadmap.md`](docs/roadmap.md).
