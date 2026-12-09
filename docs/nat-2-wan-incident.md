# NAT.2 WAN Incident Investigation and Corrective Work

## Scope and safety boundary

This work investigates the reported contradiction between an apparently active Direct QUIC connection, bidirectional Chat, one-way Ping failure, and failed Interactive Invite v3 proof. The source checkpoint is NAT.2.5 `af998a3ae746a52455383b0145fa5f21176b4b2f`; the corrective branch is based on documentation child `ea903f5c788b52912702a579841cb510c3ba1bca`. The final tested code checkpoint is `2fb542b3d37f04b223b7f24ec77ad5227a23dc99`.

WAN access is restricted to the explicitly authorized Arch workstation and Pornaul Ubuntu account. Tests use task-owned named profiles and identities and task-owned Core processes. The final NAT.2 runs used only the approved Cloudflare STUN endpoint with the transient exact-provider restriction; coordinator, Relay, port mapping, and distributed STUN were disabled. User processes, profiles, identities, system routes, firewall, and SSH configuration were left unchanged. No NAT.3, merge, tag, or release is part of this work.

## Source review findings

### Interactive Invite v3 proof failure — confirmed defect

`runInteractiveV3Checks` marked every accepted v3 session `unreachable` when the accepted Invite contained no usable direct or relay candidates. The proof handler treats that state as terminal and rejects a later signed proof, even if the initiator has since established an authenticated connection to the responder. Thus a valid responder-side Cold Genesis sequence could accept consent, wait for the reverse connection, and then reset the proof stream instead of proving the session.

The same no-candidate responder transition was present in Connectivity Core Freeze R2 and the pre-NAT.2 implementation. The evidence therefore identifies a legacy defect, not a demonstrated NAT.2 regression.

The minimal fix keeps a responder in `waiting for initiator connection` after its candidate checks have no path, while retaining `unreachable` for an initiator whose own attempts have ended. It adds no candidate, dial attempt, timeout, authentication bypass, consent change, or proof exception.

`TestInteractiveV3ResponderAcceptsProofAfterNoCandidateChecks` creates real signed Invite and Accept values, waits for the zero-candidate responder check to finish, establishes an authenticated libp2p connection from the initiator, sends the signed proof request over the production v3 stream handler, and verifies the signed response. Before the fix, this path reproduced the terminal responder state and stream reset; after the fix, the regression passes.

### Ping and Peer Registry discrepancy — not confirmed

Ping checks `host.Network().Connectedness` for the exact full Peer ID. If it is disconnected, Ping attempts its ordinary policy-approved dial path; the reported “no usable policy-approved addresses” error is consistent with that exact ID not having an active connection at the check instant. The TUI's shortened suffix is not sufficient to prove that the `connected` and `disconnected` rows were the same Peer ID.

Registry records and live libp2p connection state are separate. Registry updates use full Peer IDs. On a disconnect notification the connection lifecycle checks whether any connections to that peer remain before treating the peer as disconnected. The reported full IDs and precise event timeline are unavailable, so a Registry collision, duplicate full-ID record, or missed notification is not established. No Ping/Registry code was changed.

NAT.2 Recovery and Coordination do not close an already authenticated connection. Recovery events for unrelated Peer IDs do not explain the primary peer's state.

### Invite session disappearance

Terminal v3 sessions are retained for a bounded five-minute period before pruning. A later `No local Interactive Invite v3 sessions` result is compatible with ordinary expiry/cleanup, but the incident's timestamps are not available to confirm that explanation. The v3 proof failure is independently explained by the prematurely terminal responder state above.

## Harness and WAN execution

An earlier binary-transfer attempt reached Core readiness, created and transferred a v3 Invite, then failed at remote `invite.import` with an SSH command error and no structured CLI response. That outcome is `INCONCLUSIVE`: no authenticated WAN connection or application test occurred. The original harness recorded only stderr length, so it could not distinguish SSH transport failure from a remote command failure.

