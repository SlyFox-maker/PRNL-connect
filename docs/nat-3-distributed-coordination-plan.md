# NAT.3 — Distributed Coordination & Peer-Assisted Genesis Plan

## Checkpoint status

This is the NAT.3 architecture checkpoint from `main` commit `0d21391ba2c00d25a50f4ba86e138ee39c2e2478`. The source audit and implementation plan are complete. No production code, dependency, protocol, configuration default, or user profile was changed. Wire format and consent details remain proposals for review; implementation is not authorized by this checkpoint.

## Existing implementation

- **Interactive Invite v3** (`internal/invite/interactive_v3.go`, `internal/node/interactive_v3.go`) already signs candidate state, binds Accept to the exact Invite digest and consented candidate set, supports sequenced transcript-bound candidate updates, uses bounded connectivity checks, and proves the final session over the authenticated target connection. V3 parsing rejects unknown JSON fields and signatures cover a fixed payload. The v3 connectivity worker does not call Connection Coordination. Its existing Direct and Relay handling must remain unchanged.
- **Connection Coordination v1** (`internal/coordination`, `internal/node/coordination.go`) uses authenticated libp2p streams and forwards endpoint-signed offers; it does not attest that an address is reachable. It is bounded (including at most three coordinator choices, bounded candidate/session/rate counts, and short relative deadlines), uses local receipt time for candidate freshness, and reuses the existing Host, QUIC socket, candidate manager, dial admission and worker lifecycle. Its current caller selects already-connected peers. The coordinator must already have a live authenticated path to the target to obtain a target-signed offer. The v1 wire decoder is strict, and the existing target attempt is direct QUIC. There is no recursive coordinator referral or Invite entry-point bootstrap.
- **Recovery** (`internal/node/recovery.go`) remains the single cancellable reconnect owner. It tries ordinary dialing and DHT refresh before one bounded coordination pass through currently connected peers, and preserves existing Relay behavior. It does not bootstrap a disconnected coordinator from an Invite.
- **Peer Registry, CandidateManager, and NAT.1/NAT.2 evidence** already provide bounded peer-specific address hints, local-receipt expiry, source/provenance, generation invalidation, authenticated path history, candidate ranking, scheduling, deadlines, and cancellation. A Registry record, STUN observation, prior success, or coordinator-supplied claim is not proof of current reachability or consent. Reuse these stores and policies; do not add a duplicate history database or periodic probes.
- The `connection-coordination-v1` capability is currently advertised statically when the node starts. That describes implementation availability; it is not explicit permission to coordinate a particular user's Invite. NAT.3 needs a separate, explicit coordinator permission path.

## Main gaps to close

1. An Invite needs a bounded, authenticated way to identify alternative coordinator entry points and their currently usable dial hints.
2. Coordinator participation needs both local opt-in and a scoped, verifiable grant. Registry membership or the existing static capability is not consent.
3. The requester needs a versioned flow that can contact an invited coordinator, verify it, and ask it to help reach the named target. The coordinator must return target-authored information and cannot assert target identity or complete the target's session proof.
4. Current Coordination assumes a connected coordinator and target. NAT.3 must define a bounded way for the invited coordinator to establish or refresh its authenticated target path using only target-signed, session-scoped candidates and the existing Host/Recovery mechanisms.
5. Existing attempt, deadline, freshness, generation, cancellation, fairness, and Relay limits must cover all coordinator failover. Coordinator-only connectivity must never be reported as Invite success.

## Wire-format options

| Option | Assessment |
|---|---|
| Add fields to v3 Invite/Accept | Reject. V3 uses strict decoding and fixed signed payloads; old readers reject unknown fields, and old signatures do not bind the extra data. This would break the frozen v3 contract. |
| Separate sidecar bound to a v3 digest | Technically possible, but requires a second object/exchange and still needs explicit v3-session consent semantics. It does not satisfy a single-Invite user flow without another wrapper. |
| New v4 Invite envelope | **Recommended for review.** Keep v3 intact and add a new explicitly selected v4 format whose signature and Accept bind the complete target identity, invitee, coordinator entries, grants, candidate set, and transcript. No automatic upgrade; v1/v3 continue through their current paths. |

If v4 is approved, use a separately versioned coordination protocol/capability for its new request and grant semantics (candidate proposal: `/pornaul/connection-coordination/2.0.0`). Do not alter the strict v1 protocol or its advertised behavior. Exact IDs, canonical encoding, message schemas, and downgrade behavior require approval before implementation.

### Proposed v4 authorization and entry-point model

