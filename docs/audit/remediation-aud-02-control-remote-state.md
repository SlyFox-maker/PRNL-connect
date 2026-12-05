# AUD-02 remediation — bounded Control remote State lifecycle

**Status:** RESOLVED; final validation passed on `feature/connectivity-core-remediation`.
**Scope:** `feature/connectivity-core-remediation`; final merge/push status is recorded in the handoff and final report.
**Finding:** `control.Service.remote` retained each validated remote declaration for the entire process lifetime, with neither a disconnect cleanup path nor a hard map capacity.

## Root cause and ownership

`control.Service` owns the process-local `remote` map and `RemoteState()` API. Incoming declarations are accepted only after the existing Control message validator verifies that the declared Peer ID matches the authenticated libp2p stream. The old map had no lifecycle hook or cardinality limit. Separately bounded request-rate metadata did not bound this cache.

The live cache is consumed by `internal/node` policy and coordination code: Relay policy, clock observations, state propagation, reachability processing, Recovery, STUN selection, interactive invite checks, and the connected-peer coordinator count in `Node.Snapshot()`. `Node.CachedControlState()` is a pass-through API. TUI, CLI, and profile-local IPC read the Core Snapshot; they do not own this cache. Offline peer details remain in the bounded persistent Peer Registry, not `RemoteState()`.

`internal/node.registry` owns the separate authenticated Registry record and its revision/incarnation high-water. Node startup configures a read-only admission check from that Registry; Node shutdown closes the Control service. Clearing live state does not remove Peer Registry records, route revision data, Recovery history, or profile data.

## Bounded lifecycle

- `MaxRemoteStateCacheEntries` is 256. This matches the existing bounded Peer Registry/request-metadata scale and is a defensive cache ceiling, not a claim that 256 simultaneous peers is a supported production target.
- State is retained while at least one authenticated libp2p connection to that peer remains open. Control tracks active connection IDs per peer; closing one of several connections leaves State available.
- The last connection close removes the live State. A duplicate close or a delayed close from an older connection ID cannot clear state learned on a newer connection.
- Stream handlers bind admission to `stream.Conn()` and its authenticated remote Peer ID and connection ID. An already-closed, untracked, or superseded connection cannot repopulate the cache. Admission also fails after `Service.Close()`.
- A new process incarnation may reset the remote revision as before. Within one incarnation, the existing monotonic revision check remains. After disconnect clears the map entry, the Registry high-water check rejects an older same-incarnation replay.
- When the cache is full, a new State entry is not stored and no arbitrary map entry is evicted. The authenticated stream remains usable and the validated declaration callback still reaches the separate Registry/synchronization path. A later disconnect can free a slot. Existing cached peers can continue updating their entry.
- `Fetch` can return its validated response to the caller even if the cache is saturated; it does not imply that the response was retained as live cache state.
- `RemoteState()` deep-clones all slices and nested Reachability/STUN data. The cache Snapshot exposes only aggregate current/capacity/rejection/cleanup counters.
- Shutdown unregisters the Control-owned network notifier and clears live state/connection IDs before the host is closed. No worker or goroutine was added.

The active connection-ID index is proportional to actual open libp2p connections and is released by disconnect callbacks or shutdown; it is not a history of disconnected peers. Live connection count remains subject to the host's existing Resource Manager. No separate historical State database or TTL was added: the state is live only while authenticated connectivity exists.

## Wire, trust, and compatibility

No Control JSON message, protocol ID, size limit, authentication rule, IPC protocol version, dependency, key material, profile format, or route protocol changed. Declared roles, capabilities, and addresses retain their existing untrusted-claim semantics. The cache does not establish reachability or a route. Capacity rejection is local storage admission, not a peer ban or protocol refusal.

## Validation

Regression coverage includes hard saturation beyond 256, non-disruptive rejection, last-disconnect cleanup, retention with multiple connection IDs, late old-handler rejection after reconnect, rejection without an active connection, revision high-water after cache eviction, process-incarnation reset, nested clone isolation, concurrent accept/read/open/close/shutdown, and real two-Node disconnect/restart/reconnect while checking Registry preservation. Existing Relay Control, reachability propagation/shutdown, and three-node discovery/Ping tests were also rerun.

The fixed synthetic saturation workload used 268 unique test identities and states:

| Measure | Result |
|---|---:|
| Cache capacity | 256 entries |
| Stored / rejected at saturation | 256 / 12 |
| Entries after one final disconnect | 255 |
| Entries after admitting one previously rejected peer | 256 |
| Disconnect clears | 1 |
| Go `TotalAlloc` delta during the cache workload | 376,792 bytes |
| Go `HeapAlloc` delta at workload end | 376,792 bytes |

These are one local synthetic test-run measurements, including bounded test-state copies and map bookkeeping. They are not a production memory-per-peer estimate, supported peer-count claim, or long-term churn benchmark.

Validation performed with the existing persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=700MiB`, and `-p 1`:

- `go test -p 1 ./internal/control -count=1` — PASS.
- Targeted `internal/node` lifecycle, Registry high-water, Relay Control, reachability propagation/shutdown, and three-node discovery/Ping tests — PASS.
- `go test -race -p 1 ./internal/control -run '^TestRemoteState(Cache|Concurrent)' -count=1` — PASS.
- Targeted Node lifecycle Race Detector test — PASS.
- `go vet -p 1 ./internal/control ./internal/node` — PASS.
- One production Automation CLI/IPC `local-suite` harness cycle with isolated temporary profiles — PASS: readiness, invite create/import/accept, authenticated Direct QUIC, Control synchronization, bidirectional Ping and Chat, and cleanup. The harness reported zero leftover processes; it retained its temporary profile and token files, which were then explicitly removed with the task-owned work directory. The temporary binary was also removed. The harness used the existing displayed app version `0.5.15`; this test validates the local CLI/IPC lifecycle path, not release-version metadata.
- `git diff --check` — PASS.

No full repository suite, WAN/SSH test, Windows runtime test, or cross-build was run. The synthetic test and single local CLI cycle do not establish long-duration or production-scale capacity.

## Limitations and review status

The cache is intentionally unavailable for offline consumers after the last disconnect; those consumers must use Registry metadata with its own freshness and trust rules. When the 256-entry live cache is saturated, new peers' State is not available through `RemoteState()` until a slot opens, although validated declarations can still be processed by the bounded Registry path. The existing Registry cap/retention policy remains independent. KI-19 observation identity lifecycle and all WAN, Windows, DCUtR, and clock gates remain open.

**AUD-02 is resolved.** It does not close unrelated WAN, Windows, DCUtR, clock, or long-term recovery validation gaps, and it does not authorize a release or v0.6 implementation.
