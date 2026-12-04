# v0.5.17.5.1 — Clock-Independent Interactive Invite Research

Status: historical architecture research written before v0.5.17.5.2. The follow-up Core implementation is recorded in [Interactive Invite v3 Core](interactive-invite-v3-core-v0.5.17.5.2.md). This research remains the design basis, but is not an exact description of all implementation choices: v0.5.17.5.2 selected ephemeral replay option A instead of the recommended optional persistent digest ring, made proof initiation asymmetric, and exposed Core APIs without UI/CLI/IPC. No TLS/QUIC clock independence is claimed.

Baseline reviewed: commit ec28d036199fcfbc5b9ace7d5f0918f1da72db3a on feature/v0.5.17-clock-resilience.

## 1. Executive summary

An offline signed message cannot, by itself, prove when it was created or whether it is still current. A signature proves that an identity key signed particular bytes. A random session ID makes collisions improbable, but does not make a previously signed token fresh. Peer-relative clock estimates do not provide trusted UTC.

A future Interactive Invite v3 can avoid using calendar time to authorize an interactive session by requiring an unpredictable initiator challenge, a responder challenge bound to that exact Invite, active local session state, one-use transitions, and a short authenticated online proof over an already established libp2p connection. Each endpoint starts and enforces its own monotonic session and operation deadlines. No monotonic timestamp crosses the network.

The offline Invite and Accept remain candidate hints and explicit consent records, not proof of liveness, reachability, or candidate age. Importing an Invite must not dial. The responder must explicitly accept before candidate checks. All dials remain bounded and use only validated candidates bound to the expected Peer ID. An authenticated connection plus the v3 proof establishes that the expected peer is live on that actual Direct or Relayed path. It does not prove other candidates are reachable.

Two manual file exchanges remain achievable: Invite, then Accept. The online proof adds network messages, not another hand-copied token. If no authenticated path can be established from the exchanged candidates, a signed Candidate Update can be exchanged out of band; it cannot make an unreachable path work or prove its remote observation age.

The recommended replay design combines ephemeral active challenges with a small, bounded persistent digest ring for Invites that a user explicitly accepted. The active challenge is the primary authorization condition. The digest ring suppresses repeated acceptance of recently consumed Invites across restarts, but eviction means it cannot provide eternal replay prevention. A previously unseen old Invite cannot be distinguished from a recently created Invite by a first-time recipient without trusted time, prior state, or an online check with the issuer.

This proposal does not make TLS or QUIC independent of operating-system time. That is a separate v0.5.17.6 research question.

## 2. Audited baseline and source map

### 2.1 Existing formats

| Component | Source | Observed behavior | Absolute-time role |
| --- | --- | --- | --- |
| Advanced Invite v2 | internal/invite/advanced_invite.go:28-39, 102-147, 150-189, 200-268, 271-359 | Signed portable hints, 128-bit random SessionID, public transport/address policy, sorted bounded candidates, Peer ID/public-key binding | IssuedAt and ExpiresAt bound the standalone offline token to ten minutes. Candidates carry ObservedAt and ExpiresAt, are limited to 24 hours, and are checked against the Invite and local wall clock. Two-minute skew rejects future/expired cases. |
| Interactive Invite v1 | internal/invite/interactive.go:26-40, 59-149, 176-247, 249-321, 323-395 | Signed Invite, Accept, Confirm; each binds session/participants and prior transcript; canonical, size-bounded JSON | validateInteractiveEnvelope at :501-524 enforces a ten-minute maximum, two-minute issue skew, and absolute expiry. Candidate checks at :527 onward and :567-663 use signed observation/expiry times and local wall time. Removing these checks without replacement state would allow old signed tokens to be imported indefinitely. |
| Interactive Invite v2 | internal/invite/interactive_v2.go:20-29, 127-214, 216-302 | Signed Invite/Accept, explicit consent, 90-minute session maximum, transcript binding; removes v1 Confirm handoff | validateInteractiveV2Envelope at :522-542 retains absolute issue/expiry and two-minute skew. Accept import uses the existing 20-minute interaction window; candidates must cover the existing 60-second connectivity window. |
| Candidate Update v2 | internal/invite/interactive_v2.go:304-411 | Signed update bound to exact Invite/Accept transcript, sender/recipient, session, and increasing sequence | IssuedAt/ExpiresAt, 20-minute update maximum, and parent expiry are checked against local wall time. Sequence blocks lower/equal revisions in current process state. |
| v2 Node lifecycle | internal/node/interactive_v2.go:92-444 | Existing Core collects, validates, stores and refreshes candidates; higher sequence may permit another bounded attempt | Portable message validation still uses time.Now. v0.5.17.5 monotonic checks govern already accepted local session/candidate deadlines. |

### 2.2 Existing replay and local lifetimes

The session table is in internal/node/interactive_invite.go:22-54 under interactiveMu. Capacity is 32 sessions globally and four active sessions per peer. Terminal state is kept for five process-local minutes. Session, Confirm/attempt and sequence bookkeeping is in memory only.

Insertion and cleanup are at internal/node/interactive_invite.go:650-708. v0.5.17.5 anchors accepted session/candidate deadlines to monotonic elapsed time in internal/node/interactive_time.go:13-110, caps them at the existing v1/v2 maximum, and does not let a second signature extend the same candidate observation. Interactive v2 records the candidate sequence pair that already started an attempt in internal/node/interactive_v2.go:451 onward.

