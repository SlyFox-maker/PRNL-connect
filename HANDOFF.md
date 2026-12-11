# PRNL Connect Handoff

## Current task — NAT.6.3 ICE reproducibility / root-cause investigation

**Objective:** Explain why the NAT.6.2 integrated shared-socket ICE controller sometimes nominates on the approximate stable-mapping NAT lab while NAT.6.3 cold NAT↔NAT Genesis does not. Keep NAT.6.3 open until the discrepancy is explained or the concrete remaining blocker is recorded.

**Expected result:** A bounded, evidence-based explanation that separates lab/kernel behavior from a PRNL production defect. Update this handoff, the NAT.6.3 report, NAT Problem Knowledge Base, PROJECT_CONTEXT, ROADMAP, and Graphify; create one local checkpoint.

**Branch/worktree/base:** `feature/nat-6-3-ice-assisted-quic-genesis`, `/home/sly/PRNL Connect-nat63`, based on checkpoint `0bd716c710776e0e02cb791d7cb61613ddaa4eb4`. The changes from this diagnostic block form one local checkpoint. No push, merge, WAN, Invite v5 rerun, or NAT.6.4.

**Affected components:** Test-only ICE worker under `internal/node/lab_ice_peer_test.go`; existing isolated lab runner, Linux namespace backend and regression tests; NAT.6.3/NAT problem reports and project roadmap. No production Core source changed.

**Invariants:** One dispatcher owns shared-socket reads; use fresh isolated NAT state and existing deadlines; do not bypass stateful filtering, authentication, Invite proof, endpoint policy, resource guards, or cleanup. Do not print raw addresses, candidates, credentials, or packet payloads. Keep observations about the approximate Linux lab separate from claims about real NATs. Do not create an RKB defect without a confirmed production defect.

**Completed evidence:**

- Existing matched controller/lifecycle table is in the [NAT.6.3 report](docs/reports/nat-6-3-ice-assisted-quic-genesis.md#diagnostic-strategy-reset--lifecycle-and-minimal-ice-controller). Earlier controller runs include both nomination and timeout; start order alone did not explain them. The full-Core comparison still lacks a directly comparable per-flow pre-first-check snapshot.
- One A-first raw-PCAP controller run confirmed the LAN/WAN summary difference from packet frames. A had 16 exact peer Binding Requests on LAN and WAN. B had 16 on LAN and zero candidate-destination requests on WAN; B received 16 A requests on WAN, with ARP exchange present. The run timed out at the existing ICE check bound and cleaned up.
- The single authorized hook follow-up used counter-only exact tuple observers. In the A-first cell, B received the first candidate check on WAN 200.2 ms before its own first check appeared on B LAN. B's own 16 checks hit the forward and pre-SNAT counters (and the broad SNAT rule counter), yet none appeared on B WAN and no peer-candidate conntrack mapping was recorded. B's WAN transmit count rose by 12 total packets, with zero reported WAN TX drops; this does not account for the candidate checks.
- A had a candidate conntrack mapping; B did not. The externally advertised UDP tuples are reciprocal across the two peers. The order and missing B mapping are consistent with the first inbound packet creating conntrack state that affects the reverse outbound tuple, but this is a **hypothesis**, not a proven kernel collision or NAT behavior class.
- Evidence localizes the discrepancy to after the observed forward/pre-SNAT counters and before the candidate packets appear on B WAN. The current captures/counters do not reveal conntrack's internal tuple insertion/NAT decision or the precise drop/egress hook. No production defect is confirmed. This is a lab/kernel-state observation, not a v5-specific cause.
- Prior test-only runner setup failures were classified separately: an initial retention-path NameError occurred before namespaces; a subsequent worker exited at `dynamic_ice_gather_failed` before network checks. The corrected A-first packet run and hook follow-up both reached checks and cleaned their namespaces. No setup failure is counted as a network result.

**Diagnostic limit reached:** The planned raw-PCAP discriminator and its one exact-hook follow-up are complete. Do not run another topology, another Invite v5, or another ICE series in this block. Further exact attribution would need kernel-level conntrack/NAT evidence (e.g. event/trace visibility of the matching original/reply tuples, NAT binding decision, and output/drop reason); these hooks were not collected. Do not infer a production bug from their absence.

**Validation already run:** The 9 focused `lab.test_lab.ExperimentModelTests` for bounded check ordering, capture redaction/order, exact tuple observer setup/snapshots, and allowlisted worker diagnostics passed. The test-only Go worker was built with `-tags pornaul_lab`; no Go production suite/build was repeated. `git diff --check` passed. Scoped Graphify reports CURRENT for all 360 inputs (5,585 nodes, 15,147 edges, 245 communities). Exact commands and the experiment ledger are in the stage report.

**Task-owned artifacts/processes:** Sanitized experiment records remain under `/var/tmp/prnl-nat63-minrepro-b3755/`. After offline analysis, the eight mode-0600 router PCAPs and the 43.8 MB test-only worker binary (SHA-256 recorded in the report) were removed from their task-owned paths. Generated `lab/__pycache__` files were also removed after ownership/timestamps were checked. No `prnl-ice-lab`, `pornaul-node-order`, `tcpdump`, or lab namespace worker remained at the final process check. Preserve the existing lab artifact, Go caches, user data, profiles, identities, and unrelated files.

**Exclusions:** No full Go suite, full Invite v5, WAN/SSH, production implementation, NAT.6.4, push, merge, or public release. Do not repeat prior successful checks on unchanged code.

**Roadmap:** Keep NAT.6.3 open and partially validated. NAT.6.4 has not started. Add NAT.7.2 as **Unified Invite — Protocol Redesign & Compaction**, researching size, symmetric Genesis lifecycle, candidate freshness, readiness agreement, delay tolerance, and cross-transport interaction; do not implement it here.

**Disposition:** The report, knowledge base, project context, both roadmap views, and handoff are updated. The nine focused Python tests pass, task-generated bytecode was removed, and Graphify is CURRENT. The allowed diagnostic budget is exhausted; no further topology, ICE, or Invite v5 run is planned or authorized in this block. Save the coherent diff as one local checkpoint, then stop. Any kernel trace needed for exact attribution is a separately scoped future action, not evidence already collected.
