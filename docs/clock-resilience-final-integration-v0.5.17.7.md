# Clock Resilience Final Integration & Validation — v0.5.17.7

Status: local final-integration checkpoint on `feature/v0.5.17-clock-resilience`, based on `33be73fd09c46ffb9846d815bb837870bbb6dbd7`. This is an engineering review candidate, not a production release. No merge, rebase, push, tag, system-clock change, WAN test, SSH, VM/VPS use, dependency update, or security relaxation was performed.

## 1. Executive summary

The v0.5.17 changes compose without a confirmed source-level regression in the reviewed paths. A bounded local end-to-end test through the production daemon, profile-local IPC, and Automation CLI completed both pinned and unpinned Interactive Invite v3 flows using isolated temporary profiles. The pinned direction used Direct QUIC with its implicit TLS 1.3 security; the reverse unpinned direction used Direct TCP with `/noise`. In both cases, the initiating side's structured session state reached `proof_state=completed`; the responder's receipt remains intentionally unconfirmed by the v3 contract. Control synchronization, Ping, and acknowledged Chat in both directions passed. Candidate Update required explicit approval, and cancellation of a separate pending session preserved the established connection.

The existing regression suite supplies deterministic fake-clock coverage for expiry and clock jumps. This run did not wait for the real 90-minute session expiry and did not change the operating-system clock. The evidence does **not** establish that TLS/QUIC or all persisted network state is independent of OS time.

**Merge readiness: READY FOR REVIEW WITH KNOWN LIMITATIONS.** The feature branch is a linear eight-commit fast-forward from the currently observed `main`/`origin/main`; no merge was performed. Joint architecture acceptance is still required. The v0.6 implementation remains unstarted and gated by the planned Connectivity Core audit, remediation, and freeze.

## 2. Checkpoint and complete branch map

| Item | Value |
|---|---|
| Branch | `feature/v0.5.17-clock-resilience` |
| Source checkpoint | `33be73fd09c46ffb9846d815bb837870bbb6dbd7` |
| `main` and `origin/main` observed | `8ea0f54ed5c47dc257a08c198908e875f201414f` |
| Merge base | `8ea0f54ed5c47dc257a08c198908e875f201414f` |
| Feature commits | 8, linear and fast-forwardable relative to the observed base |
| Source diff | 57 files, 9,422 insertions, 299 deletions |
| Dependencies | No `go.mod` or `go.sum` changes; no dependency update |

Commits in order:

1. `c4ae68c` — v0.5.17.1–.3 clock resilience foundation.
2. `4592300` — v0.5.17.4 peer-assisted time estimation.
3. `ec28d03` — v0.5.17.5 Invite and session time resilience.
4. `9a74e62` — clock-independent Interactive Invite research.
5. `0d19312` — v0.5.17.5.2 Interactive Invite v3 Core.
6. `f709ee6` — v0.5.17.5.3 TUI, CLI, and IPC integration.
7. `26ea725` — v0.5.17.6 TLS and Genesis clock research.
8. `33be73f` — v0.5.17.6.1 Noise-first security and Genesis connectivity.

The only pre-existing untracked item at the start of this stage was `docs.zip`; it was not read, modified, staged, or removed. The v0.5.17.7 work adds only the existing research harness's v3 runner and documentation.

## 3. Change map and architecture audit

### Production packages changed by v0.5.17

- `internal/networkclock`: injectable wall/monotonic clock source, discontinuity diagnostics, bounded peer-relative measurements, freshness, uncertainty and conflict handling.
- `internal/control`: optional peer-time capability and bounded request/response/error message handling on the existing authenticated Control stream.
- `internal/invite`: monotonic local retention for validated legacy sessions and the separate timestamp-free v3 signed message schema.
- `internal/node`: clock observation worker, revision continuity, monotonic Interactive deadlines, v3 session/proof/update lifecycle, diagnostics, and Noise-before-TLS Host security preference.
- `cmd/pornaul`: version-explicit v3 Automation CLI and profile-local IPC adapters, redacted structured session state, and typed-cause transport diagnostics.
- `internal/tui`: clock, v3 session, and available negotiated-security details rendered from existing Core snapshots/APIs.