While state exists, conflicting reuse of a session ID is rejected, v2 updates must advance sequence, and consumed confirmation/attempt state cannot start the same bounded attempt again. Exact duplicates can be idempotent when the existing response is returned. This is bounded process-local replay state, not durable replay prevention.

After restart, monotonic deadlines and replay markers are gone. A legacy token can be imported again if it still passes absolute-time validation. This limitation is documented in docs/invite-session-time-resilience-v0.5.17.5.md.

### 2.3 Candidate provenance and time

InviteCandidate in internal/invite/advanced_invite.go:61-73 contains Multiaddr, Transport, Family, Source, Claim, ObservedAt, ExpiresAt, NetworkEpoch, and SocketGeneration. A signature attributes these claims to an identity; it does not prove their truth or accessibility. Only a successful authenticated libp2p connection proves that the selected endpoint worked for that connection at that time.

The v0.5.17.5 local monotonic anchor preserves a locally calculated remaining lifetime after import. It cannot repair an incorrect remote timestamp or establish the remote observation's actual age when clocks differ. A local TTL started on receipt is not proof that a remote observation is fresh.

### 2.4 Clock implementation

internal/networkclock/clock.go:13-41 separates local wall time from process-local monotonic elapsed time. Monotonic values are explicitly not serializable or comparable across processes. Snapshot at :85-110 sets UTCAnchored false and includes peer-relative diagnostics.

internal/networkclock/estimate.go:189-239 reports peer agreement as untrusted as UTC. internal/node/clock_observations.go:34-162 obtains optional observations over already authenticated Control connections and stores age locally. The estimate is not a time authority.

The discontinuity monitor compares wall-clock movement with monotonic movement. networkclock/clock.go:108-110 notes that suspend/resume can resemble a clock jump on platforms whose monotonic source pauses during suspend.

### 2.5 Core, TUI, CLI and IPC

- Session ownership remains in internal/node and uses the existing libp2p Host, Candidate Collector, dial semaphore, cancellation, Recovery interaction, snapshots and events. No second Connectivity Manager is proposed.
- TUI routing is in internal/tui/model.go:569-581, 1456-1457, 1600-1749 and 1877 onward. Import dispatch is in internal/tui/invite_file.go:52-82. v2 currently uses invite interactive-v2, accept and session connect.
- Automation CLI maps commands in cmd/pornaul/local_control.go:582-617 and calls existing Core APIs in :140-243 through profile-local IPC; it does not create another Host.
- The profile-local, bounded JSON protocol remains in internal/localapi. v3 should add commands to that existing API only after approval. It must not add a public listener or log tokens.
- v1/v2 handlers must remain explicit, version-aware dispatch points. A v3 validation failure must never fall back to parsing the bytes as v1/v2.

## 3. Calendar-time dependency audit

| Check | Code location | Protected property | Can v3 replace it? | Effect of removing it from legacy |
| --- | --- | --- | --- | --- |
| Advanced Invite issue/expiry and skew | internal/invite/advanced_invite.go:200-237 | Bounds a portable standalone Invite and rejects expired or implausibly future claims | No change to Advanced Invite. v3 uses active challenges as a different protocol | Legacy offline Invites could be replayed without bound |
| Advanced candidate observation/expiry | internal/invite/advanced_invite.go:271-359 | Rejects malformed, future, expired and over-age claims; caps candidates to the Invite | v3 can omit cross-peer time authorization and label remote age unknown | Old candidate timestamps could be treated as current |
| Interactive v1 envelope | internal/invite/interactive.go:501-524 | Bounds ten-minute signed session and issue skew | New v3 only, using local state and challenge binding | v1 artifacts become indefinitely importable |
| Interactive v1 candidate times | internal/invite/interactive.go:527-663 | Binds candidate claims to signed session and rejects stale/future values | New v3 only; owner-local freshness plus remote age unknown | Old candidates could be reused as fresh |
| v1 Accept/Confirm order | internal/invite/interactive.go:249-395 | Binds actions to Invite lifetime and orders messages | New v3 replaces with nonces, transcript and one-use active state | Delayed messages could authorize old sessions |
| Interactive v2 session max/skew | internal/invite/interactive_v2.go:197-214, 522-542 | Caps session at 90 minutes and rejects expired/future envelope | New v3 only; separate monotonic deadline at each endpoint | Existing offline verifier would lose expiry |
| v2 20-minute action deadline | internal/invite/interactive_v2.go:216-229, 271-302 | Bounds manual Accept/Accept import | New v3 starts each local action timer monotonically | Old actions could be replayed indefinitely |
| v2 candidate 60-second window | internal/invite/interactive_v2.go:239, 331; internal/node/interactive_v2.go:222-224, 436-440 | Leaves time for bounded checks | New v3 enforces local collection TTL and local attempt deadline; recipient cannot verify remote age | Signed timestamps would no longer give even the current clock-based check |
| v2 Update maximum/parent expiry | internal/invite/interactive_v2.go:304-410 | Prevents update extending session or exceeding update bound | New v3 uses transcript, increasing sequence and fixed local session expiry | Old updates could extend/reorder session state |
| Active local expiry/retention | internal/node/interactive_time.go:28-81; internal/node/interactive_invite.go:681-708 | Prevents local wall jumps changing already accepted interval | Reuse monotonic model | Wall changes could shorten or lengthen active state |
| TLS/QUIC validity | Installed go-libp2p security/transport path, outside Invite validators | Authenticated encrypted transport and certificate validity | No; separate research | Bypassing it would weaken transport security |

