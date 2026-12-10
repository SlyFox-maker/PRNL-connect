# NAT.3 final Core integration and WAN validation

**Date:** 2026-12-10 (corrective addendum appended)
**Accepted continuation:** `b536741e4102adf1c3d24340c93110834cc1b660`
**Original report checkpoint:** `83db4e76a222f5fc32a9e03c4a204b8e591bc6af` (historical results retained below)
**Branch:** `feature/nat-3-distributed-coordination`
**Current code checkpoint:** `7fe1cf599dde251e7a7750be43190b9bd0415a0e`. The v4 outcome in the original report was superseded by two current-code direct v4 passes documented in the corrective addendum. NAT.3 remains unmerged; NAT.4 was not started.

## Scope and safety

This checkpoint adds a real-Core multi-coordinator integration regression and completes the authorized two-device WAN comparisons. It does not change production Go code, `main`, Freeze R2, its tags, network policy, firewall, routes, or user profiles. WAN tests used isolated task-owned profiles and only the two approved devices. Own Cores were stopped through the Automation CLI/IPC; no unrelated process was stopped.

No independent third WAN coordinator or relay endpoint was available. Therefore the two-device v4 runs do not validate distributed coordinator failover over WAN. Multiple processes on either device were not treated as an independent third network point. The successful local integration test uses real libp2p Hosts on loopback and a test-only connection gater to deterministically make one coordinator unavailable and keep the direct target path closed until grant receipt; this is Core lifecycle evidence, not NAT or WAN evidence.

The standard Linux binaries were SHA-keyed, had their embedded revision verified, reported `vcs.modified=false`, and contained no lab-only interface markers:

| Runtime | Embedded revision | Binary SHA-256 | Build note |
|---|---|---|---|
| NAT.3, Arch | `83db4e76a222f5fc32a9e03c4a204b8e591bc6af` | `0e2d553f62980b7f4abede750faac9a6db71c156b44d885be132ea73ec951a01` | Standard Linux/amd64, CGO disabled, Go 1.27.3 |
| NAT.2, Ubuntu | `0d21391ba2c00d25a50f4ba86e138ee39c2e2478` | `9a01b99a67e6e1da7b4bb3d90bf0ab65afc510ef4a296595f69b0792e24a07ab` | Standard Linux/amd64, Go 1.27.4 |
| Freeze R2, Ubuntu | `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4` | `8c80abf877ed767881df2cf8e5275d6bee5d075444ff4117d283226843a60a2f` | Standard Linux/amd64, Go 1.27.4; unchanged comparison build |

The local and remote Go patch versions differ, so this is not a compiler-identical comparison. No binaries, identities, addresses, Peer IDs, Invite/Accept values, or test Chat payloads are included in Git or this report.

Both WAN peers used internal STUN Auto, External STUN Auto, and Russian-provider denial; port mapping was disabled for the matched runs. `stun status` confirmed `DenyRussian=true` and `AllowRussian=false`. Fresh external endpoint observations were present when the v3 Invites were created (two on the NAT.3 side and one on the remote side in the checked runs). These were observations, not reachability proof. Provider addresses are omitted. External STUN reveals the source public IP/UDP endpoint and request timing to the provider; the approved default policy and opt-out are documented in `AGENTS.md`.

## Multi-coordinator Core/Host integration

**Result: PASS** for the tested failover and all-unavailable lifecycle.

`internal/node/interactive_v4_multi_coordinator_test.go` starts four real Core Nodes/Hosts: two participants and two opted-in coordinators. The generated v4 Invite is asserted to contain two distinct signed coordinator entries. In the failover case the first coordinator is closed and denied, while the test-only target-path gate stays closed until the second coordinator delivers the session-bound grant. The target path then authenticates Direct QUIC; the initiator completes target proof; both directions verify Control identity, Ping, and acknowledged Chat. The common check deadline is respected and coordinator attempts remain within the three-attempt cap.

The all-coordinators-unavailable case ends at the shared 12-second test context, establishes no target connection or proof, and verifies both worker paths stop. This does not verify alternate-coordinator Recovery after a network change, nor cancellation of an in-flight remote grant RPC after a real WAN target connection.

