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

The candidate-port-to-peer-flow correlator and exact tuple hooks have now been exercised against the minimal shared-socket controller, but not against the historical full-Core v4/v5 run. The prior v4 timeout's aggregate remapped peer flow still cannot be attributed to the advertised QUIC candidate. The requested stable-mapping v4 / integrated NAT.6.2 ICE / v5 comparison, including three valid v5 cold runs over both Invite directions, remains **INCOMPLETE**. NAT.6.3 remains **IMPLEMENTED / PARTIALLY VALIDATED** and open; this report does not transfer the unresolved root-cause gate to NAT.6.4. No production defect is established.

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
- This diagnostic reset built `/var/tmp/prnl-nat63-minrepro-b3755/pornaul-node-order.test` with `GOMAXPROCS=1 GOMEMLIMIT=512MiB GOTMPDIR=/var/tmp/prnl-nat63-minrepro-b3755 go test -c -p 1 -tags pornaul_lab -o /var/tmp/prnl-nat63-minrepro-b3755/pornaul-node-order.test ./internal/node` — PASS; the standard `GOMAXPROCS=1 GOMEMLIMIT=512MiB TMPDIR=/var/tmp go test -p 1 ./internal/node -run '^$' -count=1` also passed with no tests selected. Five focused Python tests for precheck snapshot ordering, exact stable mapping, responder-first argument bounds, peer-flow metering, and v5 barrier rule placement — PASS. Four bounded ICE-only controller variants all cleaned their namespaces; outcomes are in the diagnostic table above. No full Go suite, production build, WAN, or full Invite v5 was run in this block.
- The ignored `lab/artifacts/pornaul-lab` was restored from its task-owned backup; SHA-256 is `3fdd6483e5ae15030ddbdccdf4763988c360312500dfae1ca646f0a8a9d6fd3d`. Sanitized ICE-only summaries and the diagnostic test binary remain under `/var/tmp/prnl-nat63-minrepro-b3755/` for the open investigation.
- The preceding Graphify build was CURRENT for all 360 scoped inputs. The report itself is excluded from graph extraction; generated output remains ignored and is not committed.
- WAN and physical Windows runtime: **NOT RUN**. Local checkpoint: recorded after this report is finalized.

## Open items

- No authenticated Cold Direct NAT↔NAT PASS was achieved in the current approximate default NAPT fixture. Do not claim that ICE solves this cell.
- The dynamic Core stable-mapping profile exists, but its first v4 run timed out and its aggregate evidence was inconclusive. The later exact-flow hook investigation exercised the minimal shared-socket controller, not full Core; it does not establish which mappings the full-Core QUIC socket used.
- The requested matched stable-mapping comparison (v4, NAT.6.2 integrated ICE engine, and at least three valid v5 cold runs across both Invite directions) remains **NOT RUN / INCOMPLETE**. A run counts only after both sides' candidate-to-peer-flow mapping evidence and packet capture pass.
- Controlled Core loss/latency, strict independent filtering, physical Windows runtime, and WAN are **NOT RUN**.
- NAT.6.3 remains open; NAT.6.4 has not started. No confirmed production defect was found, so no regression-knowledge defect entry was added.
- NAT.6.5, NAT.6.6, WAN, push, merge, and NAT.6.4 were not started.

## Diagnostic strategy reset — lifecycle and minimal ICE controller

The full Invite v5 NAT↔NAT scenario was **not rerun** for this diagnostic block. The diagnostic reset consolidates the earlier controls and the one authorized exact-hook follow-up; it does not satisfy the requested reversible minimal-delta gate. The same test-only ICE engine, Core Host, fixed listener ports, stable-port-preserving egress profile, and seed `20261223` were used for the order-controlled controller runs. The model remains an approximation; a result without verified candidate mappings on both NATs is not a valid stable-mapping PASS.

