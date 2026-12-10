# NAT.3 — Distributed Coordination & Peer-Assisted Genesis Plan

## Checkpoint status

This is the implementation plan for NAT.3, based on accepted architecture checkpoint `54fe0e03677a87bd4e0280367e9b9a5de65b549c` and source baseline `main` commit `0d21391ba2c00d25a50f4ba86e138ee39c2e2478`. The user approved separate Invite v4/Accept v4 and Coordination v2, unpinned-only behavior, coordinator opt-in, recipient-bound grants after identity confirmation, monotonic volatile grant state, three sequential coordinator attempts, and Relay-assisted coordinator access. No NAT.4, new transport, Data Plane, WAN, or main integration is in scope.

## Existing implementation

- **Interactive Invite v3** (`internal/invite/interactive_v3.go`, `internal/node/interactive_v3.go`) already signs candidate state, binds Accept to the exact Invite digest and consented candidate set, supports sequenced transcript-bound candidate updates, uses bounded connectivity checks, and proves the final session over the authenticated target connection. V3 parsing rejects unknown JSON fields and signatures cover a fixed payload. The v3 connectivity worker does not call Connection Coordination. Its existing Direct and Relay handling must remain unchanged.
- **Connection Coordination v1** (`internal/coordination`, `internal/node/coordination.go`) uses authenticated libp2p streams and forwards endpoint-signed offers; it does not attest that an address is reachable. It is bounded (including at most three coordinator choices, bounded candidate/session/rate counts, and short relative deadlines), uses local receipt time for candidate freshness, and reuses the existing Host, QUIC socket, candidate manager, dial admission and worker lifecycle. Its current caller selects already-connected peers. The coordinator must already have a live authenticated path to the target to obtain a target-signed offer. The v1 wire decoder is strict, and the existing target attempt is direct QUIC. There is no recursive coordinator referral or Invite entry-point bootstrap.
- **Recovery** (`internal/node/recovery.go`) remains the single cancellable reconnect owner. It tries ordinary dialing and DHT refresh before one bounded coordination pass through currently connected peers, and preserves existing Relay behavior. It does not bootstrap a disconnected coordinator from an Invite.
- **Peer Registry, CandidateManager, and NAT.1/NAT.2 evidence** already provide bounded peer-specific address hints, local-receipt expiry, source/provenance, generation invalidation, authenticated path history, candidate ranking, scheduling, deadlines, and cancellation. A Registry record, STUN observation, prior success, or coordinator-supplied claim is not proof of current reachability or consent. Reuse these stores and policies; do not add a duplicate history database or periodic probes.
- The `connection-coordination-v1` capability is currently advertised statically when the node starts. That describes implementation availability; it is not explicit permission to coordinate a particular user's Invite. NAT.3 needs a separate, explicit coordinator permission path.

## Approved user flow

- `invite v4` creates an actual unpinned Interactive Invite v4 and gathers available, explicitly opted-in coordinator entries automatically. Users do not choose coordinators, Peer IDs, endpoints, or transports.
- `connect <URL>` is the universal parser and lifecycle entry for Invite and Accept URIs. It auto-detects v1/v2/v3/v4 while preserving existing address and legacy behavior. Consent review, Accept exchange, inviter identity confirmation, coordinator authorization, fallback, and proof use this same flow in TUI and Automation CLI/IPC; there is no separate coordination command.
- TUI and headless clients expose the same consent states. The TUI presents a review and requires Y/Enter. Automation CLI/IPC `connect <URL>` without confirmation returns `identity_confirmation_required` and the full signed participant Peer ID without accepting or dialing; the user repeats the same `connect <URL> --confirm-peer <FULL_PEER_ID>` command. No separate coordination/accept command is required.
- NAT.3 is Unpinned-only. Do not add pinned Invite APIs, test variants, command flags, or TUI flows. Existing pinned v3 behavior remains only for compatibility.
- Accept is the sole out-of-band protocol exchange. No coordinator-grant token or candidate-update copy/paste step is introduced.

## Main gaps to close

1. An Invite needs a bounded, authenticated way to identify alternative coordinator entry points and their currently usable dial hints.
2. Coordinator participation needs local opt-in and a scoped, verifiable grant. Registry membership or the existing static capability is not consent.
3. The requester needs a versioned flow that can contact an invited coordinator, verify it, and ask it to help reach the target. The recipient is not known when the Invite is created. The coordinator must return target-authored information and cannot assert target identity or complete the target's session proof.
4. Current Coordination assumes a connected coordinator and target. NAT.3 must define a bounded way for the invited coordinator to establish or refresh its authenticated target path using only target-signed, session-scoped candidates and the existing Host/Recovery mechanisms.
5. Existing attempt, deadline, freshness, generation, cancellation, fairness, and Relay limits must cover all coordinator failover. Coordinator-only connectivity must never be reported as Invite success.

