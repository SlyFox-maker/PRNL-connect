# NAT.7.2 — Unified Compact Invite & Connection Readiness

**Status:** IMPLEMENTED / PARTIALLY VALIDATED WITH KNOWN LIMITATIONS on the local feature branch. WAN Invite v7 lifecycle was exercised in both orientations, but neither run established an authenticated path. This is not a merge or connectivity-pass claim.

## Scope and disposition

NAT.7.2 adds versioned Invite v7 as the default for ordinary `invite` and `invite create`. Existing Invite v1–v6 formats and explicit protocol-specific commands remain available. Users continue with `connect <URL>` for Invite, Accept, candidate revision, readiness, and acknowledgement values; the same consent and full Peer ID confirmation rules apply in TUI and Automation CLI/IPC. There is no separate technical coordination command, manual transport choice, or endpoint entry.

The implementation is additive to the existing Core. It reconstructs and verifies the signed v4 identity/consent core, carries the existing ICE/profile/predictor data in canonical bounded CBOR, and begins the existing Genesis/Recovery planner only after the signed readiness exchange. Candidate revisions are bounded, monotonically sequenced, bound to the exact Invite and Accept digests, both participants, recipient challenge, session, generation, and signatures. Reordered, replayed, cross-session, wrong-recipient, or changed-transcript values are rejected. Initial offline Invite/Accept endpoint snapshots are not treated as fresh after import.

The 30-minute parent session lifetime is separate from the maximum 120-second active connectivity window and each connectivity item's shorter freshness. Readiness started just before parent expiry receives the full active window. Local monotonic deadlines control elapsed session and candidate lifetime after local validation; clock jumps after conversion do not renew them.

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

## Delayed signed refresh and authenticated lifecycle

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
- `python3 -B -m json.tool` on both evidence/index JSON files and cross-link count checks: **PASS** on the earlier 62-record ledger. `git diff --check`: **PASS** on the earlier tracked delta. The final ledger and Graphify checks for this WAN closure are recorded below.

## Corrective production checkpoint and final WAN validation

The originally authorized WAN source was `9c67bf5740b6e9dd44e2eeefc0ad38a0ec6cb7b2`. A delayed responder confirmation exposed a confirmed v7 Accept-generation defect: the signed snapshot issue time was captured before current candidate/profile collection, so the embedded WebRTC profile had a later issue time and Accept signing failed with `v6.1 WebRTC candidate freshness or generation is invalid`.

The minimal correction is checkpoint `8f512e9af84d3869c71ba39c450e94766f8ec8ce` (`fix(invite): align v7 snapshot issue timestamps`). v7 Invite, Accept, candidate revision and readiness use the exact issue time of their collected signed profile. This does not increase any TTL or restart freshness. Regression coverage is `TestInteractiveV7AcceptSigningUsesWebRTCSnapshotIssueTime` and `TestInteractiveV7SnapshotIssueTimeUsesCollectedProfileTimestamp`.

Both WAN Cores used clean standard builds of exactly `8f512e9af84d3869c71ba39c450e94766f8ec8ce`, with `vcs.modified=false`:

| Build | Go version | SHA-256 |
|---|---|---|
| Local Arch Linux amd64 | go1.27.3-X:nodwarf5 | `116e569ccf3a26f58b913b7af3f30ae69382aab512292daa366eeb0b25348b49` |
| Ubuntu Pornaul amd64 | go1.27.4 | `0529c7c9a10a8c15990e8b6ac1bfb44d98185ff304e198635f50853add7e3215` |
| Windows amd64 cross-build | go1.27.3-X:nodwarf5 | `32bc4a0fffa49f233f31a10047c0629f44b57c82905df6e0c074e9e6ccf99143` |

All three binaries report embedded `vcs.revision=8f512e9af84d3869c71ba39c450e94766f8ec8ce`. The Windows artifact is a cross-build, not physical runtime evidence. The base source's full suite/vet results above were rerun on the corrected source: `GOMAXPROCS=1 go test -p 1 ./... -count=1` **PASS** (including `internal/node` in 333.126 s), and `GOMAXPROCS=1 go vet -p 1 ./...` **PASS**. The targeted Race command and Linux/Windows builds listed below also passed on this exact corrective source.

### WAN results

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