New tests cover those packages. New documentation records the time audit, v3 contract and interfaces, TLS research, Noise-first behavior, and known issues. No second Host, Recovery manager, Invite parser, validator, candidate coordinator, or network protocol was added in the v0.5.17.7 harness. The harness only frames complete token files and invokes production commands; semantic parsing and all decisions remain in Core.

### APIs, wire formats, and security boundaries

- `/pornaul/control/1.0.0` keeps its existing bounded envelope. The peer-time capability and `time_observe`, `time_observation`, and bounded error messages are additive. They travel only over authenticated existing streams and never cause a dial.
- `/pornaul/interactive-invite/3.0.0` is a separate protocol for signed timestamp-free Invite, Accept, Candidate Update, and online proof messages. Existing v1/v2 and Advanced Invite wire formats and strict absolute-time checks remain unchanged.
- The local IPC envelope/version is unchanged. The `invite.v3.*` and `session.v3.*` commands are additive and use the already-running profile's Core. Tokens remain bounded and redacted by default.
- Peer-relative observations are not UTC and cannot change the system clock, authorize a peer, adjust an Invite timestamp, extend a candidate TTL, change TLS validation, or rank/dial candidates.
- The standard libp2p Noise and TLS transports remain authenticated against the persistent Peer ID. A TLS handshake failure does not trigger a generic retry using Noise. QUIC continues to use strict built-in TLS 1.3. No certificate validity check or cryptographic identity check is relaxed.

### Host, persistence, and resource limits

One existing Host remains in use. Noise is registered before TLS for transports using libp2p's transport upgrader; QUIC retains its built-in TLS 1.3 path and shared UDP socket. DHT, Recovery policy, Relay, DCUtR, STUN, mapping, identity, and profile paths are otherwise unchanged by the Noise-first step.

Peer-time observations and active v3 sessions/replay markers are process-local and expire; they are not persisted. The logical route revision high-water is persisted to avoid regression after wall-clock rollback. Existing Peer Registry persistence remains separate from live neighbor/route state. A restart does not restore a running v3 session or its monotonic deadline.

Implemented bounds documented in the source/reports include one bounded peer-time worker and queue, bounded in-flight/rate/replay/sample storage, at most 32 Interactive sessions and four per peer, a six-`Host.Connect` v3 session budget, a bounded number of updates/proofs, and a 256-entry observation-ID map that fails closed instead of evicting a fingerprint and possibly minting a renewed TTL. v3 check workers use cancellable contexts and the Node worker wait group; shutdown cancels the Node context, marks Interactive state closing, then waits for workers before closing the Host.

These bounds prevent unbounded growth by design, but they do not prove every saturation or slow-stream case. Known untested stress cases are listed under KI-19 and in the v3 Core report.

## 4. Time model and dependency matrix

| Mechanism | Before v0.5.17 | After v0.5.17 | Remaining dependency/limit |
|---|---|---|---|
| Local elapsed time and deadlines | Existing Go timers/context deadlines were local elapsed-time operations; no unified clock diagnostic existed. | Injectable source separates wall time from process-local monotonic elapsed time. Validated local TTLs and active v3 deadlines are anchored locally; detected wall jumps are diagnostic. | Monotonic values are process-local and are not serialized. Suspend accounting varies by OS/runtime. |
| Peer time | No optional peer-relative diagnostic estimate. | Four-timestamp samples can estimate an authenticated peer-relative offset with RTT/asymmetry uncertainty and bounded storage. | It is not trusted UTC, consensus time, or an authorization input. |
| Persistent route revision | Revision ordering depended on persisted time-derived state. | A logical high-water survives wall-clock rollback/restart. | This is revision continuity, not durable monotonic time for every persisted record. |
| Advanced Invite, Interactive v1/v2, Candidate Update v2 | Signed issue/expiry/skew and candidate freshness use absolute local wall time. | Unchanged; strict validation still runs before any local monotonic deadline is created. | A wrong wall clock can still reject a valid offline token or accept one within the existing strict rules; no peer estimate overrides it. |
| Interactive Invite v3 | Not present. | Signed session messages omit calendar timestamps; local action/session/candidate deadlines use monotonic elapsed time after local state is established. | Session and replay state is ephemeral; importing an old unseen Invite after restart is not durable replay prevention. Candidate age at the remote side remains `unknown`. |
| TCP security | Default libp2p security order was TLS then Noise. | Stock Noise is preferred for TCP/upgrader paths when negotiated; TLS remains registered for compatibility. | A TLS-first old initiator can still select TLS. A selected TLS failure is not retried with Noise. TCP reachability must still exist. |
| QUIC security | Built-in TLS 1.3 with strict certificate validation. | Unchanged. | X.509 certificate validity uses local OS wall time. No clock-independent QUIC security path exists in the current stack. |
| Relay/DHT/Peer Registry/legacy state | Uses subsystem-specific Unix timestamps, record freshness, or reservation expiry. | Not rewritten by this stage. | AutoRelay refresh, Relay expiry, persisted DHT freshness, restored Registry hints, QUIC server token age and suspend/resume still require independent validation. |