Peer time observations are not a substitute: another peer is not a trusted UTC anchor, and a malicious or collectively wrong group can agree on a false offset. Using that estimate for token authorization would turn an explicitly untrusted diagnostic into a security authority.

## 4. Security properties and threat model

Assumptions: persistent identity keys and the OS random source are sound; libp2p reports the authenticated RemotePeer correctly; users review the peer and consent prompt. A compromised endpoint can sign false claims as itself.

| Threat | Required defense | Residual limitation |
| --- | --- | --- |
| Captured Invite replay | Random session/challenge; no dial on import; explicit Accept; issuer requires matching active challenge; optional bounded accepted-Invite digest ring | A never-seen old Invite cannot be recognized as old by a first-time recipient. Eviction can permit explicit reacceptance. |
| Accept replay | Exact Invite digest, both Peer IDs, session and challenge; consume once; no state after issuer restart means reject | Exact duplicate may return status while active, but cannot start another attempt. |
| Confirm replay | v3 has no Confirm; v1 Confirm checks remain unchanged | v1 remains clock-dependent. |
| Candidate Update replay/out of order | Exact transcript, sender/recipient, increasing sequence, active local deadline | A malicious signer can publish a false higher-revision address. |
| Proof replay | Fresh per-connection 256-bit challenge, single-use session state, local deadline and transcript binding | Same proof may be answered idempotently while that session is active; it cannot authorize a second dial budget. |
| Session ID collision | At least 128 CSPRNG bits; store full transcript digest and reject ID reuse with different transcript | Session ID is not a secret or freshness proof. |
| Peer ID substitution | Derive Peer ID from signing public key; bind ordered IDs in payload; require authenticated stream RemotePeer match | A peer can lie about its own addresses. |
| Transcript substitution | Domain-separated signatures and hash over exact signed Invite and Accept | Canonical encoding needs cross-language test vectors. |
| Downgrade/cross-protocol replay | Separate v3 URI, schema, signature domains and stream protocol; exact version only | User may explicitly choose legacy protocol; UI should explain its clock dependency. |
| False signed observation | Unverified source labels, strict address policy, bounded dial only, actual connection is evidence | A malicious signer can consume resources up to the bound. |
| Session flooding | Parse limits, global/per-peer caps, rate limits, no dial on import, shared dial semaphore, cancellation | Persistent tombstone updates also need a hard size bound and failure policy. |
| Clock jump | v3 authorization/deadlines use local monotonic time, not peer UTC | TLS/QUIC may still fail under incorrect OS time. |
| Restart/state loss | Never restore active challenge/deadline; issuer requires current session; optional digest tombstones | First-seen stale Invite remains unknowable without time/prior state. |
| Network/socket change | Bind local candidate revisions to generation; invalidate locally; higher signed update replaces set | Remote generation is not comparable to local generation. |

Authenticity, integrity, freshness, liveness, authorization, reachability and resource boundedness are separate. None implies another.

## 5. Recommended architecture

1. v3 is a distinct Interactive-only format with no calendar authorization fields. Do not retrofit v1/v2 or Advanced Invite.
2. The initiator creates a random session ID and 256-bit challenge. The responder's signed Accept echoes that exact challenge and includes a fresh 256-bit responder challenge.
3. Each endpoint starts its own monotonic session deadline: initiator at Invite creation, responder at Invite import. Each local manual action has its own local monotonic deadline. No incoming token, refresh or retry resets the overall session deadline.
4. Candidate creation uses owner-local observation records and monotonic TTL. Portable claims contain stable observation identifiers and revisions, not monotonic timestamps. A receiving peer labels origin age unknown and may use a receive-based TTL only for local retention/scheduling, never as proof of origin freshness.
5. Importing an Invite performs no dial. The responder explicitly accepts. Invite and Accept signatures bind consent to hashes of the exact candidate sets. Checks are limited to those signed candidates for the expected Peer ID and reuse current address policy, Host, Recovery interaction, dial semaphore, bounded rounds and cancellation. A later Candidate Update does not inherit dial consent for its new addresses.
6. After a libp2p connection authenticates the expected Peer ID, a short v3 proof exchange binds a fresh online nonce to the exact Invite/Accept transcript over that same connection. The proof handler cannot dial.
7. Actual Direct/Relayed path, authenticated v3 proof, Control synchronization and Ping are distinct status facts. No invite signature, AutoNAT observation, STUN result, mapping, or candidate claim implies reachability.
8. Store active sessions and deadlines in RAM only. Do not serialize monotonic values or resume active authorization after restart.
9. Consider only a fixed-size hash ring for already accepted Invite envelopes if suppressing repeat explicit acceptance across restart is a product requirement. Never persist raw tokens or all session history.
10. Reuse the production Node, Identity, Candidate Collector, Recovery, Host, CLI, IPC and TUI surfaces; add no second connectivity engine.

## 6. Proposed v3 wire format