The harness implementation and its regression tests were retained, including a Git-native remote builder and safe CLI/SSH diagnostic fields. Following the latest direction, the actual WAN operations use the standard headless CLI directly in local shell and SSH commands; no further Python WAN layers are being added. The remote account has Go installed at `/usr/local/go/bin/go`, although its non-login `PATH` does not include that location. The first Git-based build command failed because SSH began in the account's home directory and the command did not `cd` into the detached repository before `go build`; the builder now enters the exact checkout. Credential-free HTTPS fetch of the published corrective ref succeeded and confirmed the requested checkpoint is contained in it; no credentials were transferred.

The first direct `invite create v3` attempt exposed a separate CLI dispatcher defect before an Invite was sent. Automation help and `parseAutomationOptions` accept documented global options before the command, but `run` only routed Automation CLI when the first argument itself was a command. Thus `pornaul --profile a --json invite ...` fell through to application configuration parsing and rejected `--json`. `isAutomationInvocation` now recognizes a command after valid leading Automation options; the existing daemon/IPC lifecycle regression test exercises this exact options-first form and passes. The same mismatch also explains why an options-first status readiness command failed locally. The documented command-first form worked for remote readiness, so this was CLI dispatch, not remote IPC readiness or WAN behavior.

The initial long profile roots exceeded the Linux local API socket path limit; direct status then correctly returned `daemon_unavailable`. Re-running with short task-owned XDG config roots allowed the remote Core to reach active network-monitor readiness, and the local Core is now ready as well. A conflicting SSH alias selected a different account; the documented restricted `prnl-research` account works when passed explicitly. These were setup issues, not connectivity outcomes.

The remote build uses a persistent restricted-account research directory, exact ref/SHA verification, SHA-keyed build artifacts, existing persistent Go caches, and a task-owned profile root separate from user profiles. The same isolated test profiles were reused only after their prior Core processes had stopped. CLI diagnosis records IPC readiness, command shape/deadline, input-file size/hash/framing, process exit status, and a coarse sanitized SSH stderr category; raw stderr, Invite URI, tokens, keys, and profile identities are not written into results.

### Direct CLI run on the corrective checkpoint

The Automation CLI dispatch correction is committed and published as `fd0560530ec5cad554f30fa346954e6ded0fd167` on `fix/nat-2-wan-connectivity-incident`; local and remote branch SHAs matched after the ordinary fast-forward push. Standard Linux binaries were built natively from this exact clean SHA on Arch and Pornaul. Embedded revision matched and `vcs.modified=false` on both; SHA-256 values were `f05a62601e7858a2b3cdbf5f9e45a18e4e8d26ab092d40c9c8978f2db74f573d` (Arch) and `3d0c34f0a29fe6b94733e6a64284d5143f604be58c49297cdf1b044d07b0d405` (Pornaul). The standard-build laboratory marker was absent, and the existing standard-build rejection test for the lab-only provider passed.

The following operations used the standard CLI directly with short, task-owned profiles, no TUI, no external STUN, no Relay, and no coordinator. Invite and Accept values were written to private task-owned files and moved by SCP; none was placed in a shell argument or printed.

| Operation | Result | Evidence |
|---|---|---|
| IPC readiness, both Cores | PASS | Control API ready; network monitor active at stable generation 1. |
| Invite creation, Arch → Ubuntu | PASS | Expected exact test Peer ID; signed one-line value; Core reported zero usable candidates. |
| Ubuntu `invite import v3` | PASS | Explicit consent required; imported session had zero candidates. |
| Ubuntu `invite accept v3` | PASS | Accept generated; after bounded checks the responder remained `waiting for initiator connection`, with zero candidates. |
| Arch `invite import-accept v3` | PASS as a CLI/protocol operation; no route | Session completed checks as `unreachable`, with zero candidates; `proof_state=not_completed`. |
| `connections`, both Cores | PASS as a query; zero peers | No authenticated connection existed. |
| Ping, both directions | FAIL / no approved route | Both returned `cannot ping disconnected peer: no usable policy-approved addresses … waiting for a DHT peer-routing result or add a current entry point`. The structured transport category remained `unknown`; it was not reclassified. |
| Session proof | NOT RUN | No authenticated connection existed to carry proof. The responder's post-Accept waiting state is evidence for the corrected state transition, not proof completion. |
| Chat | SKIPPED | Connectivity and Ping prerequisites were not met. |
| Recovery | NOT RUN | There was no established connection to recover. |

