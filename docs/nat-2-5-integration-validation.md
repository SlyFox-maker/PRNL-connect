# NAT.2.5 Integration & Extended Laboratory Validation

## Scope and checkpoint

This local checkpoint completes NAT.2 integration from NAT.2.4 `273f10cb57c7f50f87a0172a830444c26bc5db3c` on branch `feature/nat-2-5-integration`. The baseline comparison source is `9016afbfabbd8921594d2f70cc9665f7c4d89851`. Changes add bounded, compile-tagged lab tracing, a warm-state Recovery fixture, and a narrowly scoped `Host.Connect` cancellation correction reproduced by Relay regressions. No new dependency, transport, wire protocol, production diagnostic export, Data Plane change, or automatic connectivity policy was added.

The Connectivity Core and lab controller ran only in verified isolated namespaces. The lab preflight reported `external_network_access=false` and `host_network_namespace_modified=false`. No WAN, SSH, external STUN, gateway probe, or host-network probe was run. No user profile, identity, system network setting, or Go cache was changed.

## Architecture and code findings

- The existing Core already owns candidate eligibility/ranking, libp2p transport/address scheduling, Retry/Recovery, Coordination, Interactive Invite v3, Relay fallback, DCUtR, and network/socket generations. NAT.2.5 preserves those owners; the pinned libp2p swarm remains responsible for address racing.
- Lab JSONL events distinguish Recovery candidate evaluation, PRNL `Host.Connect` request/completion, authenticated connection path, explicit Disconnect, Recovery activity, network generation, and the libp2p metrics callbacks. Peer and endpoint values are per-process aliases; the trace does not contain raw Peer IDs, multiaddrs, credentials, free-form errors, or user traffic. Events, bytes, aliases, outstanding requests, and file permissions are bounded.
- The pinned libp2p `MetricsTracer` does **not** provide per-address dial-start or execution-order callbacks. `FailedDialing` is endpoint-scoped and emitted on completion, without a target Peer ID; `DialCompleted` aggregates a worker. A PRNL candidate list is therefore labeled `PRNL_input_order_only`, never reported as the executed order. Native backoff is visible only when it is returned through a PRNL `Host.Connect` completion.
- The standard build uses no-op trace methods and has no lab trace activation path. Lab STUN and trace support remain build-tagged. Standard-build tests reject the lab-only provider option and verify that an environment variable cannot activate trace output.

### Confirmed cancellation regression and correction

Earlier NAT.2.2 behavior canceled shared `Host.Connect` calls on the low-level `ConnectedF` notification. The pinned BasicHost still waits for Identify after the transport connection appears; canceling there interrupted Identify/Relay setup. The failure reproduced in Relay Chat, Interactive v3 over Relay, alternative Relay Recovery, and forced Relay tests on NAT.2.2. The same focused tests passed on the pre-NAT.2 baseline.

`connectHost` now records the request and lets native `Host.Connect` finish for Recovery, Coordination, Relay, and non-direct Interactive paths. Only direct Interactive Invite retains cancellation after the expected peer connection appears. The direct cancellation regression and Relay suite both pass after this correction. This preserves the existing API security model and limits; it changes only the cancellation scope.

## Matched experiments

All listed experiments used seed `20261208`, isolated task-owned profiles and cleanup. NAT mappings in nftables/conntrack topologies remain **APPROXIMATED**. Results are bounded observations, not population or hardware claims.

| Scenario | Baseline `9016afbf` | NAT.2.5 final source `273f10cb` | Interpretation |
|---|---|---|---|
| Public↔Public warm Recovery, A initiates, A starts first | PASS: authenticated Direct QUIC, session proof, Control/Ping/Chat; after task-namespace UDP block, controlled disconnect and Direct TCP restoration; recovery 34 ms; dialer A; cleanup PASS. Baseline binary SHA prefix `a12791aa74f5dcf1`. | PASS: same initial Direct QUIC/session proof and application checks; after UDP block, authenticated Direct TCP is visible on both Core snapshots; A's Recovery request completes with the authenticated connection present; recovery 49 ms; dialer A; cleanup PASS. Final trace has fresh peer-specific path rank 1 and selects the same TCP endpoint alias previously observed as the authenticated result. Final lab binary SHA prefix `5dfafe515685f5ac`. | No outcome regression observed. 34 vs 49 ms is one run per build and is not evidence of a timing change. The trace's candidate list is input order only. A's TCP attempt established the path; B's separate Recovery request ended with a generic network/transport error, while B also observed the authenticated inbound TCP path. Exact per-address dial order remains unknown. |
| NAT↔NAT with isolated coordinator and Relay v2 | PASS: authenticated QUIC Relay, session proof, Control/Ping/Chat, Candidate Update, cancellation, Relay preservation and cleanup; 40,644 ms; DCUtR `FAILED` (`dcutr_failed`). Baseline binary SHA prefix `4c119c620b838615`. | PASS on the final scoped-cancellation tree: authenticated QUIC Relay, session proof, Control/Ping/Chat, Candidate Update, cancellation, Relay preservation and cleanup; 40,691 ms; DCUtR `FAILED` (`dcutr_failed`). Final binary SHA prefix `5dfafe515685f5ac`. | Relay remained a working path, with no direct upgrade confirmed. 47 ms difference from one run per build is not a performance result. |