The delayed runs demonstrate that the parent Invite remains acceptable after its initial short-lived snapshot has expired, but do **not** demonstrate a usable refreshed snapshot after arbitrarily slow manual exchanges. In the first orientation, the Invite was more than 15 seconds old before Accept creation, and the later revision was over 83 seconds old by checks start. In the reverse orientation, the newly written revision file preceded readiness processing by about 17 seconds and readiness preceded acknowledgement processing by about 20 seconds. v7 candidate/profile/ICE item TTLs are capped at 15 seconds; expired data was not revived. Both sessions entered the bounded worker with ICE unavailable/expired and no direct-dial event, then timed out. This is a measured OOB freshness limitation, not evidence that the remote network rejected a dial. Manual exchange time is not bounded by the 30-minute parent lifetime.

### Clock resilience boundary

No computer or server clock was changed. Existing controlled-clock regression coverage confirms:

- Parent Invite lifetime is 30 minutes. A receiver clock 5 minutes ahead conservatively leaves 25 minutes; a clock 5 minutes behind the signed issue time is rejected as beyond the accepted future-time tolerance. Parent lifetime therefore is not universally resilient to arbitrary clock skew.
- Signed candidate/profile/ICE/WebRTC/predictor freshness is computed from the signed issue point and remaining TTL. With a 15-second item, a 5-second receive offset leaves 10 seconds and a 16-second offset leaves none. Expired items are omitted rather than refreshed at receipt.
- Once converted, local monotonic deadlines are unaffected by a simulated three-hour wall-clock jump and still expire at their original duration.
- The 120-second active connection window is distinct from both the 30-minute parent acceptance window and every short-lived item. Passing the clock tests does not establish connectivity when short-lived signed updates expire during OOB transfer.

### Corrective-source validation

- `GOMAXPROCS=1 go test -p 1 ./internal/invite -run '^(TestInteractiveV7AcceptSigningUsesWebRTCSnapshotIssueTime|TestInteractiveV7CompactInviteAcceptRoundTripAndTranscriptBinding)$' -count=1 -timeout=120s`: **PASS**.
- `GOMAXPROCS=1 go test -p 1 ./internal/node -run '^(TestInteractiveV7SnapshotIssueTimeUsesCollectedProfileTimestamp|TestInteractiveV7CandidateAndProfileFreshnessUseLocalMonotonicTime|TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness|TestInteractiveV7ReadinessBeforeParentExpiryGetsFullActiveWindow|TestInteractiveV7ReadinessUsesSharedAuthenticatedTCPGenesis|TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline)$' -count=1 -timeout=360s`: **PASS**, including the five controlled delays.
- `GOMAXPROCS=1 go test -race -p 1 ./internal/node -run '^(TestInteractiveV7.*|TestInteractiveInviteV7.*)$' -count=1 -timeout=360s`: **PASS** on corrective source.
- Linux amd64 build and Windows amd64 cross-build: **PASS**, embedded revision and hashes listed above.
- `GOMAXPROCS=1 go test -p 1 ./... -count=1`: **PASS** on corrective source; `internal/node` took 333.126 s.
- `GOMAXPROCS=1 go vet -p 1 ./...`: **PASS** on corrective source.
- WAN: **2/2 TIMEOUT**, no authenticated target connection; no application or Recovery checks could run.

The feature branch contains the corrective production checkpoint. The final report/evidence update is documentation-only and remains unmerged; main, Freeze tags, Data Plane refs, and `.vscode/` were not changed.

## Remaining limits

- Both authorized WAN orientations timed out before authentication. No session proof, peer Control, Ping, Chat, controlled disconnect, or Recovery was established. Physical Windows runtime is NOT RUN; the standard Windows amd64 cross-build passed.
- Cold v7 requires five manual OOB URI transfers today. Revised snapshots can expire during the later revision/readiness/ack exchange; no automatic authenticated-channel exchange exists in the current cold-join path.
- OOB freshness is only usable for the signed remaining TTL. A delayed update/readiness can lose specific candidates, ICE credentials, WebRTC endpoint hints, or predictions; no safe method can infer their age from receipt alone.
- WSS, WebRTC, ICE, TCP, QUIC, predictors, coordination, Relay and Recovery retain their pre-existing evidence/limitations. This protocol change does not itself establish a route or authenticated connection.
- Candidate size reductions do not establish connectivity benefit, universal clock resilience, or universal legacy peer interoperability beyond the retained protocol regression tests.
- No merge, release, Freeze tag, Data Plane ref, user `.vscode/`, WAN endpoint change, or NAT.8.1 work is included. The corrected production checkpoint was pushed only to the authorized NAT.7.2 feature branch.