## Wire-format options

| Option | Assessment |
|---|---|
| Add fields to v3 Invite/Accept | Reject. V3 uses strict decoding and fixed signed payloads; old readers reject unknown fields, and old signatures do not bind the extra data. This would break the frozen v3 contract. |
| Separate sidecar bound to a v3 digest | Technically possible, but requires a second object/exchange and still needs explicit v3-session consent semantics. It does not satisfy a single-Invite user flow without another wrapper. |
| New v4 Invite envelope | **Approved.** Keep v3 intact and add an explicitly selected v4 format whose signature and Accept bind the target identity, coordinator entries, candidate set, and transcript. The recipient Peer ID is established by its signed Accept and the inviter's explicit confirmation, not pre-pinned in the Invite. No automatic upgrade or downgrade; v1/v3 continue through their current paths. |

Use the separately versioned Coordination v2 protocol/capability `/pornaul/connection-coordination/2.0.0` for new request and grant semantics. Do not alter the strict v1 protocol or its advertised behavior. The implementation will use canonical signed messages and strict decoding, with no automatic downgrade.

### Proposed v4 authorization and entry-point model

- V4 is unpinned-only. A creates an Invite with a random session ID, target-authored candidate state, and at most three signed coordinator entries. No recipient identity is requested or required at creation. Pinned Invite fields, tests, CLI commands, and TUI flows are out of scope.
- Each coordinator entry is issued by an opted-in C over an authenticated Coordination v2 stream. It contains C's Peer ID, signed current endpoint candidates, supported v2 capability, a random permit ID, and a relative TTL. C stores the permit in bounded volatile state using a local monotonic deadline. The permit authorizes only a pending request for that one Invite session; it grants no target candidates or coordination work by itself. C restart invalidates it.
- B explicitly accepts the exact v4 Invite with a B-signed Accept carrying B's identity and challenge. A imports that Accept and uses the existing unpinned responder-confirmation action to explicitly select/confirm B. The first confirmed identity is pinned only within that session; there is no pre-shared or preconfigured Peer ID.
- After B is confirmed, its signed Accept is the recipient proof. A's node sends a signed authorization binding A, B, the Invite digest, Accept digest, session ID, selected C, and C's permit ID over the authenticated A-C stream. C verifies stream identities, both signed artifacts, its local opt-in, and exact session/participant bindings. C then issues a C-signed B-specific, one-use grant and stores it in volatile monotonic state. Invite possession alone cannot trigger candidate disclosure or coordination. B may send a minimal authenticated `await` signal containing only session and permit IDs after explicitly accepting; libp2p necessarily reveals the authenticated remote Peer ID to C, but no Accept, candidate data, grant, or dial work is disclosed before A's signed authorization. The pending signal is hard-bounded and expires with the existing session/permit deadline; it does not create a polling loop.
- B contacts only the signed, invite-allow-listed coordinator entries. C's grant authorizes a single bounded coordination session for the named A-B pair. It cannot be replayed for another recipient, Invite, target, coordinator, or session. Registry membership and DHT presence do not authorize a coordinator.
- Candidate bundles carry bounded relative validity and signer generation/sequence metadata. Receivers start expiry from local monotonic receipt. Do not depend on synchronized wall clocks. Candidate addresses are hints validated against expected Peer IDs and current local policy; only authenticated libp2p connections establish paths. A target offer must be signed by A and bound to this session; C cannot rewrite it. Stale generations require refresh from A over an authenticated path or fail closed.
- A direct or Circuit Relay connection may be used to reach an invited coordinator through the existing Host. That coordinator connection is reported separately and never completes the Invite. Direct A-B remains preferred; existing Relay fallback remains available. Only authenticated A-B connectivity plus a valid A-B session proof completes v4.

## Lifecycle and state machine

