# NAT.1 — Connectivity Evidence and Peer Intelligence

## Checkpoint

- Branch: `feature/nat-1-connectivity-evidence`
- Base: Alternative Connectivity Research checkpoint `832bcc62fb2927463696c9a1d827ccab405794d5`
- Stage: NAT.1 implementation and local validation
- Scope: local evidence collection for existing Core connections and bounded attempts
- NAT.2: not started; requires separate authorization

NAT.1 creates a local information base for later per-peer connectivity decisions. It does not add a candidate exchange, traversal protocol, transport, active probe, or adaptive selector. The existing Host, Recovery worker, Registry, Control Protocol, DHT, Relay and DCUtR owners remain in place.

## Architecture audit

| Existing owner | Data already available | NAT.1 disposition |
|---|---|---|
| `NATBehaviorProfile` / `natBehaviorProfiler` | Bounded local mapping samples, family/transport, socket and network generations, conservative classification, peer-assisted rejection counters, and direct success counts | Extended with bounded per-peer path, attempt, and DCUtR evidence. It remains in-memory and diagnostic; it is not a shared NAT classification. |
| Peer Registry | Per-peer unverified addresses, routing hints, and bounded `LastSuccessfulAddresses` | Left unchanged. A successful address remains a historical dial hint, never a current reachability result. |
| Reachability manager | Identify and authenticated peer-assisted observations keyed by observer Peer ID and address, with provenance, destination, direction, transport, socket and network generations | Reused and extended with derived expiry/freshness in snapshots. Peer-assisted freshness starts at local receipt after the remote timestamp passes validation. |
| Endpoint Reuse | Recent successful direct remote addresses are ranked for that peer by Recovery | Left as the existing optimization. NAT.1 adds the actual local/remote path context to the in-memory profiler without changing persistence or dial ranking. |
| Recovery | One cancellable worker, per-peer retry state, selected strategy and transport, bounded parallel attempts and categorized errors | Records bounded failure categories for ordinary direct, refreshed-address, coordinated QUIC and final Recovery attempts. An aggregate failure has no endpoint when no single endpoint can be attributed. |
| Coordination | Signed, expiring candidate offers over an authenticated connection; candidate source and generations | Left unchanged. An offer remains a candidate and does not create connectivity evidence until a libp2p connection succeeds. |
| DCUtR tracer | Per-peer counters and a latest display status distinguish ordinary direct dialing from tracer-confirmed hole punching | Stable tracer outcomes are added as separate per-peer records. Raw tracer error text is not copied into evidence. |
| Connection lifecycle | Authenticated libp2p `ConnectedF` callback exposes target Peer ID, negotiated transport, local and remote multiaddresses and connection direction | The primary source for successful path evidence. The remote public key must derive the reported Peer ID before the sample is accepted. A circuit address is classified as Relay. |
| Interactive Invite v3 | Signed and transcript-bound candidates, local candidate generation, a bounded dial budget, explicit consent and authenticated transport proof | Existing behavior is unchanged. Failed direct, Relay, and overall v3 attempts can add bounded category-only evidence. Successful paths are captured by the common connection callback. |

## Evidence model

`NATBehaviorProfile.PeerConnectivity` contains the most recent 8 diagnostic records to keep local IPC diagnostics bounded. The in-memory history is capped at 128 records total and 8 per Peer ID. Evidence freshness expires after 30 minutes; expired records remain explicitly stale history until bounded eviction or Core shutdown. Core shutdown clears this history.

Records carry the Peer ID, evidence type and source, transport when exposed, address family, local and remote multiaddresses for authenticated paths, socket/listener provenance and generation when identified, network generation, local observation time and expiry, authentication status, Direct/Relay classification, outcome, DCUtR result, direction and a bounded failure category. Failed attempts do not claim one endpoint unless the underlying API provides an attributable endpoint.

`Fresh` means the timestamp is inside its TTL and the recorded network and known socket generations match the current snapshot. It does not mean the endpoint is currently dialable or that a connection remains open. The active Neighbor Registry is still the source of live connection state. Stale, expired and prior-generation records are diagnostic history only.

Current socket generations are derived from the existing shared QUIC socket and TCP listener identification. When a transport does not expose an identifiable listener/socket, the endpoint and transport can still be recorded but the socket ID/generation remain empty. No generation is guessed. The current libp2p host does not replace its listening socket in place; if that lifecycle changes, the adapter must supply the replacement generation before old evidence can be used as fresh.

The Registry’s persisted successful address list, Recovery retry state, `ObservedExternalAddress` map and candidate stores retain their current responsibilities. NAT.1 does not add a second persistent registry or copy candidate claims into success history.

## Peer-reflexive observations and trust

| Fact | Source and meaning | Reachability status |
|---|---|---|
| Third-party or routing hint | Registry/DHT or an invitation claim about an address | Unverified candidate; it is not copied into success evidence. |
| Identify observation | An authenticated connected peer reports the local endpoint it sees | Stored against that observer Peer ID with `identify` provenance; unconfirmed. |
| Peer-assisted observation | A directly connected authenticated target reports the local endpoint it sees over the existing Control request | Stored against that target Peer ID with `peer-assisted` provenance, actual path/socket context and local receipt time; unconfirmed and short-lived. |
| Authenticated connection | The libp2p lifecycle callback reports a connection and the remote public key matches the target Peer ID | Successful Direct or Relay path evidence for that specific peer and path. |
| DCUtR result | A stock libp2p event tracer reports coordination, attempt, success, failure or setup failure | Stored as a separate tracer fact. Ordinary Direct success is explicitly not DCUtR success. |