Status snapshots on both hosts had zero advertised global addresses and zero fresh external observations. STUN and External STUN were disabled, Relay was disabled, and neither Core had a configured bootstrap or routing peer. Thus the signed exchange had no usable public dial candidate. This is an experiment setup limitation, not evidence that the NAT.2 algorithm failed or that Direct connectivity is impossible. The public TCP endpoint used for SSH was not assumed to provide a UDP mapping, and no external STUN, gateway, or other probe was attempted. No WAN Direct or Relay connection was established.

An initial long profile root exceeded the local API socket path limit, and an SSH alias selected a different account. Short task-owned XDG roots and explicit use of the authorized `prnl-research` account resolved those setup issues. The initial direct CLI attempt also reproduced the options-first dispatcher mismatch: the documented `--profile … --json command` form fell through to node configuration parsing. The regression now passes through the real CLI entry point, and options-first `status`, Invite creation/import, Accept, and Accept import all worked on the final binaries. The previous harness's original raw stderr was unavailable, so the dispatcher defect is a confirmed matching failure mode but cannot be proved as the sole cause of that earlier SSH result.

Both Core processes were stopped through their profile-local CLI. The persistent task-owned research repository, SHA-keyed binaries, Go caches, and isolated test profiles remain available; user profiles and identities were untouched. NAT.2 WAN validation is still incomplete pending an explicitly permitted, current public UDP candidate or another approved route. No Chat/Recovery or version-pair matrix was attempted without that route.

### Responder consent status mapping correction

The final responder snapshot from the run above showed `session_state=waiting for initiator connection` but `acceptance_state=awaiting_local_accept`, even though the explicit Accept command had succeeded and emitted the Accept token. Source review confirmed that `interactiveV3Result` mapped known accepted states but sent this valid responder-wait state through a default that mislabeled consent as pending. The mapper now reports `acceptance_state=accepted` while retaining `session_outcome=pending`; this is a diagnostic mapping correction and does not change consent, Core state, candidate policy, or connectivity behavior. A targeted regression assertion and the bounded CLI/IPC v3 workflow pass. A later direct CLI run on both authorized test devices exercised the corrected mapping, but no authenticated connection existed, so it is not a WAN proof or connectivity pass.

The mapping correction is published in code checkpoint `14f0e553647d25630c26337f9e7afe07f5fdcf74`. Standard Linux binaries were rebuilt natively on both devices from that exact clean checkpoint: SHA-256 `f83d2b6ddb5a7f44eb97427f9b8c824be7b1e74856f2fa0d18849c684b3d555a` (Arch) and `3f3c498ecdf4bd3c886bbadd540764d5b737bbf214b0356d06745d042ffa2400` (Pornaul). Both embed the exact revision with `vcs.modified=false`; the standard laboratory build marker is absent. No connectivity policy or Core networking code changed after the WAN run.

### Latest direct CLI status-mapping verification

The final `14f0e553647d25630c26337f9e7afe07f5fdcf74` standard binaries were run on both devices with fresh task-owned profiles `c` and `d`, external STUN and Relay disabled, and no user profile or process access. Each Core reached active network-monitor readiness. An initial options-first `status` command exited with code 3 because the CLI process did not inherit the Core's task-specific `XDG_CONFIG_HOME`; it tried the default profile socket and returned `no such file or directory`. Passing the same task-owned `XDG_CONFIG_HOME` to the CLI resolved this setup mismatch. The CLI code was not changed for this issue.

| Operation | Result | Evidence |
|---|---|---|
| Local and remote `status` over profile IPC | PASS after matching `XDG_CONFIG_HOME` | Network monitor active; no connected peers. |
| Invite create → import → explicit Accept → import Accept | PASS as CLI/protocol operations | Signed values remained in private task-owned files and were transferred only between the approved devices. Both sides reported zero candidates. |
| Responder `session status v3` | PASS for corrected status mapping | `waiting for initiator connection`, `acceptance_state=accepted`, `session_outcome=pending`, `proof_state=not_started`, `transport_authenticated=false`. |
| Initiator `session status v3` | PASS for truthful no-route result | `unreachable`, consent still reported accepted, `session_outcome=failed`, `proof_state=not_completed`. |
| `connections`, both Cores | PASS as a query; zero peers | No authenticated path was established. |
| `daemon stop`, both task-owned Cores | PASS | Stopped through their own profile-local IPC. |
| Authenticated proof, Ping, Chat, Recovery, version comparison | NOT RUN / SKIPPED | No current candidate or authenticated route existed; application tests were correctly skipped. |

