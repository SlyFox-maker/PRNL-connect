# KI-19 remediation — Interactive Invite v3 observation identity lifecycle

**Status:** RESOLVED; final validation passed on `feature/connectivity-core-remediation`.
**Branch:** `feature/connectivity-core-remediation`; merge/push are governed by the final validation task.
**Scope:** Replace the issuer's growing candidate-fingerprint map without changing v3 wire data, receiver retention, or session authorization.

## Finding and root cause

The previous `interactiveV3ObservationID()` serialized the entire `InviteCandidate`, hashed the JSON as a map key, and retained a random ID for each unique fingerprint. The map correctly avoided eviction that could make an unchanged fingerprint appear new, but stopped issuing identities after 256 fingerprints.

Repeated candidate collection could create distinct fingerprints without a new source observation. `ExpiresAt` is clamped to the particular Advanced Invite lifetime, so it changes as new Invites are created. In addition, literal listener and active relay-reservation candidates used collection-time `ObservedAt=now`. A workload repeatedly creating Invites could therefore grow the map and hit the fail-closed cap while source address and service state were unchanged. The diagnostic listener already had a special normalization for this issue.

The relevant source flow is `localInteractiveCandidateStateV3()` → `CreateAdvancedInviteContext()` → `interactiveV3ObservationID()`. The collector separately filters stale Identify, peer-assisted, AutoNAT, STUN, mapping, generation, socket, and relay-reservation candidates before they reach the v3 state. Identity generation is not used to bypass those checks.

## Design alternatives and decision

| Model | Assessment |
|---|---|
| Deterministic keyed identity | Selected. HMAC-SHA-256 with a random 32-byte process-local key removes per-candidate storage, keeps IDs stable for the same canonical source record within one process, and does not expose a plain hash of the endpoint. Domain separation isolates this use. The first 16 output bytes retain the existing 32-character lowercase hex wire representation. |
| Source-owned IDs | Strong lifecycle ownership, but would require coordinated changes across Identify, peer-assisted, AutoNAT, STUN, mapping, libp2p listener, and Relay source managers. The current bounded fix can reuse their existing evidence and generation checks without introducing parallel registries. |
| Generation-only identity | Rejected as a freshness proof. Network and socket generations invalidate candidates but do not mean a new observation occurred. Existing generations remain bound into the fingerprint. |
| Keep fail-closed map | Bounded and safe, but preserves the confirmed long-lived availability failure and does not solve repeated-collection fingerprint churn. |

The canonical fingerprint is the existing `InviteCandidate` JSON with `ExpiresAt` set to zero. `ObservedAt` remains included for actual observations (Identify, peer-assisted, AutoNAT, Distributed/External STUN, and port mapping), so a new source observation at the same endpoint receives a new identity. Only `listener`, `relay-reservation`, and `diagnostic` normalize `ObservedAt`: these are current local resources/hints, not timestamped remote observations, and their eligibility is rechecked against the live source during each collection. Address, source, claim, transport, family, network epoch, and socket generation remain bound to the identity.

No dependency, peer identity, profile, persistent file, session limit, validator, protocol version, or wire field changed. The HMAC key is ephemeral, fixed at 32 bytes, created once under `interactiveMu`, never persisted or transmitted. The former map already reused the same random observation ID across Invite sessions in one process; HMAC preserves that correlation scope. Different process keys prevent the same candidate from receiving a cross-restart stable ID, matching the previous process-local behavior.

## Freshness, replay, and security invariants