This is a schema sketch, not an approved wire contract. Use bounded canonical JSON and reject unknown fields, duplicate keys, noncanonical bytes, trailing data and oversized payloads. RFC 8785 JSON Canonicalization is a candidate; confirm a standard-library or vetted implementation before coding. Cross-language golden vectors are mandatory.

Proposed bounds:

- Complete portable URI: at most 32 KiB; decoded envelope at most 24 KiB.
- At most 16 candidates; each multiaddress at most 1,024 UTF-8 bytes.
- Peer ID at most 128 bytes; network/protocol identifiers at most 128 bytes.
- Public key and signature at most 512 decoded bytes.
- Session ID: 16 CSPRNG bytes. Challenges: 32 CSPRNG bytes. Candidate observation ID: 16 CSPRNG bytes.
- No signed or unsigned v3 field contains a wall-clock, peer-clock or monotonic timestamp.

Candidate descriptor:

    {
      "candidate_id": "base64url-16-random-bytes",
      "multiaddr": "bounded literal multiaddress",
      "transport": "tcp | quic-v1 | relay-v2",
      "family": "ipv4 | ipv6",
      "source": "listener | autonat | identify | peer-assisted | distributed-stun | external-stun | port-mapping | relay-reservation",
      "claim": "observed-unverified | confirmed-for-address | mapped-unverified | active-relay-unverified",
      "owner_network_generation": 7,
      "owner_socket_generation": 4
    }

The enum vocabulary must be reconciled with current source/claim fields before implementation. A signed remote confirmed-for-address claim remains untrusted metadata; it cannot promote local reachability. Existing netpolicy and diagnostic-mode rules remain authoritative.

### InviteV3 — portable out-of-band message

    {
      "protocol": "prnl.interactive-invite",
      "schema": 3,
      "type": "invite",
      "network_id": "pornaul-main",
      "session_id": "16 random bytes",
      "initiator_peer_id": "canonical libp2p Peer ID",
      "initiator_public_key": "base64url marshaled libp2p public key",
      "initiator_challenge": "32 random bytes",
      "candidate_revision": 1,
      "candidate_set": [ ... ],
      "authorization": {
        "action": "bounded-connect-check",
        "candidate_set_digest": "SHA-256 of this exact canonical candidate set",
        "purpose": "establish-this-peer-session"
      },
      "signature": "base64url libp2p identity signature"
    }

Validation: exact version/type/network; bounded canonical payload; Peer ID derived from key; valid signature; candidate-set digest matches; current candidate address, transport and expected Peer ID policy. No expiry comparison is made. Import creates a pending local session and displays origin candidate age as unknown; it does not dial. The authorization applies only to this immutable candidate set and the recipient's own stricter local dial/time limits. It records the initiator's intent for the responder to perform only this bounded check after the responder's explicit Accept.

### AcceptV3 — portable out-of-band response

    {
      "protocol": "prnl.interactive-invite",
      "schema": 3,
      "type": "accept",
      "network_id": "pornaul-main",
      "session_id": "same session ID",
      "invite_digest": "lowercase SHA-256 of canonical signed Invite",
      "initiator_peer_id": "same initiator",
      "responder_peer_id": "canonical responder Peer ID",
      "initiator_challenge": "exact challenge from Invite",
      "responder_challenge": "new 32-byte CSPRNG challenge",
      "candidate_revision": 1,
      "candidate_set": [ ... ],
      "consent": {
        "action": "bounded-connect-check",
        "invite_candidate_set_digest": "exact digest authorized by Invite",
        "responder_candidate_set_digest": "SHA-256 of this exact canonical candidate set",
        "purpose": "establish-this-peer-session"
      },
      "responder_public_key": "base64url marshaled libp2p public key",
      "signature": "base64url libp2p identity signature"
    }

Validation: exact active Invite/session/digest/challenge; responder key derives responder Peer ID; responder differs from initiator; consent names the exact Invite and responder candidate sets; candidates pass local policy. Import at the initiator requires its own still-active session and monotonic deadline. Consume Accept once; an exact duplicate may return current status but never redial. The signed Accept authorizes the initiator's bounded check of the responder's exact candidate set. Each receiver applies its own hard attempt/time/concurrency caps; signed consent cannot raise them.

Responder must not Accept on parse. Show signer, candidate provenance, age unknown, intended action and local deadline before explicit consent.

### CandidateUpdateV3 — portable or over an existing authenticated path

    {
      "protocol": "prnl.interactive-invite",
      "schema": 3,
      "type": "candidate-update",
      "network_id": "pornaul-main",
      "session_id": "active session ID",
      "transcript_hash": "SHA-256 of exact signed Invite and Accept",
      "sender_peer_id": "one transcript participant",
      "recipient_peer_id": "other participant",
      "sequence": 2,
      "update_nonce": "32 random bytes",
      "candidate_revision": 2,
      "candidate_set": [ ... ],
      "public_key": "base64url marshaled sender key",
      "signature": "base64url libp2p identity signature"
    }

Validation: exact active transcript and recipient; key/Peer ID binding; sequence greater than the last accepted sequence from this sender; bounded candidate policy. Lower/equal is replay. Update never extends the overall session deadline. A higher sequence can replace that sender's candidate snapshot but does not authorize a dial to newly introduced addresses. The user must explicitly start a new bounded attempt for that revision; a future explicit session-wide grant could be considered separately. Repeated candidate_id cannot extend receiver-local retention. The sender must not mint new IDs for old observations solely to imply freshness.