This run confirms the responder's accepted consent is represented accurately after its zero-candidate wait state. It does not validate proof over a WAN path. The task-owned Cores have been stopped; their isolated profiles and identities remain preserved. No external STUN, gateway check, port scan, or other probe was used.

## Validation evidence

- Focused Go tests for the responder proof path, existing v3 proof cases, and cancellation: PASS.
- Targeted Race Detector for the new proof regression and cancellation lifecycle: PASS.
- `go vet -p 1 ./internal/node`: PASS.
- Local pinned and unpinned Interactive Invite v3 Automation CLI/IPC scenarios: PASS for proof, Control, bidirectional Ping/Chat, candidate update/cancellation, and cleanup. These are loopback results, not WAN evidence.
- Python harness and lab tests: 75 passed, 1 skipped after the safe diagnostic and input-size changes.
- Graphify scoped check/build/freshness: PASS, CURRENT (312 inputs, 4,686 nodes, 12,490 edges, 216 communities); generated HTML parsed by the builder. Graphify is local-only and was followed by source/test verification.
- `TestDaemonIPCStartsOneProfileAndStopsCleanlyWithoutPTY` passed with the options-first invocation regression; `TestStandardBuildExposesNoLaboratoryRuntimeInterface` passed.
- The responder waiting-state `acceptance_state` regression passed in `TestInteractiveInviteV3AutomationCommandContract`; the CLI/IPC v3 workflow passed on the mapping correction.
- The binaries used for the direct WAN run were native Linux standard builds of `fd0560530ec5cad554f30fa346954e6ded0fd167`, with matching embedded revision, `vcs.modified=false`, and no lab-build marker.
- The final status-mapping code checkpoint `14f0e553647d25630c26337f9e7afe07f5fdcf74` was rebuilt natively on both devices; hashes and metadata are recorded above. The WAN run itself used the prior code checkpoint `fd0560530ec5cad554f30fa346954e6ded0fd167` and was not repeated because no route was available and no network behavior changed.
- The remote Invite import failure mode was isolated and the direct import now passes; authenticated WAN connectivity and proof remain `NOT RUN` because both test Cores advertised zero global endpoints and produced zero usable candidates.
- Physical Windows runtime: `NOT RUN`. Cross-platform behavior is not established by Linux builds or loopback evidence.

### Cloudflare-only provider scoping

Before using the newly authorized Cloudflare STUN provider, source review found that the existing standard CLI could not guarantee a Cloudflare-only request. The automatic catalog group contains Cloudflare plus Google, STUNProtocol, and three XCALLY endpoints; explicit Manual requests can also include optional catalog entries. `-external-stun-provider` adds an endpoint and does not restrict that catalog. Sending a request with the existing flags could therefore contact providers outside this task's approval.

The corrective code adds transient `-external-stun-only-provider host:port`. It filters the already policy-eligible provider set by normalized exact host and port. An empty value preserves the existing catalog behavior, so production defaults are unchanged. The option is not saved to profile settings, and `DenyRussian` still excludes Russian endpoints before filtering. The standard laboratory build rejects the option and continues to permit only its isolated observer.

Targeted configuration, CLI, and External STUN tests pass. The External STUN tests also pass under the Race Detector; `pornaul-lab` isolation regressions and targeted `go vet` pass. No external STUN request has been made with this new option yet; the next run uses only `stun.cloudflare.com:3478`.

## Final authorized WAN validation continuation (2026-12-09)

### Build and provider safety

The tested standard code is `2fb542b3d37f04b223b7f24ec77ad5227a23dc99`. Its only Go-source changes relative to the earlier targeted Race run at `434b6c5` were none. Both authorized devices built standard `pornaul` natively from the exact clean SHA, with matching `vcs.revision` and `vcs.modified=false`:

| Device | SHA-256 |
|---|---|
| Arch | `0611240f5f851559fafa098630535eeff9c0d270ca8021931b742ac4a0751c8c` |
| Pornaul Ubuntu | `6d50ac4886a49fd14cab4ec12ba858b51ef0e5af33fa64c0cfa4e948de5c6afa` |

The task binaries used `-external-stun-only-provider stun.cloudflare.com:3478`, manual External STUN, and the Russian-provider deny rule. Each explicit observation was reported as `observed · unverified`; it was used only as a fresh, policy-validated dial candidate, not as reachability proof. No Russian or other STUN provider was queried. Port mapping, Relay, and distributed STUN were disabled, and no coordinator or third-party peer was used.

### NAT.2 cold Invite trials

Both trials used isolated task-owned profiles on Arch and Ubuntu, with the same `2fb542b` standard binaries. Full expected Peer IDs matched locally; raw IDs and addresses are intentionally omitted here.

| Trial | Invite result | Authenticated path and proof | Ping RTTs | Chat |
|---|---|---|---|---|
| Arch invited Ubuntu | PASS; Invite had 2 usable candidates | Direct QUIC IPv4; initiator proof completed and session authenticated; responder reported response sent with peer receipt unknown | Arch→Ubuntu 374.207 ms; Ubuntu→Arch 258.708 ms | Acknowledged both directions |
| Ubuntu invited Arch | PASS; Invite had 1 usable candidate | Direct QUIC IPv4; initiator proof completed and session authenticated; responder reported response sent with peer receipt unknown | Arch→Ubuntu 263.201 ms; Ubuntu→Arch 301.025 ms | Acknowledged both directions |

The responder's `response_sent_peer_receipt_unknown` is the established one-way proof receipt state, covered by the existing v3 proof regression; it is not reported as an initiator proof failure. Both ends showed the expected authenticated peer and Direct QUIC path, with no Relay connection. These observations establish these two successful WAN runs only; they are not a general NAT success rate or a measured connection-time comparison. Direct TCP was not observed or separately tested.

### Controlled Recovery

During the Arch→Ubuntu trial, the Arch CLI deliberately disconnected the task peer. Recovery restored the authenticated Direct QUIC path in 11.649 seconds. The event stream contained a failed Recovery attempt during simultaneous recovery activity followed by a successful direct reconnection; this was not treated as a defect because the final authenticated path was restored. Post-recovery Ping measured 261.193 ms Arch→Ubuntu and 261.300 ms Ubuntu→Arch. Acknowledged Chat succeeded in both directions after recovery. Both task Cores were stopped through their own CLI/IPC; task-owned profiles and identities were preserved.

### Freeze R2 compatibility boundary

The exact `connectivity-core-freeze-r2` tag is `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4`. Standard native builds were prepared and verified at that revision: Arch SHA-256 `8facbba97336c2862d344bfcefbf465e7dda3d9889800211cf8c43f26b34d994`; Pornaul Ubuntu SHA-256 `8c80abf877ed767881df2cf8e5275d6bee5d075444ff4117d283226843a60a2f`.

In the earlier Cloudflare-only run, R2's `-external-stun-provider` option was correctly found to add to its built-in provider catalog rather than restrict requests. External STUN therefore remained disabled on that R2 test profile; Invite creation returned `candidate_count=0` and `external_stun_requests=0`, so no connection attempt was made. That result was `NOT RUN`, not a connectivity failure. A source and binary audit later confirmed that the unchanged R2 build supports `-external-stun-mode auto -external-stun-deny-russian`, enabling its built-in automatic group while excluding Russian endpoints. The mixed-version results under that policy are below. No Freeze tag or `main` ref is changed.

### Current External STUN defaults and privacy

The current policy change keeps internal PRNL STUN in Auto mode and enables External STUN Auto fallback for new profiles and profiles without a saved choice. External requests start only when eligible internal candidates are insufficient. If a sufficient internal invite candidate appears during fallback, any current bounded operation may finish, but later provider probes stop. Existing per-profile `disabled` choices remain effective; users can disable fallback with `-external-stun-mode disabled`. The reviewed non-Russian automatic provider group is eligible by default. Russian catalog or explicitly classified custom providers require `-external-stun-allow-russian`, and `-external-stun-deny-russian` always wins.

