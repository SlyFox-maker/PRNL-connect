# NAT.6.3 — ICE-assisted QUIC Genesis

## Outcome

**Implemented / partially validated on `feature/nat-6-3-ice-assisted-quic-genesis`.** Interactive Invite v5 carries an identity-signed, bounded ICE extension around an unchanged signed v4 Invite/Accept. The ICE engine uses the NAT.6.1 dispatcher on the existing shared QUIC UDP socket. A nominated pair is only an attempt path: success still requires the expected libp2p Peer ID, the existing v4 session proof, and an observed QUIC path matching the nominated endpoint and socket generation.

The production-style v5 workflow passed authenticated Direct QUIC on Public↔Public, NAT↔Public, and Public↔NAT in the isolated lab. In the recorded sessions for all three placements and both Invite directions, ICE nominated a pair and the authenticated QUIC path matched that nominated endpoint and shared socket. A v5 three-Core NAT↔NAT coordinator/Relay control passed coordinator grant, target proof, Control, bidirectional Ping/Chat, and cleanup over **Relayed TCP** after ICE fell back. The cold NAT↔NAT Direct-only target was **not achieved** on the available approximate kernel-NAPT topology: v5 ICE failed to nominate, and the existing bounded v4 Direct fallback timed out. No production defect was established. Full Core validation of the stable source-port-preserving NAT profile remains unsupported by the current CLI harness; the existing NAT.6.2 shared-socket ICE-only result is not promoted to authenticated QUIC Genesis evidence.

## Signaling and lifecycle

- `invite v5` creates a real unpinned Invite v5. The outer envelope signs the exact core v4 Invite digest, session, initiator identity, ICE credentials, role, candidate set, network/socket generations, and short TTL. The nested v4 signed message remains unchanged.
- `connect <URL>` recognizes v5 Invite/Accept and follows the existing identity-confirmation and consent path. The responder's v5 Accept signs the exact Invite and the existing signed v4 Accept. No auto-downgrade, new user transport choice, or new dependency was added.
- ICE credentials are volatile, bounded, single-session state. Remote candidates must match an endpoint already present in the signed v4 candidate set and pass the existing policy. Stale network/socket generations and expiry invalidate the engine. ICE fields in CLI/lab diagnostics are limited to status, bounded counts, and booleans; credentials, raw candidates, endpoints, tokens, and full Peer IDs are not emitted.
- The engine opens a logical ICE endpoint over the existing dispatcher. No competing UDP reader or second Host/Recovery worker is introduced. After nomination, Core performs a force-Direct QUIC dial to the nominated remote endpoint. It checks the selected transport/address and local socket generation before recording ICE-path match; Peer ID authentication and the existing v4 proof remain authoritative.
- Failed/unavailable ICE returns control to the existing v4 connectivity worker and preserves Direct, Coordination, and Relay options under the original deadlines and budgets. The NAT↔NAT Relay run below exercised this fallback.

## Reused NAT.6.2 engine evidence

The user-requested pre-Genesis experiment is already covered at the exact unchanged NAT.6.2 checkpoint `9f9111ea81e95b0db2a2bb664dee18d511c8957b`; it was not repeated. Two real `Node` Hosts exchanged credentials and candidates through the test-only controller while using their actual shared UDP sockets and the integrated dispatcher. The NAT.6.2 report records:

| Topology / mapping | Integrated shared-socket ICE | Standalone Pion comparison |
|---|---|---|
| Public↔NAT, both placements and controlling roles | PASS; nominations in all recorded role/placement cells | No matching retained standalone matrix; no comparative claim |
| NAT↔NAT, verified source-port-preserving mapping, seed `20261223` | PASS; nominated pairs and candidate ports matched peer-flow conntrack mappings | PASS at the same seed; qualitative agreement, not timing-identical |
| NAT↔NAT, default approximate kernel NAPT, seed `20261223` | FAIL to nominate; checks observed through the virtual NAT path | Standalone Pion also failed on its tested default Level 2 cell |
| NAT↔NAT, deliberate destination-dependent mismatch, seed `20261221` | FAIL; candidate mapping mismatch verified by the fixture | Standalone Pion also failed; qualitative agreement |

