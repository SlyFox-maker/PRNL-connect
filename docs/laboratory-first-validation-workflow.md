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

Use standard `pornaul` and `pornaul.exe` for production and field runs. WAN, SSH, real servers, and user devices may be used only after explicit approval for the particular scope. If the approved task includes restricted access instructions, Codex runs supported scenarios through the existing harness, Automation CLI, and IPC; the user need not execute each command manually. Verify the SSH alias resolves to the approved host, restricted account, port, and explicit identity before connecting. Use only the approved devices, temporary profiles, and finite attempt budget. Do not use sudo, other servers/accounts, third-party STUN, gateway probes, scans, or unrelated endpoints without separate approval. Never modify user processes, profiles, identities, firewalls, or routes. Manual participation is needed only for physical action, unavailable access, or a separately gated decision. Keep field observations separate from lab evidence and hypotheses; preserve exact build identifiers and the limits of the observed network conditions. No lab-only interface or experimental strategy may become standard runtime behavior automatically.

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