The historical `bad_certificate` cause remains **unknown**. There is no paired verifier evidence establishing clock skew as its cause. Fake-clock tests prove only application-level behavior where the test clock is injectable; they do not test libp2p TLS/QUIC under an incorrect OS clock.

## 5. Interactive Invite v3 integration result

The existing `scripts/research_harness.py` supported v2 only, so it was minimally extended with a bounded `local-v3` mode. It starts two Cores per scenario using the production `daemon start` command and isolated temporary profiles, then makes all operations through production Automation CLI/profile-local IPC. It ran pinned and unpinned scenarios sequentially; no more than two Cores were live at a time. Relay, port mapping, Distributed STUN, External STUN and Hole Punching were disabled. The result stream omitted Peer IDs, addresses, token contents, identities, and profile data. The harness validated only token framing/type/size and did not parse or verify signed contents itself.

| Scenario | Observed runtime path | v3 identity/proof | Control and application checks |
|---|---|---|---|
| Pinned, A initiates to B | Direct QUIC; `TLS 1.3 (QUIC; implicit)` | Exact expected Peer ID; initiator's structured status reported proof complete. Responder receipt is not asserted. | Control records synchronized both ways; Ping succeeded both ways; Chat acknowledged both ways; Candidate Update sent on the authenticated path and required explicit approval. |
| Unpinned, B initiates to A | Direct TCP; `/noise` | Invite import did not connect. Unknown responder remained at zero attempts until the exact Peer ID was explicitly confirmed; then the initiator's structured status reported proof complete. Responder receipt is not asserted. | Control records synchronized both ways; Ping succeeded both ways; Chat acknowledged both ways. |

The ordinary Invite/Accept procedure used two complete token transfers in each scenario: Invite and Accept. The harness passed the full values via the supported exclusive-file CLI flow, which models those two exchanges without PTY, clipboard, or a test-only Invite implementation. Importing an Invite alone did not dial. The harness also created and cancelled a separate pending session after the pinned connection was established; the selected session became `cancelled` and the independent authenticated connection remained up.

The local run completed both bounded scenarios successfully and shut down all four harness-owned Core processes. Temporary profiles, token files, payloads, logs and the run directory were removed. Local Ping RTTs were about 0.28–0.32 ms. These are loopback measurements, not WAN latency or NAT evidence. Candidate freshness/non-renewal was not remeasured by waiting: the existing fake-clock Core regression verifies that re-signing an unchanged observation cannot renew its deadline.

Session expiration: **NOT RUN as a real-time wait**. Existing deterministic tests cover v3 session/action deadlines through forward/backward wall jumps and candidate expiry; no 90-minute wall-clock wait was added. OS clock remained unchanged.

## 6. Compatibility matrix