- The issuer retains no per-fingerprint identity map, so there is no cleanup or eviction path that can reissue a different ID for unchanged data during a process lifetime.
- Invite-local `ExpiresAt` changes do not create a new observation identity. Actual source timestamps and network/socket generations still change identity when the source evidence changes.
- Candidate collection continues to enforce source TTL, address policy, network generation, socket generation, and active Relay reservation state before identity generation. HMAC output is not evidence of freshness, reachability, public status, or trust.
- The receiver's v3 session stores each candidate payload and its monotonic deadline under the Observation ID. Repeating an identical Candidate Update does not extend the first deadline; reuse of an ID for different address/provenance bytes is rejected atomically. An expired candidate remains unusable after replay and wall-clock jumps while that session's retention state exists.
- Explicit Accept, expected Peer ID verification, signed transcript binding, update sequencing, proof checks, cancellation, and bounded dial behavior are unchanged.
- v3 remains timestamp-free. The receiver cannot infer the actual remote observation age, and `remote observation age = unknown` remains correct. After a receiver process restart, ephemeral session/replay state is lost; an unseen old offline Invite can be explicitly imported again, but is not treated as freshness evidence. A matching live issuer proof is still required to authenticate the session. This existing limitation is not solved by a keyed ID and remains documented.
- Listener or reservation disappearance and reactivation at the exact same endpoint within one still-active session has no separate source lifecycle generation today. Its current-state ID remains the same; the receiver's old deadline therefore fails closed until a new session. Do not claim the same-session reactivation path is refreshed.

## Bounds

Issuer identity state is constant-size: one 32-byte key plus transient HMAC/JSON buffers. It no longer grows with the number of candidate fingerprints and has no 256-entry candidate cap. Receiver state remains bounded by the existing maximum of 64 distinct candidate observations per session and existing global/per-peer session limits. This is a bounded lifecycle change, not a claim of unlimited v3 session/replay storage.

## Validation

Resource preflight found 21 GiB free on the system filesystem, 1.5 GiB currently available RAM, 5.0 GiB free swap, and 3.4 GiB free tmpfs. Existing Go caches were reused (`/home/sly/.cache/go-build`, `/home/sly/go/pkg/mod`); Go temporary build files were directed to task-owned disk-backed `/var/tmp/prnl-ki19-gotmp`. All compilation/test work used `GOMAXPROCS=1`, `GOMEMLIMIT=700MiB`, and `-p 1` where applicable.

- `gofmt` — passed for modified Go files.
- `go test -p 1 ./internal/node -run '^TestInteractiveV3(ObservationIdentity|RepeatedCandidateUpdateCannotRenewExpiredObservation)' -count=1` — passed. Covers 4096 distinct identities (well above the old limit), identity stability after churn, envelope-expiry normalization, new Identify observation at the same endpoint, metadata/generation changes, current-resource normalization, separate process keys, concurrent initialization, and replay of an expired same-session candidate after a wall-clock jump.
- `go test -p 1 ./internal/node -run '^(TestInteractiveV3.*|TestAdvancedInviteCollectorUsesFreshIdentifyEvidenceAndInvalidatesOldGeneration)$' -count=1` — passed. This includes v3 consent/proof/update/replay/restart, direct and relay integration fixtures, generation invalidation, and collector freshness.
- `go test -race -p 1 ./internal/node -run '^TestInteractiveV3Observation(Identity|ID)' -count=1` — passed for the changed shared key initialization and identity path.
- `go vet -p 1 ./internal/node ./internal/invite` — passed.
- One bounded production `local-v3` Automation CLI/IPC harness cycle — passed both pinned and unpinned isolated-profile scenarios. Direct QUIC authenticated, Control synchronization, bidirectional Ping and Chat succeeded; Candidate Update required approval; cancellation preserved the connection; harness-owned Cores stopped with zero leftover processes. Relay, mapping, Distributed/External STUN, and Hole Punching were disabled. Real 90-minute session expiry was not awaited; fake-clock tests cover local expiry.
- No full Go suite, WAN/SSH, Windows runtime, cross-build, or system-clock experiment was run. No dependency changed.

### Final validation checkpoint