```text
A creates unpinned v4 Invite and obtains session permits from opted-in C/D/E
  -> B imports and verifies A, each C-signed entry, limits and freshness
  -> B explicitly accepts the exact Invite with a B-signed identity/challenge
  -> A imports Accept; inviter explicitly confirms B's first responder identity
  -> existing direct Genesis attempts run with the current budget
  -> if needed, try one permitted coordinator at a time (maximum three)
       -> dial/verify coordinator using existing Direct or Circuit Relay paths
          and the expected coordinator Peer ID
  -> B optionally sends C an authenticated, candidate-free wait signal after
     explicit Accept; C learns B's transport Peer ID but performs no work
  -> C checks its active permit and waits for A's authenticated authorization
  -> A sends the signed Invite/Accept binding after confirming B's identity
  -> C issues a B-specific one-use grant and signals B over the authenticated path
       -> C obtains a fresh A-signed candidate offer over the authenticated A-C path
       -> A/B perform bounded, scheduled attempts using existing shared sockets,
          candidate ranking, attempt admission, deadlines and cancellation
  -> only an authenticated A-B connection can stop coordination as success
  -> A-B session proof completes; cancel outstanding coordinator work
  -> preserve existing Relay and Recovery fallback if Direct does not succeed
  -> otherwise report bounded failure, never coordinator-only success
```

This flow does not guarantee connection if no permitted route reaches A, B, or an invited coordinator. Possession of an Invite can cause only a small, rate-limited pending request to its named coordinator; the coordinator withholds target candidates and coordination service until A confirms B and signs the session binding. It does not create a central coordinator, multi-hop user-data route, or full-graph gossip. Relay may carry the B-C or A-C coordinator connection; a relayed coordinator path is not mislabeled as an A-B target path.

## Coordinator selection, freshness, and privacy

Select only from the v4-signed allow-list after B's explicit Accept. Prefer currently reachable/authenticated candidates, fresh generation-bound endpoint evidence, and recent authenticated success for the same peer/path. Use measured RTT only if the existing peer-specific evidence actually has a fresh applicable value. Consider coordinator load only through existing bounded admission/rejection signals; NAT.3 will not add probes, global scores, or a distributed load balancer. Try sequentially, one active coordinator at a time, then fail over within the same session deadline. Do not recursively ask coordinators for more coordinators.

Limit each coordination request to the A/B pair and the one Invite session. An authenticated `await` stream can expose B's Peer ID to C before A confirms it; this is inherent in libp2p peer authentication and is not authorization. Before A's signed authorization, C retains only the bounded session/permit-to-peer wait binding and receives no signed Accept or candidate data, issues no grant, and starts no dial. After authorization it can learn the signed endpoint candidates needed for this session, but receives no private keys, chat/application payload, unrelated Registry contents, or peer graph. Do not put grants, candidate lists, session IDs, or observations in Control, DHT, logs, Graphify, or persistent Registry state. Diagnostics should use bounded reason codes and monotonic elapsed durations.

## Resource and compatibility envelope (proposal)

Reuse the existing limits rather than increasing aggregate connectivity work: maximum three Invite entry points and three sequential coordinator attempts; one coordinator in flight; existing v4 session deadline, attempt budget, `dialSem`, Recovery backoff, and per-peer fairness remain authoritative. Keep coordinator candidates and grants under the existing coordination candidate/message/session ceilings where possible; do not exceed the current 32 KiB Invite envelope without measured need. Use the same Host and shared sockets. New permit/pending/grant memory must have hard global and per-peer caps, local-monotonic expiry, cancellation, terminal eviction, one-use replay protection, and restart invalidation. The user approved existing Relay paths for reaching coordinators; the actual target path remains classified independently.

Backward compatibility is additive: v1 and v3 messages/handlers remain byte-for-byte semantically unchanged; no client silently upgrades or assumes support. A v4 Invite is not readable by a v1/v3-only binary; users of those versions must explicitly create/use the existing v3 Invite flow. Do not silently strip coordinator entries or downgrade an accepted v4 transcript. A peer lacking v4/coordination-v2 continues with the current direct, Relay, Recovery, and v3 flows. Keep the accepted NAT.2 mixed-version result at 3/4 and the legacy R2 responder-state race assigned to NAT.8.2; do not reopen that gate here.

## Implementation and validation sequence

1. Implement the approved v4 envelope, signatures, coordinator permit/opt-in, replay/expiry, and compatibility rules.
2. Add pure invite/grant validation and consent tests: canonical encoding, wrong signer/Peer ID, wrong target/recipient/session, modified candidate set, unknown fields, expired/consumed grant, replay, stale generation, excess entries/bytes, and v3 golden compatibility. Do not add Pinned Invite code or tests.
3. Integrate the new protocol with the existing Coordination service, CandidateManager, Host, `dialSem`, Recovery worker and v3/Relay owners; do not create parallel workers or a second Host.
4. Add cancellation/deadline/resource/concurrency/Race tests and ensure coordinator-only success never completes v4 proof.
5. Compare the exact baseline and new flow in isolated three-plus-Core LAB fixtures, recording authenticated Peer IDs, session proof, actual path/transport, candidate freshness, attempt order, Direct/Relay/coordinator-only state, monotonic elapsed time, failure category, and cleanup. Do not interpret unsupported topology or fixture setup failures as network failures.
6. Run the supported subset of scenarios A–L below, targeted Go tests, relevant Race Detector tests, full suite/vet and Linux/Windows cross-builds at the major checkpoint. WAN testing requires separate authorization for each checkpoint; the specifically authorized NAT.3 final WAN run is recorded in [`reports/nat-3-final-integration-wan-validation.md`](reports/nat-3-final-integration-wan-validation.md). Update Graphify and docs.