An external provider sees the source public IP/UDP endpoint and request timing. The Binding request contains no Peer ID, PRNL metadata, credentials, or application payload. A resulting mapped endpoint remains `observed-unverified`; when selected into an Invite, it is shared only through the normal signed Invite with its existing provenance. The full policy and provider catalog are documented in [External STUN Provider Diversity](external-stun-providers-v0.5.13.4.2.md).

### Mixed-version compatibility matrix — 2026-12-09

The current standard binary was built from `235e48ae091736a77d6748156c6f17803ef088c6`: Arch SHA-256 `68a772c4edf1a6665b814088ba072fc23498d344d65781a8ef7710cfac648f3a`; Pornaul Ubuntu SHA-256 `9481e7be08ddea7fd1175c7b5d16a580bd5a03fbf1e24b94ef6892d400dc7345`. Freeze R2 remained the exact `connectivity-core-freeze-r2` source checkpoint `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4`: Arch SHA-256 `8facbba97336c2862d344bfcefbf465e7dda3d9889800211cf8c43f26b34d994`; Pornaul Ubuntu SHA-256 `8c80abf877ed767881df2cf8e5275d6bee5d075444ff4117d283226843a60a2f`. Native builds reported the expected revision and `vcs.modified=false`.

Each matrix cell used fresh task-owned profiles and identities, `-stun-mode auto`, `-external-stun-mode auto`, Russian providers denied, and port mapping/Relay disabled. Thus these are Direct-path tests; Relay fallback was deliberately not part of the comparison. Cloudflare appeared in provider observations and both profiles showed Russian allow=false/deny=true. Late provider snapshots did not retain a provider host, so no exclusivity claim is made for every single request. No firewall, route, or user profile was changed.

| Version placement and Invite direction | Result | Authenticated path and proof | Ping and Chat |
|---|---|---|---|
| NAT.2 Arch → Freeze R2 Ubuntu | **PASS, Direct** | Direct QUIC; expected Peer ID authenticated; NAT.2 initiator proof completed. R2 responder later displayed `awaiting initiator proof` after a late retry overwrote its proof-response state; see below. | Ping 257.376 ms Arch→Ubuntu and 253.828 ms Ubuntu→Arch; Chat delivered and ACKed both ways. |
| Freeze R2 Ubuntu → NAT.2 Arch | **PASS, Direct** | Direct QUIC; initiator proof completed; responder reported `proof response sent · peer receipt unknown`, the expected one-way receipt state. | Ping 273.897 ms Arch→Ubuntu and 271.033 ms Ubuntu→Arch; Chat delivered and ACKed both ways. |
| Freeze R2 Arch → NAT.2 Ubuntu | **PASS, Direct** | Direct QUIC; initiator proof completed; responder reported `proof response sent · peer receipt unknown`. A fresh repeat of this same direction also passed. | First run: Ping 268.380/268.923 ms; repeat: 296.531/322.462 ms; Chat delivered and ACKed both ways in each run. |
| NAT.2 Ubuntu → Freeze R2 Arch | **FAIL, Direct-only** | Six bounded direct attempts per side; no authenticated connection or session proof. Ubuntu reported an unavailable IPv6 route and R2 reported direct-dial timeout. The session had two NAT.2 candidates and one R2 candidate. | Ping and Chat **SKIPPED** because connectivity was not confirmed. |

The repeated Arch NAT.2 → Ubuntu R2 run confirms a legacy responder state race, not a failed proof signature: the NAT.2 initiator recorded `session authenticated` at 10:11:12.007 Mexico time; the R2 event stream then recorded another direct attempt and `transport-authenticated` at 10:11:13.479 Mexico-equivalent time, after which R2's state was `authenticated transport · awaiting initiator proof`. Freeze R2's retry loop can re-enter `setV3TransportAuthenticated` after an inbound authenticated connection; that setter overwrites the responder's later proof-response state. The current NAT.2 code checks live connectedness before retrying, which prevents the corresponding late dial. R2 was not modified. A minimal legacy fix would make the retry loop stop on an already-connected peer and prevent transport-state updates from downgrading a session after proof handling. The Direct connection and the initiator's verified signed proof succeeded despite the R2 snapshot inconsistency.