| Experiment / variable | Result | Confirmed fact | Hypothesis disposition |
|---|---|---|---|
| NAT.6.2 integrated controller, prior checkpoint `9f9111e` | PASS in retained stable-mapping control | Shared-socket ICE can nominate in this fixture at least once; no authenticated Genesis was tested | Establishes a prior working control, not a repeatable baseline. |
| Matched concurrent controller runs without extra PRNL STUN | Both PASS and FAIL | Same nominal setup does not produce a deterministic result | Does not support attributing one later failure to a single treatment. |
| Concurrent controller with one PRNL-like STUN probe before ICE gathering | FAIL; both probes succeeded and matched the socket | Extra probe was present, but a subsequent no-extra-probe run also failed | Extra STUN alone is not established as the cause or repair. |
| Controlled-role-first, controlling side A (about 10 ms lead) | FAIL after 20 s | B had a candidate mapping; A did not; both had observer tuples and no peer-candidate tuple before checks | Start order is correlated with mapping side in this run, but not a sufficient cause. |
| Concurrent control, controlling side A, immediately after A-first treatment | PASS in about 602 ms; both mappings verified | One same-role sequence observed PASS→FAIL→PASS | Suggests an order effect but is not causal because other concurrent controls failed; not a controlled reversible confirmation. |
| Controlled-role-first, controlling side B | FAIL after 20 s | A had a candidate mapping; B did not; the mapping followed the first released side in this run | Reversing role placement did not restore ICE; role assignment alone is not explanatory. |
| Concurrent control, controlling side B | FAIL after 20 s | A mapping present, B absent | Refutes the claim that directed start order alone explains all failures. |
| Full-Core v5 fixed-port tests with both workers held at a readiness barrier | Two A→B timeouts before nomination | No authenticated target, nominated QUIC path, or v4 proof; check workers were released after both reported ready | Natural responder-first timing alone is not sufficient to explain full-Core failure. Full-Core v5 remains a separate unresolved symptom. |
| Forced-order raw-PCAP A-first controller | FAIL after 20 s | A had 16 exact peer checks on LAN/WAN; B had 16 on LAN, none on WAN, and received A's 16 on WAN | Confirms the LAN/WAN packet discrepancy is real, not just a summary-parser artifact. Does not locate the kernel decision. |
| Exact-hook A-first follow-up, same seed/profile/ports and fresh state | FAIL after 20 s; cleanup PASS | B's 16 checks reached forward/pre-SNAT counters but were absent from WAN and had no candidate conntrack mapping; B received the reciprocal inbound checks 200.2 ms earlier | Narrows the disappearance to after measured pre-SNAT and before WAN capture. Reverse-tuple conntrack interaction is plausible but unproven; no reversible minimal change was confirmed. |

### Lifecycle and pre-check comparison

| Boundary | NAT.6.2/minimal controller | Full Core Invite v5 | Evidence status |
|---|---|---|---|
| Host and UDP ownership | Real `Node` Host; ICE uses its existing shared QUIC UDP socket through the dispatcher | Same Host/dispatcher/shared socket | Confirmed by source and `shared_quic_socket=true`; no second ICE raw-socket reader. |
| Candidate gathering | Pion gathers one allowlisted server-reflexive candidate from the local test observer; optional probe variant invokes the same dispatcher once before ICE gather | Core first gathers the signed v4 candidate state, then v5 ICE candidates and retains only candidates bound to the eligible signed QUIC endpoint set | Full Core runs reported one ICE candidate per side; exact raw candidates are deliberately not retained for comparison. |
| Candidate and role checks | One candidate per side; controlling/controlled roles selected explicitly and then resolved by the shared ICE engine | Initiator is controlling and responder controlled; remote candidates pass the v5 endpoint policy before Pion checks | Role and candidate count match the controller; no policy rejection was recorded before the failed ICE checks. |
| Check start order | Concurrent baseline, or a test-only controlled-first release with an observed ~10–11 ms lead | Responder worker starts during Accept before returning Accept; initiator starts after the signed Accept is imported and confirmed | Source confirms the lifecycle difference. The test-only ordering variant reproduced that ordering, but its failure did not reproduce deterministically in the control. Full Core's synchronized-barrier failures show ordering is not a complete explanation. |
| NAT state immediately before first check | Direct conntrack snapshot: each NAT had one observer/STUN UDP tuple and zero peer-candidate tuples. Egress-only source-port rules were installed before release. | The Core-side local STUN observation and mapped-port/socket match were recorded, but the prior full-Core run did not retain the same pre-check conntrack snapshot | No evidence of a pre-existing peer mapping or inbound exception in the controller. Exact Core-vs-controller pre-check conntrack equivalence is **not confirmed**. |
| First ICE network activity | On PASS both sides form candidate mappings and checks nominate. On FAIL the candidate mapping is absent on one side; the absent physical side varies with the run | Failed captures show ICE check traffic but no nominated pair; captured full-Core run does not retain a comparable event-by-event pre-check timeline | The fail boundary is before QUIC/authentication. The available measurements do not establish why one peer's candidate flow is missing. |
| Post-nomination path | Controller stops at ICE nomination | Core forces Direct QUIC to the nominated endpoint and still requires Peer ID authentication, v4 proof, and socket/path match | No Core run reached nomination in the fixed NAT↔NAT target, so the post-ICE transition is not implicated by these failures. |

### Finding

