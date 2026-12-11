# Laboratory-First Connectivity Validation Workflow

This document defines the permanent validation workflow for Connectivity Core, NAT traversal, transport selection, Recovery, and Genesis development. It is process guidance only: it does not authorize NAT.2 or later work, production implementation, field testing, merge, push, or release. Stage scope and explicit user approval still govern each task.

## Research-driven NAT methods

Before implementing or integrating a new NAT traversal method, record the relevant standards/RFCs, peer-reviewed research, and existing maintained implementations with exact versions and applicable limitations in [`NAT_PROBLEM_KNOWLEDGE_BASE.md`](NAT_PROBLEM_KNOWLEDGE_BASE.md). Prefer an established implementation over reimplementing a protocol. Reproduce the motivating behavior or mark the lab model `UNSUPPORTED`/`APPROXIMATED` with its technical limit; a paper, RFC, or unit test alone is not evidence that a NAT topology is supported.

For every new method that reaches the Connectivity Core, define its relevant lab scenarios and baseline before integration. After integration, run the same topology/model, directions, and scenario composition with comparable seeds and report the baseline and changed behavior side by side. Keep the matrix and any weights fixed while evaluating a stated target; never remove, reweight, or replace difficult scenarios to improve a percentage. Record the exact checkpoint and classify final paths separately: cold Genesis, STUN-assisted, coordinator-assisted, Relay-assisted Direct (Relay used during introduction/upgrade, final target path Direct), and final Relayed connectivity. These assistance labels may overlap; do not double-count them as independent attempts or collapse final path into the assistance method.

## Small implementation checkpoints

For each small change that can affect network behavior:

1. Analyze the changed component and its callers, state owners, lifecycle, and security boundaries. Use the current project Graphify workflow where applicable, then verify conclusions against source and tests.
2. Run focused unit and integration tests for the changed behavior.
3. Run the isolated PRNL Lab scenarios that exercise the affected path, plus closely related regressions. Keep the run bounded and use `pornaul-lab` only when the scenario needs a lab-only interface.
4. Use a comparable prior checkpoint when a suspected regression or concrete design question calls for a baseline; do not repeat old-version experiments routinely.
5. Update Graphify once the coherent change set is complete, following root `AGENTS.md`.

Do not run the complete lab matrix after every small implementation change. Documentation-only changes and changes that cannot affect network behavior do not require Core lab experiments; use the applicable documentation and Graphify checks instead.

Choose tests in proportion to the change and reuse existing coverage when it already proves the required behavior. Do not add redundant test cases or infrastructure. For a confirmed defect within the authorized stage, reproduce it where practical, fix it minimally, add or extend a regression test, and rerun the failing scenario. Do not carry a material confirmed defect to Freeze without a documented technical blocker.

## Major implementation checkpoints

At completion of a major implementation stage (reuse applicable unchanged-code evidence):

- Run an expanded regression matrix selected for the stage's changed behavior and known risk. Include relevant cold/warm, direction, Direct/Relay, lifecycle, and negative-control cases when the backend supports them.
- Compare stable checkpoints when needed to answer a specific regression/design question under identical confirmed conditions. Preserve per-run results and avoid statistical or real-world claims beyond the sample and topology evidence.
- Run the full Go test suite (`go test -p 1 ./... -count=1`), `go vet -p 1 ./...`, required targeted Race Detector checks, and Linux and Windows builds/cross-builds. Apply the repository's resource gates and do not run expensive build and lab series concurrently without sufficient capacity.
- Verify that laboratory-only interfaces remain compile-time isolated from the standard user binaries.
- Record authenticated connection success, session proof, connection direction, transport, Direct or Relay path, time to connection, failure category, application checks, cleanup, and any unsupported or unrun cases relevant to the stage.

## Behavior preservation and version compatibility

Preserve working Direct, Relay, DCUtR, entry-point and Recovery behavior, and keep compatibility regression tests. Current↔current is the normal gate. Use prior checkpoints as matched baselines for suspected regressions or a concrete architecture question. Mixed-version WAN matrices require a specific compatibility objective or explicit request; broad matrices belong to Grand Challenge, Freeze R3 and stable-release preparation. Frozen binaries stay unchanged. Document architecture rationale and rollback for intentional protocol breaks; never weaken security silently.

A lab PASS proves only the stated assertion in the isolated topology and build. It does not prove operation on physical routers, carrier networks, or the public Internet.

## Field validation gate

Field tests require explicit authorization for devices, scope and a finite attempt budget. Usually current↔current in both Invite directions suffices for a Genesis change. Select only the stage-relevant authentication, proof, path/transport, Control, Ping, Chat and Recovery checks. The wider Arch/Ubuntu/Windows, NAT, Relay and restart matrix is a menu for separately authorized major gates, not a mandatory per-stage matrix.

Use standard binaries, direct shell/SSH Automation CLI/IPC and the existing Git-native build workspace/caches. Diagnose failing CLI operations directly. Use the existing harness for bulk/comparative studies only when it fits the task. The operational checklist and access/safety constraints are canonical in root `AGENTS.md`; command details are in [Automated Test Infrastructure](automated-test-infrastructure-v0.5.16.1.md). WAN supplements isolated-lab/regression evidence and does not replace it.

## Runtime separation

- Use `pornaul-lab` for isolated experiments that require lab-only providers, hooks, or diagnostics. Use the shared Connectivity Core source; do not fork or copy Core behavior for the lab.
- Compile-time guards must keep lab interfaces out of `pornaul` and `pornaul.exe`. A standard binary may be exercised inside the isolated lab when the scenario needs no lab-only interface.
- Keep lab profiles, identities, IPC endpoints, generated binaries, and results task-owned and separate from user runtime state. Never read, overwrite, or clean user profiles or identities as part of laboratory setup or cleanup.
- Preserve production authentication, consent, freshness, address validation, and resource policies in all experiments.

## Evidence and resource handling

For each checkpoint, state which tests and lab scenarios ran, which were skipped and why, the remaining limitations, and which conclusions are measured observations versus hypotheses. Keep unsupported topology and behavior explicitly unsupported. If backend setup, host capability, or a resource gate prevents an experiment, report that setup status and blocker; do not label the run a network failure.

Check RAM, CPU, disk, swap, and relevant temporary filesystems before resource-intensive validation. Keep existing Go caches, reduce parallelism when resources are constrained, and run expensive Go builds and lab series sequentially unless the measured budget safely supports concurrency. Choose validation depth in proportion to change risk. If a safety or resource gate cannot be met, stop the affected run and record `NOT_RUN` or the most accurate existing status with its reason.

## Related instructions

- Root engineering, Graphify, and resource requirements: [`AGENTS.md`](../AGENTS.md).
- Laboratory isolation and evidence rules: [`lab/AGENTS.md`](../lab/AGENTS.md).
- Current stage status and NAT/LAB sequence: [`docs/roadmap.md`](roadmap.md).
- Reusable isolated-lab operations: [`lab/README.md`](../lab/README.md).
