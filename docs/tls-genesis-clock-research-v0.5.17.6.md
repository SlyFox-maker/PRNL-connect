# TLS & Genesis Clock Research — v0.5.17.6

Status: documentation-only source review on `feature/v0.5.17-clock-resilience`, based on checkpoint `f709ee62548e6d95ade329fe9e58da69ff3b52b9`. This is an architecture recommendation, not implemented behavior and not a release.

## Executive findings

- The current Host uses libp2p's stock secure transports. In `go-libp2p v0.50.0`, the default security order is TLS then Noise. PRNL does not set a custom `libp2p.Security` option. For peers that support both, an outbound TCP upgrade normally negotiates TLS first. A failed TLS handshake is not automatically retried with Noise on the same dial; Noise is the negotiated alternative when it is selected/supported, not a general failed-TLS fallback.
- The stock libp2p TLS transport makes and validates a self-signed, ephemeral certificate. The persistent libp2p identity signs a certificate extension binding its public key to the temporary TLS public key; the TLS handshake proves possession of the temporary key; libp2p checks the expected Peer ID. X.509 validity is still checked against the local OS wall clock. The default certificate is backdated by one hour and expires about 100 years after local certificate creation.
- QUIC in this dependency set uses that libp2p TLS identity for its TLS 1.3 handshake. TLS is integral to standardized QUIC; Noise cannot replace it inside the current QUIC transport. QUIC's relative transport timers and its server-local address-validation token age are separate from certificate validity. The shared UDP socket and quicreuse behavior are independent of the TLS clock issue and must remain intact.
- Stock libp2p Noise is a supported authenticated, encrypted security protocol for transports handled by the libp2p transport upgrader, including TCP. Its XX handshake uses fresh X25519 Noise keys and binds them to the persistent libp2p identity through signatures and Peer ID validation. The inspected handshake has bounded local deadlines but no X.509 validity or trusted-UTC comparison. This makes TCP + Noise a technically viable *conditional* Genesis security path when a TCP route exists and both endpoints negotiate Noise. This behavior has not been tested against altered OS clocks and is not selected first by PRNL's current default order.
- An untrusted calendar does not automatically prevent secure Genesis if a reachable TCP path can use authenticated Noise, or if the peers' local wall clocks happen to place the self-signed certificates inside both verification windows. The current application does not guarantee that path under arbitrary clock disagreement. When only QUIC is reachable and strict TLS verification rejects the peer certificate, there is no clock-independent QUIC security mode in this stack. With no usable direct, local-discovery, or relay path, no clock or security protocol can establish a connection.
- The historical `bad_certificate` cause remains **unknown**. The committed reports retain the alert label and the lack of a reproduced clock-skew test, but no paired raw initiator/responder handshake logs or certificate validity details were found. RFC 8446 describes `bad_certificate` broadly; it does not prove that a certificate failed because of time.
- Recommendation: keep current strict TLS and QUIC unchanged; retain stock Noise as a possible TCP security path. A separate implementation proposal should first validate a single-Host, Noise-first TCP security ordering (while keeping TLS registered for inbound/legacy negotiation) and preserve QUIC/TLS and the shared UDP socket. Do not implement a catch-all TLS-error retry, trust peer time, or weaken certificate checks. This is a candidate for review, not a design decision already accepted.

## Scope, versions, and evidence

The audit used the versions pinned in the repository's `go.mod` and read the configured module cache without changing it:

| Component | Resolved version |
| --- | --- |
| Go language/module directive | `go 1.26.0` |
| `github.com/libp2p/go-libp2p` | `v0.50.0` |
| `github.com/libp2p/go-libp2p-kad-dht` | `v0.43.0` |
| `github.com/quic-go/quic-go` | `v0.62.0` |

TLS, Noise, TCP, QUIC, quicreuse, AutoNAT, AutoRelay, Identify, Circuit Relay v2 and DCUtR are in the pinned go-libp2p module. PRNL creates its Host in `internal/node/node.go`; it enables AutoNAT v2 and the AutoNAT service, uses `QUICReuse` with the existing shared socket manager, and enables AutoRelay. It does not explicitly set a security protocol order. The audit reviewed exact tagged source files and the current PRNL call sites; it did not modify production code, module cache, dependency versions, system time or network state.

This was a source/documentation review only. There was no TLS/QUIC handshake experiment with altered clocks, no WAN, SSH, VPS, build, test, Race Detector, vet or cross-compilation. Linux and Windows runtime behavior under OS clock offsets is therefore unverified.

## Time model used in this report

- **OS wall clock:** the local calendar instant returned by `time.Now`. X.509 validity, Unix/RFC3339 timestamps and signed Invite times compare against this value. A timezone display setting alone does not change the instant; an incorrect system date/time does.
- **Absolute time / UTC encoding:** a timestamp serialized as Unix time or RFC3339. It has no Go monotonic reading. Another machine's absolute value is not trustworthy merely because it is signed or authenticated.
- **Monotonic elapsed time:** an in-process duration measured from a monotonic clock, such as `time.Since(start)` when both values came from `time.Now`. Go drops the monotonic component when serializing a `time.Time`; a restart cannot reconstruct elapsed time from it. Suspend behavior varies by operating system/runtime.
- **Local deadline/timer:** a bounded operation timeout or retry interval. It needs a functioning local timer/monotonic source, not trusted UTC. It can still be affected by platform suspend behavior or a timer/runtime defect.

