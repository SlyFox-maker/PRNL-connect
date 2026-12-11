# NAT.6.2 — ICE Connectivity Engine

## Outcome

**Implemented / partially validated on `feature/nat-6-2-ice-connectivity-engine`.** Pinned Pion ICE v4.0.10 now runs through the NAT.6.1 shared-socket dispatcher. A narrow test-only lab controller exchanged ICE credentials and candidates between two real PRNL `Node` Hosts without production Invite signaling. Public↔NAT passed in both placements; NAT↔NAT passed with the tested source-port-preserving mapping and failed when the candidate-to-peer mapping changed. The results qualitatively agree with the standalone Pion observations from NAT.6.0. This does not validate authenticated QUIC Genesis; that belongs to NAT.6.3.

## Implementation and boundaries

- `internal/iceconnectivity` adapts the already-pinned `github.com/pion/ice/v4 v4.0.10`. No dependency version changed. Pion provides gathering, STUN integrity/short-term credential checks, checklist execution, role handling, peer-reflexive candidates, triggered-check behavior, and nomination.
- Each session opens one bounded, generation-bound `stunservice.ICESession` on an existing libp2p QUIC UDP socket. The NAT.6.1 dispatcher remains the only reader of the shared non-QUIC receive queue. QUIC itself remains demultiplexed by quic-go/libp2p; Pion reads only its private logical dispatcher queue.
- Session creation requires an explicit role and the caller's current candidate-validation callback. The adapter bounds candidates, STUN servers, gathering/check durations, binding requests, concurrent dispatcher sessions, and queue capacity. Context cancellation, endpoint closure, dispatcher shutdown, and network-generation change release Pion state and the logical endpoint.
- Candidate strings and ICE passwords are ephemeral signaling data. This stage does not add production signaling, Invite fields, CLI/IPC, or a second Core/Recovery worker. ICE nomination is only path evidence. It is not Peer ID authentication, session proof, Direct classification, or application-data success.
- The test-only `TestLabICEPeer` starts a normal in-process `Node`, verifies the selected dispatcher socket matches its requested QUIC listener, and exchanges short-lived ICE parameters via mode-restricted files in a private task directory. The controller exists only in the Go test binary and is started by `lab.cli ice-engine-run` inside the existing rootless isolated namespaces. It filters candidates to the synthetic peer address and enables neither Relay nor TURN.

## ICE engine experiments

The runs used fresh isolated namespace/NAT state, seed `20261223` for the Public↔NAT and stable NAT↔NAT cases, and seed `20261221` for the deliberate mismatch. The controller exercised both ICE controlling-role assignments for the Public↔NAT placements. “PASS” below means both ICE agents reported a nominated path; it does not mean a PRNL authenticated connection.

| Topology/profile | Integrated engine result | Evidence and limits |
|---|---|---|
| Public↔NAT, A controlling | **PASS** | Both agents nominated a pair. Candidate summaries included peer-reflexive discovery on one endpoint. The selected peer candidate passed the isolated-address allowlist. One WAN-interface capture was empty; packet-capture evidence for that interface is **INCONCLUSIVE**, while the ICE result and available conntrack evidence remain valid. |
| Public↔NAT, NAT side controlling | **PASS** | Both agents nominated a pair; the NAT endpoint selected its server-reflexive candidate. No Invite or application protocol was involved. |
| NAT↔Public, A controlling | **PASS** | Both agents nominated a pair; peer-reflexive candidate selection was observed at one endpoint. The isolated route and candidate allowlist were checked. |
| NAT↔Public, public side controlling | **PASS** | Both agents nominated a pair. The run used the same shared-socket engine; packet evidence for one WAN-side interface was incomplete as noted above. |
| NAT↔NAT, `stable-port-preserving` | **PASS** | Both peers nominated host↔server-reflexive pairs. On each NAT, conntrack found one peer-candidate flow; the advertised candidate port matched the peer-destination translated port and no alternate external source port was observed. Fixture fidelity is still **APPROXIMATED**; this is not a general endpoint-independent NAT certification. |
| NAT↔NAT, default kernel stateful NAPT | **FAIL** | Neither endpoint nominated a pair. Captures showed ICE checks on the virtual NAT path; the NAT's approximate mapping behavior changed the peer-destination mapping. This default fixture does not define an exact RFC mapping/filtering class. |
| NAT↔NAT, `destination-port-mismatch` | **FAIL (expected for this fixture)** | No nominated pair. Both router rules were hit; conntrack found one peer-candidate mapping on each side and both differed from the advertised candidate port. Checks ran to the bounded deadline, with no authenticated endpoint path. Cleanup passed. |

All lab runs reported the same shared QUIC UDP socket / dispatcher path and completed task-owned cleanup. The Public↔NAT empty capture was not counted as a packet-level PASS. The lab's nftables/conntrack router remains approximate; it does not establish physical-router, ISP, CGNAT, or exact filtering behavior. Public↔Public was not rerun in this user-directed follow-up. Strict independent filtering, controlled Core packet loss/latency comparisons, and changing-mapping behavior were **NOT RUN** in the integration matrix. The current backend has no independently verified strict-filtering Core fixture; these cases remain open rather than being replaced by another model.

