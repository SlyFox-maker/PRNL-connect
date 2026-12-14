# NAT.7.2 — Unified Compact Invite & Connection Readiness

**Status:** IMPLEMENTED / PARTIALLY VALIDATED WITH KNOWN LIMITATIONS on the local feature branch. On the current 90-minute source, default v7 established Direct QUIC in one orientation and a delayed expired-snapshot exchange established Direct QUIC in the reverse orientation, with asymmetric Invite session-state evidence. Explicit v6.1 controls connected in both orientations. These Arch↔Ubuntu NAT-to-public controls are not private-to-private proof and do not justify a full connectivity-pass claim.

## Scope and disposition

NAT.7.2 adds versioned Invite v7 as the default for ordinary `invite` and `invite create`. Existing Invite v1–v6 formats and explicit protocol-specific commands remain available. Users continue with `connect <URL>` for Invite, Accept, candidate revision, readiness, and acknowledgement values; the same consent and full Peer ID confirmation rules apply in TUI and Automation CLI/IPC. There is no separate technical coordination command, manual transport choice, or endpoint entry.

The implementation is additive to the existing Core. It reconstructs and verifies the signed v4 identity/consent core, carries the existing ICE/profile/predictor data in canonical bounded CBOR, and begins the existing Genesis/Recovery planner only after the signed readiness exchange. Candidate revisions are bounded, monotonically sequenced, bound to the exact Invite and Accept digests, both participants, recipient challenge, session, generation, and signatures. Reordered, replayed, cross-session, wrong-recipient, or changed-transcript values are rejected. Initial offline Invite/Accept endpoint snapshots are not treated as fresh after import.

The current v7 parent Invite lifetime is 90 minutes, separate from the maximum 120-second active connectivity window and each connectivity item's shorter freshness. The signed connectivity snapshot itself remains capped at 30 minutes, and ordinary candidate, ICE, WebRTC, and prediction evidence retains its own stricter TTL. Readiness started just before parent expiry receives the full active window. Local monotonic deadlines control elapsed session and candidate lifetime after local validation; clock jumps after conversion do not renew them. The earlier WAN runs below used source `8f512e9`, whose parent lifetime was 30 minutes; they are historical evidence and are not validation of the 90-minute extension.

## Freshness and clock handling

A code-path audit found that received signed candidate TTLs were previously started anew at receipt. That could revive an already expired out-of-band snapshot. The v7 receiver now calculates each signed profile, candidate, ICE, WebRTC, and predictor item's remaining lifetime from its signed issue time and TTL using a conservative absolute clock difference, then installs only that remaining duration against the local monotonic clock. Expired items are omitted. A signed participant issue time is not trusted UTC and does not certify absolute remote age; the conservative check prevents receipt from granting a fresh full TTL. The local listener's refreshed deadline still comes only from the local collector's monotonic expiry.

The signed parent lifetime retains the project's existing bounded wall-clock tolerance and is converted to a local monotonic deadline. Exact calendar synchronization is not claimed. A large clock offset can consume the remaining short candidate lifetime and cause that hint to be skipped. Short-lived revision/readiness snapshots must arrive while their signed remaining freshness is positive; the parent Invite can remain valid after those individual hints expire. In that case the stale hint is not used, and connectivity depends on another fresh revision or an existing eligible fallback. No candidate freshness is artificially extended.

Freshness correction regressions: `TestInteractiveV7SnapshotFreshnessDoesNotRestartAtReceipt` and `TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness`. Local WRTC/profile deadlines remain covered by `TestInteractiveV7CandidateAndProfileFreshnessUseLocalMonotonicTime`.

## Matched v6.1 → v7 size measurements

The same deterministic identities, semantic candidate/profile contents, and session roles are signed in both formats. “Payload bytes” are decoded serialized envelope bytes before URI base64url encoding; “URI chars” are the complete final user-exchanged URI. Reduction is `(v6.1 - v7) / v6.1`. Cases cover the explicit maxima independently where applicable; they do not claim every maximum can be combined into one envelope.