Commands run on checkpoint `83db4e76a222f5fc32a9e03c4a204b8e591bc6af`:

```text
GOMAXPROCS=1 GOMEMLIMIT=1GiB go test -p 1 ./internal/node -run '^TestInteractiveV4(MultiCoordinatorFailoverCoreIntegration|AllCoordinatorsUnavailableTerminatesOnDeadline)$' -count=1 -v  PASS
GOMAXPROCS=1 GOMEMLIMIT=1GiB go test -race -p 1 ./internal/node -run '^TestInteractiveV4MultiCoordinatorFailoverCoreIntegration$' -count=1 -v  PASS
GOMAXPROCS=1 GOMEMLIMIT=1GiB go test -p 1 ./internal/node -run '^TestInteractiveV4' -count=1  PASS
GOMAXPROCS=1 GOMEMLIMIT=1GiB go test -p 1 ./cmd/pornaul -run '^TestInteractiveInviteV4AutomationCLIAndIPCUsesConnectURL$' -count=1 -v  PASS
GOMAXPROCS=1 GOMEMLIMIT=1GiB go test -p 1 ./internal/coordination -count=1  PASS
```

Full-suite, full-vet, and Linux/Windows cross-build evidence from the prior NAT.3 validation remains applicable because production Go code is unchanged. The new test file and this documentation checkpoint are not evidence of physical Windows runtime; Windows runtime is `NOT RUN`.

## WAN result matrix

The identity confirmation step compared the complete signed Peer IDs internally. The report records only whether those comparisons matched.

| Pair / Invite direction | Result | Evidence and boundary |
|---|---|---|
| NAT.3 Arch invites NAT.3 Ubuntu, v4 | `TIMEOUT` for target connection; `INCONCLUSIVE` for multi-coordinator WAN | Candidate observations were available and signed identity/consent steps completed. The bounded checks ended `unreachable`; no authenticated target connection or proof, so Ping/Chat were skipped. The run had no independent coordinator or public Relay endpoint. Arch→Ubuntu was repeated once after refreshing observations with the same result. |
| NAT.3 Ubuntu invites NAT.3 Arch, v4 | `TIMEOUT` for target connection; `INCONCLUSIVE` for multi-coordinator WAN | The reverse Invite/Accept role was exercised with exact identity confirmation. No authenticated target connection or proof resulted; Ping/Chat were skipped. No multi-coordinator endpoint was present. |
| NAT.3 Arch invites NAT.2 Ubuntu, v3 | `TIMEOUT` / `INCONCLUSIVE` | The v3 Invite and signed Accept passed validation and the expected identity matched. Bounded direct checks ended `unreachable` after six attempts; no authenticated connection or proof, so applications were skipped. |
| NAT.2 Ubuntu invites NAT.3 Arch, v3 | `PASS` | Direct QUIC, exact expected Peer ID, authenticated session, and completed initiator proof. Bidirectional Ping and acknowledged Chat passed. A controlled disconnect recovered Direct QUIC in 1.031 s. The older NAT.2 CLI used its supported explicit v3 import/accept commands; this was not a wire-format failure. |
| NAT.3 Arch invites Freeze R2 Ubuntu, v3 | `TIMEOUT` / `INCONCLUSIVE` | Freeze R2 validated the Invite and exact signer identity and explicitly accepted it. NAT.3's bounded checks ended `unreachable` after six attempts; no authenticated connection or proof, so Ping/Chat were skipped. This single result does not isolate a NAT.3 regression from path conditions. |
| Freeze R2 Ubuntu invites NAT.3 Arch, v3 | `PASS` | Direct QUIC; the expected Peer ID matched on both Cores. Freeze R2 initiator reported authenticated session and completed proof. NAT.3 responder reported `response_sent_peer_receipt_unknown`, which is the existing v3 responder receipt semantics, not a failed initiator proof. Control was ready on both sides. Bidirectional Ping passed (about 254.5/251.5 ms); Chat was acknowledged and present in both task histories. After a controlled disconnect Direct recovered in 0.631 s; post-recovery Ping passed both ways (about 276.7/251.4 ms). |