| Case | Result/evidence | Qualification |
|---|---|---|
| Interactive Invite v1/v2 and Advanced Invite | Existing parsers, wire schemas, defaults and strict absolute checks retained; prior targeted and full suite passed. | No new interoperability run with historical released binaries in this stage. |
| Interactive Invite v3 | Local production CLI/IPC pinned and unpinned flows, exact confirmation, proof, update consent, cancellation, Control, Ping and Chat passed. | Local TCP/QUIC only. Cross-language JSON canonicalization is not established. |
| Noise-first ↔ Noise-first | `/noise`, verified in the stock libp2p compatibility tests and local CLI run. | No altered-OS-clock test. |
| Noise-first initiator ↔ TLS-first peer | `/noise` negotiated in a fixture modeling the prior libp2p order. | The fixture is not an older PRNL executable. |
| TLS-first initiator ↔ Noise-first responder | `/tls/1.0.0` negotiated in the fixture. | A strict TLS certificate-time failure is not retried with Noise. |
| Noise-first ↔ TLS-only peer | TLS negotiated by protocol negotiation, not by retry after failed Noise. | Strict certificate validation remains. |
| TLS-only ↔ Noise-only | Rejected as no common security protocol. | Expected fail-closed behavior. |
| Wrong expected Peer ID | Rejected; mismatched connection not retained. | Error may be `unknown` where libp2p drops the typed cause. |
| Direct QUIC | Direct authenticated connection, implicit TLS 1.3, Control/Ping and v3 proof passed. | `ConnState.Security` is absent for QUIC; the UI does not invent a selected ID. |
| Circuit Relay | Existing local tests cover Control, v3 proof/update and Chat through a relay circuit. | The relay wrapper may omit the outbound security ID; it remains unreported rather than inferred. |
| Recovery after disconnect | Existing Core regression suite covers the established Recovery paths; no new Recovery worker or policy was added. | No new WAN or wrong-clock Recovery test. |

## 7. Validation record

### Checks run for this final integration

