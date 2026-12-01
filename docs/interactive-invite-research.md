# Interactive Invite / Answer Research — v0.5.13

**Status:** design proposal only. No format, command, UI, protocol, or dependency was changed. A manual invite is an optional external signaling channel; it does not remove the need for signaling or guarantee a direct path.

## Current v1 baseline

`internal/config/connect_uri.go` implements `prnlconnect://invite/v1/...`. The parser limits a link to 8 KiB and 16 addresses, validates supported TCP, QUIC v1 and Circuit Relay forms, and requires a Peer ID to match the multiaddresses. It carries address hints, not a signed session, protocol capability exchange, candidate provenance, candidate-specific freshness, replay protection, or reachability proof. The actual connection must still authenticate the claimed Peer ID through libp2p. The format and manual use are documented in [Connect URI](connect-uri.md).

Do not silently change v1 semantics. A separately versioned v2 is needed if a threat-reviewed design is approved.

## What candidate information helps

| Field | Available now? | Value | Trust / lifetime rule |
|---|---|---|---|
| Peer ID | Yes, existing identity | Target binding for libp2p authentication | Treat as an expected identity, not proof that the invite sender controls it until signature/authenticated connection verifies. |
| Protocol/schema version | v1 has URI version | Parsing and compatibility | Unknown major version must reject safely; optional fields may be ignored only within a defined schema rule. |
| Supported transports/capabilities | Available in Control State for authenticated peers | Avoid checks using unsupported path types | In an offline invite they are signed claims, not verified negotiation. Keep an allowlisted small set. |
| TCP / QUIC v1 IP multiaddresses | Host/Identify/Control/registry state may supply | Possible dial targets | Scope and provenance required; only libp2p dialer should use them, and resulting peer ID must authenticate. |
| Listening/local endpoints | Host knows local listeners | LAN scenario only | Do not include by default. Explicit local-network sharing should show the IP disclosure and require user action. Never include loopback/wildcard/Docker automatically. |
| Identify observed endpoint | Reachability Manager records it | Useful hypothesis for the same mapped UDP socket | Source and time must be shown. An endpoint observed by peer X may map differently toward peer Y and is never reachability proof. |
| AutoNAT-confirmed endpoint | Available from current reachability state | Stronger recent evidence for the tested address | Still specific to address/transport/time and the test vantage; do not guarantee reachability from the recipient's network. |
| UPnP/NAT-PMP mapped endpoint | Current mapping manager can report mappings | Potential direct candidate when mapping remains live | Mapping success is not external reachability. Include only while mapping is current; the present mapper supports UPnP/NAT-PMP, not PCP. |
| Relay multiaddress | Registry/Control State can know advertised relay path | Robust fallback when reservation/path is current | Only include a bounded, fresh, non-diagnostic relay path. Reservation status is not an unbounded guarantee. Do not export loopback diagnostic circuits. |
| Candidate provenance, family, transport, priority | CandidateManager already has most of these | Helps candidate ordering and diagnostics | Priority is a local preference, never authority. Keep source/status distinct from cryptographic identity. |
| Observation time / lifetime | Existing state stores timestamps and TTL | Limits stale dial hints | Sign issuance and per-candidate age; use local receipt time for own cap. Absolute timestamp comparison is vulnerable to clock skew. |
| Network generation | Current process has a local generation | Can invalidate the issuer's previous snapshot | Receiver cannot compare two machines' generation numbers. Treat as opaque issuer epoch/change marker, not proof of freshness or comparable version. |
| NAT behavior label | Not reliably available as a complete, destination-independent fact | Could inform strategy if measured correctly | Do not transmit a categorical “symmetric NAT” inferred from one STUN server or one peer. Per transport and vantage only; privacy-sensitive. |
| Session ID / one-time nonce | Not in v1 | Replay detection and session correlation | Generate cryptographically random value; bounded local replay cache; do not use as reusable credential. |
| Private key / permanent token | Must never be included | None | Never serialize identity key, profile secret, long-lived credential or logs. |

## Candidate envelope proposal

If approved, define `prnlconnect://invite/v2/` as a compact, versioned envelope. The first candidate implementation should use the standard library and the existing libp2p identity APIs; a new serialization or compression dependency is not justified until real-world link/QR size is measured. Canonical JSON plus base64url is straightforward but expands content. An alternative is a carefully specified canonical compact encoding, but it would need independent parser review and cross-platform fixtures. Do not introduce an ad-hoc binary codec.

Conceptual signed fields:

```json
{
  "schema": 2,
  "peer_id": "<libp2p peer id>",
  "public_key": "<libp2p public key encoding>",
  "app_version": "<version>",
  "protocols": ["/pornaul/control/1.0.0"],
  "transports": ["tcp", "quic-v1"],
  "session_id": "<random one-use id>",
  "issued_at": "<signed timestamp for display/replay policy>",
  "candidates": [
    {
      "multiaddr": "<address ending in /p2p/<peer-id>>",
      "transport": "quic-v1",
      "family": "ipv4",
      "source": "autonat|identify|mapped|active|relay|history",
      "claim": "confirmed-for-address|observed-unverified|mapping-unverified|active-relay|historical",
      "observed_age_ms": 1200,
      "max_age_ms": 60000,
      "network_epoch": "<opaque issuer generation>"
    }
  ],
  "signature": "<identity signature over domain-separated canonical payload>"
}
```