| Matched fixture | Invite payload bytes | Invite URI chars | Accept payload bytes | Accept URI chars |
|---|---:|---:|---:|---:|
| Minimal, no candidates or ICE | 2937 → 414 (**85.9%**) | 3948 → 584 (**85.2%**) | 4102 → 665 (**83.8%**) | 5502 → 919 (**83.3%**) |
| IPv4/IPv6, TCP/QUIC candidates | 5307 → 893 (**83.2%**) | 7108 → 1223 (**82.8%**) | 6470 → 1144 (**82.3%**) | 8659 → 1558 (**82.0%**) |
| ICE and four predictive models | 6771 → 1493 (**78.0%**) | 9060 → 2023 (**77.7%**) | 7935 → 1744 (**78.0%**) | 10612 → 2358 (**77.8%**) |
| Four WebRTC endpoints | 5468 → 1244 (**77.2%**) | 7323 → 1691 (**76.9%**) | 6630 → 1495 (**77.5%**) | 8872 → 2026 (**77.2%**) |
| Three coordinators × twelve WSS candidates | 27271 → 5676 (**79.2%**) | 36394 → 7600 (**79.1%**) | 5487 → 959 (**82.5%**) | 7348 → 1311 (**82.2%**) |
| Maximum 16 peer candidates and ICE candidates, four predictors and four WebRTC endpoints | 15085 → 3823 (**74.7%**) | 20146 → 5130 (**74.5%**) | 16249 → 4074 (**74.9%**) | 21698 → 5464 (**74.8%**) |

Measured by `TestInteractiveV7MatchedV61SizeMatrix`. This is a deterministic protocol-size test, not a user-typing study or a connectivity result. Compact coordinator encoding preserves the signed WSS underlay (`TestInteractiveV7CompactCoordinatorPreservesSignedWSSUnderlay`).

## Historical delayed signed refresh validation on the 30-minute source

`TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline` uses two fresh real libp2p Core hosts and a controlled manual clock, avoiding wall-clock waiting while preserving the production Invite/session checks. For each delay, the original Invite's short-lived initial profile is expired and omitted; the recipient returns a fresh signed Accept, the initiator sends a signed candidate revision, the responder sends readiness, and both sides acknowledge before the existing Genesis worker starts.

| Simulated Invite-to-Accept delay | Parent session | Candidate refresh/readiness | Result after readiness |
|---|---|---|---|
| 30 seconds | Valid | Signed refresh and symmetric readiness accepted | Authenticated Direct TCP, Invite proof, Control, bidirectional Ping and Chat |
| 2 minutes | Valid | Signed refresh and symmetric readiness accepted | Authenticated Direct TCP, Invite proof, Control, bidirectional Ping and Chat |
| 5 minutes | Valid | Signed refresh and symmetric readiness accepted | Authenticated Direct TCP, Invite proof, Control, bidirectional Ping and Chat |
| 15 minutes | Valid | Signed refresh and symmetric readiness accepted | Authenticated Direct TCP, Invite proof, Control, bidirectional Ping and Chat |
| 29 minutes 59 seconds | Valid; original hints expired | Fresh local snapshots used; expired Invite snapshot not installed | Authenticated Direct TCP, Invite proof, Control, bidirectional Ping and Chat |

All five are controlled-clock Core integration tests on loopback TCP-only listeners with STUN, Relay and hole punching disabled. They establish delayed authenticated lifecycle behavior and evidence refresh, not NAT traversal or WAN reachability. The responder's old snapshot is not made fresh by receipt; current signed revision/readiness carries new local evidence.

## Validation