The endpoint observation is not an ICE peer-reflexive candidate and does not prove that the observed endpoint is reachable from another network. NAT.1 adds no Control message, wire field, protocol ID or signed candidate update. Interactive Invite v3 signatures and transcript rules are unchanged.

## Security, lifecycle and resource limits

- All new evidence is local process memory and local diagnostics. It is not added to Control State, Registry persistence, DHT records, route gossip, or event logs.
- Endpoint strings are bounded. Peer IDs are decoded before storage; successful connection samples also verify that the remote public key derives the reported Peer ID.
- Failure records contain normalized categories only; raw dial, protocol, address and tracer error strings are not stored in the new evidence list.
- Histories, per-peer records, endpoint strings and snapshot output have hard caps. The new summary stays small relative to the 64 KiB local IPC frame limit; the existing NAT sample and peer-assisted diagnostic bounds remain in effect.
- Evidence timestamps are taken locally after a peer-assisted response passes remote timestamp validation. Local `time.Time` values retain monotonic clock data for in-process age checks. Signed invite/candidate timestamps are not changed.
- Network or socket generation mismatch makes evidence stale. TTL and bounds limit retention. Core shutdown clears the profiler state after the Host has stopped producing connection callbacks.
- No worker, Host, Recovery owner, dependency, transport or external request was added.

## New information now available to Core

For a specific Peer ID, the Core can now locally inspect recent authenticated Direct and Relay paths with their transport, address family, local and remote endpoint, direction, listener/socket provenance, network/socket generation and expiry. It can also inspect bounded category-only failures from Recovery, coordination and Interactive Invite v3, plus tracer-confirmed DCUtR outcomes. Existing Identify and peer-assisted observations expose their target observer, provenance and generation, and now report derived freshness and expiry.

This information is diagnostic input for a future selector only. NAT.1 does not make the selector choose a better route, does not infer global NAT behavior from one connection, does not promote a candidate, and does not change Recovery decisions. Historical success remains evidence about a prior path, not proof of present reachability.

## Architecture preparation only

The evidence record uses a bounded transport identifier rather than a QUIC-only enum, so a future TCP, WebSocket or other adapter can report its transport and path type through the same local model. No such adapter is implemented here. A future adapter must still bind to the same PRNL Peer ID authentication policy, identify its own socket/path provenance, honor cancellation and generation changes, and report Direct versus Relay/proxy accurately.

The current Control endpoint observation and libp2p connection callback do not expose a full ICE candidate-pair lifecycle, consent freshness, trickle updates, or a peer-reflexive nomination hook. NAT.1 does not simulate those semantics. It also does not add TCP hole punching, WebRTC, WSS, a TURN service, QUIC NAT Traversal, port prediction, or a new signaling exchange.

## Validation record

Resource checks before package validation and cross-builds found at least 21 GiB free on the source/cache filesystem, at least 2.4 GiB available RAM, and 9 GiB swap; `GOMAXPROCS=1`, `-p 1` and `GOMEMLIMIT=1200MiB` were used for Go commands. Existing Go caches were reused.

Commands and results:

- **PASS — targeted node regressions:** `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 -count=1 -run 'Test(PeerConnectivity|PeerReflexiveObservation|PeerAssistedObservationUsesOnlyAuthenticatedDirectPeer|PeerAssistedQUICObservationRequiresCurrentSharedSocket|InteractiveV3DirectTCPProof|InteractiveV3ProofOverRelayCircuit|InteractiveV3NetworkGenerationInvalidatesLocalCandidateSnapshot|InteractiveV3CancelStopsChecksWithoutRevivingSession|InteractiveV3DirectBudgetFallsBackToRelay|RecoverySuccessfulEndpointHistoryUsesBoundedAge|RecoveryRankerPrefersRecentSuccessfulEndpoint)' ./internal/node`
- **PASS — targeted Race Detector:** `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -race -p 1 -count=1 -run 'Test(PeerConnectivity|PeerReflexiveObservation|PeerAssistedObservationUsesOnlyAuthenticatedDirectPeer|PeerAssistedQUICObservationRequiresCurrentSharedSocket|InteractiveV3CancelStopsChecksWithoutRevivingSession|InteractiveV3DirectBudgetFallsBackToRelay)' ./internal/node`
- **PASS — local IPC/diagnostics compatibility:** `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 -count=1 -run 'TestNATProfileIsAvailableThroughLocalControlAndDiagnostics' ./cmd/pornaul`
- **PASS — vet:** `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go vet -p 1 ./...`
- **PASS — Linux cross-build:** `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -p 1 ./...`
- **PASS — Windows cross-build:** `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -p 1 ./...`
- **PASS — source whitespace:** `git diff --check`; changed Go files were formatted with `gofmt`.

The full Go test suite was not run; this stage requested targeted regressions, the affected lifecycle and IPC checks passed, and no external probe or WAN scenario is part of NAT.1. Physical Windows runtime is **NOT RUN**. WAN, SSH, STUN, gateway and external probes were not run. Graphify freshness is verified after the final documentation and source update.

Graphify status: **used first: YES**; the isolated worktree initially had no generated graph, so freshness was recorded as unavailable before the scoped local build. Update: **PASS** (`python -B scripts/graphify_project.py --check`, `build`, then `--freshness`). Freshness: **CURRENT**, 268 inputs matched. The generated `graphify-out/graph.html` parsed successfully. The final scoped query was navigation evidence only and source/tests remain authoritative.