## Time-dependency map

| Subsystem | Concrete clock use in inspected version | Consequence for Genesis / classification |
| --- | --- | --- |
| libp2p TLS | Certificate `NotBefore`/`NotAfter` are generated from `time.Now`; custom verification calls `x509.Certificate.Verify` without setting `VerifyOptions.CurrentTime`, so Go uses local current time. | A certificate can be rejected as not-yet-valid/expired when the two local clocks disagree enough. Not a trusted-UTC service. |
| TCP transport/upgrader | TCP connects first; libp2p then negotiates a registered security protocol and stream muxer. Handshake contexts/deadlines are local bounded durations. | Network reachability and security negotiation are independent failure stages. TCP itself has no certificate calendar check; its selected security transport does. |
| Noise | Fresh key generation uses `crypto/rand`; local context deadline may be applied to the socket. No absolute timestamp, X.509 certificate or calendar comparison is in the handshake path inspected. | Potentially independent of calendar time, but not of TCP reachability, secure randomness, expected-Peer-ID checks or functioning local deadlines. |
| QUIC and quicreuse | QUIC invokes the same libp2p TLS identity/configuration. quicreuse garbage collection compares in-process `time.Now` values. quic-go uses local transport timers; retry/address-validation tokens contain a locally generated timestamp and are aged by the issuing server with `time.Since` after decoding. | Strict TLS certificate time applies. Relative timers are local. A wall-clock step on the QUIC server can perturb its own token freshness; this is distinct from remote peer certificate validity. |
| QUIC 0-RTT/resumption | The libp2p TLS config sets `SessionTicketsDisabled: true`. The inspected quicreuse configuration does not set a `TokenStore` or `Allow0RTT`; these remain absent/false in the configured path. | No application-configured QUIC 0-RTT path was found. Do not attribute a Genesis TLS failure to session resumption without new evidence. |
| shared UDP socket | PRNL passes its existing `sharedQUICManager` through `libp2p.QUICReuse`; quicreuse intentionally reuses UDP listeners for QUIC and related datagram work and keeps in-process idle timestamps for garbage collection. | No calendar anchor is needed to share the socket. Clock work must not create a second QUIC socket or change port/mapping behavior. |
| Circuit Relay v2 | Reservation messages encode `Expire` as Unix UTC seconds. The client parses it with `time.Unix` and rejects an expiration earlier than its local `time.Now`. Circuit durations, handshake deadlines and stream deadlines are local durations. | A clock disagreement can make reservation lifecycle/expiry appear wrong. Relay changes reachability, not the secure-channel time model. A relay itself must already be reachable; the circuit still uses libp2p security for the endpoint path. |
| AutoRelay | Candidate/backoff/refresh scheduling uses local timers and a clock abstraction. It consumes libp2p reachability events and obtains reservations through an already usable peer path. | Its retry intervals do not establish UTC. Reservation expiry handed back by Circuit Relay is an absolute-time input. AutoRelay cannot bootstrap without an available relay candidate/path. |
| AutoNAT v1/v2 | Probe throttling, confidence, request deadlines and event processing use local timers / `time.Now`; the result is a dial-back observation from a connected peer. | It can operate without trusted UTC once peers can exchange requests, but cannot authenticate its way through a blocked route or bootstrap that path by itself. |
| Identify | Identify exchanges public keys, supported protocols, listening addresses and an observed address over a libp2p connection. Address TTL is managed by the peerstore. | An Identify observation is a candidate, not proof that an arbitrary third party can dial it. Identify itself requires an authenticated connection. |
| DHT | Kademlia v0.43.0 stamps received value records in RFC3339 and the value store parses that value and compares it using `time.Since`; persistence removes any monotonic component. | DHT record freshness after persistence is wall-time sensitive. DHT requests/discovery still require a reachable libp2p connection and cannot be the only Genesis path when no peer can be contacted. |
| Peer Registry / Peerstore / Recovery | PRNL persists registry wall timestamps/expiry, validates and re-anchors them on restore, and adds approved hints to the libp2p Peerstore. In-memory retry/backoff and connection deadlines are local durations. | Clock jumps may influence restored-hint freshness. A successful dial still must authenticate the target Peer ID; address history alone is not a connection. PRNL does not persist a separate libp2p Peerstore. |
| PRNL Control / peer time observations | Peer time observations compare wall readings but use the authenticated Control stream and local monotonic RTT. They are explicitly untrusted as UTC. | Unavailable before the first authenticated connection. Not a genesis clock oracle and never a basis to relax TLS or signed timestamp checks. |
| Distributed / external STUN | Binding exchange has no trusted-UTC field. RTT and observation TTL/backoff are local. The result is an observed mapping, not reachability proof. | Can contribute a candidate before direct peer authentication if configured, but cannot itself authenticate or create a route. External STUN use is not required by this research. |
| Port mapping | PCP/NAT-PMP/UPnP leases are finite protocol durations; PRNL schedules refresh/expiry locally. | A mapping may improve reachability but is neither a clock source nor a proof that a remote dial will work. No router setting was changed in this task. |
| Interactive Invite v1/v2 and Advanced Invite | Their signed issue/expiry/candidate fields retain strict absolute-time validation. | These formats remain dependent on locally comparable calendar time and are unchanged. |
| Interactive Invite v3 | Signed Invite/Accept/update/proof values contain no calendar expiry. The normal session, manual-action and candidate lifetimes are anchored to the local monotonic elapsed source. Diagnostic view timestamps are wall-clock display values. Proof requires an already authenticated connection and uses `WithNoDial`. | Removes the Invite-token UTC dependency, not TLS/QUIC dependence. It cannot establish the transport it later proves. |
| Resource Manager / bounded worker lifecycle | Limits are counts/bytes/scopes; handshake, circuit, worker and cancellation deadlines are local durations. | Not an UTC anchor. Expiry inputs inherited from Relay or persisted state remain subject to their own time semantics. |