- Matched size test `GOMAXPROCS=2 go test -p 1 ./internal/invite -run '^TestInteractiveV7MatchedV61SizeMatrix$' -count=1 -v -timeout=120s`: **PASS**, six fixtures; full raw sizes and reductions are above.
- Targeted Invite/Node/TUI/Automation IPC regressions: **PASS** on the feature source. This covered ordinary v7 creation, the single `connect <URL>` lifecycle, consent and identity confirmation, session proof, application checks, legacy command/help compatibility, and token redaction.
- Final delayed integration check `GOMAXPROCS=1 go test -p 1 ./internal/node -run '^TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline$' -count=1 -v -timeout=240s`: **PASS**, 30 s / 2 min / 5 min / 15 min / 29:59. Each row used fresh task test nodes, signed refresh/readiness, authenticated Direct TCP, Invite proof, Control for the expected peer, and bidirectional Ping/Chat.
- Targeted shared-lifecycle Race `GOMAXPROCS=1 go test -race -p 1 ./internal/node -run '^(TestInteractiveV7.*|TestInteractiveInviteV7.*)$' -count=1 -timeout=360s`: **PASS** on the final delayed-lifecycle assertions, including direct-path, Control and bidirectional application checks.
- Full Go suite `GOMAXPROCS=1 go test -p 1 ./... -count=1`: **PASS** on the original v7 production tree; this historical run preceded the timestamp correction below.
- `GOMAXPROCS=1 go vet -p 1 ./...`: **PASS** on the original v7 production tree; this historical run preceded the timestamp correction below.
- Historical standard Linux build before the timestamp correction, `GOMAXPROCS=1 go build -p 1 -o /var/tmp/pornaul-nat72-linux-amd64 ./cmd/pornaul`: **PASS**, revision `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`, `vcs.modified=true`, SHA-256 `2317721c079bb70b857d7a9a0de48cedb327f0481d93414aa44182cda18f80a7`.
- Historical Windows amd64 cross-build before the timestamp correction, `GOMAXPROCS=1 CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -o /var/tmp/pornaul-nat72-windows-amd64.exe ./cmd/pornaul`: **PASS**, revision `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`, `vcs.modified=true`, SHA-256 `bfac9a09a187af2de0ab161a3c57c47ac0fbeae6a595fe2cbbf5bc9de2dcd2c4`. This is not physical Windows runtime evidence.
- `python3 -B scripts/test_research_harness.py`: **PASS**, 70 tests, 1 existing skip. No lab code or lab fixtures changed; no NAT packet matrix or WAN experiment was rerun.
- Final documentation closure: `git diff --check`, JSON parsing, unique evidence IDs, record count, and current-source linkage: **PASS** for the 69-record ledger. Graphify check/build/freshness is run once against this final documentation set; its result is reported in the closeout.

## Historical corrective source and WAN validation — 8f512e9

The originally authorized WAN source was `9c67bf5740b6e9dd44e2eeefc0ad38a0ec6cb7b2`. A delayed responder confirmation exposed a confirmed v7 Accept-generation defect: the signed snapshot issue time was captured before current candidate/profile collection, so the embedded WebRTC profile had a later issue time and Accept signing failed with `v6.1 WebRTC candidate freshness or generation is invalid`.

The minimal correction is checkpoint `8f512e9af84d3869c71ba39c450e94766f8ec8ce` (`fix(invite): align v7 snapshot issue timestamps`). v7 Invite, Accept, candidate revision and readiness use the exact issue time of their collected signed profile. This does not increase any TTL or restart freshness. Regression coverage is `TestInteractiveV7AcceptSigningUsesWebRTCSnapshotIssueTime` and `TestInteractiveV7SnapshotIssueTimeUsesCollectedProfileTimestamp`.

Both WAN Cores used clean standard builds of exactly `8f512e9af84d3869c71ba39c450e94766f8ec8ce`, with `vcs.modified=false`:

| Build | Go version | SHA-256 |
|---|---|---|
| Local Arch Linux amd64 | go1.27.3-X:nodwarf5 | `116e569ccf3a26f58b913b7af3f30ae69382aab512292daa366eeb0b25348b49` |
| Ubuntu Pornaul amd64 | go1.27.4 | `0529c7c9a10a8c15990e8b6ac1bfb44d98185ff304e198635f50853add7e3215` |
| Windows amd64 cross-build | go1.27.3-X:nodwarf5 | `32bc4a0fffa49f233f31a10047c0629f44b57c82905df6e0c074e9e6ccf99143` |

All three binaries report embedded `vcs.revision=8f512e9af84d3869c71ba39c450e94766f8ec8ce`. The Windows artifact is a cross-build, not physical runtime evidence. The base source's full suite/vet results above were rerun on the corrected source: `GOMAXPROCS=1 go test -p 1 ./... -count=1` **PASS** (including `internal/node` in 333.126 s), and `GOMAXPROCS=1 go vet -p 1 ./...` **PASS**. The targeted Race command and Linux/Windows builds listed below also passed on this exact corrective source.

### Historical WAN results on 8f512e9