- Resource preflight: 21 GiB free on `/` and `/var/tmp`, 3.3 GiB free on tmpfs, 1.5–1.8 GiB available RAM and about 5 GiB free swap. Existing persistent Go caches were reused; task build temp files used disk-backed `/var/tmp/prnl-final-validation.ZHfEMN/gotmp`. Build/test parallelism was one.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-final-validation.ZHfEMN/gotmp go test -p 1 ./... -count=1` — PASS; `internal/node` 276.046 s, all packages passed.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-final-validation.ZHfEMN/gotmp go vet -p 1 ./...` — PASS.
- `go test -race -p 1 ./internal/node -run '^(TestInteractiveV3SessionViewReportsCheckLifecycle|TestInteractiveV3Observation.*|TestInteractiveV3RepeatedCandidateUpdateCannotRenewExpiredObservation)$' -count=1` with the same resource environment — PASS (1.141 s).
- Production Automation CLI/IPC `local-suite` — PASS with isolated profiles, authenticated Direct connection, Control, bidirectional Ping, Chat/ACK/hash verification, and zero leftover harness processes. The source change since that run was limited to the v3 session snapshot and harness readiness gate; `local-suite` exercises the unchanged v2 path.
- Production Automation CLI/IPC `local-v3` — PASS in pinned and unpinned scenarios using the binary built from source checkpoint `76bc33f002f1486c70fa34f8b0acb5907873b33b`. Both authenticated over Direct TCP/Noise, synchronized Control, passed bidirectional Ping and Chat SHA-256 checks; Candidate Update was explicitly approved, cancellation preserved the active connection, temporary profiles were removed and leftover process count was zero. Run duration 8.4 s. Real 90-minute expiry was not awaited; existing fake-clock regressions cover expiry.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-final-validation.ZHfEMN/gotmp go build -p 1 -buildvcs=false -trimpath -o /var/tmp/prnl-final-validation.ZHfEMN/pornaul-linux-amd64 ./cmd/pornaul` — PASS; 43,511,292 bytes, SHA-256 `1e00dae9d846684c1ea39c05763f0e37b8cbc2b8ee35c026e234d59d94e6d07b`.
- `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=700MiB GOTMPDIR=/var/tmp/prnl-final-validation.ZHfEMN/gotmp go build -p 1 -buildvcs=false -trimpath -o /var/tmp/prnl-final-validation.ZHfEMN/pornaul-windows-amd64.exe ./cmd/pornaul` — PASS; PE32+ x86-64 console executable, 43,758,592 bytes, SHA-256 `08e7781cde0ccce3d6b90025f1da51bafbbd7be7180c1b93b38e192eed8e91d8`. This is cross-build evidence, not Windows runtime validation.
- `git diff --check` — PASS for the final documentation/source diff.
- Project-local Graphify scope check and rebuild — PASS; freshness CURRENT over 253 inputs, graph has 3,795 nodes / 10,464 edges / 200 communities. The local HTML visualization is generated under ignored `graphify-out/` and is not part of the Git publication.
- The first local-v3 run after KI-19 source changes failed before Candidate Update. Its sanitized error fingerprint matched the existing guard text `no active, confirmed v3 session is available for candidate update`. The production session snapshot did not expose whether background checks were still running, so the harness could not wait on the actual lifecycle condition.
- A local-only `checks_running` field was added to the existing InteractiveSession view and the production Automation CLI harness now polls that field until false (bounded at 10 seconds) before creating the Candidate Update. It does not extend candidate or session lifetime and does not change signed or wire data. This addresses the eligibility timing race without changing production connectivity behavior.

## Review state and remaining limits

KI-19's 256-fingerprint issuer-capacity failure and false fingerprint churn are resolved. The timestamp-free protocol's accepted ephemeral restart behavior, unknown remote observation age, and same-endpoint resource reactivation within an active session remain limitations. The `checks_running` addition is local IPC/snapshot readiness metadata only; it is not a v3 wire field. WAN, Windows runtime, DCUtR, and clock limitations remain open. No WAN/SSH, physical Windows, system-clock, or long-term recovery experiment was run in this final validation task.