### TLS certificate validity detail

The certificate is self-signed and added as its own temporary root for verification. `VerifyPeerCertificate` parses the remote certificate and calls `PubKeyFromCertChain`; this invokes `cert.Verify(x509.VerifyOptions{Roots: pool})` with no `CurrentTime`. The returned public key is then checked against the expected remote Peer ID, and the certificate extension signature over the temporary TLS public key is verified with the persistent libp2p public key. The TLS handshake itself proves possession of the temporary TLS private key. These are separate checks; passing the identity/signature checks does not bypass validity dates.

The default template uses `NotBefore = time.Now() - 1 hour` and `NotAfter = time.Now() + 100 years`. Therefore small offsets within the backdate can be tolerated, but the acceptance window is asymmetric: a receiver whose wall clock is substantially behind the certificate issuer can see `NotBefore` in the future, while a receiver ahead of the issuer may still be inside the unusually long `NotAfter`. In a pair of hosts with unequal clocks, one side can reject while the other side accepts. At exactly one hour, generation-call ordering and subsecond boundaries matter; it is not a safe guaranteed boundary. A matching large offset on both hosts can still make each self-issued certificate look currently valid to the other host; this says nothing about true UTC.

The TLS package exposes `WithCertTemplate`, which changes the locally generated certificate template. It does not supply a verification clock. The stock `libp2p.Security` API can register/reorder security transports, but no public app-level clock source for the standard TLS verifier was found. Making the validity interval wider would not remove the verifier's dependence on wall time and would further weaken the certificate freshness window; it is not recommended as a fix.

## TLS peer-authentication model

1. `NewIdentity` generates an ephemeral ECDSA P-256 key and self-signed X.509 certificate.
2. The certificate extension carries the persistent libp2p public identity key and its signature over the temporary TLS certificate public key.
3. TLS 1.3 establishes the encrypted channel and proves possession of the temporary certificate private key.
4. libp2p validates the certificate chain/time, validates the extension signature, derives the Peer ID, and checks it against the expected Peer ID when dialing a known peer.
5. `NextProtos` selects the libp2p ALPN. This custom identity verification is why the `InsecureSkipVerify` field alone must not be read as an omitted certificate check: libp2p deliberately performs its own X.509 verification callback. No part of this task proposes changing it.

## QUIC findings

`p2p/transport/quic.NewTransport` creates `p2ptls.NewIdentity` from the persistent libp2p key. Dial configures `ConfigForPeer` and passes it to quicreuse's QUIC dial; listener setup obtains the same libp2p TLS identity. The QUIC transport does not run the TCP security-protocol selector around that handshake. RFC 9001 defines TLS 1.3 as QUIC's security handshake, so Noise cannot be substituted inside QUIC while retaining standard QUIC.

The pinned quicreuse config sets QUIC v1, bounded receive windows and a 15-second keepalive. These are transport policy/timers, not certificate validity. Its shared UDP reuse manager has local idle/GC time handling and is explicitly used by PRNL. quic-go Retry/NEW_TOKEN address-validation tokens encode a timestamp generated by that server and are aged by the same server. Such token expiration is not evidence that remote system clocks are synchronized; a local wall step can still affect server-local token age. No configured token store/0-RTT or TLS session tickets were found in the standard PRNL path.

No supported standard API in the inspected versions injects a trusted clock into the libp2p TLS certificate verifier used by QUIC. Retaining QUIC without weakening its TLS security model is feasible for peers whose certificates pass the strict local validity check; it does not provide an arbitrary-clock-independent Genesis path.

## Noise findings

The pinned Noise transport uses `Noise_XX_25519_ChaChaPoly_SHA256`. The Go implementation creates a fresh X25519 Noise keypair for a handshake, exchanges encrypted handshake payloads, signs the Noise static public key with the persistent libp2p identity key, derives and checks the remote Peer ID, and verifies the signature. The libp2p Noise specification describes XX as mutual authentication and encryption of static keys/payloads, with replay-resistant handshake behavior.

The handshake applies a socket deadline only when the local context has a deadline. It has no X.509 certificate or absolute-time comparison. Fresh cryptographic keys still require a functioning operating-system random source, and the bounded operation needs working local timers. Those are prerequisites, not trusted-calendar requirements.

TCP is a raw stream transport followed by the libp2p upgrader, so it can negotiate Noise and then the normal stream multiplexer. A Relay changes the network path; it does not create a secure channel by itself or eliminate the need for a usable connection to a relay. A TCP circuit can carry a Noise-secured endpoint connection if the participating peers negotiate that protocol; QUIC remains TLS-secured.

### Negotiation behavior and compatibility