Each run used fresh, short task-owned profiles, the ordinary bare `invite` command (which produced protocol v7), and the normal `connect <URL>` lifecycle. Port mapping remained at its standard Auto setting; Relay remained Auto; External STUN remained Auto with Russian providers denied. No transport was manually selected. Identity confirmation was performed only after checking the signed peer identity against the other task-owned running Core.

| Orientation | v7 exchange and Core readiness | Connectivity result | Authentication/path/application checks | Recovery |
|---|---|---|---|---|
| Arch Mexico → Ubuntu Pornaul | Invite, Accept, candidate revision 1, readiness and acknowledgement were accepted. Both IPC endpoints were ready; both checks workers started. | **TIMEOUT** at the 120-second active window; 0 connected target peers. | No authenticated target connection or session proof. No direct-dial event was recorded; ICE was unavailable at start and later expired; no Relay path was selected. Peer Control, Ping and Chat were **SKIPPED**. | **NOT RUN** because there was no successful connection to disconnect. |
| Ubuntu Pornaul → Arch Mexico | Invite, Accept, candidate revision 1, readiness and acknowledgement were accepted. Both IPC endpoints were ready; both checks workers started. | **TIMEOUT** at the 120-second active window; 0 connected target peers. | No authenticated target connection or session proof. No direct-dial event was recorded; ICE was unavailable at start and later expired; no Relay path was selected. Peer Control, Ping and Chat were **SKIPPED**. | **NOT RUN** because there was no successful connection to disconnect. |

These are connectivity timeouts, not `daemon_unavailable`: each Core remained alive and IPC-ready through its wait, then stopped through its own Automation CLI with process exit status 0. Logs had no panic/fatal matches. The configured Relay policy waited for confirmed public reachability, so this pair had no selected Relay route. No `interactive-v4-connectivity-attempt` event or per-flow packet evidence was recorded; **no NAT, firewall, ISP, or transport root cause is assigned**. The results do not establish that NAT traversal failed after a packet-level dial.

### OOB sizes and user steps

Sizes below are exact ASCII URI characters, excluding the one trailing file newline. Each cold session used five signed URI transfers:

1. Invite → responder
2. Accept → inviter
3. Candidate revision → responder
4. Readiness → inviter
5. Acknowledgement → responder

| Orientation | Invite | Accept | Revision | Readiness | Acknowledgement | Required OOB transfers |
|---|---:|---:|---:|---:|---:|---:|
| Arch → Ubuntu | 1704 | 1626 | 1932 | 1431 | 557 | 5 |
| Ubuntu → Arch | 1291 | 2175 | 1383 | 1981 | 557 | 5 |

The protocol requires five out-of-band URI transfers in this cold-join flow. The WAN operator moved the signed values through task-owned files over the authorized SSH path; the application itself sent none over an authenticated channel. In ordinary user flow these are five manual copy/paste exchanges. TUI/CLI automatically recognized each message through the same `connect <URL>` entry. Each side still performed the existing explicit identity review when first receiving the other participant's Invite/Accept. Source inspection found no v7 readiness/revision sender over Control or another pre-existing authenticated stream; a cold join has no such channel before Genesis. Therefore current v7 does not remove these five manual OOB transfers.

The delayed WAN runs on source `8f512e9` demonstrate that the then-30-minute parent Invite remained acceptable after its initial short-lived snapshot had expired, but do **not** demonstrate a usable refreshed snapshot after arbitrarily slow manual exchanges. In the first orientation, the Invite was more than 15 seconds old before Accept creation, and the later revision was over 83 seconds old by checks start. In the reverse orientation, the newly written revision file preceded readiness processing by about 17 seconds and readiness preceded acknowledgement processing by about 20 seconds. v7 candidate/profile/ICE item TTLs are capped at 15 seconds; expired data was not revived. Both sessions entered the bounded worker with ICE unavailable/expired and no direct-dial event, then timed out. This is a measured OOB freshness limitation, not evidence that the remote network rejected a dial. Manual exchange time was not bounded by the then-current 30-minute parent lifetime. These two TIMEOUT outcomes remain historical and are not replaced by the later 90-minute-source cohort.

### Clock resilience boundary

No computer or server clock was changed. Existing controlled-clock regression coverage confirms:

- In the earlier tested source `8f512e9`, parent Invite lifetime was 30 minutes; a receiver clock 5 minutes ahead conservatively left 25 minutes, and a clock 5 minutes behind the signed issue time was rejected as beyond the accepted future-time tolerance. The current 90-minute parent uses the same bounded clock policy; this is not universal resilience to arbitrary clock skew.
- Signed candidate/profile/ICE/WebRTC/predictor freshness is computed from the signed issue point and remaining TTL. With a 15-second item, a 5-second receive offset leaves 10 seconds and a 16-second offset leaves none. Expired items are omitted rather than refreshed at receipt.
- Once converted, local monotonic deadlines are unaffected by a simulated three-hour wall-clock jump and still expire at their original duration.
- The 120-second active connection window is distinct from both the parent acceptance window (90 minutes in the current v7 source; 30 minutes in historical WAN artifacts) and every short-lived item. Passing the clock tests does not establish connectivity when short-lived signed updates expire during OOB transfer.

## Current 90-minute parent lifetime correction — source 1424b4d

The current corrective source sets the signed standard Invite v7 parent lifetime to 90 minutes while keeping `InteractiveV7MaxSnapshotTTL` at 30 minutes and `InteractiveV7ConnectWindow` at 120 seconds. Candidate, ICE, WebRTC and predictor freshness remain individually bounded; no import, receipt, or parent extension restarts those clocks. At 30, 60, and 89:59, the controlled-clock Core test accepts the still-valid parent Invite, drops expired original evidence, creates a fresh signed Accept, and completes a fresh revision/readiness exchange before authenticated Direct TCP, Invite proof, Control, bidirectional Ping and Chat. At exactly 90 minutes and one second later, the Core rejects the Invite with `ErrSessionExpired` and creates no session or Accept.

The TUI consent review derives the displayed expiry from the signed v7 parent fields. Automation CLI/IPC's returned session expiry and remaining-seconds value come from the same Core monotonic deadline; the regression confirms the default `invite` command produces a signed 90-minute v7 Invite. Legacy Invite lifetimes are unchanged; existing v6.1 30-minute tests remain the compatibility control. Expired candidate snapshots do not by themselves invalidate a parent session: the user proceeds through the same `connect <URL>` review and signed refresh lifecycle. Fast Path remains available only when a fresh authenticated contact route and eligible signed evidence exist; otherwise the existing Interactive fallback applies.

Targeted validation on the current uncommitted delta:

- `GOMAXPROCS=1 go test -p 1 ./internal/invite -run '^TestInteractiveV7Parent' -count=1 -timeout=120s`: **PASS**.
- `GOMAXPROCS=1 go test -p 1 ./internal/node -run '^(TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline|TestInteractiveV7AcceptRejectsInviteAfterParentLifetime)$' -count=1 -timeout=360s`: **PASS**; 30m, 60m, 89:59 accepted with fresh signed lifecycle; 90m and 90m+1s rejected.
- `GOMAXPROCS=1 go test -p 1 ./internal/tui -run '^TestInteractiveInviteV7IsDefaultAndUsesOneConnectLifecycle$' -count=1 -timeout=120s`: **PASS**, including expiry shown from the signed parent.
- `GOMAXPROCS=1 go test -p 1 ./cmd/pornaul -run '^TestInteractiveInviteV7AutomationCLIAndIPCUsesDefaultInviteAndSingleConnectLifecycle$' -count=1 -timeout=180s`: **PASS**, including CLI/IPC signed TTL and Core session expiry.
- Legacy Invite v6 and v6.1 lifetime checks: **PASS**, including `GOMAXPROCS=1 go test -p 1 ./internal/node -run '^TestInteractiveV61(ParentLifetimeAndActiveConnectWindow|AcceptAtRequestedDelaysUsesParentExpiryAndFreshness)$' -count=1 -timeout=360s`; their 30-minute parent remains unchanged.
- Full `GOMAXPROCS=1 GOMEMLIMIT=1500MiB go test -p 1 ./... -count=1`: **PASS**, all packages, `internal/node` 332.681s. The test-only fixture was subsequently simplified to avoid replacing a live Core Host during worker startup; that exact test then passed under the targeted Race run.
- `GOMAXPROCS=1 go vet -p 1 ./...`: **PASS**.
- `GOMAXPROCS=1 GOMEMLIMIT=1500MiB go test -race -p 1 ./internal/node -run '^(TestInteractiveV7.*|TestInteractiveInviteV7.*)$' -count=1 -timeout=360s`: **PASS** after removing the test-only Host replacement race.
- Standard Linux amd64 build and Windows amd64 cross-build from exact clean checkpoint `1424b4d2d4eeaa1a4f3011e65b775335ffce2840`: **PASS**, Go `go1.27.3-X:nodwarf5`, `vcs.modified=false`. SHA-256: Linux `72535f92ad75a02ef27835af6aa2fdaec1cd1760d5f4989de0778c40ae1e35b9`; Windows `f0c5ba60f7835254abede1238a07c082621231ded07f993ca8ab94daf932de98`. The Windows artifact is a cross-build, not physical runtime evidence.
- WAN on the exact clean source `1424b4d2d4eeaa1a4f3011e65b775335ffce2840` is summarized below. No production code changed after those checks.

