# NAT.3 implementation block 6 — Three-Core coordinator and Relay fixture

## Scope

Extend the existing isolated lab runner so Interactive Invite v4 can be exercised with a temporary, explicitly opted-in Coordination v2 coordinator and its existing Circuit Relay v2 service. Keep all operations on the Automation CLI/profile IPC path; do not add a custom Invite or grant implementation in Python.

## Implemented behavior

- `lab.cli run --invite-protocol v4 --coordinator-relay` now selects the v4 runner instead of returning early as `UNSUPPORTED`.
- The harness starts one task-owned public-in-IX coordinator with `-coordination-service`, bootstrap role, and Relay service enabled. Participant profiles opt in to neither coordination nor coordinator service.
- Both participant profiles connect to the coordinator through the signed bootstrap entry. The harness verifies each authenticated coordinator connection, the advertised `connection-coordination-v2` Control capability, and an available Relay reservation before creating the Invite.
- A v4 Invite must actually contain an entry for the opted-in coordinator. `invite v4`, both `connect <URL>` phases, identity confirmation, target proof, Control, Ping and Chat remain the production Core operations.
- The harness reads only event-kind strings when checking coordinator traversal. Grant traversal is `PASS` only when the inviter's authorization-accepted event and the responder's post-validation grant-received event are both present. If target Direct succeeds before coordination is needed, the grant step is `NOT_RUN` rather than inferred from entry presence.
- The laboratory summary keeps coordinator availability, actual grant execution, and Relay reservation preservation as separate result fields; an advertised entry or enabled fixture cannot by itself produce grant-flow `PASS`.
- Core regression coverage now asserts that a successful direct v4 path does not consume a coordinator attempt and that the per-session coordinator attempt counter stops at three.
- A→B and B→A use separate temporary profile names and identities. The bounded namespace map remains capped at six entries, while no more than three Core processes are started at once.
- The v4 lab candidate summary now reports a count of coordinator entries without exposing coordinator IDs, candidates, endpoints or Invite values.

## Validation

- `python3 -B -m unittest lab.test_lab scripts.test_research_harness` — PASS, 86 tests, 1 existing skip.
- `python3 -B scripts/research_harness.py local-v4 --help` — PASS.
- `python3 -B -m lab.cli run --help` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node ./internal/coordination -run '^(TestInteractiveV4|TestCoordinationV2)' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^TestInteractiveV4' -count=1` — PASS after adding the direct-no-coordinator and three-attempt-bound regressions.
- `git diff --check` — PASS.
- Full Go suite/vet, race, cross-build, and v4 Core lab execution are still `NOT_RUN`. Available RAM remains below the 1 GiB laboratory resource gate; the ignored `lab/artifacts/pornaul-lab` binary is absent.

## Evidence and limits

This change makes a three-Core fixture available; it does not establish that the grant path works in a real Core lab run. No v4 Core process or NAT topology was started in this block. The prior service-level Coordination v2 integration test covers signed authorization, pending waiter delivery, grant redemption, and replay rejection. The lab fixture still needs execution after RAM clears the gate.

Warm-state Recovery, multi-coordinator failover, fixed-forward v4, delayed reverse connection, and v4 negative-control remain unsupported/not run. The Linux NAT emulator remains an approximation and no real-device or WAN result is implied.

No WAN, SSH, external STUN, gateway probe, merge, push, or release was performed.

## Graphify

Graphify is updated for the changed source, harness and documentation; freshness is recorded after the complete block-6 edits.