The NAT.3↔NAT.2 and NAT.3↔Freeze R2 v3 role pairs each produced one successful and one unsuccessful direction. Neither pair is a full backward-compatibility PASS. The known NAT.2 Ubuntu→Freeze R2 Arch case was not repeated; it remains assigned to NAT.8.2. No Relay validation was performed.

### v4 WAN limitation

The v4 WAN roles exercised the two authorized devices and the existing direct checks, but neither device had an independent, authenticated alternate coordinator available. The local two-coordinator Core integration above passes, while the WAN coordinator/Relay path is `NOT RUN`. Therefore the v4 `unreachable` outcomes do not disprove the coordinator failover implementation and do not prove that two NATs can connect without a third reachable route.

## Runtime, cleanup, and remaining evidence

- The local available memory varied around 0.9–1.0 GB with about 5.2 GB swap free at preflight. Runs were sequential and used existing binaries/caches. Memory PSI later rose to `avg10=8.95` after the task-owned Cores had stopped; its source was not attributed. No fixed 1 GiB gate was used. The global `/proc/vmstat` `oom_kill` counter was 0 at the post-run observation; the expected cgroup OOM counter file was unavailable, so no per-task counter claim is made.
- `wait peer-connected` returned IPC EOF at its deadline during a failed v4 run; bounded `connections` and `session status` polling supplied the final state. This is an observed CLI timeout-reporting anomaly, not a confirmed connectivity defect.
- Two failed v4 foreground processes did not exit after the stop request and required termination after exact binary/profile ownership was verified. The successful v3 pairs stopped cleanly. This one-off v4 shutdown anomaly was not reproduced as a source-level defect and remains a lifecycle item for the Grand Challenge; no unrelated process was signaled.
- WAN results are individual path outcomes on one device pair, not statistical measurements or a claim about other NAT hardware. Candidate freshness, Direct/Relay classification, authentication, and proof are reported separately.
- No third WAN point, WAN coordinator failover, WAN Relay-assisted coordination, alternative-coordinator Recovery, broad NAT matrix, WAN DCUtR, or physical Windows runtime was tested (`NOT RUN`).

## Final disposition

The branch contains NAT.3 and the final Core/Host integration regression, with no production behavior change in this validation checkpoint. The local failover contract is covered; WAN v3 compatibility is partial and v4 distributed coordination remains unvalidated without an independent coordinator. The feature branch is prepared for merge review but is not merged. `main`, Freeze R2 source/tags, and Data Plane checkpoints remain unchanged. NAT.4 remains not started.

Required follow-up remains in the Grand Challenge: reproduce and explain failed v3 directions under matched baselines; provide an independent third WAN coordinator/Relay point for v4; validate v4 alternate-coordinator Recovery and in-flight cancellation; extend heterogeneous NAT fixtures; and investigate the one-off headless process-exit anomaly. Do not infer physical NAT behavior from the approximate lab model.

## Corrective addendum — current v4 directions and v3 proof-state fix

**Date:** 2026-12-10 (America/Mexico_City)
**Code checkpoint:** `7fe1cf599dde251e7a7750be43190b9bd0415a0e`
**Branch/ref:** `feature/nat-3-distributed-coordination`; local and origin SHA matched at this code checkpoint before documentation updates.
**Scope:** finish NAT.3 v4 Invite direction checks and resolve/report observed defects. Per the user's latest steering, no further mixed-version matrix, Relay validation, or NAT research was run.

### Confirmed v3 responder state defect and correction

A late additional authenticated transport could unconditionally replace the responder's already-advanced proof state with a pre-proof “awaiting initiator proof” state. This was a lifecycle/diagnostic state regression; it did not relax or replace proof verification. The fix preserves responder `proof response sent · peer receipt unknown` and initiator `session authenticated` states when the transport-authenticated callback runs again. Regression coverage extends `TestInteractiveV3ImportConsentConnectionAndOnlineProof` to apply that late transition and assert no rewind.