## Required laboratory matrix A–L

| Case | Expected evidence | Current evidence |
|---|---|---|
| A. Direct A↔B works | Existing path succeeds without unnecessary coordinator work. | `PASS` isolated two-Core public↔public v4, both directions, Direct QUIC, proof/Control/Ping/Chat. |
| B. Direct initially fails; B reaches C; C can reach A | Authenticated A-B result only; coordinator link alone is not success. | `PASS` isolated NAT↔NAT three-Core v4, both directions over QUIC Relay; authorization, redeemed grant, target proof and applications verified. NAT model is approximate. |
| C. First C unavailable, second available | Sequential bounded failover; no unbounded retries. | `PASS` in targeted real-Core/Host integration: the v4 Invite contained two distinct signed coordinator entries; the first was closed/denied, the second granted the session, then the target authenticated over Direct QUIC and completed proof/Control/Ping/Chat within the shared deadline and attempt cap. A loopback-only test gater makes the case deterministic; this is not NAT or WAN evidence. |
| D. Target observation stale | Refresh through A or reject/expire it; never dial it as proven reachable. | `NOT_RUN` as a v4 lab case; no stale-target fixture exists. Existing signed candidate freshness and generation checks are unit-covered but do not substitute for this scenario. |
| E. Wrong target identity/signature | Reject before candidate use or session completion. | Targeted v4 wrong-confirmed-Peer-ID, Invite/Accept signature, tamper, grant binding, and replay tests `PASS`; no separate adversarial lab run. |
| F. Coordinator disconnects mid-session | Cancel its work and try the next allowed coordinator within the original deadline. | `UNSUPPORTED` as a Core-lab case: there is no multi-coordinator disconnect fixture. Target-scoped cancellation and worker cleanup tests `PASS`; failover after coordinator loss remains unverified. |
| G. Several coordinators available | One-at-a-time selection, fair order, bounded work; cancel extras after A-B authentication. | `PASS` for the tested failover order and hard cap in the same targeted Core/Host integration as C. Fairness among multiple simultaneously healthy coordinators and cancellation of an in-flight grant after target authentication remain `NOT_RUN`/`INCONCLUSIVE`. |
| H. A-B becomes authenticated | Cancel pending coordination; finish only after A-B proof. | Public↔public coordinator-control Core run `PASS`: Direct QUIC, proof, Control/Ping/Chat, cleanup; grant flow `NOT_RUN` because Direct Genesis won first. In-lab cancellation is therefore `INCONCLUSIVE`; targeted Node cancellation/skip tests and Race Detector `PASS`. The earlier setup timeout was caused by the fixture's now-corrected Relay-reservation assumption. |
| I. Recovery through an alternate coordinator | Revalidate capability, generation and grant after network change/restart; no stale trust. | V4 alternate-coordinator Recovery `UNSUPPORTED` by the current runner. Supporting v3 public↔public warm Recovery after generation 1→2 and task-namespace UDP block `PASS` over Direct TCP in 35 ms; this does not verify v4 grants or alternate coordinators. |
| J. All coordinators unavailable | Bounded terminal failure and complete cleanup. | `PASS` in targeted real-Core/Host integration: both signed entries were unavailable, no target connection or proof was reported, the shared 12-second context ended the operation, and both worker paths cleaned up. Not a WAN all-routes-failed result. |
| K. Existing Invite with no alternate entries | V3 path and current behavior remain unchanged. | Legacy v3 public↔public paired run `PASS` for pinned and unpinned Invite, Direct QUIC, proof, Control/Ping/Chat and cleanup; no downgrade was involved. |
| L. No permitted route | Correct `NO_ROUTE`/bounded failure; never report false success. | Topology `NO_ROUTE` verified by route lookup; v4 Core timed out in both directions without authentication/proof, cleanup `PASS`. Overall lab result `NO_ROUTE`; Core does not emit a typed `NO_ROUTE` category. |