The current `DefaultSecurity` chain registers TLS before Noise. The outbound upgrader calls `multistream-select.SelectOneOf` once with the configured protocol list; the inbound side negotiates one protocol. The inspected code returns a selected protocol or a negotiation error; it does not retry a second secure transport after a selected protocol's handshake fails. This distinguishes (a) selecting Noise because the other peer does not offer TLS from (b) TLS failing for a certificate or network reason.

The stock current libp2p host supports both `/tls/1.0.0` and `/noise`. Older PRNL versions built with a libp2p version that has the same Noise protocol can interoperate at the protocol level, but their exact dependency versions, preference order, and runtime behavior must be checked for the target releases. A new node that initiates with Noise-first can potentially reach an older node whose inbound upgrader supports Noise; an older node that initiates TLS-first can still select TLS toward the new node and fail on clock disagreement. No cross-version skew test was performed.

## Prior `bad_certificate` evidence audit

The committed v0.5.17 audit, Invite time report, integration report and current Known Issues record say that `bad_certificate` was observed in an earlier Windows QUIC/TLS connectivity attempt and that clock skew was not established. A search of committed project text found no original packet trace or paired raw logs. Specifically absent from retained evidence are:

- the exact initiator and responder logs for the same connection attempt;
- which side sent versus received the TLS alert, and whether this was TLS over QUIC or another connection attempt;
- a correlated attempt/connection identifier and precise local monotonic stage durations;
- each host's local wall reading at handshake time and its independently measured offset/uncertainty;
- certificate `NotBefore`/`NotAfter`, which verifier rejected it, and the underlying Go `x509.CertificateInvalidError` reason;
- whether the failure happened during protocol negotiation, certificate validation, Peer ID matching, signature validation, or after TLS completion.

RFC 8446 defines `bad_certificate` broadly as a corrupt or otherwise unacceptable certificate (including signature verification examples); `certificate_expired` is a separate alert description. A reported alert label is not enough to identify which check failed, and it is not proof of a time issue. Plausible alternatives include not-yet-valid/expired dates, an invalid/malformed certificate or extension, signature/key mismatch, unexpected Peer ID, unsupported protocol/ALPN/cipher, a remote TLS policy rejection, an interrupted/replaced connection, or lower-layer QUIC/network failure that was collapsed by the caller. These are hypotheses only.

**Classification remains `unknown`.** Do not infer a root cause from clock monitor output or timestamp proximity alone. To resolve it later, collect sanitized structured diagnostics on both controlled peers, correlate the same attempt with a random local attempt ID, and preserve the exact typed local error category without exporting certificate DER, private material, Invite tokens or full sensitive addresses.

## Genesis Connectivity dependency diagram

```mermaid
flowchart TD
    A[Persistent local identity] --> B[Create/import signed Interactive Invite v3]
    B --> C[Candidate set: local listen, approved observations, optional mapping/STUN, relay hints]
    C --> D{Reachable path exists?}
    D -->|No| X[No transport handshake; Genesis cannot proceed]
    D -->|Direct TCP| E[TCP connect]
    D -->|Direct UDP| Q[QUIC v1 + strict TLS 1.3]
    D -->|Relay path| R[Reachable Relay connection + Circuit Relay path]
    E --> F{libp2p security negotiation}
    F -->|TLS selected| T[TLS 1.3 + X.509 local wall-time validity + Peer ID binding]
    F -->|Noise selected| N[Noise XX + identity signature/expected Peer ID; no calendar check]
    R --> RF[Relay path still needs authenticated libp2p connection/security]
    RF --> F
    Q --> T
    T --> G[Authenticated Host connection]
    N --> G
    G --> H[Identify / AutoNAT / Control / DHT / Peer assistance / Recovery]
    G --> I[Interactive Invite v3 online session proof]
    H --> J[Later candidate exchange, reservation, discovery, Ping]
    I --> J
    S[STUN / mapping] -. candidate assistance only .-> C
```

**Before the first authenticated connection:** local identity/key operations; candidate construction from the local listener; parsing and signature validation of a v3 Invite; limited out-of-band invite transfer; optional local discovery; endpoint reflection/mapping probes; and dials to supplied candidate addresses. STUN or Identify-style observations are not themselves authenticated endpoint proof. Identify, peer-assisted candidate exchange, distributed STUN, AutoNAT dial-back, Control synchronization, DHT routing discovery, Recovery through authenticated registry peers, Ping, and v3 online session proof require a working libp2p connection (AutoNAT dial-back additionally needs a reachable AutoNAT service).

**Consequences by topology:**

- If TCP reaches the peer and both endpoints select Noise, authentication can be independent of calendar time, subject to local deadlines, CSPRNG, peer-ID checks and key ownership.
- If TCP reaches the peer but TLS is selected, a wall disagreement can fail certificate validity before application-level Invite proof. A valid signed Invite cannot repair that transport failure.
- If only UDP/QUIC is reachable, strict TLS certificate validity remains required. The default QUIC transport has no Noise substitute.
- If a Relay is already reachable, it can provide a path. The Relay connection and endpoint security handshakes still use their configured libp2p security. Relay reservation expiry uses UTC, so badly skewed clocks can also affect reservation interpretation.
- If both peers are behind NAT and no candidate can be dialed, no shared Relay exists, and no direct path can be punched or mapped, neither Noise nor a clock change can create reachability. AutoNAT, Control, DHT, Recovery and peer time observations cannot bootstrap themselves from zero paths.
- If both systems have the same large wall offset, a self-signed TLS certificate may still be within both peers' local verification windows. This is relative compatibility, not validation of actual UTC.