Validation on the code checkpoint:

```text
GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 ./internal/node -run '^TestInteractiveV3ImportConsentConnectionAndOnlineProof$' -count=1  PASS
GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -race -p 1 ./internal/node -run '^TestInteractiveV3ImportConsentConnectionAndOnlineProof$' -count=1  PASS
GOMAXPROCS=1 GOMEMLIMIT=512MiB go test -p 1 ./... -count=1  PASS
GOMAXPROCS=1 GOMEMLIMIT=512MiB go vet -p 1 ./...  PASS
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -trimpath -buildvcs=true ./cmd/pornaul  PASS
```

The Windows cross-build reports embedded `vcs.revision=7fe1cf599dde251e7a7750be43190b9bd0415a0e` and `vcs.modified=false`; physical Windows runtime is `NOT RUN`. The Windows binary SHA-256 is `0a6d62e72ff4262eb8a2bc54e6b7f27a607fbf106fdaf73d8077362722e5cb5a`.

Freeze R2 was not modified and retains its legacy responder state transition; the old code behavior remains a Grand Challenge observation. No additional mixed-version run was performed after the user stopped that matrix.

### Current-code NAT.3 v4 direct WAN results

Both authorized devices used fresh short task-owned profiles, standard binaries built for the exact checkpoint, External STUN Auto with Russian providers denied, port mapping disabled, and the existing Relay Auto policy. No coordinator or Relay path was involved. Each was a direct two-device Genesis run, not a distributed-coordinator WAN test.

| Invite direction | Result | Evidence |
|---|---|---|
| Arch Mexico → Ubuntu Russia | `PASS` | Expected full Peer IDs were confirmed at identity prompts; initiator reached `session authenticated`; responder reported `proof response sent · peer receipt unknown` (correct responder semantics). Direct QUIC IPv4; Control ready. Ping passed both ways (~262.7 ms / ~261.7 ms); acknowledged Chat delivered both ways. |
| Ubuntu Russia → Arch Mexico | `PASS` | Expected full Peer IDs confirmed; initiator `session authenticated`; responder `proof response sent · peer receipt unknown`. Direct QUIC IPv4; Control ready. Ping passed both ways (~270.0 ms / ~264.6 ms); acknowledged Chat delivered both ways. |

Both runs used two bounded candidate attempts on the inviter and three and four attempts respectively on the responders. Candidate counts were three per side. These two successful runs do not establish a general success rate or explain NAT behavior outside this device pair. A prior single reverse-direction timeout on checkpoint `3387078` was not reproduced in these current runs; it is not attributed to NAT/ISP without evidence.

| Standard Linux runtime | SHA-256 | Build/source evidence |
|---|---|---|
| Arch local | `0f17e9227624fcbde788c0da6bd0daaaefebdbee15d6c492ebb0d72253ac49b1` | revision `7fe1cf599dde251e7a7750be43190b9bd0415a0e`, `vcs.modified=false` |
| Ubuntu remote | `878d698ef0793b624c9ac495c0e40c4bb9a6188e8c7c57351e368ee1f98e28d5` | native build from exact revision `7fe1cf599dde251e7a7750be43190b9bd0415a0e`, `vcs.modified=false` |

The task-owned Core processes were stopped using the Automation CLI. Available OOM counters remained zero; no panic/fatal matches appeared in available logs. An earlier local foreground Core was lost when its IDE shell exited; this was classified as `daemon_unavailable`/process setup, not a connectivity failure. No unrelated process or profile was touched. No v4 Recovery, WAN coordinator failover, Relay path, or third-party WAN point was tested. No WAN, SSH, or external probes were run beyond the authorized PRNL Core traffic and approved non-Russian External STUN.

### Current disposition

Current-code v4 Direct Genesis is `PASS` in both Invite directions on the tested pair. Multi-coordinator WAN failover remains `NOT RUN`. The previously recorded mixed-version results remain partial and historical; this report does not claim mixed-version compatibility is closed. The feature branch remains unmerged, Freeze R2 and its tag remain unchanged, Data Plane refs remain untouched, and NAT.4 is not started.
