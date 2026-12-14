# NAT.7.2 — Unified Compact Invite & Connection Readiness

**Status:** IMPLEMENTED / VALIDATED WITH KNOWN LIMITATIONS on the local feature branch. This is a local stage result, not a merge or WAN claim.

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
- Full Go suite `GOMAXPROCS=1 go test -p 1 ./... -count=1`: **PASS** on the final production source after the TUI help correction. All packages passed, including `internal/node` (332.160 s) and `internal/tui`; later changes only strengthened assertions in the delayed-flow test, which was rerun separately and passed. The first run exposed the TUI legacy URI help omission; the compatibility wording was restored and verified.
- `GOMAXPROCS=1 go vet -p 1 ./...`: **PASS**.
- Standard Linux binary build `GOMAXPROCS=1 go build -p 1 -o /var/tmp/pornaul-nat72-linux-amd64 ./cmd/pornaul`: **PASS**, build metadata revision `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`, `vcs.modified=true`, SHA-256 `2317721c079bb70b857d7a9a0de48cedb327f0481d93414aa44182cda18f80a7`.
- Windows amd64 cross-build `GOMAXPROCS=1 CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -o /var/tmp/pornaul-nat72-windows-amd64.exe ./cmd/pornaul`: **PASS**, revision `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`, `vcs.modified=true`, SHA-256 `bfac9a09a187af2de0ab161a3c57c47ac0fbeae6a595fe2cbbf5bc9de2dcd2c4`. This is not physical Windows runtime evidence.
- `python3 -B scripts/test_research_harness.py`: **PASS**, 70 tests, 1 existing skip. No lab code or lab fixtures changed; no NAT packet matrix or WAN experiment was rerun.
- `python3 -B -m json.tool` on both evidence/index JSON files and cross-link count checks: **PASS** (62 unique evidence records, 55 linked records, 32 mechanisms, no dangling references). `git diff --check`: **PASS** on the final tracked delta. The Graphify build and final `--freshness` check run after all report/index/document changes; generated output remains ignored. Its generated output remains ignored and is not part of the checkpoint.

## Remaining limits

- No WAN validation or public-user field run; physical Windows runtime is NOT RUN. The standard Windows amd64 cross-build passed.
- OOB freshness is only usable for the signed remaining TTL. A delayed update/readiness can lose specific candidates, ICE credentials, WRTC endpoint hints, or predictions; no safe method can infer their age from receipt alone.
- WSS, WebRTC, ICE, TCP, QUIC, predictors, coordination, Relay and Recovery retain their pre-existing evidence/limitations. This protocol change does not itself establish a route or authenticated connection.
- Candidate size reductions do not establish connectivity benefit, universal clock resilience, or universal legacy peer interoperability beyond the retained protocol regression tests.
- No push, merge, release, Freeze tag, Data Plane ref, user `.vscode/`, WAN endpoint, or NAT.8.1 work is included.