Each case is labeled `PASS`, `FAIL`, `TIMEOUT`, `INCONCLUSIVE`, `UNSUPPORTED`, or `NOT_RUN`; actual transport and authentication evidence are required. Virtual NAT behavior is not generalized to physical networks.

## NAT.3 completion criteria

- Wire and consent design explicitly approved; v1/v3 unchanged and legacy behavior regression-tested.
- Coordinator permission, identity, grant scope, candidate freshness, replay protection, privacy, and hard limits covered by tests.
- One-Invite multi-entry cold Genesis failover, deadline, attempt cap, target proof, and all-coordinators-unavailable cleanup are Core/Host-tested. Alternate-coordinator Recovery after restart/network-generation change remains open.
- All supported A–L cases have attributable evidence; unsupported cases and fixture limitations are documented without invented outcomes.
- Targeted tests, relevant Race tests, full Go suite/vet, Linux/Windows cross-builds, Graphify freshness, and architecture documentation pass for the major checkpoint.
- Backward Connectivity Compatibility findings remain explicitly tracked; no claim of universal NAT or WAN success.

## Implementation block checkpoints

Create a local report and commit after each logically complete block: (1) v4 signed Invite/Accept types and parser; (2) v2 coordinator permit, authorization, and one-use grant service; (3) Node Genesis/Recovery integration and proof lifecycle; (4) `invite v4` plus universal `connect <URL>` behavior in TUI and Automation CLI/IPC; (5) bounded v4 two-Core runner; (6) bounded three-Core coordinator/Relay fixture; (7) supported A–L scenarios and major-checkpoint validation. Each report records exact changed behavior, targeted tests, relevant lab outcomes, limitations, and Graphify state. Do not create additional worktrees or expand the lab harness unless an observed blocker requires it.

Blocks 1–4 and runner blocks 5–6 have local reports and checkpoints. Block 6's two-Core public↔public v4 and three-Core NAT↔NAT coordinator/Relay fixtures passed for their measured scopes; the virtual NAT remains approximate. Block 7's corrected H Direct control and targeted cancellation/Race tests pass, while grant-triggered in-flight cancellation remains inconclusive. The added two-coordinator real-Core/Host integration passes C/G's unavailable-first failover and J's bounded all-unavailable cleanup; it does not simulate WAN/NAT. The original WAN report recorded mixed-version partial results and v4 timeouts at the then-current code. A later corrective checkpoint `7fe1cf599dde251e7a7750be43190b9bd0415a0e` fixed the v3 responder proof-state rewind and passed v4 Direct Genesis in both Invite directions on the authorized Arch↔Ubuntu pair; the addendum in [`reports/nat-3-final-integration-wan-validation.md`](reports/nat-3-final-integration-wan-validation.md) supersedes only the earlier v4 outcome. Mixed-version testing stopped per user instruction and is not claimed as a compatibility pass. No independent WAN coordinator/Relay endpoint was available. Freeze R2, `main`, and Data Plane refs remain unchanged. NAT.4 remains not started.

## Approved constraints

- Separate Interactive Invite v4/Accept v4 and Coordination v2; preserve Invite v1/v2/v3 and Coordination v1 without automatic downgrade.
- Unpinned Invite v4 only. The recipient identity is obtained from the signed Accept and explicitly confirmed by the inviter. No pre-shared Peer ID or Pinned Invite CLI/TUI/API/test variant.
- The user flow is `invite v4` plus universal `connect <URL>` for both Invite and Accept; TUI and Automation CLI/IPC preserve the same explicit consent and identity-review semantics. Accept is the only out-of-band exchange. No manual coordinator selection, endpoint entry, transport selection, or grant-copy step.
- Coordinator opt-in and signed per-session grants are mandatory. A grant binds both authenticated identities and exact Invite/Accept session material, is single-use, volatile, monotonic, and invalidated by C restart. Invite possession alone never reveals target candidates or starts coordination.
- At most three sequential coordinator attempts. Existing shared deadlines, attempt budgets, admission, fairness, cancellation, and cleanup remain in force.
- Existing direct or Circuit Relay paths may reach a coordinator. Coordinator connectivity is distinct from target connectivity; target Direct is preferred and target proof is mandatory.
- No NAT.4, Data Plane, or new transport in NAT.3. The finite NAT.3 WAN matrix specifically authorized for final review is complete; any additional WAN run, merge, or release requires separate authorization.

The current NAT.3 corrective checkpoint `7fe1cf599dde251e7a7750be43190b9bd0415a0e` is published on `feature/nat-3-distributed-coordination`; it is not merged. No NAT.4, Data Plane, or new transport work is authorized.
