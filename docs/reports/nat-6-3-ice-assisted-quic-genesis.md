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

For the captured no-Relay v5 NAT↔NAT run, the topology and packet capture passed and showed ICE packets on the LAN/WAN captures at both routers. Conntrack reported multiple UDP source mappings/local sockets/remote tuples but did not correlate a peer-candidate tuple to the advertised endpoint. That run confirms a failed ICE check under the default approximate fixture, but does **not** prove the exact mapping mismatch responsible for that failure. Do not classify it as a production regression or a real NAT class.

## NAT.6.3 stable-mapping closure

The prior NAT.6.2 stable mapping profile selected fixed ICE test-engine ports `41101/41102`; that did not fit the production-style Core runner, which binds its QUIC UDP listener dynamically with `/udp/0`. The profile now installs an egress-only IPv4 SNAT rule for UDP from each task-owned Core namespace, without a source-port constraint. Core continues to bind dynamically. The lab verifies that the rule is only in `postrouting`, that the pre-existing conntrack filter remains `policy drop` with established/related return traffic, and that there is no `prerouting`/DNAT rule or unsolicited inbound exception. This is a Linux conntrack approximation, not a complete EIM/EI-filtering NAT emulator.

Independent checks so far:

- The isolated nftables dry-run accepted the rule syntax. The lab regression suite verifies the installed rule does not pin a port or configure inbound mapping; it also verifies source-port counters are summarized without retaining tuples.
- A cold current-Core Invite v4 A→B run used seed `20261223`, fresh task-owned profiles, Relay/port mapping/DCUtR disabled, the local STUN observer, and packet capture on both interfaces at both NATs. The Core run was **TIMEOUT** after three bounded dial requests per side; no authenticated connection, proof, or application PASS occurred. Cleanup and namespace teardown passed.
- Both local STUN observations matched their dynamic shared QUIC listener ports. The Invite and Accept each carried one external-STUN QUIC candidate. The egress-only mapping rule received packets on both sides, and pcap/conntrack observed peer UDP flows at both NATs. The nft rule snapshot confirmed the configured stateful filter policy and absence of inbound mapping/allow rules. A separate unsolicited-inbound negative-control packet test was not run, so packet-level filter rejection is not independently established.
- Aggregate conntrack showed one remapped UDP flow on side A and none on side B, but this first run predated candidate-port-to-peer-flow correlation. It therefore does not establish whether the remapped flow belonged to the selected QUIC socket. The mapping-evidence status for this run is **INCONCLUSIVE**.

The lab now carries the local observer's mapped UDP port as a task-owned diagnostic scalar (without an address) and correlates it against conntrack tuples destined for the other synthetic NAT. This correlation was added after the above v4 run, so no per-candidate match/mismatch result is claimed yet. The failed run does not count as a verified stable-mapping trial. No static inbound mapping, manual forwarding, pre-existing target connection, hidden Relay, permissive inbound rule, or production socket-allocation change was used.

The bounded follow-up series is **NOT COMPLETE**: no current-Core NAT.6.2 engine comparison was rerun, and no v5 stable-mapping cold run has yet produced verified mapping evidence. Three invocations were refused before namespace setup by sustained full-memory PSI; an earlier setup-only invocation exposed a strict nft display-string check, which was corrected and covered by a regression. These are setup/resource results, not network failures. The latest `pornaul-lab` is test-only, SHA-256 `3fdd6483e5ae15030ddbdccdf4763988c360312500dfae1ca646f0a8a9d6fd3d`, embedded Core revision `1233f889ba8ba87503e49d34b3839d424532dbb2`, build tag `pornaul_lab`, `vcs.modified=true`; it is ignored by Git.

## Final targeted validation at checkpoint `c404b014`

The current resource preflight reported `MemAvailable=728395776` bytes (~695 MiB), free swap `2588647424` bytes (~2.4 GiB), memory PSI `full avg10=10.08%` and `avg60=5.26%`, 13 GiB free on the root filesystem, and `oom_kill=0`. No lab/Core run was started because pressure was above the existing adaptive guard. This is `NOT_RUN / RESOURCE_GUARD`, not a network outcome; no user process or system setting was changed.

The candidate-port-to-peer-flow conntrack correlator has still not been exercised against a Core run. The prior v4 timeout's aggregate remapped peer flow cannot be attributed to the advertised QUIC candidate, so its cause remains unlocalized. The requested stable-mapping v4 / integrated NAT.6.2 ICE / v5 comparison, including three valid v5 cold runs over both Invite directions, remains **INCOMPLETE**. NAT.6.3 remains **IMPLEMENTED / PARTIALLY VALIDATED**. Carry stable mapping evidence, the matched comparison, and v5 repeat runs into NAT.6.4, after its resource guard permits the first focused evidence run. Coordinator-Assisted Direct Root Cause Investigation remains a separate mandatory NAT.6.4 item. No production defect is established.

Raw run records are task-owned and outside Git under `/var/tmp/prnl-nat63/`: `baseline-{public-public,nat-public,public-nat,nat-nat}.jsonl`, `v5-public-public-setupfixed.jsonl`, `v5-nat-public.jsonl`, `v5-public-nat.jsonl`, `v5-nat-nat-default.jsonl`, `v5-nat-nat-diagnostic.jsonl`, and `v5-nat-nat-relay-fallback-retry1.jsonl`. They contain sanitized structured evidence only; report values above omit identities and network endpoints.