This is a conceptual schema, not a committed wire format. The final format should avoid redundant fields, cap the full link at the current 8 KiB budget unless usability evidence supports a reviewed change, and cap candidates at or below the current 16-address limit. Candidate count, protocol strings and every address component require explicit per-field limits.

### Signature and identity binding

Use the existing libp2p identity key to sign a domain-separated canonical payload, excluding the signature field itself. Verify the signature using the included public key and derive/verify that key's libp2p Peer ID equals the claimed Peer ID. If the public key can be recovered from a given Peer ID encoding, use the library's canonical rules; do not implement a parallel Peer ID/crypto parser. A valid signature proves only that the identity signed these bytes. It does not prove address reachability, current router mapping, honesty of the claim, or that the receiving network can dial it.

Every eventual stream still uses the existing libp2p authenticated transport. The invite should not contain a session secret unless a later feature has a narrowly defined authorization need. If a one-time capability is ever proposed, bind it to session ID, target Peer ID, expiry, use count and revocation, deliver it through a confidential channel, and redact it from URI history, clipboard logs, TUI events and diagnostics. Current design has no such requirement, so do not add credentials.

## Candidate validation and address policy

1. Validate envelope size and schema before allocating candidate structures.
2. Verify signature and public-key-to-Peer-ID binding before showing “verified identity.”
3. Parse each multiaddress with the existing multiaddr/libp2p parser; require the expected peer ID suffix and a supported transport.
4. Reject unspecified, multicast, link-local and special-use addresses. Reject loopback and private IPv4 by default. Permit a private LAN candidate only through a separate, visible user choice for a declared local-network use case; current local diagnostic exceptions must not leak into production invite parsing.
5. Never dial arbitrary DNS names or private IPs merely because a signed invite contains them. A user must explicitly accept an invite before any network attempt. Reuse current policy and the libp2p dialer; no raw socket scanner.
6. Preserve candidate source and claimed verification exactly. A signed “confirmed” label remains a remote claim; local connection success is established only after the expected libp2p Peer ID authenticates.
7. Sort deterministically by trusted local facts first: existing live connection, locally confirmed fresh candidate, fresh active relay path, recent authenticated success, fresh observed/mapped hint, then historical. Keep all available alternatives within the cap and both IP families/transports when appropriate.
8. Expire imported candidate state locally. Include signed issuance and per-candidate age, but never rely on the sender's wall clock alone. Clock skew and delayed messenger delivery mean a short receiver-local hard TTL and an explicit “refresh invite” UX are still needed.

Do not state that a mapping observed to one STUN or Identify peer will be the same when packets go to the invite recipient. Endpoint-dependent mapping specifically violates that assumption.

## Invite / Answer lifecycle

Proposed states are local session states, not shared network state:

`draft → issued → imported/validated → answer-created → answer-imported → checks-running → connected | relay-fallback | unreachable | expired | cancelled | rejected`.

The invite does not enter DHT, Peer Registry gossip, Control State propagation or public event streams. It is an explicit pairwise user exchange. Session state is bounded in memory and may be removed after completion; persistent peer identity and ordinary successful connection history continue through current paths.

### Two messages versus a third Confirm

Two messages are sufficient to exchange candidate sets: A sends Invite; B validates it, accepts and returns Answer containing B's candidates; A imports Answer. B already has A's candidates from Invite, so both sides can start bounded attempts once their local confirmation/acceptance state permits. This does not require synchronized wall clocks. To address delivery asymmetry, use paced, limited retries over a short local session window rather than schedule one single simultaneous packet at a timestamp.

A third Confirm is not inherently a correctness guarantee: if it is sent through the same asynchronous external channel, the final delivery still has delay and reordering. Prefer two messages for candidate exchange. Add a third `Ready`/Confirm only if a measured scenario proves that the recipient needs an explicit approval or that a staged start materially improves success; treat it as a UX/authorization signal, not a synchronized clock. Existing PRNL Coordination can be used if both endpoints already have a live coordinator path, but Interactive Invite must not require it.

### Connectivity checks and fallback

- Reuse the existing libp2p host, TCP/QUIC listeners, shared QUIC socket, dialer and authentication.
- Reuse CandidateManager validation concepts and current bounded Recovery scheduling; do not build an independent ICE-like background loop.
- Use a short finite attempt window, a small candidate checklist, capped parallelism (initial proposal: one transport attempt per peer at a time, then controlled fallback), per-candidate timeout, and jittered retry. The final values need measured timing and resource budgets.
- Start with candidates supplied by the other party; if a new authenticated connection or observed address arrives during the session, an optional bounded candidate refresh may replace stale candidates. It must remain source-labeled and session-bound.
- Direct success requires a normal authenticated libp2p connection. A successful TCP/QUIC dial is not a “hole-punch success”; only the DCUtR tracer can establish DCUtR outcome.
- If direct checks fail, use a current relay multiaddress only if the peer has a live/usable reservation path; otherwise report “no usable path” and retain the peer as a hint. Do not falsely report success because a relay address was parsed.
- Cancel all checks on user cancellation, node shutdown, expiry or successful connection. Keep active streams and existing relay paths intact while checking a direct alternative.