- Require the target A to create a named, bounded list of at most three coordinators C/D/E. Each entry contains a Peer ID, a coordinator-signed candidate bundle, and a coordinator-signed, short-lived grant scoped to the target A, intended invitee B, random invite session ID, allowed coordination operation, and grant nonce. A's signature binds the complete list. For this assisted flow, require a known expected invitee; do not make an open Invite silently authorize arbitrary requesters.
- A coordinator must locally opt in to advertise the NAT.3 capability and explicitly approve or issue a per-session grant. The grant expresses the coordinator's consent. B separately accepts the exact v4 Invite and coordinator list. A coordinator is never selected just because it appears in Registry or DHT.
- A new v4 Accept binds the exact v4 Invite digest and selected coordinator permissions. Existing v3 Accept and proof formats remain untouched. Only A and B can complete the end-to-end session proof; C can forward signed material but cannot impersonate either endpoint.
- Candidate bundles carry bounded relative validity and signer generation/sequence metadata. Receivers start expiry from local monotonic receipt. Do not depend on synchronized wall clocks. A coordinator grant is kept in bounded volatile state owned by the existing Coordination service; restart invalidates outstanding grants. Grant IDs are one-use/replay-protected within the existing bounded session/rate machinery. The exact grant lifetime and limits need approval.
- Candidate addresses are hints. They are validated against the expected Peer ID and current local policy, and only a libp2p-authenticated connection establishes a path. A target offer must be signed by A and bound to this session; C cannot rewrite it. Stale generations require refresh from A over an authenticated path or fail closed.

## Lifecycle and state machine

```text
A creates v4 Invite and obtains scoped grants from opted-in C/D/E
  -> B imports and verifies A, each C grant, identities, limits and freshness
  -> B explicitly accepts the exact Invite; no dial occurs before consent
  -> existing direct Genesis attempts run with the current budget
  -> if needed, try one permitted coordinator at a time (maximum three)
       -> dial/verify coordinator using ordinary Host transports and expected Peer ID
       -> validate active grant, capability, session binding and replay state
       -> coordinator obtains a fresh A-signed candidate offer, or establishes its
          own authenticated A path using only A-signed session candidates
       -> A/B perform bounded, scheduled attempts using existing shared sockets,
          candidate ranking, attempt admission, deadlines and cancellation
  -> only an authenticated A-B connection can stop coordination as success
  -> A-B session proof completes; cancel outstanding coordinator work
  -> preserve existing Relay and Recovery fallback if Direct does not succeed
  -> otherwise report bounded failure, never coordinator-only success
```

This flow does not guarantee connection if no permitted route reaches A, B, or an invited coordinator. It does not create a central coordinator, multi-hop user-data route, or full-graph gossip.

## Coordinator selection, freshness, and privacy

Select only from the v4-signed allow-list after B's explicit Accept. Prefer currently reachable/authenticated candidates, fresh generation-bound endpoint evidence, and recent authenticated success for the same peer/path. Use measured RTT only if the existing peer-specific evidence actually has a fresh applicable value. Consider coordinator load only through existing bounded admission/rejection signals; NAT.3 will not add probes, global scores, or a distributed load balancer. Try sequentially, one active coordinator at a time, then fail over within the same session deadline. Do not recursively ask coordinators for more coordinators.

Limit each coordination request to the A/B pair and the one Invite session. The coordinator can learn the two Peer IDs and endpoint candidates needed for that session, but receives no Invite secret beyond the necessary session binding, private keys, chat/application payload, unrelated Registry contents, or peer graph. Do not put grants, candidate lists, session IDs, or observations in Control, DHT, logs, Graphify, or persistent Registry state. Diagnostics should use bounded reason codes and monotonic elapsed durations.

## Resource and compatibility envelope (proposal)

Reuse the existing limits rather than increasing aggregate connectivity work: maximum three Invite entry points; one coordinator in flight; existing v3/NAT.2 session deadline, attempt budget, `dialSem`, Recovery backoff, and per-peer fairness remain authoritative. Keep coordinator candidates and grants under the existing coordination candidate/message/session ceilings where possible; do not exceed the current 32 KiB Invite envelope without a measured need and a separate approval. Use the same Host and shared sockets. New grant/session memory must have hard global and per-peer caps, local-monotonic expiry, cancellation, terminal eviction, and restart invalidation. Final numerical limits and whether Relay candidates may be used to reach a coordinator are wire/design decisions, not implementation assumptions.