No production root cause is established. The suspected additional STUN probe did not yield a repeatable outcome. A same-role concurrent→controlled-first→concurrent sequence produced PASS→FAIL→PASS, but later concurrent and opposite-role controls failed. The physical side lacking a candidate mapping changes between runs. Therefore start order is a **correlated hypothesis**, not a confirmed cause. The stable mapping fixture has not produced a deterministic controller baseline, despite fixed ports and a verified egress-only rule. The task's required minimal delta with a controlled PASS→FAIL and reverse FAIL→PASS has **not** been established. Do not claim a NAT, Pion, dispatcher, or production lifecycle defect from these results.

The known full-Core difference remains the signed v4/v5 candidate lifecycle and asynchronous worker start around Accept. Existing full-Core barrier failures demonstrate that merely synchronizing the checks does not recover Direct in this fixture. The exact per-flow conntrack snapshot before full-Core's first check is unavailable from those historical runs, so the complete requested pre-check comparison is incomplete. The subsequent forced-order and packet/hook results are recorded below; no full Invite v5 was rerun.

The NAT.7.2 roadmap entry is now **Unified Invite — Protocol Redesign & Compaction**. Its future research scope includes message size, symmetric Genesis lifecycle, candidate freshness, readiness agreement, delay tolerance, and interactions among transports. NAT.6.3 did not begin an Invite redesign.

## Diagnostic strategy reset — exact packet/hook follow-up

This bounded follow-up compared the single A-first controller run with the prior raw-PCAP run using the same seed (`20261223`), fixed local ports (`41101/41102`), stable egress-only mapping profile, fresh NAT state, no Relay, and no production Core changes. It was an ICE-only test with real `Node` Hosts and their shared QUIC sockets, not a full Invite v5 run. The extra observers were test-only exact-tuple counters at the existing forward and pre-SNAT points. They added no accept/drop verdict and did not alter firewall or mapping policy.

| Evidence at side B | Observation | What it establishes |
|---|---|---|
| First peer check ordering | B received the first A candidate check on WAN 200.2 ms before B's first candidate check appeared on its LAN interface | The targeted arrival order is independently present in pcap; seed alone is not being used as a proxy for order. |
| Incoming A checks | 16 exact candidate Binding Requests on B WAN; the matching inbound traffic did not create a candidate-to-peer mapping or reach B LAN | No inbound mapping/forwarding was present for this cold flow. |
| B's own candidate checks | 16 exact requests on B LAN and at the exact forward and pre-SNAT counters; the broad SNAT rule counter also advanced by 16 | Those packets reached the observed forwarding and SNAT-rule points. |
| B WAN egress | Zero B candidate checks in the WAN pcap; WAN TX rose by 12 packets total and the reported WAN TX drop counter remained zero | The candidate flow disappears after the observed pre-SNAT counter and before WAN capture, but aggregate interface counters do not identify its kernel disposition. |
| Conntrack | A had a candidate mapping and source-port match; B had no candidate mapping. B's sanitized summary retained one peer-IP UDP tuple and one STUN-port UDP tuple, with three UDP entries total, one unreplied and zero assured | The expected B peer-flow NAT binding was not present in the snapshot. This does not expose why conntrack/NAT failed to install or use it. |
| ICE outcome and cleanup | No nomination before the existing 20 s bound; the lab cleaned its namespaces | ICE path check failed in this controller run; no QUIC, authentication, Invite proof, or app result is inferred. |

At this A-first timing, the reciprocal public candidate tuples mean B's inbound A→B packet has the reverse tuple of B's intended B→A check. That ordering plus the missing B candidate mapping is **consistent with** an inbound-created conntrack entry affecting the later reverse outbound tuple (including a possible conntrack/NAT tuple collision or reply-direction classification). It is not proof of that mechanism: the run did not collect a kernel conntrack event with original/reply tuple and NAT binding state, an nftables trace identifying the final verdict, or a kernel drop/egress reason for the exact packet. The observer is counter-only and cannot provide that internal decision evidence.

The diagnostic budget for this block is exhausted. Do not run another ICE topology or full Invite v5 merely to add instrumentation. Exact attribution would require a separately approved, bounded kernel-level trace correlating the exact packet through conntrack/NAT tuple registration to output/drop, with before/after state; without that evidence, keep reverse-tuple conntrack interaction as a lab-model hypothesis. The result localizes this test failure to after the measured pre-SNAT point and before WAN egress, but does not establish a PRNL production defect or explain the historical v5 failure.

### Minimal kernel NAT reproducer follow-up