### Current-source WAN validation and user flow — 1424b4d

The local Linux and native Ubuntu binaries were clean standard builds of exact checkpoint `1424b4d2d4eeaa1a4f3011e65b775335ffce2840`, both reporting `vcs.modified=false`. Local Arch Linux SHA-256: `72535f92ad75a02ef27835af6aa2fdaec1cd1760d5f4989de0778c40ae1e35b9`; remote Ubuntu SHA-256: `f37395bbab977aff03a26a90a2ea9364247912c0d8f5bf6813ed6bc89cc582ac`. Runs used fresh task-owned profiles, ordinary CLI/IPC, standard listeners, automatic port mapping, Relay Auto, internal and external STUN Auto with Russian providers denied. The endpoint pair was Arch Mexico and the Ubuntu Pornaul research endpoint; this is a NAT-to-public control, not private-to-private evidence.

| Run | Invite lifecycle and candidate freshness | Path, identity and applications | Session proof / Recovery / cleanup |
|---|---|---|---|
| Default v7, Arch → Ubuntu (`n72c90`) | Bare `invite` created v7. One out-of-band Invite transfer; the responder's signed Accept returned automatically over the authenticated Fast Path after explicit identity review. | Expected task peer authenticated over Direct QUIC/IPv4. Control state, bidirectional Ping and Chat passed. | Initiator reported the session authenticated; responder reported proof response sent with peer receipt unknown. Controlled disconnect recovered the same Direct QUIC path and post-recovery Ping passed. Both Cores stopped through CLI; this run had no wrapper exit-status record, but PIDs exited and no panic/fatal log was found. A later remote full-status request exceeded the local API response-size bound; smaller IPC requests remained usable. |
| Explicit v6.1, Arch → Ubuntu (`n72c91`) | Fresh profiles; Invite and Accept were transferred out of band. | Expected peer, Direct QUIC/IPv4, Control state, bidirectional Ping and Chat passed. | Initiator reported authenticated session; responder reported proof response sent with peer receipt unknown. Wrapper exit status 0 on both Cores. |
| Explicit v6.1, Ubuntu → Arch (`n72c92`) | Independent fresh profiles and reverse Invite orientation. | Expected peer, Direct QUIC/IPv4, Control state, bidirectional Ping and Chat passed. | Initiator authentication was recorded; responder UI remained in a waiting state at the final sample. Wrapper exit status 0 on both Cores. |
| Delayed default v7, Ubuntu → Arch (`n72c93`) | Waited until the original signed candidate snapshot was actually stale (about 10 minutes after issue); the 90-minute parent still had about 80 minutes remaining. The signed Accept and a fresh signed candidate revision were accepted through the same `connect <URL>` lifecycle. Three OOB values were transferred: Invite, Accept and revision; no extra readiness/ack URI was exported. | Both Cores showed the exact target as authenticated Direct QUIC/IPv4. Control was ready; bidirectional Ping and Chat passed. | Ubuntu initiator reported `session authenticated`; the Arch responder remained `waiting for v4 initiator` and its bounded worker ended at the deadline. No proof-rejected event was recorded. This is asymmetric session-state evidence: initiator-side proof completion is observed, but responder-side state did not converge, so full two-sided proof completion remains inconclusive. Recovery was not repeated for this delayed run. Both wrapper exit statuses were 0, both PIDs exited, and neither log had panic/fatal output. |

