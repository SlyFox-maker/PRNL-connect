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

- `python3 -B -m unittest lab.test_lab scripts.test_research_harness` — PASS, 90 tests, 1 existing skip. Regression coverage checks observer selection, candidate-based STUN cancellation, and redaction of provider errors/endpoints.
- `python3 -B scripts/research_harness.py local-v4 --help` — PASS.
- `python3 -B -m lab.cli run --help` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node ./internal/coordination -run '^(TestInteractiveV4|TestCoordinationV2)' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^TestInteractiveV4' -count=1` — PASS after adding the direct-no-coordinator and three-attempt-bound regressions.
- `git diff --check` — PASS.
- Initial public↔public Core-lab attempt — `INCONCLUSIVE`: the fixture requested local STUN observation for a topology with no NAT, and setup failed with `lab_stun_observation_failed` before Invite/Accept. This is a harness setup failure, not a connectivity result. The run cleaned its task-owned namespaces and left the host network namespace unchanged.
- Fixed the observer selection so public↔public and no-route skip local STUN, while NAT topologies retain it. A second run was blocked before topology setup: the lab preflight reported 991,608,832 available bytes, below its 1 GiB gate, so status is `UNSUPPORTED` for resources; no Core was started.
- The ignored `lab/artifacts/pornaul-lab` binary is available and was verified against checkpoint `6594765e48779c5c098d5c552e8762aac04e26fa`, with `vcs.modified=false`. Its SHA-256 is `033d4ea35ca435798e3b8da29ab9090dcb2a6e50866e8a172a58fd9416472ceb`. The lab run did not modify it.
- Retried public↔public with the observer-selection fix: `PASS` for both Invite v4 directions; both peers authenticated over Direct QUIC, session proof passed, and Control, Ping, and bidirectional Chat passed. Reported connection times were 79 ms and 98 ms in this run. Warm-state Recovery was `NOT_CONFIRMED`; the run does not establish it.
- The initial NAT↔NAT setup retries returned `INCONCLUSIVE` before Invite/Accept. The enhanced bounded diagnostic showed zero STUN requests and a Core cancellation because an internal candidate was already available. The harness had incorrectly treated this permitted fallback decision as an obligatory observer failure. It now marks only the exact `internal_candidate_available` cancellation as `NOT_NEEDED`, explicitly records that this is not reachability proof, and proceeds to verify the actual signed Invite separately. Raw provider errors and endpoints remain redacted.
- Three-Core NAT↔NAT coordinator/Relay run after that fix — `PASS` in both Invite directions. Both participants authenticated to the explicitly opted-in coordinator and held Relay reservations; each v4 Invite contained 3 candidates (1 Identify, 2 Relay reservation) and 1 coordinator entry. In both directions, inviter authorization and responder grant receipt were observed, target session proof/Control/Ping/Chat passed, target path was QUIC over Relay, and coordinator Relay reservations remained present. Per-direction connection times were 8,264 ms and 8,277 ms. Mapping/filtering is the existing kernel nftables/conntrack approximation; packet capture was `NOT_RUN`.
- Namespace cleanup was `PASS` for both completed lab runs; host network namespace modification and external network access remained `false`.
- Full Go suite/vet, race, and cross-build remain `NOT_RUN`. The two-Core public baseline and three-Core NAT↔NAT v4 coordinator/Relay Core lab runs are now complete for this fixture.

## Evidence and limits

The public↔public v4 baseline passed after correcting unnecessary observer setup. The NAT↔NAT three-Core fixture subsequently completed both directions with the grant path confirmed by both Core event types and authenticated target sessions over Relay. This validates the tested local fixture only: nftables/conntrack behavior is approximate, packet capture was not collected, and the run does not establish Internet or operator-NAT behavior.

Warm-state Recovery, multi-coordinator failover, fixed-forward v4, delayed reverse connection, and v4 negative-control remain unsupported/not run. The Linux NAT emulator remains an approximation and no real-device or WAN result is implied.

No WAN, SSH, external STUN, gateway probe, merge, push, or release was performed.

## Graphify

Graphify is updated for the changed source, harness and documentation; freshness is recorded after the complete block-6 edits.