## Architecture options

| Option | Security and time | Peer ID / Invite v3 / Relay | QUIC, NAT, Recovery and shared socket | Older peers, platforms, dependency and cost | Assessment |
| --- | --- | --- | --- | --- | --- |
| **A. Keep current strict TLS-first TCP + QUIC/TLS** | Retains current authenticated TLS 1.3 and X.509 validity. TCP and QUIC may fail when local certificate clocks do not overlap. | Persistent Peer ID and v3 format unchanged. Relay can carry traffic only after its own usable path exists; it does not remove certificate checks. | QUIC, UDP, shared socket, AutoRelay/DCUtR and current Recovery behavior unchanged. | No dependency/platform change; lowest maintenance. | Safest immediate freeze. Add better error attribution, but no clock-independent path guarantee. |
| **B. TCP + Noise only** | Stock Noise provides encryption and identity authentication without X.509 date validation. It still needs local timers and secure randomness. | Peer ID stays the persistent identity; v3 Invite unchanged. Relay over TCP can use it if all relevant endpoints negotiate Noise. | Leaves direct QUIC and shared UDP untouched only if the Host still registers QUIC; QUIC itself remains TLS. TCP remains subject to NAT/firewall reachability. Recovery can use the path if configured. | Stock library; low code volume but major policy/compatibility change if TLS is removed. Old TLS-only custom peers fail. Linux/Windows crypto path is portable in source, but runtime requires validation. | Not recommended as a global TLS replacement. Could be a constrained profile/security policy only after compatibility review. |
| **C. Coexistence: TLS + Noise on TCP; QUIC remains TLS** | Preserves both standard authenticated protocols. A deliberate Noise-first TCP policy can avoid the calendar check on that path; strict TLS remains available. No catch-all unauthenticated retry. | Existing identity, Invite v3 and stream protocols remain unchanged. Relay path can use whichever supported secure transport is negotiated. | Preserves QUIC, UDP NAT traversal, shared socket and recovery architecture. Security protocol order is Host/upgrader configuration, not a per-connection clock oracle; failed TLS is not auto-retried by current upgrader. | No dependency required. Must test old-initiator/new-responder and new-initiator/old-responder, inbound/outbound, Linux/Windows, Control/Ping/Relay/Recovery. Medium implementation/test cost. | **Recommended candidate for a separately approved stage:** keep TLS/QUIC; evaluate Noise-first TCP ordering while registering TLS for inbound compatibility. Not implemented or validated here. |
| **D. Use supported upstream API/configuration** | Current libp2p exposes `Security` registration/order and TLS identity certificate-template options. The inspected standard path exposes no trusted-clock injection for certificate verification. A different certificate template still uses local time for validation. | Peer ID semantics stay intact if the stock protocols are used. A custom security constructor is an application policy, not an upstream clock fix. | QUIC's TLS 1.3 requirements remain. No API found to replace QUIC TLS with Noise while retaining standard QUIC. | No new package needed for a Noise preference; any TLS verifier modification or custom QUIC transport would need separate upstream/security review. | Prefer existing upstream Noise over a libp2p/quic-go fork. No safe stock setting makes TLS/QUIC cert verification arbitrary-clock independent. |
| **E. Keep the limitation explicit** | No security changes. Strict TLS cert validity remains wall-clock dependent; Noise is not selected as a Genesis guarantee. | All existing formats and identities work as now. | Existing connectivity and shared socket are unchanged. An all-QUIC route with invalid certificate dates may have no path; without any network path no solution exists. | No code/dependency cost; transparent support limitation. | Required fallback statement even if C is later implemented. A successful TCP+Noise mode still cannot guarantee every topology. |

### Recommendation and explicit answers

1. **Can one safe Genesis path be established without a trusted calendar?** Conditionally yes at the protocol level: a reachable TCP path authenticated with stock libp2p Noise does not need a trusted calendar. Current PRNL does not guarantee that route because its default order prefers TLS, and this review did not test altered system clocks. Strict TLS may also succeed when both local clocks place the ephemeral certificates inside their validity windows, but it is not a general untrusted-time solution.
2. **Can QUIC be retained without weakening TLS?** Yes. Keep QUIC v1 and its strict TLS 1.3 identity/date checks for normal paths. That does not make QUIC independent of calendar time; standard QUIC uses TLS, and no stock Noise substitute was found.
3. **Can TCP + Noise be used as a supported alternate?** The pinned libp2p implements and registers Noise as a stock security protocol for upgraded stream transports. It preserves the expected Peer ID check and normal stream multiplexing. It is a feasible candidate if TCP is reachable and both peers negotiate `/noise`; current default order and absent clock-skew runtime tests prevent claiming PRNL currently provides a guaranteed Noise Genesis path.
4. **What remains impossible?** Cryptographic negotiation cannot create an IP path. Without a direct, local-discovery, mapped/punched or already reachable Relay path, Genesis is impossible. With only QUIC and rejected strict TLS certificates, this dependency set has no clock-independent QUIC security path. No clock-independent Invite can prove reachability or replace AutoNAT/Control/DHT connectivity.