The warm experiment observes both the Recovery candidate decision and the authenticated endpoint alias. The request still offered QUIC and TCP candidates in PRNL input order; the libp2p execution sequence is unavailable. The result proves reuse of an existing authenticated Direct path and recovery over an alternate transport under a local UDP block. It does not prove NAT behavior or a real-network path.

### Relay fixture investigation

The coordinator/Relay fixture was variable under short bounds: an earlier 12-second run timed out, while the same 45-second class of run completed. On the pre-final cancellation-scope NAT.2.5 tree, a 45-second Relay run reached authenticated Relay and preserved reservations, then failed Candidate Update approval after the session-wide connectivity-check budget was exhausted. The baseline run passed this update. The final scoped-cancellation run passed Candidate Update and cancellation. This establishes fixture variability and an earlier failed operation; the small sample does not prove that the cancellation correction caused the difference. The final run verifies coordinator readiness, authenticated bootstrap links, Relay reservations, Invite authentication/session proof, Relay path, DCUtR result, application checks and cleanup.

## Laboratory observability and fixture changes

- Lab-only tracing writes only when the isolated harness provides a new file path in a private directory. The output is created exclusively with mode `0600`; event count, byte size, peer/endpoint aliases, and pending connect requests are capped. Standard builds have no-op trace implementations.
- Warm Recovery keeps the same two Core processes and task-owned temporary identities alive. It verifies fresh authenticated Direct evidence, applies UDP-drop rules only inside both participant namespaces, asks A to disconnect, and records Recovery plus the resulting authenticated TCP path. It checks Control, bidirectional Ping, Chat, session proof, drop counters and cleanup.
- A first final-tree warm rerun was `INCONCLUSIVE` because the harness inspected only the first active connection; it selected a still-listed QUIC path even though trace and peer state also showed the new TCP path. The harness now enumerates all active authenticated paths and requires Direct/TCP on both Cores. A targeted regression covers multiple simultaneous transport paths. The corrected same-seed rerun passed.
- `--warm-generation-change` remains available as a separate check. The task-owned dummy interface advances network generation but does not recreate sockets. Earlier matched generation-change runs passed; socket generations remained unchanged. The final warm comparison did not request a generation change.
- The warm two-Core fixture has no Relay fallback; Relay was exercised separately in the three-Core scenario.

## Validation results

Commands below ran on the final Go source tree. Go compilation and tests were sequential with `GOMAXPROCS=1`, `-p 1`, and `GOMEMLIMIT=384MiB` to fit current resources.

| Check | Command | Result |
|---|---|---|
| Full Go suite | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./... -count=1` | PASS; all packages, including `internal/node` (290.540 s). |
| Standard-build Race regressions | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -race -p 1 ./internal/node -run '^(TestInteractiveDialCancelsAfterAuthenticatedInboundConnection\|TestChatProtocolThroughRelayCircuit\|TestInteractiveV3ProofOverRelayCircuit\|TestRecoveryUsesAlternativeCircuitPath\|TestDiagnosticForcedRelayCircuitOnly\|TestStandardBuildCannotActivateLabDialTraceFromEnvironment)$' -count=1` | PASS. |
| Lab-trace Race regressions | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -race -tags pornaul_lab -p 1 ./internal/node -run '^TestLabDialTrace' -count=1` | PASS, including bounded concurrent updates. |
| Python harness/lab regressions | `python3 -B -m unittest scripts.test_research_harness lab.test_lab` | PASS; 61 tests, 1 expected skip. |
| Vet | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go vet -p 1 ./...` | PASS. |
| Standard Linux binary | `GOMAXPROCS=1 GOMEMLIMIT=384MiB CGO_ENABLED=0 go build -p 1 -o lab/artifacts/nat25-pornaul-linux-amd64 ./cmd/pornaul` | PASS; SHA-256 `6e5e30b7f694c6d0cd6326c02c8032ab64a531f925c7651eeb1b5bbb34f7f518`. |
| Standard Windows binary | `GOMAXPROCS=1 GOMEMLIMIT=384MiB GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -p 1 -o lab/artifacts/nat25-pornaul-windows-amd64.exe ./cmd/pornaul` | PASS cross-build; SHA-256 `26f1af1966be0c7542888d3ab94bf30f87f6d507454631294ee5c4c143b6d852`. Physical Windows runtime is **NOT RUN**. |
| Laboratory binary | `GOMAXPROCS=1 GOMEMLIMIT=384MiB CGO_ENABLED=0 go build -p 1 -tags pornaul_lab -o lab/artifacts/pornaul-lab ./cmd/pornaul` | PASS; SHA-256 `5dfafe515685f5acdbd7f1681570f561170793d6b0773b789513b7512ab15b31`. |
| Compile-time isolation | Full Go suite includes standard build rejection tests for lab-only config and trace activation; standard binary help omitted `lab-local-stun-provider`, lab binary help exposed it. | PASS. No lab flags or lab trace activation are available in standard builds. |
| Python check after the final harness adjustment | `python3 -B -m unittest scripts.test_research_harness lab.test_lab` | PASS; 61 tests, 1 expected skip. |
| Diff hygiene | `git diff --check` | PASS. |