These are ICE path checks only, with no PRNL Invite signaling, authenticated QUIC, or application traffic. Strict independent filtering and exact physical NAT behavior remain unverified. See [`nat-6-2-ice-connectivity-engine.md`](nat-6-2-ice-connectivity-engine.md) and [`NAT_PROBLEM_KNOWLEDGE_BASE.md`](../NAT_PROBLEM_KNOWLEDGE_BASE.md).

## Comparable QUIC Genesis results

The unchanged v4 baseline and v5 after-runs used seed `20261210`, cold task-owned profiles and independent task-namespace/NAT state. External/PRNL STUN, Relay, port mapping, and DCUtR were disabled except for the explicit coordinator/Relay cell. The nftables/conntrack NAT model is **APPROXIMATED**; no rates are inferred from these bounded runs.

| Topology | v4 baseline | v5 after | Evidence / boundary |
|---|---|---|---|
| Public↔Public, both Invite orientations | PASS, Direct QUIC | PASS, Direct QUIC; ICE nomination and nominated-to-QUIC endpoint/socket match observed on both sessions | Expected Peer IDs, v4 proof, Control, bidirectional Ping/Chat, cleanup passed. One pair per build. |
| NAT↔Public, both Invite orientations | PASS, Direct QUIC | PASS, Direct QUIC; each session nominated an ICE pair and matched the QUIC path to it | Expected authentication/proof and applications passed. One pair per build. Mapping/filtering are approximate. |
| Public↔NAT, both Invite orientations | PASS, Direct QUIC | PASS, Direct QUIC; each session nominated an ICE pair and matched the QUIC path to it | Expected authentication/proof and applications passed. One pair per build. Mapping/filtering are approximate. |
| NAT↔NAT, no coordinator/Relay, both Invite orientations | TIMEOUT after three bounded v4 dial requests | TIMEOUT in both orientations; one fresh A→B packet-capture run added ICE diagnosis | v5 had one external-STUN candidate per signed message. ICE status was `failed · v4 fallback`, no nominated pair/path match; packet capture observed ICE STUN/check packets across both NATs. Four existing v4 `Host.Connect` attempts per side then timed out. No target authentication, proof, or application PASS. |
| NAT↔NAT with isolated v4 coordinator and Relay, A→B Invite | Not run | PASS on target Relay TCP after ICE was unavailable and existing v4 fallback ran | Coordinator grant, expected target authentication/proof, Control, bidirectional Ping/Chat, Relay preservation, and cleanup passed. This proves fallback, not ICE or Direct. |

For the captured no-Relay v5 NAT↔NAT run, the topology and packet capture passed and showed ICE packets on the LAN/WAN captures at both routers. Conntrack reported two UDP source mapping ports, two local sockets, and two remote tuples per NAT, but did not correlate a peer-candidate tuple to the advertised endpoint (`peer_candidate_mapping_tuples=0`). Therefore the run confirms a failed ICE check under this fixture, but does **not** independently prove the exact mapping mismatch responsible for this particular failure. Do not classify it as a production regression or a real NAT class. Stable full-Core NAT↔NAT ICE-to-QUIC remains **UNSUPPORTED** by the current `lab.cli run` topology options: the existing source-port-preserving profile targets fixed test-engine sockets, not the dynamic Core listeners. No static inbound mapping or firewall exception was introduced to manufacture a PASS.

Raw run records are task-owned and outside Git under `/var/tmp/prnl-nat63/`: `baseline-{public-public,nat-public,public-nat,nat-nat}.jsonl`, `v5-public-public-setupfixed.jsonl`, `v5-nat-public.jsonl`, `v5-public-nat.jsonl`, `v5-nat-nat-default.jsonl`, `v5-nat-nat-diagnostic.jsonl`, and `v5-nat-nat-relay-fallback-retry1.jsonl`. They contain sanitized structured evidence only; report values above omit identities and network endpoints.

## Validation and execution notes