## Threat model and trust boundaries

| Threat/failure | Required invariant |
| --- | --- |
| Active MITM or route manipulation | Never accept a candidate as identity proof. Authenticate the expected Peer ID through stock TLS or Noise before Control/Invite proof. |
| TLS downgrade or forced fallback | Do not treat any TLS failure as evidence of clock skew. If a future TCP Noise path is enabled, it must be a standard registered Noise protocol with expected-Peer-ID validation; record the selected protocol and keep QUIC TLS unchanged. Review whether fallback can be induced by an attacker and whether it masks other failures. |
| Compromised/stale persistent identity | Time-independent Noise authenticates possession of the persistent key but supplies no UTC-backed key revocation. Existing user identity/pinning policy remains authoritative; no remote claim can silently replace the key. |
| Replay | Preserve Noise XX and v3 transcript/session/replay checks. Keep v3 process-local replay limitation visible; do not introduce wall-time-based trust as a replacement. |
| Malicious or colluding peer time observations | Peer-relative observations are not UTC and cannot change system time, authorize certificates, or relax signed Invite bounds. |
| Stale or poisoned candidates | Candidate source, freshness, scope and target Peer ID remain validated. STUN/Identify observations are hints, never authentication or public-reachability proof. |
| Clock rollback/jump/suspend | Keep bounded local timers and monitor diagnostics. Treat restored wall-time records conservatively. Never extend candidate or certificate lifetime based on untrusted peers. |
| No route / blocked transports | Report a network/transport failure distinctly from a certificate/identity failure. Do not claim Recovery or Relay can guarantee a path without a reachable entry point. |

## Safe diagnostic proposal (not implemented here)

Diagnostics should classify the layer at which the attempt stopped, not infer cause from a single alert string. Proposed bounded structured fields:

| Field | Safe value / rule |
| --- | --- |
| `attempt_id` | Random local correlation ID, scoped to one dial attempt; do not derive from Invite or identity. |
| `stage` | `candidate`, `dial`, `transport`, `security-negotiation`, `security-handshake`, `peer-id-check`, `identify`, `control`, `invite-proof`. |
| `transport` / `security_protocol` | `tcp`, `quic`, `relay`; `tls`, `noise`, `unknown` only when known from the selected protocol. |
| `role` / `failure_side` | `initiator` or `responder`; `local` when the local verifier emitted a typed failure, `remote-alert` when only a peer alert is known, otherwise `unknown`. |
| `category` | `network-unreachable`, `dial-timeout`, `transport-negotiation`, `security-negotiation`, `certificate-not-yet-valid`, `certificate-expired`, `certificate-invalid`, `peer-id-mismatch`, `identity-signature-invalid`, `tls-alert`, `quic-handshake`, `noise-handshake`, `unsupported-security`, `cancelled`, `unknown`. Emit a precise certificate category only when the local typed error confirms it. |
| `certificate_validity` | Optional enum (`not-yet-valid`, `valid`, `expired`, `unknown`) and sanitized bound delta bucket from a local X.509 error; never log DER, private keys, identity signature bytes, or full cert extensions. Do not include exact wall readings by default. |
| `elapsed_ms` | Local monotonic durations by phase; never compare timestamps from different machines as if clocks were aligned. |
| `expected_peer_match` | Boolean or typed mismatch. Avoid full Peer IDs in broadly exported diagnostics. |
| `candidate_source` / `path_kind` | Existing bounded source and `direct`/`relayed`; omit full sensitive multiaddresses from generic logs. |
| `network_generation` | Local generation integer only. |
| `alternative_attempts` | Bounded list of actually attempted transport/security options and safe outcome categories. Do not label a protocol “failed” if it was not selected/attempted. |

A remote `bad_certificate` alert should be reported as `tls-alert` plus `failure_side=remote-alert`, unless the other endpoint supplies the correlated local typed verifier error. This retains `unknown` where evidence is insufficient.

## Future validation plan

No system clock is changed in this stage. For a later, separately approved integration stage, use disposable isolated Linux and Windows VMs or snapshots; ensure no production profiles, keys or services are involved. Run both (a) same offset on both hosts and (b) one host offset while the other remains correct, in both orientations. Record local offset setup separately; never correlate event order solely by displayed UTC.

### Offset matrix

| Clock scenario (A relative to B) | TCP + Noise expectation | TCP + TLS / QUIC + TLS expectation | Notes |
| --- | --- | --- | --- |
| Equal, both nominal | Secure handshake should succeed if route and protocol are available. | Expected to pass strict certificate validity. | Baseline per OS and transport. |
| Equal, both shifted by ±5m | No calendar dependency in Noise. | Expected to pass because both certificates and verifiers share the offset and the local one-hour backdate covers small generation skew. | Not a trusted-UTC proof. |
| A differs from B by ±5m | No certificate-time check in Noise. | Expected within the default backdate in either direction, subject to scheduling/runtime; verify, do not assume. | Capture both verifier sides. |
| A differs by ±1h | No calendar dependency in Noise. | Boundary-sensitive: one receiver may be at/outside `NotBefore` due to certificate-generation timing and precision. Do not encode a guaranteed PASS. | Test just inside and outside the nominal one-hour backdate too. |
| A differs by ±24h | No certificate-time check in Noise. | The side whose clock is behind the issuer by more than the backdate should reject as not-yet-valid; the opposite side may still be within the 100-year `NotAfter`. TLS may fail asymmetrically. | Verify actual local typed error/alert. |
| A differs by ±30d, ±1y, ±10y | Same Noise expectation, assuming the OS timer and CSPRNG work. | Same asymmetric not-yet-valid behavior for the host behind the certificate issuer; overall TLS/QUIC handshake should not be claimed successful. | Use fresh Hosts/certificates for every case. |
| No direct path and no Relay | No handshake can start. | No handshake can start. | Expected `network-unreachable` / no candidate, not a clock conclusion. |