- `python -B scripts/research_harness.py --help` and `python -B scripts/research_harness.py local-v3 --help` — PASS; no `__pycache__` was created.
- One current-source Linux binary was built with the existing persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=700MiB`, `-p 1`, and task-owned `GOTMPDIR` on disk. The build was only to enable the requested production CLI E2E; it was not a release artifact.
- `scripts/research_harness.py local-v3` — PASS for the two isolated scenarios described above; all Core processes stopped cleanly and the task-owned profile directory was removed.
- Resource preflight: approximately 22 GiB free on `/`, 3.4 GiB free on `/tmp` tmpfs, 2.3 GiB available RAM and 6.7 GiB free swap. Existing persistent `GOCACHE`/`GOMODCACHE` were used. No cache was created, copied or cleared.

### Reused Go validation on unchanged source

No Go source or Go test file changed in v0.5.17.7. The following existing results apply to the exact Go source checkpoint `33be73fd09c46ffb9846d815bb837870bbb6dbd7` and were not rerun after documentation/harness-only edits:

- Targeted clock, invite, registry and UI tests passed; fake-clock jumps, route revision continuity, freshness, replay and cancellation are recorded in `docs/time-dependency-audit-v0.5.17.md` and `docs/invite-session-time-resilience-v0.5.17.5.md`.
- Targeted `TestInteractiveV3` passed, including canonical/golden vectors, clock jumps, replay, Direct TCP, Direct QUIC proof over an existing connection, Relay proof/update, cancellation/restart, identity confirmation and observation-ID bounds. Its targeted Race Detector run passed (`docs/interactive-invite-v3-core-v0.5.17.5.2.md`).
- The two-profile CLI/IPC and TUI v3 regressions passed; targeted Race Detector runs covered the CLI/IPC workflow, TUI adapter, and v3 Core tests (`docs/interactive-invite-v3-integration-v0.5.17.5.3.md`).
- The exact checkpoint full suite passed: `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./...`; `internal/node` completed in 274.963 s. The subsequent Go changes were a comment and a direct-QUIC assertion; that targeted assertion passed. `go vet -p 1 ./cmd/pornaul ./internal/node ./internal/tui` passed (`docs/noise-first-genesis-v0.5.17.6.1.md`).
- Clock monitor/control Race Detector checks and focused worker/shutdown checks passed at the v0.5.17.4 source checkpoint (`docs/time-dependency-audit-v0.5.17.md`). The Noise-first .6.1 change introduced no application-owned shared state, worker, or synchronization path; its report correctly records no additional Race Detector run.

`git diff --check` is run for the final v0.5.17.7 diff and recorded at checkpoint time; it is not represented as an earlier cached result.

### Not run

- Linux or Windows OS clock changes, suspend/resume, physical Windows runtime, or historical released-binary runtime compatibility.
- WAN/NAT/CGNAT, SSH/VPS, external time services, production-profile use, or Relay Auto behavior under altered clocks.
- Real 90-minute session expiration wait, cross-language v3 interoperability, unbounded flood/saturation tests, or additional build/cross-compilation beyond the one local Linux E2E binary.

## 8. Known Issues and gate assessment

The detailed register remains in [`known-issues.md`](known-issues.md). KI-19–KI-22 are not treated as equivalent:

This table is the v0.5.17.7 checkpoint assessment. KI-19's 256-entry capacity issue was addressed later on the remediation branch; see [the KI-19 report](audit/remediation-ki-19-observation-identity.md). The historical table below is not the current KI-19 status.

| Issue | Confirmed facts / consequence | Reproducibility and current limitation | Merge blocker | v0.6 blocker | Production-release gate |
|---|---|---|---|---|---|
| KI-19 — observation-ID capacity | Map holds at most 256 fingerprints and fails closed. It avoids renewing an unchanged observation by eviction but can stop admitting new distinct observations in a long-running process. | Capacity behavior is source-backed and has a regression test; long-run workload and safe cleanup are not validated. | No. Fail-closed and bounded; retain for review. | Not by itself. Include the lifecycle decision in the planned Core audit. | Blocks unqualified claims of indefinite v3 observation capacity; bounded use can be documented. |
| KI-20 — cancellation scope | Cancel/proof failure/expiry terminate one v3 session; they do not revoke the identity, delete Registry/routes, or globally stop independent Recovery. | Confirmed and exercised over CLI/IPC; this is the explicit current contract, not an accidental global deny-list failure. | No. | No, unless v0.6 introduces broader authorization semantics. | Not by itself if user-facing wording remains explicit; do not advertise it as peer revocation. |
| KI-21 — incorrect OS clock | Noise TCP can avoid X.509 date validation when reachable and negotiated; TLS and QUIC remain strict and OS-time-dependent. Historical `bad_certificate` cause is unknown. | Source review and normal-clock negotiation tests exist; isolated Linux/Windows clock-offset matrix is not run. | No source regression is known; architecture review must retain this limitation. | Not a prerequisite to design work, but do not promise clock-independent QUIC. Planned Core audit/freeze remains the project gate before implementation. | Yes for any broad wrong-clock or clock-independent connectivity claim; current support statement must remain conditional. |
| KI-22 — other absolute-time lifecycles | Relay expiry/AutoRelay, DHT records, restored Registry hints, legacy invites, QUIC token age and suspend/resume retain subsystem-specific time behavior. | Dependency is source-backed; affected changed-clock and suspend/resume scenarios remain untested. | No; these subsystems were not rewritten in this branch. | Not individually, but must be carried into the planned audit and any transport/lifecycle design. | Yes for a claim that the entire network stack is time-independent; no such claim is made here. |

Other public-release blockers remain KI-01 DCUtR instability, KI-02/KI-05 representative WAN/NAT evidence, KI-03 manual candidate freshness/handoffs, and KI-08 physical Windows runtime (plus KI-09 if the optional portable terminal kit is claimed). These do not imply a defect in the v0.5.17 code, but the v0.5 line remains a research candidate.

## 9. Merge readiness and next stages

The observed merge base is current `main`/`origin/main`; the branch contains eight commits after it and has no divergence or merge conflict surface at this checkpoint. A fast-forward would be structurally possible if `main` stays unchanged, but this report performs no merge or history operation. The only starting-tree untracked file, `docs.zip`, remains untouched.

**Verdict: READY FOR REVIEW WITH KNOWN LIMITATIONS.** No KI-19–KI-22 source defect currently blocks review or a future fast-forward. The wrong-OS-clock matrix, Windows runtime, WAN validation, and the other public-release gates remain open. This is not approval to merge or publish.

The following roadmap stages remain separate and **planned**, not implemented:

1. Graphify Integration.
2. Full Connectivity Core Architecture Audit.
3. Connectivity Core remediation and freeze.
4. v0.6 Multi-Transport & Xray.

The v0.6 implementation has not started. Await joint architecture acceptance of this checkpoint before any next stage.