- NAT.6.2 integrated engine and standalone Pion evidence: reused from `9f9111ea81e95b0db2a2bb664dee18d511c8957b`, as documented above; not rerun.
- Targeted Go tests before the full suite: `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/invite ./internal/node ./internal/tui ./cmd/pornaul -run '^(TestInteractiveV5.*|TestInteractiveInviteV5.*|TestAutomationCommandParsingAndTimeoutBounds|TestInteractiveInviteV3AutomationCommandContract|TestNormalizeInvitationText.*|TestAutomationHelp)$' -count=1` — PASS.
- Targeted Race: `GOMAXPROCS=1 GOMEMLIMIT=384MiB TMPDIR=/var/tmp go test -race -p 1 ./internal/invite ./internal/node ./internal/tui ./cmd/pornaul -run '^(TestInteractiveV5.*|TestInteractiveInviteV5.*)$' -count=1` — PASS. After adding the v5 network-generation cleanup regression, `GOMAXPROCS=1 GOMEMLIMIT=384MiB TMPDIR=/var/tmp go test -race -p 1 ./internal/node -run '^TestInteractiveV5.*$' -count=1` — PASS.
- Full Go suite: `GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go test -p 1 ./... -count=1` — PASS; `internal/node` completed in 312.542 s. It ran before adding the final v5 network-generation regression test; production source was unchanged afterward, and that test was executed under the targeted Race command below.
- Vet: `GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go vet -p 1 ./...` — PASS.
- Lab Python regression suite: `python3 -B -m unittest lab.test_lab` — PASS, 64 tests.
- Linux standard build: `GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go build -p 1 -o /var/tmp/prnl-nat63/pornaul-linux ./cmd/pornaul` — PASS, SHA-256 `bd9604971423125e493a9aed76e292d8c05899e2af88c31d93c8c986cb3b9433`.
- Windows cross-build: `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go build -p 1 -o /var/tmp/prnl-nat63/pornaul-windows-amd64.exe ./cmd/pornaul` — PASS, SHA-256 `5392c0b35b0aadba718ef92aa0e7830bee76ae1e0b876b2e5cda2f2c5acc83b0`. Both standard builds embed revision `9f9111ea81e95b0db2a2bb664dee18d511c8957b`, report `vcs.modified=true` for uncommitted feature changes, and omit the `pornaul_lab` build tag. Physical Windows runtime: **NOT RUN**.
- Build/test resource use was sequential with `GOMAXPROCS=1` and bounded `GOMEMLIMIT`; free disk stayed above 13 GB and OOM count stayed at zero. One Relay-lab invocation was stopped by the existing memory-PSI guard before topology setup; it ran once after PSI subsided. No user process was stopped.
- v5 isolated lab Public↔Public, NAT↔Public, and Public↔NAT in both Invite orientations: PASS for the bounded runs described above.
- v5 NAT↔NAT no-Relay capture: TIMEOUT; cleanup and namespace isolation PASS. No authenticated Direct claim.
- v5 NAT↔NAT coordinator/Relay fallback: PASS over Relay TCP, not ICE or Direct.
- The first v5 Public↔Public invocation failed before connectivity because the harness looked up `vv5` profile names; this setup bug was fixed and covered by a targeted Python test. A second invocation was rejected before running because the results path already existed. Neither is a connectivity failure. A separate fallback-control invocation was also correctly stopped before topology creation by sustained memory PSI; after the pressure dropped below the guard it ran once with a fresh output path.
- The isolated Core artifact was `lab/artifacts/pornaul-lab`, SHA-256 `82fadd9d6c01c4af9b782c3982f42c44ac784f6fa8f077d151dbaf2533636844`; embedded base revision `9f9111ea81e95b0db2a2bb664dee18d511c8957b`, `pornaul_lab` build tag, `vcs.modified=true` because it contains the task's uncommitted v5 source. It is ignored and is not part of Git.
- Graphify scoped build completed at the final working-tree content: 357 inputs, 5,510 nodes, 15,008 edges, 249 communities; generated HTML is 291,764 bytes. `python3 -B scripts/graphify_project.py --freshness` reports **CURRENT**, with all allowlisted input hashes matching. Graphify output is ignored and not committed.
- WAN and physical Windows runtime: **NOT RUN**. Local checkpoint: recorded after this report is finalized.

## Open items

- No authenticated Cold Direct NAT↔NAT PASS was achieved in the current approximate default NAPT fixture. Do not claim that ICE solves this cell.
- A Core-level stable source-port-preserving NAT profile and better per-flow candidate-to-conntrack correlation would be needed to validate v5 Direct on that mapping. Current packet summaries are insufficient to prove the exact cause of the captured timeout.
- Controlled Core loss/latency, strict independent filtering, physical Windows runtime, and WAN are **NOT RUN**.
- NAT.6.4 owns adaptive mapping/candidate-discovery work. No confirmed production defect was found, so no regression-knowledge defect entry was added.
- NAT.6.5, NAT.6.6, WAN, push, merge, and NAT.6.4 were not started.
