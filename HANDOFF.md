# HANDOFF

**Updated:** 2026-12-14 (America/Mexico_City)

## Active task

LAB.7 — Independent Held-Out Validation. Feature branch/worktree: `feature/lab-7-independent-heldout-validation`, `/home/sly/PRNL Connect-lab7`. Base: published main `c6533f1e2f728718ab7d3312debbe60e3abce9c9`. Main and the user-owned `.vscode/` remain untouched.

**Objective:** independently measure the existing standard production Connectivity Core cascade on a predeclared held-out lab set. Do not add transports, predictors, algorithms, lifecycle redesign, or stages; do not tune to held-out outcomes. Preserve negative outcomes and distinguish setup failures from network failures.

**Expected deliverables:** bounded sanitized observability; regression tests for it; immutable held-out manifest declared before the first run; standard-binary outcomes with denominators and attribution limits; LAB.7 report and evidence/inventory/knowledge/roadmap/context updates; Graphify-current local checkpoint.

## Invariants and exclusions

Use task-owned rootless lab profiles and standard production binaries. No synthetic allocator metadata, forced candidates, candidate-policy bypass, wider budgets, public probes, WAN unless a concrete gap requires an already-authorized endpoint, or user profiles/processes. Preserve authentication, consent, candidate freshness/provenance, one shared attempt budget, strategy planner, cancellation, Relay fallback, cleanup, Freeze tags and Data Plane refs. Keep LAB.7 held-out inputs fixed after manifest creation. Do not claim a model caused nomination from mapping match alone. Do not begin NAT.7.1 or alter Invite lifecycle (NAT.7.2 scope).

## Starting state

LAB.6 closed/integrated at feature commit `b5fe1419459839d77cb2ada71d7a9a3702235c2d`, verified source `f8fb2aea1a38313b5aa0c20f771f5f69bc3419cc`. LAB.6 found that current standard Core does not report selected ICE candidate identity, check sequence or numeric per-session attempt consumption. The broad historical/held-out LAB.6 set is not to be reused as LAB.7 held-out data. Relevant details are in the LAB.6 report, evidence ledger, NAT problem knowledge base and Regression Knowledge Base.

## Validation and completion gates

1. Graphify freshness/query before broad source inspection; verify every conclusion in source.
2. Implement only bounded/sanitized lifecycle observability supported by current libp2p/Pion APIs; targeted tests must prove redaction, bounds and no network behavior change before matrix runs. Record inaccessible metrics as NOT_AVAILABLE.
3. Write and commit the held-out manifest (conditions, seeds, direction, repeats, outcomes, resource/setup exclusion rules and comparison method) before executing its first row. Never modify membership or tune parameters after observing outcomes.
4. Run a limited representative fixed matrix sequentially. Track authenticated Direct, authenticated Relay, timeout and setup failure separately; report model attribution only when actually observed.
5. Risk-based tests/builds for changed production components; at closure run the authorized major gates if production behavior/observability changes require them, without repeating unrelated WAN.
6. Update report, sanitized evidence ledger, inventory, knowledge base only for confirmed defects, ROADMAP, PROJECT_CONTEXT, HANDOFF and Graphify. Create one local checkpoint; no push, merge, release or NAT.7.1 transition.

## Completed work in this continuation

- Reused the base-main CURRENT Graphify graph for ICE/Core/lab navigation and verified findings in production source and pinned Pion ICE v4.0.10.
- Added local-only selected-pair stats availability/counters, ICE elapsed time, selected ordinary/predicted model label, and an 8-entry actual Genesis stage trace. No endpoint, candidate string, error text, credentials, or altered candidate ordering is emitted. The strategy trace is a bounded scalar string; Core snapshots expose it read-only.
- Pion v4.0.10 does not expose failed-pair check history or retransmission counts after checklist cleanup. Missing counters remain unavailable; no zero-filled or inferred check sequence is recorded. Predictor rejection reasons remain unavailable because production evaluators return only eligible/not-eligible and do not identify a specific rejection cause.
- Extended the existing research harness to retain only allowlisted model labels, attempt counts, stage names/outcomes/latencies, and available ICE stats. A stale helper assertion was corrected: standard `pornaul` is permitted to query only the task-local isolated STUN observer; arbitrary or missing observers remain rejected. No external STUN provider or network access is enabled in the lab.
- Targeted validation passed:
  - `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/node -run '^(TestInteractiveV5ICEQUICPathAndProof|TestInteractiveSessionICEObservabilityIsSanitized|TestInteractiveStrategyDiagnosticSnapshotIsImmutable)$' -count=1`
  - `GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/iceconnectivity -run '^TestSharedSocketICEChecksCoexistWithPRNLSTUN$' -count=1`
  - `python3 -B scripts/test_research_harness.py` — 70 tests, PASS (1 existing skip).
  - `python3 -B -m unittest lab.test_lab` — 117 tests, PASS.
  - Targeted Race check for the ICE path and immutable diagnostic snapshot — PASS.
- Rootless lab preflight: VERIFIED; external access false; rootless namespaces/tools available; 0 OOM kills. Latest observed MemAvailable 1,469,046,784 bytes, free swap 4,277,981,184 bytes, memory PSI some/full avg10 3.69%/3.63%, and task temp free 6,228,836,352 bytes. Recheck immediately before each bounded run; the lab's adaptive gate, not a fixed RAM threshold, controls admission.

No held-out Core run has occurred yet. No manifest has been frozen yet.

## Current next action

Finish source diff review and checkpoint the telemetry delta, then commit the fixed held-out manifest before the first Core run. Build the standard binary from the exact instrumentation checkpoint and execute the preregistered matrix sequentially. Keep unsupported fixtures explicitly out of the run denominator.