If a path exists, send the same signed update through an authenticated v3 session operation. Without a path, it remains an explicit out-of-band token. Signature and sequence prove attribution/order within the active session, not real-world age. Delivery of an update alone must not silently cause another dial.

### Online SessionProof messages

Proposed stream protocol ID: /pornaul/interactive-invite/3.0.0. Use the existing Host and only the authenticated connection already established by bounded candidate checks. A stream must not silently cause Recovery or a new dial. Bound each frame to 4 KiB, deadline to 10 local seconds, and attempts per peer/session. Reject unknown sessions without inserting state.

    Request:
    {
      "schema": 3, "type": "proof-request",
      "session_id": "...", "transcript_hash": "...",
      "initiator_peer_id": "...", "responder_peer_id": "...",
      "initiator_challenge": "...", "responder_challenge": "...",
      "proof_nonce": "new 32-byte initiator CSPRNG nonce",
      "candidate_revision_initiator": 1, "candidate_revision_responder": 1,
      "initiator_public_key": "...", "signature": "..."
    }

    Response:
    {
      "schema": 3, "type": "proof-response",
      "session_id": "...", "transcript_hash": "...",
      "initiator_peer_id": "...", "responder_peer_id": "...",
      "proof_nonce": "exact request nonce", "accepted": true,
      "responder_public_key": "...", "signature": "..."
    }

Every proof message has a separate signature domain. The authenticated stream RemotePeer and signer key must both match the expected identity. The responder requires a live accepted session and exact transcript/challenge pair, then consumes proof_nonce once. The initiator requires an exact outstanding nonce and active local deadline. An identical request may receive a cached response during the same live session; it cannot restart dial work.

The response proves that the expected identity answered a fresh challenge on that authenticated connection. The connection proves the selected runtime path only. Responder-local status means it received a valid request and wrote a response; initiator-local status means it verified the response. Do not claim a globally synchronized completion instant.

## 7. Signed bytes and transcript

Each message signs a canonical JSON payload with signature omitted and a distinct NUL-terminated domain:

    PRNL CONNECT Interactive Invite v3
    PRNL CONNECT Interactive Accept v3
    PRNL CONNECT Interactive Candidate Update v3
    PRNL CONNECT Interactive Session Proof Request v3
    PRNL CONNECT Interactive Session Proof Response v3

Payload includes protocol, schema, type, network, session, ordered Peer IDs, public key, relevant challenge, candidate revision and consent/action fields. The public key must derive the signer's Peer ID.

Transcript digest proposal: SHA-256 over a dedicated transcript domain, length-prefixed canonical signed Invite bytes, and length-prefixed canonical signed Accept bytes, including both signatures. Golden vectors must reject cross-message, cross-session, cross-peer and cross-version substitution.

No private key, monotonic timestamp, credential or raw token appears in diagnostics. Token output remains a user-requested artifact and follows existing redaction/export rules.

## 8. Message count and achievable freshness

| Stage | Established | Not established |
| --- | --- | --- |
| A creates Invite | A signed exact claims and generated unpredictable challenge; A starts local monotonic deadline | B has not seen it; token may be copied/delayed |
| B imports Invite | Signature/key/claims validate; B starts its own monotonic deadline | B cannot know creation time or whether A still has state; candidate age is unknown |
| B explicitly Accepts | B consents to exact transcript and signs response to A's unpredictable challenge; B collected its own locally eligible candidates | A cannot infer out-of-band transfer delay from signature or B's clock |
| A imports Accept | A matches its active challenge/session and local deadline, then consumes response once | Does not prove candidate reachability or exact response age |
| Authenticated connection and proof | Expected Peer ID is live on actual connection and answered a fresh online challenge bound to transcript | Does not establish UTC, future availability, or reachability of other candidates |

Two manual transfers suffice for a bounded user-approved attempt. Online proof is automatic over the established path. If tokens arrive after A's local deadline, A rejects them. A first-time recipient cannot recognize an unseen old Invite; import must not auto-dial and explicit Accept must be visible and bounded. An optional third out-of-band Start authorization could add another active-state check but still cannot reveal absolute age; it worsens UX without solving the fundamental limit.

Before proof, state is pending/unverified. A valid signature does not authorize chat or future data-plane traffic. Direct/Relay, proof, Control and Ping are distinct facts.

## 9. State machines

### Initiator

| State | Event | Action/check | Next state |
| --- | --- | --- | --- |
| Empty | Create Invite | Collect only locally eligible candidates; create session ID/challenge; store transcript anchor and monotonic deadline; sign | InviteIssued |
| InviteIssued | Import Accept | Require active session, exact digest/challenge/IDs, valid consent/signature/policy; consume once without resetting deadline | Accepted / BoundedChecks |
| BoundedChecks | Candidate attempt | Exact signed candidates only, existing semaphore/backoff, strict rounds/window and cancellation | WaitingForUpdate, Failed or AuthenticatedTransport |
| AuthenticatedTransport | Open proof stream | Verify RemotePeer; make fresh proof nonce; bind transcript and revisions | ProofPending |
| ProofPending | Valid response | Verify key/Peer ID, transcript, exact outstanding nonce and active state | SessionAuthenticated |
| Any active state | Higher Candidate Update | Verify transcript/recipient/sequence; replace candidate set; do not extend overall deadline; await explicit local authorization before dialing new addresses | WaitingForConsent |
| Any active state | Cancel/expiry/shutdown/restart | Cancel work and discard challenge | Cancelled / Expired |

