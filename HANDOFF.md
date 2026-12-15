# HANDOFF

**Updated:** 2026-12-15 (America/Mexico_City)

## Active task

NAT.8.2 Connectivity Grand Challenge. Branch `feature/nat-8-2-grand-challenge`; worktree `/home/sly/PRNL Connect-nat82`; base/main `78219d53f6b05fd6c482f8f3955433d2a0c355fe`.

## Objective and completion

Evaluate the standard current Invite v7 Core against immutable Freeze R1, Freeze R2, and NAT.2 adaptive baselines across the already specified L0–L9 matrix. Deliver a committed immutable manifest before the first primary lab/WAN experiment; then sanitized machine-readable results, a readable report, mechanism coverage, evidence-led NAT.8.3 backlog, updated project records and Graphify. Publish the final feature checkpoint only. Do not change production connectivity policy, merge, start NAT.8.3/NAT.8.4, or touch Freeze/Data Plane refs.

## Invariants and exclusions

- Primary cohort is ordinary default `invite`/`connect <URL>` on standard v7 builds, with existing budgets, consent, freshness, identity checks and cleanup. Legacy baselines remain distinct and are never presented as v7 evidence.
- Rootless isolated lab only; independent fixture calibration precedes interpretation. No host networking, external probes, static inbound path or manual forwarding. Setup/resource failures remain separate from network outcomes.
- Keep peer-only, STUN/mapping-assisted, coordinator-assisted, Relay-assisted Direct and Relayed outcomes separate. Preserve `UNKNOWN`; absent recorder events do not prove absent network actions. Honor NAT Inspector caps (1024 events, 512 KiB, 30 minutes, 4 MiB export) and segment longer runs.
- Preserve existing strategies and shared budgets. NAT.8.2 is evaluation/harness adaptation, not production strategy development. Confirmed test-harness defects may be fixed with focused tests; production fixes are NAT.8.3 inputs unless a critical security issue requires stopping.
- Use task-owned artifacts and profiles only. Keep historical worktrees, tags, branches, caches, user `.vscode/`, and unrelated processes unchanged. WAN scope is only the previously authorized Arch/Ubuntu pair; push only this feature branch.

## Initial state / evidence

- `main`, `origin/main`, and remote main were `78219d53f6b05fd6c482f8f3955433d2a0c355fe`; feature worktree starts at that exact commit. Tracked worktree was clean; main's user-owned untracked `.vscode/` is outside this worktree and untouched.
- Freeze R1 peeled source: `dd15c464bc5693af804ea28807507bbe30efd2a8`; Freeze R2: `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4`. NAT.2.5 source candidate: `af998a3ae746a52455383b0145fa5f21176b4b2f`; `ea903f5c788b52912702a579841cb510c3ba1bca` is its follow-up validation-preparation checkpoint. Verify source equivalence before using either.
- Current NAT.8.1 source: `97fe91ae564b5b3e171380ade08d8f281f32bf82`; verified clean standard-binary/test tree `5ceb31a0600388b546a6fc37ed11707beb8cbd8e`; docs-only main is later. Reuse old validation only for unchanged production source.
- Prior evidence and limits are in `docs/reports/{nat-8-1-nat-inspector,lab-7-independent-heldout-validation,lab-6-adaptive-connectivity-optimization}.md` and `docs/reports/connectivity-evidence.json`; preserve the LAB.7 manifest/outcomes untouched.
- Graphify navigation on the main base identified `internal/invite/interactive_v7*.go`, `internal/node/connectivity_planner.go`, `internal/node/nat_inspector.go`, `internal/natinspector/recorder.go`, `scripts/research_harness.py`, and `lab/{cli.py,linux_backend.py}`. It also found the current lab runner explicitly rejects v7 coordinator/Relay, warm recovery, and transparent per-side mapping. Verify every relationship in source before adapting the harness.
- Initial host check: root filesystem has 5.5 GB free; `MemAvailable` 815 MiB, `SwapFree` about 5.0 GiB, memory PSI avg10 1.44%; persistent Go cache/module cache are `/home/sly/.cache/go-build` and `/home/sly/go/pkg/mod`. Use sequential low-parallelism work and re-check before expensive blocks. Do not change the lab's resource guard.

## Completed this cycle