## Replay, resource and privacy threat model

| Threat | Proposed boundary |
|---|---|
| Forged Peer ID or endpoint substitution | Signature covers canonical peer ID, key binding, session, candidates and metadata; final connection verifies expected peer ID. |
| Replay of a previously valid invite | Random session ID, signed issue/expiry metadata, bounded expiring one-use cache, explicit user acceptance; cache loss/reinstall cannot provide global replay prevention, so short lifetime remains necessary. |
| Expired address / mapping | Per-candidate age and bounded receiver-local lifetime; mark stale and require refresh. Signature is not freshness proof. |
| Unsolicited dial/reflection/amplification | No dial before user acceptance; messages are external and small; no response larger than an accepted bounded request without consent. No open unauthenticated reflector. |
| SSRF/private-network probing | Scope validation, default rejection of private/link-local/loopback, explicit LAN sharing/dial consent, no arbitrary URL resolution or scans. |
| Candidate flooding/resource exhaustion | Max link 8 KiB; max 16 candidates or less; cap sessions per profile/peer, one active attempt set per target, bounded workers/timeouts/rates. |
| Local/public IP disclosure | Explicit preview before export; omit local candidates by default; clipboard/QR warning; redact raw endpoints in logs and export diagnostics. |
| NAT fingerprint disclosure | No categorical NAT type by default; if later used, opt-in, coarse and short-lived, explain information leak. |
| Identity/session secret leak | Never include private identity or permanent credentials; redact full invite from logs/command history; clipboard is sensitive. |
| Abuse of obsolete relay path | Include only fresh public relay path known at export time; require normal libp2p authentication and destination authorization. |

## UX and compatibility proposal

Retain current `prnlconnect://invite/v1/` parser and manual connect behavior. A future v2 UI can expose:

1. **Standard Invite:** current simple shareable address list, with honest “addresses may be stale” wording.
2. **Advanced Invite:** candidate provenance/status and transport summary; user can deselect local/private candidates.
3. **Interactive Invite:** create one-use session and copy/export; recipient import shows identity, version, candidate scope and expiry before Accept.
4. **Answer:** response link/file bounded to the same schema and Session ID; import completes candidate exchange.
5. **Session Status:** waiting for answer, checking candidate N, direct authenticated, relay path, expired or no known route; no endless spinner.

TUI remains English and network-core independent. The first prototype should be command-mode or wizard UI only after protocol and security review; it should not be added in this research stage. Future GUI/mobile clients can call the same core API; no `gomobile` dependency is needed for an invite format.

## Compatibility and exit criteria

Do not implement unless all of the following hold:

- The expected use case is cold join or pairwise recovery when no currently connected PRNL coordinator is available, but the user has an external channel to pass a link.
- The invite transports useful fresh candidates that are not already present in the v1 network file or local Recovery registry.
- An authorized WAN comparison shows improvement beyond existing v1 invite + a reachable entry point/relay, not only loopback.
- Direct and relay outcomes are separately measured; no claim of universal NAT support.
- v1 remains readable; signature, expiration, replay, link-length and private-address rules have independent tests.
- Candidate attempts reuse the one Recovery architecture and honor native libp2p backoff.

If it only produces stale candidate lists, requires synchronized clocks, cannot fit practical QR/messenger limits, or duplicates Connection Coordination without measured gain, keep v1 and reject the feature.

## References

- Current [Connect URI v1](connect-uri.md), [Connection Coordination](connection-coordination.md), [Candidate Manager](../internal/coordination/candidates.go), and [libp2p Peer ID specification](https://github.com/libp2p/specs/blob/master/peer-ids/peer-ids.md).
- Standards background: [ICE RFC 8445](https://datatracker.ietf.org/doc/html/rfc8445), [Trickle ICE RFC 8838](https://datatracker.ietf.org/doc/html/rfc8838), [ICE offer/answer RFC 8839](https://datatracker.ietf.org/doc/html/rfc8839), [STUN RFC 8489](https://datatracker.ietf.org/doc/html/rfc8489).

## v0.5.13.3 implementation decision

The follow-up stage implements a separate `/session/v1/` signed Invite/Accept/Confirm flow, reusing the existing v2 candidate collector and libp2p host. Confirm was included only as explicit transcript-bound start intent after the recipient's Accept; it does not schedule synchronized dial times. Attempts use `WithForceDirectDial`, `WithSimultaneousConnect`, existing shared sockets, the existing dial semaphore, native libp2p backoff, and a finite retry window. The current relay path is retained on direct failure, and a fresh public signed relay path may be tried as a bounded fallback. No candidate trickling, full ICE, or new Recovery worker was added. See [the v0.5.13.3 protocol report](interactive-invite-v0.5.13.3.md).