## Validation and execution notes

- NAT.6.2 integrated engine and standalone Pion evidence: reused from `9f9111ea81e95b0db2a2bb664dee18d511c8957b`, as documented above; not rerun.
- Targeted Go tests before the full suite: `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/invite ./internal/node ./internal/tui ./cmd/pornaul -run '^(TestInteractiveV5.*|TestInteractiveInviteV5.*|TestAutomationCommandParsingAndTimeoutBounds|TestInteractiveInviteV3AutomationCommandContract|TestNormalizeInvitationText.*|TestAutomationHelp)$' -count=1` — PASS.
- Targeted Race: `GOMAXPROCS=1 GOMEMLIMIT=384MiB TMPDIR=/var/tmp go test -race -p 1 ./internal/invite ./internal/node ./internal/tui ./cmd/pornaul -run '^(TestInteractiveV5.*|TestInteractiveInviteV5.*)$' -count=1` — PASS. After adding the v5 network-generation cleanup regression, `GOMAXPROCS=1 GOMEMLIMIT=384MiB TMPDIR=/var/tmp go test -race -p 1 ./internal/node -run '^TestInteractiveV5.*$' -count=1` — PASS.
- Full Go suite: `GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go test -p 1 ./... -count=1` — PASS; `internal/node` completed in 312.542 s. It ran before adding the final v5 network-generation regression test; production source was unchanged afterward, and that test was executed under the targeted Race command below.
- Vet: `GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go vet -p 1 ./...` — PASS.
- Lab Python regression suite before this closure: `python3 -B -m unittest lab.test_lab` — PASS, 64 tests. After the test-only stable-mapping/correlation changes: the same command — PASS, 67 tests.
- Linux standard build: `GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go build -p 1 -o /var/tmp/prnl-nat63/pornaul-linux ./cmd/pornaul` — PASS, SHA-256 `bd9604971423125e493a9aed76e292d8c05899e2af88c31d93c8c986cb3b9433`.
- Windows cross-build: `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go build -p 1 -o /var/tmp/prnl-nat63/pornaul-windows-amd64.exe ./cmd/pornaul` — PASS, SHA-256 `5392c0b35b0aadba718ef92aa0e7830bee76ae1e0b876b2e5cda2f2c5acc83b0`. Both standard builds embed revision `9f9111ea81e95b0db2a2bb664dee18d511c8957b`, report `vcs.modified=true` for uncommitted feature changes, and omit the `pornaul_lab` build tag. Physical Windows runtime: **NOT RUN**.
- Build/test resource use was sequential with `GOMAXPROCS=1`, bounded `GOMEMLIMIT`, and disk-backed `GOTMPDIR`; free disk stayed above 13 GB and OOM count stayed at zero. Several stable-mapping invocations were stopped before Core startup by the adaptive guard when full memory PSI exceeded 5%. No user process was stopped.
- v5 isolated lab Public↔Public, NAT↔Public, and Public↔NAT in both Invite orientations: PASS for the bounded runs described above.
- v5 NAT↔NAT no-Relay capture: TIMEOUT; cleanup and namespace isolation PASS. No authenticated Direct claim.
- v5 NAT↔NAT coordinator/Relay fallback: PASS over Relay TCP, not ICE or Direct.
- The first v5 Public↔Public invocation failed before connectivity because the harness looked up `vv5` profile names; this setup bug was fixed and covered by a targeted Python test. A second invocation was rejected before running because the results path already existed. Neither is a connectivity failure. A separate fallback-control invocation was also correctly stopped before topology creation by sustained memory PSI; after the pressure dropped below the guard it ran once with a fresh output path.
- The earlier NAT.6.3 lab artifact is superseded locally by the checkpoint-matched build listed above; artifacts remain ignored and are not part of Git.
- Graphify is refreshed once after the final documentation update; exact freshness and graph statistics are reported with this checkpoint. Generated output remains ignored and is not committed.
- WAN and physical Windows runtime: **NOT RUN**. Local checkpoint: recorded after this report is finalized.

## Open items

- No authenticated Cold Direct NAT↔NAT PASS was achieved in the current approximate default NAPT fixture. Do not claim that ICE solves this cell.
- The dynamic Core stable-mapping profile exists, but its first v4 run timed out and its aggregate evidence was inconclusive. The new candidate-port-to-peer-flow conntrack correlation still needs a run to establish which NAT mappings the actual QUIC socket used.
- The requested matched stable-mapping comparison (v4, NAT.6.2 integrated ICE engine, and at least three valid v5 cold runs across both Invite directions) remains **NOT RUN / INCOMPLETE**. A run counts only after both sides' candidate-to-peer-flow mapping evidence and packet capture pass.
- Controlled Core loss/latency, strict independent filtering, physical Windows runtime, and WAN are **NOT RUN**.
- NAT.6.4 owns adaptive mapping/candidate-discovery work. No confirmed production defect was found, so no regression-knowledge defect entry was added.
- NAT.6.5, NAT.6.6, WAN, push, merge, and NAT.6.4 were not started.