### Responder

| State | Event | Action/check | Next state |
| --- | --- | --- | --- |
| Empty | Import Invite | Bounded canonical signature/key/address checks; rate/capacity check; start local monotonic deadline; show candidate age unknown; no dial | InvitePending |
| InvitePending | Explicit user Accept | Collect current local candidates; generate responder challenge; sign response; optionally commit bounded digest tombstone before returning token | Accepted |
| Accepted | Candidate check | Only after explicit user authorization; exact Invite candidates within existing limits | BoundedChecks or AuthenticatedTransport |
| AuthenticatedTransport | Proof request | Require authenticated RemotePeer, exact transcript/challenges, active state; consume proof nonce; sign/return response | ProofResponded |
| Any active state | Candidate Update | Same transcript, other participant, strictly higher sequence; no session renewal; no dial to new addresses until explicit local authorization | WaitingForConsent |
| Any active state | Cancel/expiry/shutdown/restart | Cancel and discard active challenges | Cancelled / Expired |

An identical Invite imported during the same active responder session may return the already-created Accept to support delivery recovery, but cannot create new candidates or dial budget. Different transcript with same session ID is rejected.

## 10. Sequence diagrams

### Normal two-transfer flow

    Peer A / initiator                 User/file transfer                  Peer B / responder
    create Invite; store N_A and
      local monotonic deadline
             |---------------- Invite ------------------------------->|
             |                                  verify; age = unknown;
             |                                  start B-local deadline;
             |                                  no dial on import
             |                                  explicit user Accept;
             |                                  collect B-local candidates;
             |                                  create N_B; sign Accept
             |<--------------- Accept -------------------------------|
    match N_A, transcript, Peer B,
      active local deadline; consume once
    bounded candidate checks          <==== existing libp2p Host ====>
    authenticate expected RemotePeer
    A -> B proof request (fresh C_A, transcript, N_A, N_B)
    A <- B signed proof response (echo C_A and transcript)
    report proof/path; Control and Ping remain separate

### Candidate refresh with no current path

    A creates signed CandidateUpdate(sequence n+1, same transcript)
      -> user/file transfer -> B checks active session and higher sequence
      -> original local session deadlines remain unchanged
      -> explicit local start/consent for the replacement revision
      -> one bounded check within existing Core limits
      -> if connection succeeds, run online proof
      -> otherwise remain waiting/failed; no unbounded retry

### Delayed or replayed message

    old Invite -> B import: signature may validate; origin age remains unknown
      -> no network action until explicit consent
      -> B may produce only a bounded Accept/check
      -> A has no active matching session or local deadline expired
      -> no active challenge/proof state; proof is rejected
      -> no v3 session completion is reported

If a selected persistent digest ring contains the accepted Invite, B rejects it as previously consumed. If it has been evicted or never seen, bytes alone cannot establish its age.

## 11. Replay and restart options

| Option | Security guarantee | Restart behavior | Resource/UX |
| --- | --- | --- | --- |
| A. Ephemeral active sessions only | Active challenge/transcript/sequence rejects replay during that process. Issuer with no pending state rejects replayed Accept/proof. | All active state dies. Recipient may re-import and explicitly accept the same old Invite because it has no durable record. | Lowest storage/privacy cost. A may reject the resulting response; user gets a clear “create a fresh Invite” outcome. |
| B. Bounded persistent replay registry | Rejects recorded session/Invite digests while retained | Active sessions still die; never restore monotonic deadlines | Example 4,096 SHA-256 digests = 128 KiB raw plus index. No trusted UTC means no safe time expiry; FIFO eviction eventually permits an old replay. |
| C. Ephemeral challenge plus minimal persistent tombstones | Active challenge is primary connection gate; bounded digest ring suppresses repeat explicit acceptance of recently consumed Invites after restart | Active session discarded; retained consumed Invite rejected; an Accept without active initiator state cannot complete | Recommended if cross-restart duplicate suppression matters. Crash after tombstone commit but before token export may burn that Invite; user must create another. |

### Recommendation and limit

Use C only if cross-restart suppression of a previously accepted Invite is required. Keep a fixed-capacity per-profile ring of hashes of complete signed Invite envelopes, not raw tokens, candidate addresses or all session activity. Proposed cap is 4,096 entries, private permissions, bounded atomic update and no time-based expiry. Commit the tombstone before returning Accept; storage failure fails closed for that acceptance. A crash after commit may require a new Invite.

This is not eternal replay prevention. After eviction, an old Invite may be explicitly accepted again. An unseen delayed Invite cannot be identified as old by a first-time receiver without trusted time or prior state. The security boundary remains: import alone does nothing, explicit consent is required, actions are bounded, and completion requires the issuer's active challenge over an authenticated path.