## Standalone Pion comparison

NAT.6.0's standalone Pion v4.0.10 tests used Pion-owned UDP sockets and reported two fully evidenced passes plus one failure on the approximate Level 2 NAT↔NAT topology. The integrated engine used PRNL `Node` Hosts and the NAT.6.1 shared-socket dispatcher. Comparable outcomes were:

| Mapping condition / seed | Integrated PRNL shared-socket ICE | NAT.6.0 standalone Pion | Comparison |
|---|---|---|---|
| Stable candidate/peer mapping, `20261223` | **PASS**, candidate ports matched both peer conntrack mappings | **PASS**, observer and peer-flow ports matched | Qualitative agreement. Not a timing-identical paired replay. |
| Peer-destination mapping differs from candidate, `20261221` | **FAIL**, explicit mismatch verified on both NATs | **FAIL**, A's peer flow used a different port and remained undelivered | Qualitative agreement. The fixture does not isolate ICE algorithm from mapping and timing. |
| Public↔NAT placements | **PASS** in both placements and both controlling-role assignments | No retained same-topology standalone matrix for a direct comparison | No comparison claim. |

The shared-socket runs demonstrate that this Pion engine can receive and send ICE checks through the existing dispatcher without opening a competing raw reader, and that the observed result tracks the tested mapping conditions. They do not demonstrate that ICE overcomes a changing mapping. No success-rate estimate is inferred from these bounded runs.

## Tests and builds

Commands run sequentially from the feature worktree, with `GOMAXPROCS=1` and bounded `GOMEMLIMIT` for Go work:

```sh
GOMAXPROCS=1 GOMEMLIMIT=512MiB go test -p 1 ./internal/stunservice ./internal/iceconnectivity ./internal/node -run '^(TestLabICEPeer|TestExternalSTUNUsesSharedQUICSocketAndKeepsObservationUnverified|TestExternalSTUNStopsAfterFreshInternalCandidateAppears|TestNodeSharesQUICSocketForSTUNAndChangesPolicy|TestSharedSocketICE.*|TestICE.*|TestNodeSharesQUICSocketForSTUNAndChangesPolicy)$' -count=1
GOMAXPROCS=1 GOMEMLIMIT=512MiB go test -race -p 1 ./internal/stunservice ./internal/iceconnectivity -count=1
GOMAXPROCS=1 GOMEMLIMIT=512MiB go test -race -p 1 ./internal/node -run '^TestICEChecksShareLibp2pQUICSocketWhileQUICAndPRNLSTUNContinue$' -count=1
python3 -B -m unittest lab.test_lab
GOMAXPROCS=1 GOMEMLIMIT=512MiB go test -p 1 ./... -count=1
GOMAXPROCS=1 GOMEMLIMIT=512MiB go vet -p 1 ./...
GOMAXPROCS=1 GOMEMLIMIT=512MiB go build -p 1 -o /var/tmp/prnl-nat62-iceengine/pornaul-linux ./cmd/pornaul
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOMAXPROCS=1 GOMEMLIMIT=512MiB go build -p 1 -o /var/tmp/prnl-nat62-iceengine/pornaul-windows-amd64.exe ./cmd/pornaul
```

The focused Go regressions passed. `lab.test_lab` passed 60 tests. The full suite passed, including `internal/node` in 311.764 s; `go vet` and both builds completed without diagnostics. The Linux build was native; the Windows result is an amd64 cross-build only, with physical Windows runtime **NOT RUN**.

On the first full-suite run, three existing STUN readiness tests failed because the node observed an unstable initial network generation. The identical failures reproduced on an unmodified, clean worktree at base `fecd093fe339339fb7fa05f28d1a3bf279d708ef`, so they were test setup failures rather than an ICE production regression. Their shared test startup now waits for `waitForInitialNetworkBaseline`; the three tests passed at `-count=3`, and the subsequent full suite passed. No production NAT behavior or security policy was altered for that correction. `docs/REGRESSION_KNOWLEDGE_BASE.md` was not changed because no confirmed production defect was found.

The lab unit tests were run as `python3 -B -m unittest lab.test_lab` (60 passed). The standalone packet emulator calibration suite was not rerun; strict mapping/filtering packet-vector results remain those from the existing lab baseline and are not being presented as Core integration coverage.

## Remaining limits and next stage

- No Invite/Accept credentials exchange or production signaling was implemented. NAT.6.3 owns integration with authenticated QUIC Genesis and Invite proof.
- ICE connectivity does not guarantee that quic-go can establish an authenticated QUIC session on the nominated tuple. NAT.6.3 must prove that with existing Peer ID authentication and PRNL proof, retain Direct/Relay fallback, and keep budgets and cancellation.
- Strict independent filtering, controlled latency/loss Core behavior, exact NAT conformance, changing mappings, physical Windows runtime, WAN, and a broad shared Node integration matrix remain unverified.
- No WAN, external probe, merge, push, release, or NAT.6.3 work was performed.