**Compatibility conclusion:** the mixed-version wire path and applications passed in three unique cells, but the full requested Direct-only matrix is not closed. The fourth cell failed at path establishment, with IPv6 route-unavailable and timeout evidence; this does not by itself establish a version-protocol defect. A bounded next check using the standard Relay Auto fallback on both versions (or the exact previously successful manual connectivity settings) is required to determine whether backward connectivity remains available through an alternate approved path. Until then, this branch is not marked ready to merge.

### Integration checks

The first two results below are the earlier `2fb542b3d37f04b223b7f24ec77ad5227a23dc99` baseline, before the External STUN default change. They are retained as historical evidence and are not claimed as new runs against `235e48a`:

- `GOMAXPROCS=1 GOMEMLIMIT=512MiB go test -p 1 ./... -count=1`: PASS; `internal/node` completed in 291.317 seconds.
- `GOMAXPROCS=1 GOMEMLIMIT=512MiB go vet -p 1 ./...`: PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./internal/config ./cmd/pornaul -count=1`: PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./internal/tui -run '^(TestWizardCreatesPeerProfileUsingOnlyName|TestSettingsExplainsStartupOnlyChanges)$' -count=1`: PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./internal/node -run '^(Test.*AdvancedInvite.*|TestExternalSTUN.*)$' -count=1`: PASS.
- Targeted Race Detector for External STUN stopping after a fresh internal candidate, shared-socket observation, and generation invalidation: PASS. `GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./internal/config ./internal/node ./internal/tui ./cmd/pornaul`: PASS.
- Standard Linux binaries on Arch and Pornaul: exact `235e48ae091736a77d6748156c6f17803ef088c6`, `vcs.modified=false`, SHA-256s listed above.
- Windows amd64 `CGO_ENABLED=0` cross-build: PASS; embedded revision `235e48ae091736a77d6748156c6f17803ef088c6`, `vcs.modified=false`, SHA-256 `2c079c4ac45fe400e1c2c3e5e44b54323f25aa1f15d387aae784fd773dc696f9`. Physical Windows runtime: `NOT RUN`.
- Full `go test ./...` and full `go vet ./...` were not rerun for this defaults-focused change; earlier full-suite evidence belongs to the prior code checkpoint and is not claimed as a new pass. Graphify is refreshed after this report change below.
- Earlier targeted regression evidence for the accepted v3 responder proof fix, CLI status mapping, candidate policy, and lab isolation remains applicable because the corresponding source is unchanged.

The mixed-version gate remains open because one Direct-only Invite direction did not establish a path and the Relay Auto fallback was not part of this matrix. The verified R2 provider flags resolved the earlier configuration blocker; R2 was not changed. This branch has not been merged. `main`, Freeze tags, force-push, release, and NAT.3 remain untouched.

## Final NAT.2 integration disposition — 2026-12-09

The user accepted the mixed-version findings and explicitly transferred the remaining Backward Connectivity Compatibility gate to NAT.8.2 Grand Challenge. The recorded matrix remains **3/4**, not PASS: the NAT.2 Ubuntu inviter → Freeze R2 Arch responder Direct-only path did not authenticate, and the separate late-retry responder-state overwrite remains a legacy Freeze R2 observation. Both items are required NAT.8.2 coverage. No additional WAN test, Relay validation, or NAT research was performed for this integration. Freeze R2 source, binaries, and tags were not modified; the unrelated R2 process on Pornaul was not touched.

The NAT.2 code checkpoint `235e48ae091736a77d6748156c6f17803ef088c6` passed the final full local validations before integration:

```text
GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go test -p 1 ./... -count=1  PASS
GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go vet -p 1 ./...       PASS
```

The branch was integrated into `main` by fast-forward after the full suite and vet passed. Documentation-only integration updates do not alter the tested Go source. Physical Windows runtime remains `NOT RUN`; this is not a public production release. NAT.3 has not started. See [`PROJECT_CONTEXT.md`](../PROJECT_CONTEXT.md) for the integrated architecture history, refs, and remaining gates.
