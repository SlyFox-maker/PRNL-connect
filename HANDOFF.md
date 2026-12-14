# HANDOFF

**Updated:** 2026-12-14 (America/Mexico_City)

## Active task

NAT.7.2 Final Session-State Consistency Gate in `/home/sly/PRNL Connect-nat72`, branch `feature/nat-7-2-unified-compact-invite`. WAN-validated production baseline is `1424b4d2d4eeaa1a4f3011e65b775335ffce2840`; corrective production source is `884e24b`. The consistency investigation and bounded validation are complete. The final local deliverable includes its regression test, capability audit, evidence ledger, Regression Knowledge Base, report, HANDOFF, and Graphify update. User authorized ordinary push only to this feature branch. No merge, release, or NAT.8.1.

## Confirmed finding and correction

- In historical WAN run `n72c93`, both peers authenticated the expected target over Direct QUIC; Control, bidirectional Ping, and Chat worked. The Ubuntu initiator's authenticated event proves it received and verified the signed proof response. Arch accepted a valid delayed revision after proof, restarted a second bounded worker, overwrote its completed responder state, and timed out at that worker's deadline. This was a confirmed production session-state/worker lifecycle regression, not UI-only or a path failure.
- Source `884e24b` records responder proof response only after successful local frame write, marks initiator proof complete only after signed response verification, prevents post-proof revision/readiness from restarting Genesis, keeps terminal cancellation terminal, and reports generic successful local write as `response sent · peer receipt unknown`. No extra acknowledgement was added.
- Regression `TestInteractiveV7LateRevisionAfterProofDoesNotRestartGenesis` uses two real Core hosts and asymmetric dial ordering, then injects a delayed signed revision. It checks no worker/deadline/attempt reset, application behavior, write failure, and cancellation.

## Validation

- Targeted Node/CLI/IPC/TUI lifecycle checks: PASS on corrective source.
- Targeted Node Race test: PASS.
- v3/v4 proof-path compatibility tests: PASS.
- Signed v7 capability symmetry across Invite, Accept, candidate revision, and responder readiness: PASS; acknowledgement remains snapshot-free.
- No full suite, vet, cross-build, or WAN repeat was run for the correction. Historical full-suite/vet/Linux/Windows cross-build results apply to `1424b4d`, not `884e24b`. Corrective-source WAN and physical Windows runtime are NOT RUN.
- Graphify freshness and final JSON/diff checks are part of this closeout.

## Preserved WAN evidence

- `1424b4d` `n72c90`: default v7 Arch→Ubuntu authenticated Direct QUIC, proof, Control, bidirectional Ping/Chat, controlled disconnect and Recovery. Fast Path used one OOB Invite transfer; Accept returned over a fresh authenticated contact route after exact identity review.
- `1424b4d` `n72c93`: delayed v7 Ubuntu→Arch accepted fresh signed revision after the initial snapshot expired; three OOB values (Invite, Accept, revision); authenticated Direct QUIC, proof on initiator, Control, bidirectional Ping/Chat. The responder worker/state bug above was present. No post-fix WAN repeat was necessary or performed.
- Explicit v6.1 controls `n72c91/n72c92` connected over Direct QUIC in both orientations. Historical `8f512e9` timeouts remain a separate cohort.
- These two authorized endpoints provide NAT-to-public controls, not private-to-private evidence. WAN WSS, private NAT↔NAT, corrective-source WAN, and physical Windows runtime are NOT RUN.

## Closeout boundary

Corrective source and associated consistency evidence are limited to `feature/nat-7-2-unified-compact-invite`. The final report distinguishes WAN-tested source `1424b4d`, corrected source `884e24b`, and the documentation checkpoint. No task-owned WAN process remains. Freeze tags, Data Plane refs, main, user `.vscode/`, and unrelated processes are untouched. No merge, release, or NAT.8.1 work is authorized.