A later separately authorized NAT.6.3 task isolated the same counter/WAN anomaly with ordinary UDP packets and fresh state in the existing two-NAT Linux fixture. With fixed local ports and the exact one-port egress-only SNAT profile, the A–D sequence reproduced a prior-inbound-dependent tuple collision: a side's send passed before inbound state, failed after the peer packet created the reciprocal conntrack tuple, and passed in the no-inbound control. In the A-first case, the existing B entry's reply tuple equaled B's only permitted outbound SNAT tuple. Linux v6.18.60 source documents this tuple-uniqueness condition and duplicate-confirmation handling; the exact runtime confirmation/drop hook was unavailable, so the internal disposition remains inferred. See the [minimal NAT reproducer report](nat-6-3-minimal-kernel-nat-reproducer.md) and [NAT-PROB-009](../NAT_PROBLEM_KNOWLEDGE_BASE.md#nat-prob-009--prior-inbound-tuple-conflicts-with-forced-one-port-outbound-snat).

After localization, the current shared-socket ICE-only fixed-port control passed: both agents nominated and candidate mappings matched. Full-Core fixed-port Invite v4 timed out A→B. Fixed-port v5 timed out in both orientations before nomination; dynamic-listener v5 also timed out in both orientations. These Core attempts verified peer-flow mapping on only one side each, so the complete stable-mapping precondition was inconclusive. They do not establish that the ordinary-UDP tuple collision is the complete cause of the full-Core failures. No production defect was confirmed; NAT.6.3 remains open.

**Validation for this diagnostic block:** The following nine focused tests passed (`Ran 9 tests ... OK`):

```sh
python3 -B -m unittest \
  lab.test_lab.ExperimentModelTests.test_ice_peer_flow_observers_are_exact_and_counter_only \
  lab.test_lab.ExperimentModelTests.test_ice_peer_flow_observer_snapshot_returns_only_counts \
  lab.test_lab.ExperimentModelTests.test_ice_worker_diagnostics_allowlist_status_and_failure_code \
  lab.test_lab.ExperimentModelTests.test_ice_check_start_order_requires_deferred_stable_mapping \
  lab.test_lab.ExperimentModelTests.test_packet_capture_records_only_first_candidate_binding_request_time \
  lab.test_lab.ExperimentModelTests.test_first_binding_order_is_relative_and_strips_raw_timestamps \
  lab.test_lab.ExperimentModelTests.test_packet_capture_correlates_exact_peer_candidate_wan_tuples \
  lab.test_lab.ExperimentModelTests.test_packet_capture_identifies_ice_checks_without_exposing_addresses \
  lab.test_lab.ExperimentModelTests.test_responder_first_ice_controller_requires_deferred_stable_mapping
```

`git diff --check` passed. Graphify was updated once after this block's documentation changes: `python3 -B scripts/graphify_project.py --check`, `python3 -B scripts/graphify_project.py build`, and `python3 -B scripts/graphify_project.py --freshness` all passed; freshness is **CURRENT** for 360 inputs, with 5,585 nodes, 15,147 edges, and 245 communities. The test-only Go worker was built with the `pornaul_lab` tag; its SHA-256 was `976b40a6e3aa12b7ff66560267bcf8ef9a88b8e9093720211ec41d4cb50148e1`. No production Go source changed. No full Go suite, full v5 run, WAN, or platform build was repeated. Four mode-0600 router PCAPs from each of the two diagnostic runs were analyzed offline, then removed from their task-owned mode-0700 directories. Sanitized summaries remain under `/var/tmp/prnl-nat63-minrepro-b3755/`. No lab worker remained after cleanup.

## Follow-up — stable EIM reference correction (2026-12-11)

The stable-mapping gate left open by the historical runs above was later tested from base checkpoint `32cc559feec980a78d25571c6e87c943e4d24d25`. A transparent test-only EIM/APDF reference was independently validated with ordinary UDP before running ICE or Core. The integrated ICE controller nominated with either controlling role. Four cold Invite v5 Core runs passed on fixed and dynamic listeners in both directions, including nomination-to-QUIC path match, authenticated Direct QUIC, Invite proof, Control, bidirectional Ping/Chat, and cleanup. See [`nat-6-3-stable-eim-reference.md`](nat-6-3-stable-eim-reference.md) for the complete matrix, binary/source identity, commands, lab-only corrections, and limitations.

The earlier timeouts remain valid historical outcomes for their approximate kernel-NAPT or forced one-port SNAT setups. They do not contradict the corrected reference result. NAT-PROB-009 remains unchanged and limited to the deliberately forced one-port source-preserving SNAT collision; neither result classifies real NAT hardware. No production Go source or policy changed in this follow-up. WAN, physical Windows runtime, endpoint-dependent/changing mappings, and broader filtering behavior remain unvalidated; NAT.6.4 was not started.