At each offset, test direct TCP with TLS explicitly selected, direct TCP with Noise explicitly selected, direct QUIC/TLS, and existing Relay paths over TCP and QUIC separately. Include asymmetric host order (A dials B, then B dials A), confirm the current production configuration still has no enabled TLS session-ticket/QUIC 0-RTT path, recovery after disconnect, v3 Invite import/Accept/Confirm/proof, Control synchronization and Ping. Keep strict validation enabled in every test. A missing route is recorded separately from security failure.

### Validation classes

| Class | Purpose | Proves / does not prove |
| --- | --- | --- |
| Application fake-clock tests | Existing `internal/networkclock` and v3 tests. | Local expiry/diagnostic behavior only; not TLS, QUIC or OS clock behavior. |
| Library-level deterministic tests | Small tests with explicit certificate timestamps/verification times where upstream APIs permit. | Exact verifier behavior in isolation; not host configuration or real network. Do not patch Go/libp2p or suppress validation. |
| Local transport integration | Two independent Hosts with controlled direct/relay paths on each supported OS. | Negotiation, identity, stream, Control, Ping and recovery within one runtime; not real NAT. |
| Isolated OS-clock integration | Disposable snapshot VMs, both same-offset and asymmetric-offset matrix, Linux and Windows. | Real TLS/Noise behavior under that VM/runtime setup; not a universal platform guarantee or WAN. Restore snapshots instead of changing primary machine time. |
| Real network test | Separately authorized WAN path, record actual candidates and selected transport. | Only the topology and clock setup tested; do not generalize to all NAT/CGNAT. |
| Physical Windows runtime | Run exact build on Windows 10/11 after Linux and VM gates. | Actual console/runtime behavior only; cross-build alone is insufficient. |

## Recommended follow-up scope, pending joint acceptance

If the architecture review accepts a time-independent TCP path, a separate implementation task should be limited to:

1. Add an explicit, documented Host-level TCP security preference using the stock libp2p `Security` registration API. Prototype Noise-first while retaining TLS as a registered inbound/compatibility option; do not fork dependencies or alter QUIC TLS.
2. Confirm the exact negotiation behavior for current/current, current/older and older/current initiators. Do not promise that an old TLS-first initiator can use Noise after a TLS certificate failure.
3. Run isolated wrong-clock Linux/Windows transport tests with strict Peer ID and signature checks, then Control, Ping, Invite v3 proof, Recovery and Relay where the path exists.
4. Add stage-aware typed diagnostics before considering any automatic fallback. Never map generic `bad_certificate`, TLS alert, timeout or QUIC error to “clock skew.”
5. Keep candidates, port mapping, shared QUIC socket, DHT/Recovery and relay policy unchanged unless a reproducer demonstrates a concrete defect.
6. Preserve the limitation: no correct time-independent path is guaranteed when TCP/Noise is unavailable; QUIC remains TLS-bound; no path means no connection.

No production code change is approved by this research report. The proposed scope must be jointly accepted before implementation.

## Source references

### Repository and exact pinned source

