# HANDOFF

**Updated:** 2026-12-16 (America/Mexico_City)

## Active task

NAT.8.3 — final bounded improvements and operator handoff. Worktree `/home/sly/PRNL Connect-nat83`; branch `feature/nat-8-3-final-improvements`; base main `1a771c2112dd745d982978d8a3e4817db3d69eaf`; verified production source `5d0db43c31946643bee46121e4d9625994a8b989`. This stage is **READY FOR OPERATOR MANUAL VALIDATION / IMPLEMENTED, PARTIALLY VALIDATED WITH KNOWN LIMITATIONS**. Do not merge, release, start Freeze R3, or begin another stage until operator results are reviewed. The user authorized ordinary pushes only to this feature branch and bounded Arch↔Ubuntu WAN controls.

## Objective and invariants

Close the H08-targeted improvement attempt, complete risk-based validation, and provide a practical operator checklist. Preserve both immutable manifests, denominators, scenario weights, budgets and all failed outcomes. Preserve zero-configuration P2P, signed provenance, consent, authentication, candidate freshness, monotonic deadlines, generations, replay protection, cancellation, Direct/Relay/DCUtR/Recovery, privacy and bounded resources. The task-only disk exception is over; the standard 5 GiB guard is restored. RAM/PSI/OOM policy was never changed. Never remove worktrees, caches, evidence, profiles or user data.

## Completed results

- Corrected bounded responder observation preparation before signed v7 Accept. H07 APDM/APDF↔EIM/APDF passed authenticated Direct QUIC in both Invite orientations, including proof, Control, bidirectional Ping/Chat and cleanup. Do not repeat without a relevant source change.
- The single matched H08 APDM/APDF↔APDM/APDF iteration, seed `770707`, independent observer, both orientations, remains TIMEOUT. Both peers had eight fresh same-socket observations and selected signed N+1; EVM/PSM/Variable Increment/Adaptive Statistical/Combined abstained at their evidence gates. No ICE nomination or authenticated target path. The initiator reached the predicted-candidate dial API; responder candidate submission did not occur and the precise reason remains UNKNOWN. Peer mapping correlation is INCONCLUSIVE. No safe H08-specific improvement was supported by this evidence; do not repeat H08.
- Fixed a separate confirmed v7 coordinator freshness starvation defect at `5d0db43`. The bounded ICE window now preserves the already-budgeted coordinator operation inside signed candidate freshness; an ICE stage is deferred without spending an attempt when it cannot fit. Snapshot monotonic deadlines only shorten to the signed TTL. No security policy, consent, candidate policy, freshness, retry limit, strategy order or shared budget was relaxed. Targeted Core regression confirms both coordination attempts, signed grant authorization/receipt, target Direct, proof and Ping.
- Targeted test, full Go suite, vet, targeted Race, Linux amd64 build and Windows amd64 cross-build all PASS on the exact production source `5d0db43`. Physical Windows runtime is NOT RUN. Commands, output hashes and build metadata are in the stage report.
- Current-source Git-native WAN controls used exact `5d0db43` standard binaries: Arch SHA-256 `097dbd3ae2aced5c169263158f9cab3d907e5c7f727e2d2f08bb2a1358fb9c03`; Ubuntu SHA-256 `bcf7f1649ae856d628435ffa14810bc737cf1a29518d3cbc200700d9d9839662`; remote `vcs.modified=false`. Arch→Ubuntu initial default-v7 control timed out. A single diagnostic follow-up saw Arch report Direct QUIC and `interactive-direct=connected`, while the Ubuntu snapshot did not report the target connection; proof and two-sided application readiness were not confirmed. Reverse Ubuntu→Arch is INCONCLUSIVE (`wan_flow_failed`, failure stage not retained); not a network failure. No third coordinator peer was separately authorized/available, so the coordinator fix remains isolated-Core validated, not WAN validated. Both are NAT-to-public controls, not private-to-private evidence.
- WAN startup setup hiccups were resolved without changing remote Git config, system state or production code: non-login SSH required a task-scoped Go `PATH`; the remote persistent repo already used the HTTPS URL for the same project; the generic task temp helper did not recognize the explicit NAT.8.3 disk override, so the WAN temp path applied its task-only 1 GiB floor and 2 GiB warning directly. No public probes or binary transfer were used.

## Final evidence and limitations

- H08 remains TIMEOUT with unknown responder candidate-stage reason; the coordinator fix does not apply because H08 disables coordination and Relay.
- WAN is incomplete for full two-sided user acceptance: one Arch→Ubuntu run timed out, its diagnostic follow-up observed an asymmetric partial Direct QUIC state, and reverse direction is INCONCLUSIVE. This is not labeled a production regression without proof/cause evidence. Coordinator freshness has no WAN result.
- No private-to-private WAN proof; no physical Windows runtime; no individual causal predictor effectiveness claim; no universal NAT traversal claim. Historical controls remain tied to their original source/cohort.
- Full automation, laboratory, manifest, ledger, JSON/diff and Graphify checks are recorded in [`docs/reports/nat-8-3-final-connectivity-improvements.md`](docs/reports/nat-8-3-final-connectivity-improvements.md). The immutable NAT.8.2 manifest hash remains `990d64b5b41e45f874aa6428772c87137149c96ab1e3821c7c6e5dc7f8e490a3`; NAT.8.3 manifest hash remains `4244a9f3c3d6d3325d1fdf696d210d949bf81d4f62f50a6684cf5d9d6962ce6c`.

## Operator checklist

Use ordinary production `invite` and `connect <URL>` flows, standard binaries, fresh task-owned identities, and sanitized NAT Inspector output:

1. Repeat current-v7 cold Arch↔Ubuntu in both directions; confirm both peers' expected identity, proof state, Control, path/transport, bidirectional Ping/Chat, and cleanup. Specifically capture both peer status/session proof states if one side reports Direct while the other does not.
2. Repeat from physical Windows↔Ubuntu in both directions; record that this is native runtime evidence, not cross-build evidence.
3. Test ordinary home and mobile-hotspot networks. Do not infer private-to-private success from a public research listener.
4. Test delayed Accept inside the 90-minute Invite parent lifetime, a warm Fast Path, controlled disconnect/Recovery, and a network-generation change.
5. If a consenting third peer is available, test temporary authenticated coordination and confirm target Direct persists after coordinator disconnect. Keep coordinator evidence separate from final Relay.
6. Check TUI identity review, cancellation, actionable errors, same-identity restart, sanitized NAT Inspector export and bounded endurance.

## Next action

The bounded H08 attempt, production-source gates, authorized WAN controls, evidence updates, and final documentation checks are complete. Await the operator checklist results before any merge or Freeze R3 decision. Do not run additional H08/WAN/NAT matrices, begin a new stage, or change production policy without a specific new authorization. This task permits ordinary publication only to `origin/feature/nat-8-3-final-improvements`; main, release and Freeze R3 remain untouched.

No Core, test or build process started by the completed WAN run remains. The task-owned temporary build directory contained only the two final platform binaries; those scratch outputs were removed after verification. Persistent Go caches, the remote SHA-keyed build, worktrees, profiles, evidence and all unrelated processes were preserved.
