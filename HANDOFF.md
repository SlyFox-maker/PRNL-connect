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
- No primary Grand Challenge experiment has run. The 45-row L0–L9 manifest is finalized at SHA-256 `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`; the preregistration ledger explicitly records zero experiments.

## Next action

Commit the manifest, preregistration ledger, HANDOFF and roadmap status now; confirm the committed manifest hash and publish this preregistration checkpoint to the authorized feature branch. Then run only manifest-listed fixture calibration, targeted harness tests, and scenario rows, recording each result incrementally in the JSONL ledger. First experiment gate is fixture calibration, not Core connectivity.

## Task-owned processes / blockers

No task-owned processes or lab namespaces are running. Current blockers: v7 three-Core, v7 transparent NAT, v7 delayed Accept/revision, and v7 warm/Recovery harness coverage need source-level feasibility checks and possibly bounded test-harness adaptation. Preserve unsupported results if an adaptation cannot safely reuse the production Automation CLI/IPC flow.