For delayed run `n72c93`, exact URI lengths excluding trailing newline were Invite 1370, Accept 2255, and candidate revision 1456 characters. The operator transferred three signed values; users still perform the existing explicit identity reviews. The revision was imported through `connect <URL>`; no separate technical command was required. The default Fast Path run (`n72c90`) reduced the cold exchange to one manual Invite transfer when the signed contact route was usable. These checks demonstrate that a 90-minute parent may outlive an expired initial candidate snapshot and permit a fresh signed exchange; they do not extend the original observations. The per-item freshness limit remains 15 seconds, so delayed revisions still need to arrive while fresh or be replaced through a valid later lifecycle.

No ICE nomination was recorded in these WAN runs; the observed target path was QUIC. Neither side was a private NAT peer, and no WAN result proves private-to-private traversal. The asymmetric session UI state in `n72c93` has no established root cause and is not classified as a production defect without further evidence. The historical `8f512e9` two-orientation TIMEOUT results remain in the ledger as a separate source cohort.

### Historical corrective-source validation — 8f512e9

- `GOMAXPROCS=1 go test -p 1 ./internal/invite -run '^(TestInteractiveV7AcceptSigningUsesWebRTCSnapshotIssueTime|TestInteractiveV7CompactInviteAcceptRoundTripAndTranscriptBinding)$' -count=1 -timeout=120s`: **PASS**.
- `GOMAXPROCS=1 go test -p 1 ./internal/node -run '^(TestInteractiveV7SnapshotIssueTimeUsesCollectedProfileTimestamp|TestInteractiveV7CandidateAndProfileFreshnessUseLocalMonotonicTime|TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness|TestInteractiveV7ReadinessBeforeParentExpiryGetsFullActiveWindow|TestInteractiveV7ReadinessUsesSharedAuthenticatedTCPGenesis|TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline)$' -count=1 -timeout=360s`: **PASS**, including the five controlled delays.
- `GOMAXPROCS=1 go test -race -p 1 ./internal/node -run '^(TestInteractiveV7.*|TestInteractiveInviteV7.*)$' -count=1 -timeout=360s`: **PASS** on corrective source.
- Linux amd64 build and Windows amd64 cross-build: **PASS**, embedded revision and hashes listed above.
- `GOMAXPROCS=1 go test -p 1 ./... -count=1`: **PASS** on corrective source; `internal/node` took 333.126 s.
- `GOMAXPROCS=1 go vet -p 1 ./...`: **PASS** on corrective source.
- WAN on source `8f512e9`: **2/2 TIMEOUT**, no authenticated target connection; no application or Recovery checks could run. This result is preserved separately from the 90-minute source WAN outcomes above.

The feature branch contains current production source `1424b4d`; this section preserves the earlier `8f512e9` correction and its distinct WAN timeout cohort. The report/evidence closeout is documentation-only and remains unmerged; main, Freeze tags, Data Plane refs, and `.vscode/` were not changed.

## Remaining limits

- Historical source `8f512e9` timed out in both orientations. On current source `1424b4d`, one default v7 orientation completed the Fast Path and Recovery, and the reverse delayed exchange established Direct QUIC and applications but has asymmetric responder session-state evidence. Explicit v6.1 controls connected in both orientations. Physical Windows runtime is NOT RUN; the standard Windows amd64 cross-build passed.
- The Fast Path can automatically return Accept over a usable authenticated contact route. Without such a route, the delayed cold path still needs out-of-band Invite, Accept and candidate revision transfers; short-lived evidence can expire during manual exchange. No expired observation is renewed at receipt.
- OOB freshness is only usable for the signed remaining TTL. A delayed update/readiness can lose specific candidates, ICE credentials, WebRTC endpoint hints, or predictions; no safe method can infer their age from receipt alone.
- WSS, WebRTC, ICE, TCP, QUIC, predictors, coordination, Relay and Recovery retain their pre-existing evidence/limitations. This protocol change does not itself establish a route or authenticated connection.
- Candidate size reductions do not establish connectivity benefit, universal clock resilience, or universal legacy peer interoperability beyond the retained protocol regression tests.
- No merge, release, Freeze tag, Data Plane ref, user `.vscode/`, WAN endpoint change, or NAT.8.1 work is included. The current production source and final documentation checkpoint are published only to the authorized NAT.7.2 feature branch.