Backward compatibility is additive: v1 and v3 messages/handlers remain byte-for-byte semantically unchanged; no client silently upgrades or assumes support. A v4 Invite is not readable by a v1/v3-only binary; users of those versions must explicitly create/use the existing v3 Invite flow. Do not silently strip coordinator entries or downgrade an accepted v4 transcript. A peer lacking v4/coordination-v2 continues with the current direct, Relay, Recovery, and v3 flows. Keep the accepted NAT.2 mixed-version result at 3/4 and the legacy R2 responder-state race assigned to NAT.8.2; do not reopen that gate here.

## Implementation and validation sequence after approval

1. Finalize v4 envelope, signatures, coordinator grant/opt-in, replay/expiry, and exact compatibility rules.
2. Add pure invite/grant validation and consent tests: canonical encoding, wrong signer/Peer ID, wrong target/invitee/session, modified candidate set, unknown fields, expired/consumed grant, replay, stale generation, excess entries/bytes, and v3 golden compatibility.
3. Integrate the new protocol with the existing Coordination service, CandidateManager, Host, `dialSem`, Recovery worker and v3/Relay owners; do not create parallel workers or a second Host.
4. Add cancellation/deadline/resource/concurrency/Race tests and ensure coordinator-only success never completes v4 proof.
5. Compare the exact baseline and new flow in isolated three-plus-Core LAB fixtures, recording authenticated Peer IDs, session proof, actual path/transport, candidate freshness, attempt order, Direct/Relay/coordinator-only state, monotonic elapsed time, failure category, and cleanup. Do not interpret unsupported topology or fixture setup failures as network failures.
6. Run the supported subset of scenarios A–L below, targeted Go tests, relevant Race Detector tests, full suite/vet and Linux/Windows cross-builds at the major checkpoint. WAN testing requires separate authorization for that checkpoint. Update Graphify and docs.

## Required laboratory matrix A–L

| Case | Expected evidence |
|---|---|
| A. Direct A↔B works | Existing path succeeds without unnecessary coordinator work. |
| B. Direct initially fails; B reaches C; C can reach A | Authenticated A-B result only; coordinator link alone is not success. |
| C. First C unavailable, second available | Sequential bounded failover; no unbounded retries. |
| D. Target observation stale | Refresh through A or reject/expire it; never dial it as proven reachable. |
| E. Wrong target identity/signature | Reject before candidate use or session completion. |
| F. Coordinator disconnects mid-session | Cancel its work and try the next allowed coordinator within the original deadline. |
| G. Several coordinators available | One-at-a-time selection, fair order, bounded work; cancel extras after A-B authentication. |
| H. A-B becomes authenticated | Cancel pending coordination; finish only after A-B proof. |
| I. Recovery through an alternate coordinator | Revalidate capability, generation and grant after network change/restart; no stale trust. |
| J. All coordinators unavailable | Bounded terminal failure and complete cleanup. |
| K. Existing Invite with no alternate entries | V3 path and current behavior remain unchanged. |
| L. No permitted route | Correct `NO_ROUTE`/bounded failure; never report false success. |

Each case is labeled `PASS`, `FAIL`, `TIMEOUT`, `INCONCLUSIVE`, `UNSUPPORTED`, or `NOT_RUN`; actual transport and authentication evidence are required. Virtual NAT behavior is not generalized to physical networks.

## NAT.3 completion criteria

- Wire and consent design explicitly approved; v1/v3 unchanged and legacy behavior regression-tested.
- Coordinator permission, identity, grant scope, candidate freshness, replay protection, privacy, and hard limits covered by tests.
- One-Invite multi-entry cold Genesis and Recovery use the existing Core lifecycle, with bounded sequential failover, cancellation, and Relay preservation.
- All supported A–L cases have attributable evidence; unsupported cases and fixture limitations are documented without invented outcomes.
- Targeted tests, relevant Race tests, full Go suite/vet, Linux/Windows cross-builds, Graphify freshness, and architecture documentation pass for the major checkpoint.
- Backward Connectivity Compatibility findings remain explicitly tracked; no claim of universal NAT or WAN success.

## Decisions requested before implementation

1. Approve or revise the separate v4 Invite plus v4 Accept and coordination-v2 protocol approach.
2. Approve named-invitee scope and coordinator opt-in plus one-use per-session signed grants.
3. Approve volatile monotonic grant expiry (restart invalidates grants), sequential maximum-three coordinator attempts, and no expansion of existing session/attempt budgets.
4. Decide whether an invited coordinator may be reached over existing Relay paths, or only existing direct Host paths, while keeping the target connection outcome classified separately.

No implementation, WAN run, merge, or push is part of this architecture checkpoint.