The lab's final preflight reported rootless namespace support, isolated packet capture support, no external network access, no host namespace modification, and 18.4 GB task temporary space. The final public warm run and three-Core Relay run both cleaned their namespaces and temporary profiles. A heterogeneous Single↔Double attempt was correctly refused before setup when available RAM was 824,688,640 bytes (`UNSUPPORTED`, less than the lab's 1 GiB safety threshold). A separate final-tree warm attempt at 988,524,544 bytes was likewise refused before setup. These are resource-limit outcomes, not network failures.

## Coverage limits and remaining evidence gaps

- No repeated statistical sample was collected. The single-run timing differences are not performance measurements.
- Exact per-address dial starts, exact native execution order, target Peer ID for failed-address callbacks, and exact attempt counts remain unavailable in pinned libp2p/PRNL diagnostics.
- The final warm experiment is Public↔Public with UDP blocked inside task namespaces. Heterogeneous NAT↔NAT, one-sided port mapping, stale-candidate eviction, IPv6-only/dual-stack, independent directional latency/loss, and delayed reverse Core behavior were not compared in this final stage. Some NAT backends remain approximate, and several topologies were refused before setup by the RAM gate.
- The warm fixture does not test Relay fallback. The three-Core Relay fixture did not produce a Direct upgrade; DCUtR was observed as failed and the authenticated Relay path remained usable.
- Peer-assisted-only candidate exchange was not exercised; the tested Relay Invite had zero peer-assisted candidates.
- The previous LAB.3.3 asymmetric Cold Genesis target remains **NOT REPRODUCED**. This stage did not retest or change that result.
- IPv6-only/dual-stack, independent latency/loss, exact mapping/filtering, shared CGNAT, and transparent Core integration of the UDP NAT emulator remain unsupported or not run. No artificial reachability or candidate data was injected.

## WAN preparation; execution requires separate approval

Standard user binaries are ready in ignored `lab/artifacts/` for a separately authorized field stage. Their hashes are listed above. The Windows artifact is a cross-build only; run it physically on Windows before treating it as runtime validation.

Proposed bounded field matrix:

1. Arch Linux Mexico ↔ Ubuntu Pornaul Russia: both Invite directions, cold Genesis, warm Recovery after process restart, and both available Direct and Relay paths.
2. Windows ↔ Ubuntu Pornaul and Windows ↔ Arch Linux: both Invite directions, cold Genesis and Recovery.
3. For every successful connection, require expected authenticated Peer ID, completed Interactive v3 session proof, actual connection type/transport and dialer, Control, Ping and Chat; preserve sanitized failure categories and explicit user consent.
4. Use only the standard `pornaul`/`pornaul.exe` binaries. Capture participant consent and test budget before any WAN or SSH action. Stop after the separately approved attempts; do not include friends before Connectivity Core Freeze R3.

No field, WAN, SSH, public release, merge, push, NAT.3, or Data Plane action is performed or authorized by this local checkpoint.

## Graphify

Graphify was unavailable at the start because the managed graph output was absent. After changes, `python3 -B scripts/graphify_project.py --check`, `build`, and `--freshness` all passed. Freshness is **CURRENT** across 310 scoped inputs (187 Go, 108 Markdown, 15 Python); the graph has 4,622 nodes, 12,335 edges, and 229 communities. `graphify-out/graph.html` parsed successfully (5,209,078 bytes). Graphify remains a local optional development aid; no repository content was sent to an external service.