It is unnecessary to persist every SessionID or Candidate Update. An active random challenge is required for consequential actions; after the bounded session ends no challenge is active. Persisting all IDs forever adds privacy/storage cost without eternal assurance. Never persist active session deadlines, raw tokens or monotonic values; never expire tombstones using wall time.

## 12. Candidate freshness model

### Owner-local observation

The owner keeps local observation time and expiry in monotonic form. Invite/Accept creation includes only candidates eligible at that moment. Candidate Update re-reads the current Candidate Collector and never rewrites old timestamps. A stable candidate_id is assigned when a real observation is created and retained across re-signing.

Local candidate eligibility ends at the existing TTL or a local network/socket generation change. The next snapshot uses a higher signed revision. Existing Candidate Collector and Reachability Manager remain authoritative.

### Remote observation

A remote candidate's origin age is unknown. Receiver may record local receive_monotonic and impose a bounded local retention/scheduling TTL, but that means only “this copy has been held locally for no more than this process duration.” It must not be called “the endpoint was observed within this interval.”

The receiver validates source syntax, address policy and expected Peer ID; it dials the exact candidate only after consent. Successful authenticated connection validates the selected path at that time. A signature does not repair a stale candidate.

### Re-signing and generation

The source must not mint a new candidate_id or revision solely to re-sign an old observation. The production collector associates candidate_id with the original local monotonic record. Repeated Identify/peer-assisted metadata cannot renew it absent a genuinely new observation under source policy.

Receiver rejects repeated sequence values and does not extend local retention for a repeated candidate_id. A malicious signer can still invent a new ID for an old address; only a successful connection confirms a route.

Candidate transport/family remain explicit: TCP/QUIC × IPv4/IPv6 are independently checked, as are valid relay candidates. Existing port-mapping, AutoNAT, STUN and peer-assisted source policies remain. Signed source/claim values are not promoted to trusted reachability.

Network/socket generations are issuer-local tags, not comparable to the receiving machine's generation. A receiver may compare a sender's revisions only within that sender's active session. No remote monotonic time is transmitted.

## 13. Pre-completion actions and no-path behavior

| Phase | Permitted | Prohibited |
| --- | --- | --- |
| Import Invite | Bounded parse/signature/key/address checks, local rate/capacity, consent display | Dial, create Relay reservation, trigger External STUN, persist raw token, mark connected |
| Explicit Accept | Collect local candidates, sign one response, perform only the bounded check set covered by the Invite's exact candidate-set authorization, store digest tombstone if selected | Arbitrary addresses, system/network changes, unlimited retries, candidate-policy bypass |
| Import Accept | Match active challenge/session and consume once; bounded check on exact responder candidates | Reset local deadline, accept mismatch/replay, duplicate attempts |
| Authenticated transport | Verify actual libp2p RemotePeer/path; run proof stream | Treat signed hints as reachability; let proof handler create a dial |
| Proof complete | Record transcript proof on actual path; continue existing Control/Ping validation separately | Claim UTC, future availability, public reachability, or Direct if connection is Relayed |
| Candidate Update | Same active transcript and higher sequence; display replacement; require explicit local consent before dialing new addresses | Renew session lifetime, auto-dial newly introduced addresses, accept lower revision, artificially preserve stale observation |

Whether responder starts simultaneous checks immediately after explicit Accept is an architecture decision. It helps NAT traversal but means a user-approved old Invite may cause finite outbound traffic. Conservative choice is to wait for the inviter to dial, but that may fail with NATs requiring simultaneous checks. Recommended compromise: allow the initial check only after explicit Accept, only for the exact signed candidate set and within existing global/per-peer limits, with a clear “Invite age unknown” consent. Mere import never causes network actions. A later Candidate Update does not inherit this authorization; show the new set and require an explicit local start action before dialing it.

If no path is available, no proof occurs and session remains pending/failed until local expiry or cancellation. Do not create a new connectivity manager. Use current Core dial/recovery controls. A failed v3 proof does not close unrelated existing Core connections.

## 14. Backward compatibility and integrations

1. Preserve Advanced Invite v1/v2, Interactive v1/v2 and Candidate Update v2 byte formats and strict timestamp validation.
2. Use distinct v3 URIs, e.g. prnlconnect://session/v3/invite, /accept and /candidate-update; exact schema dispatch only.
3. A v3 parse failure must never fall back to v1/v2. Older binaries report unsupported version.
4. Keep current commands; add explicit v3 selectors. Do not silently downgrade or reinterpret an existing token.
5. User may explicitly create a fresh v1/v2 invite if clocks are suitable. UI explains absolute-time dependence.
6. Do not add token fields to Control State, Registry, DHT or logs. The v3 proof uses a dedicated bounded control-plane stream on the existing Host; it carries no user traffic.
7. Keep one Candidate Collector, Recovery, dial semaphore and snapshot/event path.

Proposed user-facing integration, not implemented:

- TUI: invite interactive-v3; accept a v3 Invite; session connect a v3 Accept; retain status/cancel/refresh. Show remote age unknown, local monotonic time remaining, proof stage, and actual Direct/Relayed path.
- Automation CLI: extend existing invite create/accept/connect/update and session status/cancel with explicit v3 selection. Keep complete values on file/stdin paths and structured JSON status; never log raw tokens or private data.
- IPC: add versioned request variants to existing profile-local API, call existing Node APIs and reuse size/deadline/concurrency/rate limits. No public listener or second Host.
- Snapshot/events: separate signature, user consent, check start/result, online proof, actual path, Control and Ping. Bound event history and redact token.