- Repository `go.mod`: Go `1.26.0`, go-libp2p `v0.50.0`, kad-dht `v0.43.0`, quic-go `v0.62.0`.
- PRNL Host construction and options: [`internal/node/node.go`](../internal/node/node.go) (Host setup around `StartWithOptions`; includes `EnableAutoNATv2`, `EnableNATService`, existing `QUICReuse` and AutoRelay, with no custom security option).
- TCP, security negotiation and Noise framing: go-libp2p `v0.50.0` [`p2p/transport/tcp/tcp.go` (`TcpTransport.Dial`, `dialWithScope`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/tcp/tcp.go#L250-L290), [`p2p/net/upgrader/upgrader.go` (`Upgrade`, `setupSecurity`, `negotiateSecurity`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/net/upgrader/upgrader.go#L137-L222), and [`p2p/security/noise/handshake.go` (`runHandshake`, `generateHandshakePayload`, `handleRemoteHandshakePayload`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/security/noise/handshake.go#L29-L64).
- libp2p default security and selection: [`defaults.go` at go-libp2p v0.50.0](https://github.com/libp2p/go-libp2p/blob/v0.50.0/defaults.go#L26-L33), [`upgrader.go`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/net/upgrader/upgrader.go#L325-L355).
- TLS identity, certificate template, custom verifier and identity extension: [`crypto.go`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/security/tls/crypto.go#L37-L103), [`peer verification`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/security/tls/crypto.go#L111-L209), [`certificate template`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/security/tls/crypto.go#L239-L285).
- Noise handshake, signature binding and Peer ID check: [`handshake.go`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/security/noise/handshake.go#L22-L64), [`identity validation`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/security/noise/handshake.go#L217-L285).
- QUIC uses libp2p TLS and existing quicreuse: [`transport.go`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/quic/transport.go#L72-L100), [`QUIC dial`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/quic/transport.go#L136-L160), [`quicreuse config`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/quicreuse/config.go#L9-L20).
- quic-go address-validation token timestamps/age: [`token_generator.go`](https://github.com/quic-go/quic-go/blob/v0.62.0/internal/handshake/token_generator.go#L18-L43), [`server token validation`](https://github.com/quic-go/quic-go/blob/v0.62.0/server.go#L660-L677).
- Circuit Relay expiration: [`client reservation.go`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/protocol/circuitv2/client/reservation.go#L103-L125), [`relay reservation encoding`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/protocol/circuitv2/relay/relay.go#L619-L640).
- AutoRelay scheduling and reservation refresh: go-libp2p `v0.50.0` [`p2p/host/autorelay/relay_finder.go` (`background`, `runScheduledWork`, `refreshReservations`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/host/autorelay/relay_finder.go#L168-L230), [`refreshReservations`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/host/autorelay/relay_finder.go#L678-L725), and [`p2p/host/autorelay/options.go` (`RealClock`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/host/autorelay/options.go#L175-L212).
- AutoNAT v1/v2 and Identify: go-libp2p `v0.50.0` [`p2p/host/autonat/autonat.go` (`getPeerToProbe`, `probe`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/host/autonat/autonat.go#L385-L430), [`p2p/protocol/autonatv2/client.go` (`GetReachability`, `getReachability`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/protocol/autonatv2/client.go#L51-L105), and [`p2p/protocol/identify/id.go` (`createBaseIdentifyResponse`, `consumeMessage`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/protocol/identify/id.go#L636-L680).
- DCUtR local elapsed timing and stream deadline: go-libp2p `v0.50.0` [`p2p/protocol/holepunch/holepuncher.go` (`initiateHolePunch`, `initiateHolePunchImpl`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/protocol/holepunch/holepuncher.go#L187-L245) and [`p2p/protocol/holepunch/svc.go` (`incomingHolePunch`)](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/protocol/holepunch/svc.go#L170-L233).
- Resource Manager policy: go-libp2p `v0.50.0` [`p2p/host/resource-manager/rcmgr.go`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/host/resource-manager/rcmgr.go) and [`limit.go`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/host/resource-manager/limit.go) enforce resource scopes/capacities; they do not provide a trusted clock or alter TLS validation.
- DHT value receive-time stamp and age test: [`routing.go`](https://github.com/libp2p/go-libp2p-kad-dht/blob/v0.43.0/routing.go#L68-L70), [`value_store.go`](https://github.com/libp2p/go-libp2p-kad-dht/blob/v0.43.0/records/value_store.go#L155-L164) and [`expiry`](https://github.com/libp2p/go-libp2p-kad-dht/blob/v0.43.0/records/value_store.go#L191-L202).
- PRNL persisted registry and retry lifecycle: [`internal/node/registry.go` (registry persistence/restore)](../internal/node/registry.go), [`internal/node/recovery.go` (`restorePeerstore`, `runRecovery`, `connectAutomatically`)](../internal/node/recovery.go), and [`internal/node/recovery_policy.go` (`recoveryAddressAllowed`, `rank`)](../internal/node/recovery_policy.go).
- PRNL STUN observations and candidate expiry: [`internal/node/stun_state.go` (`ProbeSTUNPeer`, `runSTUNProbes`, `stunSnapshot`)](../internal/node/stun_state.go) and [`internal/node/external_stun.go` (`performExternalSTUNWithProviders`, `makeExternalObservation`)](../internal/node/external_stun.go).
- PRNL finite port-mapping lifecycle: [`internal/portmapping/manager.go` (`run`, `reconcile`, `nextDelay`, `renewalDelay`)](../internal/portmapping/manager.go) and [`internal/portmapping/pcp.go` (`Map`, `Remove`)](../internal/portmapping/pcp.go).
- PRNL v3 no-dial proof and monotonic session expiry: [`interactive_time.go`](../internal/node/interactive_time.go#L154-L162), [`interactive_v3.go`](../internal/node/interactive_v3.go#L1178-L1219).
- Earlier evidence: [`time dependency audit`](time-dependency-audit-v0.5.17.md), [`v3 Core report`](interactive-invite-v3-core-v0.5.17.5.2.md), [`v3 integration report`](interactive-invite-v3-integration-v0.5.17.5.3.md), and [Known Issues](known-issues.md).

### Primary specifications and API documentation

- [RFC 9001: Using TLS to Secure QUIC](https://www.rfc-editor.org/rfc/rfc9001.html) — standardized QUIC TLS integration.
- [RFC 8446, §6.2 alert descriptions](https://www.rfc-editor.org/rfc/rfc8446.html#section-6.2) — `bad_certificate` is broad; `certificate_expired` is a distinct alert.
- [libp2p Noise specification](https://github.com/libp2p/specs/blob/master/noise/README.md) — `/noise` negotiation, XX, identity signature and handshake properties.
- [Go `x509.VerifyOptions`](https://pkg.go.dev/crypto/x509#VerifyOptions) — zero `CurrentTime` means current time is used.
- [Go `time` package](https://pkg.go.dev/time#Time) — monotonic component and serialization semantics.