- Read stage specification, root/lab instructions and stage/architecture/evidence records.
- Confirmed the current harness has no Invite v7 three-Core coordinator/Relay path and does not accept v7 for the transparent per-side NAT model. These are harness-capability gaps, not connectivity results.
- Committed and pushed the immutable 45-row L0–L9 manifest (`ab3a7e6463a1b25fe2a33ef8554146774bf89882`; SHA-256 `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`). It precedes every primary Core/WAN run; the separate ledger records the preregistration event.
- Four primary current-v7 Core controls have run: L0 public/public cold Genesis, A→B and B→A at seeds 820000 and 820001; all four passed. Both passed authenticated Direct QUIC, Invite proof, Control, bidirectional Ping and acknowledged bidirectional Chat. Run 820000 predates the compact strategy-name allowlist correction and process-health reporting; its attribution/process health are explicitly incomplete and it is not repeated. Run 820001 recorded both Core PIDs, clean exit status 0, scanned 209-byte logs with no panic/fatal markers, cleanup and zero leftovers. Its NAT Inspector rows show B's compact `direct` event completed while A emitted no strategy rows; all predictors generated zero candidates, so model causality remains UNKNOWN. The after-run global OOM count was 0; PSI full avg10 rose to 6.27 after the run. Two resource-guard setup blocks for A→B seed 820001 occurred before it later passed (PSI full avg10 9.31 and 5.33); neither started a namespace/Core or consumed a network attempt. Detailed evidence is in the JSONL ledger. Preflight verified rootless namespaces, packet capture and no external access/host namespace change.
- Harness-only v7 support now forwards the existing production CLI/IPC lifecycle for coordinator/Relay, WSS, PCP, transparent per-side mapping, bounded delay and per-Core NAT Inspector recording. v7 candidate metadata remains opaque; missing event attribution remains `UNKNOWN`. Added an explicit four-router `nat-nat-double-double` Linux approximation for the already preregistered L4 row; the isolated topology check with seed 824002 passed both local mapping observations, isolated IX return route and cleanup. This is nested NAPT approximation, not shared CGNAT.
- Validation after the adaptation: `python3 -B -m unittest lab.test_lab lab.test_asymmetric_search lab.test_pcp_gateway_fixture lab.test_predictive_nat_models` passed 149 tests, including v7 coordinator/WSS admission, delayed Accept, recorder, double-double topology and warm Recovery argument propagation. The packet-only `lab.test_nat_emulator` suite remains restricted to `python3 -B -m lab.cli calibrate`; its earlier 19-vector PASS is recorded in `CAL-EMULATOR-0001`. An attempted unrestricted `unittest discover` is recorded as `SETUP_FAILURE` because `PacketVectorTests.setUpClass` correctly rejected execution outside the task-owned rootless namespace; no connectivity failure is inferred. The same packet-vector run independently checks transparent mapping and filtering model behavior.
- Published harness checkpoint `da1150b471b1ade21f27bfd286e372e7a7404d57` to the authorized feature branch. Standard Linux binary built from that exact clean revision with no tags, embedded `vcs.modified=false`; SHA-256 `18fca131e2e184a826ffbc01495a076215076b0c23b153682304d7fcbbda882a`. An initial `go build .` target error was corrected to `./cmd/pornaul` and is recorded separately; it is not a build or connectivity failure.
- The first primary run showed `planner` component events and predictor evaluations, but its harness allowlist omitted the analyzer's compact strategy names. Added those allowlisted names with a bounded-output regression test. Added task-owned Core PID/exit/log panic/fatal reporting and an after-run resource/OOM snapshot; test suite passed 152 tests, including stop-timeout reporting. These are harness/diagnostic changes only and do not affect the already-built production binary or the first run's interpretation.

## Next action

Continue preregistered current-v7 L0 cold controls with fresh profiles: only B→A seed 820001 remains. B→A seed 820000 passed Direct QUIC with authentication, proof and all applications; the actual dialer was A, with the same run-level attribution caveat as the A→B rows. PID/exit/log checks passed on both Cores; there were no panic/fatal markers, no OOM increment and cleanup passed. Its after-run full PSI avg10 reached 7.63, so recheck the adaptive guard and let pressure settle before the final L0 run. Check IPC/process readiness around each significant CLI operation and record guard blocks separately from network outcomes.

## Task-owned processes / blockers

No task-owned Core processes or lab namespaces are running. Latest completed Core run's post snapshot: MemAvailable about 973 MiB, free swap about 3.49 GiB, full memory PSI avg10 7.63%, OOM counter 0, task filesystem free about 5.37 GiB. The adaptive guard's thresholds are disk ≥5 GiB, memory ≥256 MiB, sustained full PSI <5%; below 512 MiB it also requires ≥1 GiB free swap. Recheck immediately before each run. Linux conntrack is approximate and shared CGNAT allocation remains unsupported. All four L0 cold controls are complete; warm, delayed and broader matrix rows remain.