## 15. Future test matrix

Invite-layer fake-clock tests and real TLS/QUIC tests must remain separate.

| Scenario | Expected behavior | Property |
| --- | --- | --- |
| Equal clocks | v3 succeeds; v1/v2 unchanged | Baseline and compatibility |
| Offsets ±5 minutes, ±1 hour, ±24 hours, ±30 days, ±1 year, ±10 years at each exchange | v3 Invite/Accept validation does not read calendar time; local deadlines remain local. v1/v2 preserve current results. Do not infer TLS success. | Clock independence |
| Wall jump forward/backward at every exchange | No extension/shortening of active monotonic deadline | Monotonic expiry |
| Suspend/resume where monotonic pauses/continues | Characterize each OS; old local candidates invalidated on generation change; proof still needs fresh challenge | Platform lifecycle |
| Invite signature, key, network or candidate tampering | Reject before state/dial | Integrity/authenticity |
| Valid but delayed unseen Invite | Show age unknown; no dial on import; explicit consent; issuer without active state cannot complete proof | Offline freshness limit |
| Duplicate Invite while active | Return stored response/status; no new collection or dial budget | Idempotence |
| Accepted Invite replay after restart | C + retained digest rejects; A allows only explicit bounded reacceptance; document distinction | Replay policy |
| Accept replay or conflicting Accept under same ID | No second attempt; conflict rejected | One-use/transcript |
| Legacy Confirm replay | Existing v1 result unchanged | Compatibility |
| Candidate Update lower/equal sequence, wrong transcript/recipient | Reject without state change | Replay/integrity |
| Higher Update, same candidate ID | No freshness/retention renewal | Candidate freshness |
| Higher Update, genuinely new local observation | Owner-local TTL checked; remote age remains unknown; update does not dial until a new local consent action | Provenance/bounds |
| Cross-session/version/type replay | Reject | Domain separation |
| Wrong authenticated RemotePeer | Close proof stream; no proof success | Peer identity |
| Proof nonce replay/wrong transcript/late response/concurrency | Reject or bounded idempotent reply; no second completion | Liveness/replay |
| Network/socket generation change | Invalidate local set; higher update required; no session renewal | Generation binding |
| TCP/QUIC, IPv4/IPv6, relay candidates | Existing policy and actual path reported | Candidate/path correctness |
| No path | Bounded failure; no false authenticated/reachable state | Honest failure |
| Flood, oversized JSON, slow stream, registry capacity, tombstone corruption | Early rejection; memory/goroutines/disk bounded; explicit failure policy | Resource safety |
| Restart initiator before Accept/after Accept/during proof | No active state restored; reject without matching challenge; new Invite works | Restart behavior |
| Restart responder after Invite/Accept/during proof | Challenges gone; new explicit session required; digest ring behavior follows selection | Restart behavior |
| Control/Ping after proof | Run and report independently | Separation of evidence |

### Real-network tests later

After separately scoped TLS & Genesis Clock Research, use controlled test systems with mismatched clocks and no manual changes to user machines. Test Direct and Relayed separately, network changes, candidate updates, restart and resume. Local fake-clock tests do not establish TLS/QUIC behavior under a wrong OS clock. This research ran no WAN or remote experiment.

## 16. Recommendation and unresolved decisions

Recommended: distinct v3; no UTC fields; random session/challenges; per-endpoint monotonic deadlines; explicit responder consent; bounded candidate-only checks; authenticated proof on existing connection; active state in RAM; optional bounded digest ring for consumed Invites; remote candidate age explicitly unknown; no second connectivity manager.

Joint approval is needed for:

- Option C tombstones vs ephemeral-only A, including crash-before-export and disk/privacy tradeoffs.
- Whether explicit Accept authorizes responder-side simultaneous checks.
- Exact session/action/proof durations and candidate attempt budget; v2 values are reference values, not automatically inherited.
- Canonical JSON approach and whether a dependency is justified.
- Automatic in-band Candidate Update delivery when a path exists versus manual file exchange only; either way, new addresses require explicit local start consent before dialing.
- Suspend/resume handling per supported platform.
- Profile-local tombstone path, atomic persistence and corruption response if C is selected.

## 17. Proposed v0.5.17.5.2 scope

Proposal only; not authorization. If approved, .5.2 should first freeze threat model, message schema, canonical signatures, state transitions, replay policy, consent and timing bounds. Publish cross-language golden vectors and deterministic tests before production changes. A development-only validation prototype may reuse production Identity and Node test machinery; it must not create an independent Invite parser or connection manager. Demonstrate clock-offset, replay, cancel/restart, bounded storage and compatibility behavior. Defer production TUI/CLI/IPC exposure until architecture review.

Not proposed: TLS bypass, changing libp2p security, external time services, full ICE, new transport, Relay/Exit/Data Plane, WAN claims, or release.

## 18. Research limits

Source-based review of the local checkpoint only. No production code/profile change, Go tests, Race Detector, vet, build, WAN, SSH, VM/VPS, system-time change, TLS setting or external service. The proposal does not establish Windows runtime behavior or resolve the earlier unconfirmed TLS bad_certificate report.
