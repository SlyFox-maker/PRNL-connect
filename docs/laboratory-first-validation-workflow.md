# Laboratory-First Connectivity Validation Workflow

This document defines the permanent validation workflow for Connectivity Core, NAT traversal, transport selection, Recovery, and Genesis development. It is process guidance only: it does not authorize NAT.2 or later work, production implementation, field testing, merge, push, or release. Stage scope and explicit user approval still govern each task.

## Small implementation checkpoints

For each small change that can affect network behavior:

1. Analyze the changed component and its callers, state owners, lifecycle, and security boundaries. Use the current project Graphify workflow where applicable, then verify conclusions against source and tests.
2. Run focused unit and integration tests for the changed behavior.
3. Run the isolated PRNL Lab scenarios that exercise the affected path, plus closely related regressions. Keep the run bounded and use `pornaul-lab` only when the scenario needs a lab-only interface.
4. Compare with the previous stable checkpoint when both can be run under the same topology, parameters, and evidence requirements. If a fair comparison is unavailable, state why.
5. Update Graphify once the coherent change set is complete, following root `AGENTS.md`.

Do not run the complete lab matrix after every small implementation change. Documentation-only changes and changes that cannot affect network behavior do not require Core lab experiments; use the applicable documentation and Graphify checks instead.

Choose tests in proportion to the change and reuse existing coverage when it already proves the required behavior. Do not add redundant test cases or infrastructure. For a confirmed defect within the authorized stage, reproduce it where practical, fix it minimally, add or extend a regression test, and rerun the failing scenario. Do not carry a material confirmed defect to Freeze without a documented technical blocker.

## Major NAT checkpoints

At completion of major NAT.2, NAT.3, and subsequent stages:

- Run an expanded regression matrix selected for the stage's changed behavior and known risk. Include relevant cold/warm, direction, Direct/Relay, lifecycle, and negative-control cases when the backend supports them.
- Compare against previous stable checkpoints under identical confirmed conditions. Preserve per-run results and avoid statistical or real-world claims beyond the sample and topology evidence.
- Run the full Go test suite (`go test -p 1 ./... -count=1`), `go vet -p 1 ./...`, required targeted Race Detector checks, and Linux and Windows builds/cross-builds. Apply the repository's resource gates and do not run expensive build and lab series concurrently without sufficient capacity.
- Verify that laboratory-only interfaces remain compile-time isolated from the standard user binaries.
- Record authenticated connection success, session proof, connection direction, transport, Direct or Relay path, time to connection, failure category, application checks, cleanup, and any unsupported or unrun cases relevant to the stage.

## Backward Connectivity Compatibility

Backward connectivity compatibility is a mandatory acceptance gate for every major Connectivity Core, NAT traversal, transport-selection, Recovery, and Genesis checkpoint. New strategies must be additive. Preserve established Direct and Relay connection paths, DCUtR, entry-point use, and Recovery behavior; do not silently disable or starve an existing working path when adding a candidate source or transport.

Compare with the preceding stable freeze under equivalent conditions. For mixed-version checks, test both version placements and both Interactive Invite initiator directions where supported. Require expected authenticated Peer ID, completed session proof, Direct/Relay classification, Control, Ping, Chat, and relevant Recovery behavior. Preserve the prior source reference and standard binaries for rollback until the new checkpoint passes its separately approved gate. If an existing path regresses, stop acceptance, reproduce and explain it, or obtain separate explicit review for a compatibility break with a migration and rollback plan.

A lab PASS proves only the stated assertion in the isolated topology and build. It does not prove operation on physical routers, carrier networks, or the public Internet.

## Field validation gate

Real-world field testing is a separate phase at a separately approved major checkpoint. The expected matrix, when specifically authorized and technically available, is:

- Arch Linux Mexico ↔ Ubuntu Pornaul Russia, with both initial connection directions.
- Windows ↔ Ubuntu Pornaul and Windows ↔ Arch Linux.
- Participants behind different NATs, including asymmetric Cold Genesis and peer-assisted introduction.
- Recovery after restart, Direct and Relay connectivity, and Control, Ping, Chat, and session proof.

Use standard `pornaul` and `pornaul.exe` for production and field runs. WAN, SSH, real servers, and user devices may be used only after explicit approval for the particular scope. For ordinary approved WAN runs, use headless mode and the Automation CLI/IPC directly from the local shell and approved SSH session. Exchange Invite/Accept, verify the expected authenticated Peer ID and session proof, inspect connection path/transport, then run Control and Ping before Chat; test Recovery and diagnostics when required and when prerequisites are met. Diagnose a failing CLI/IPC command directly instead of adding wrappers around it. Use the existing research harness for bulk, repeatable, matched, and comparative experiments; do not expand it without a demonstrated need. Laboratory-First remains required and WAN testing never replaces regression tests or isolated-lab validation.

Resolve the SSH alias against the supplied host, restricted account, port, and explicit identity before connecting. Use only approved devices, task-owned test profiles, and the finite attempt budget. Do not use sudo, other servers/accounts, gateway probes, scans, or unrelated endpoints. The standard built-in non-Russian External STUN automatic catalog may be used by the on-demand fallback during an otherwise authorized WAN test; Russian providers require separate explicit opt-in. Never modify user processes, profiles, identities, firewalls, or routes. Use Git fetch/checkout of the exact approved ref/SHA and native remote Linux builds with existing Go caches; avoid transferring compiled binaries unless that workflow is technically unavailable and explicitly permitted. Manual participation is needed only for unavailable authorized access, physical action, UI review, a major architecture checkpoint, or additional approval for a new/potentially dangerous action. Preserve field results as distinct from lab evidence and hypotheses; record exact build identifiers and limits. No lab-only interface or experimental strategy may become standard runtime behavior automatically. The detailed command, remote-build, and cleanup requirements are in [Automated Test Infrastructure](automated-test-infrastructure-v0.5.16.1.md). This workflow does not itself authorize WAN activity.

For every WAN run, set `XDG_CONFIG_HOME` and the named profile under a short, task-owned temporary path. Check the resolved Unix-domain IPC socket path against the OS limit before starting the Core; the NAT.2 long-profile failure showed that a Core can start while its IPC endpoint is unusable. Check the task-owned PID and IPC readiness from a separate shell/SSH call before and after each significant CLI action. Record exit status, sanitized logs, panic/fatal status, and available OOM counters. Treat `daemon_unavailable` and IPC framing/timeout errors as process or IPC setup/management failures until readiness is proven; never count them as network connectivity failures. Keep the local Core in its dedicated foreground process session while other shell invocations use IPC; use the approved detached, exit-recording remote wrapper so SSH disconnect does not stop the remote Core. Verify this lifecycle instead of assuming either launch mode survives its owning session.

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
