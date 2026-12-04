# Noise-First Security & Genesis Connectivity — v0.5.17.6.1

Status: local implementation checkpoint on `feature/v0.5.17-clock-resilience`, based on v0.5.17.6 research. This is not a production release, a WAN result, or proof of operation under incorrect operating-system clocks.

## Change summary

The single libp2p Host now explicitly registers the stock security transports in this order:

1. Noise (`/noise`)
2. TLS (`/tls/1.0.0`)

This uses `libp2p.Security` with the upstream Noise and TLS constructors. It changes only the preference used by the libp2p transport upgrader. It does not retry Noise after a selected TLS handshake fails: Noise is selected when negotiation chooses it, not as a catch-all fallback. TLS remains registered for peers that offer TLS, including TLS-first legacy initiators.

The option is not TCP-only. Circuit Relay's client transport passes its virtual connection through the Host's upgrader too. QUIC does not use this selector: it retains its built-in TLS 1.3 handshake. The existing `QUICReuse` shared socket, STUN, port mapping, transport settings, Relay, DCUtR, identity, and Host lifecycle are unchanged.

No dependency, wire protocol, certificate verifier, TLS configuration, identity path, or user profile changed.

## Security negotiation behavior

The pinned go-libp2p v0.50.0 `Security` option appends registered secure transports to the Host configuration in option order. The outbound upgrader selects among its registered security protocol IDs in that order. If the selected protocol's handshake fails, this code path returns the handshake error; it does not fall through to another security transport. If the remote does not support a proposed protocol, negotiation can proceed to a mutually supported protocol.

### Compatibility matrix

| Initiator | Responder | Observed result | Evidence / limit |
| --- | --- | --- | --- |
| Noise-first | Noise-first | `/noise` | Independent stock libp2p TCP fixture Hosts; both `ConnState` values checked. |
| Noise-first | TLS-first | `/noise` | The responder fixture uses `libp2p.DefaultSecurity` order from the pinned module. It models the old preference; it is not an older PRNL executable. |
| TLS-first | Noise-first | `/tls/1.0.0` | The initiator fixture uses the pinned module's default TLS-first registration. It models the old preference; it is not an older PRNL executable. |
| Noise-first | TLS-only | `/tls/1.0.0` | Noise is rejected during protocol selection and TLS is negotiated; no handshake-error retry is involved. |
| Noise-first | Noise-only | `/noise` | Independent stock libp2p TCP fixture Hosts. |
| TLS-only | Noise-only | rejected | No common security protocol; the typed multistream error is classified as unsupported security when it remains available. |
| Any valid initiator | Wrong expected Peer ID | rejected | The connection is not retained. The public dial path may not preserve the typed mismatch through libp2p's error aggregation; diagnostics do not infer a precise type from error text. |

The matrix verifies protocol-order compatibility, not compatibility with every historical PRNL dependency version or release. In particular, a TLS-first old initiator can still choose TLS toward a new peer and fail strict certificate validation when local clocks disagree; no failed TLS handshake is retried with Noise.

## Selected-transport visibility

- **Direct TCP:** `ConnState.Security` reports the negotiated protocol. The integration test observed `/noise`; the compatibility matrix also observed `/tls/1.0.0` where TLS was selected.
- **Direct QUIC:** the pinned QUIC transport performs TLS 1.3 but its `ConnState` reports no security protocol ID. The local connection summary displays `TLS 1.3 (QUIC; implicit)` as an explicit transport fact, not as a value negotiated by the TCP upgrader.
- **Circuit Relay:** the Relay client invokes the Host upgrader for the virtual endpoint connection. Its outbound `capableConn.ConnState` reports the circuit transport and hides the security ID; the incoming upgraded side can expose `/noise`. Local tests require an authenticated relay circuit and observe `/noise` on an endpoint where the API provides it. The UI labels an empty circuit field `not reported (circuit)` and does not infer the hidden value. The relay path is verified by the circuit address and successful Control/Invite exchanges.

The TUI adds the protocol only to existing peer/topology detail views. The profile-local Automation `connections` command includes the available `SecurityProtocol` summary. Failed connect, ping, and interactive-connect IPC responses gain an additive `failure_category`. It is derived from typed causes only: cancellation, timeout, typed Peer ID mismatch, typed X.509 invalidity, TLS alert, QUIC handshake/transport error, unreachable network, and typed multistream negotiation failure. When libp2p hides the cause, the result remains `unknown` or a broader typed category. A generic `bad_certificate` is never mapped to clock skew. No protocol-specific Noise handshake error type is available through this app-level path, so those failures remain unknown unless a supported typed cause survives.

No private key, raw certificate, Invite token, candidate payload, full address, or Peer ID was added to generic diagnostics. Existing local `connections`/Snapshot behavior is unchanged except for the protocol summary field.

## Connectivity integration

Local stock-libp2p tests cover:

- Direct TCP: Noise selection, Control state exchange, and Ping.
- Direct QUIC: successful connection, Control state exchange, and Ping; the summary accurately identifies QUIC's implicit TLS 1.3 despite the missing `ConnState.Security` ID.
- Circuit Relay v2: authenticated circuit establishment, Control protocol behavior, and Interactive Invite v3 online proof/candidate update. A separate test exercises Chat through a relay circuit.
- Existing Recovery circuit dial behavior remains covered by the package's prior test suite. No Recovery, Relay, AutoRelay, DCUtR, or DHT policy was changed.
- Automation JSON and TUI peer/topology detail views expose only the available protocol fact.

These are local integration tests, not evidence of WAN, NAT/CGNAT, DCUtR reliability, or changed-clock operation.

## Clock-related conclusions and retained dependencies

Noise-first makes a Noise-secured TCP upgrader path available when both peers negotiate Noise and a TCP path exists. It does not guarantee that path, eliminate the need for correct cryptographic randomness and functioning local deadlines, or repair a missing route.

The following dependencies remain unchanged:

| Subsystem | Time dependency | Status |
| --- | --- | --- |
| TCP with TLS | libp2p TLS certificate `NotBefore` / `NotAfter` validation uses the verifier's local OS wall clock. | Confirmed dependency; strict verification unchanged. |
| QUIC | Built-in TLS 1.3 certificate validation uses local OS time. QUIC server token age uses server-local elapsed/time data. | Certificate dependency confirmed; token behavior under wall-clock jumps not tested here. |
| Circuit Relay v2 | Reservation expiry is encoded as Unix time and compared with local time. | Confirmed dependency in pinned library; unchanged. |
| AutoRelay | Scheduling/backoff uses local timers and reservation expiry from Relay. | Confirmed source behavior; runtime under shifted clocks untested. |
| DHT persisted values | Stored record timestamps use absolute serialized time for freshness handling. | Confirmed dependency in pinned library; unchanged. |
| Peer Registry / restored hints | Persisted freshness metadata is validated and re-anchored using local time rules. | Existing behavior; no change here. |
| Advanced Invite and Interactive Invite v1/v2 | Signed issue, expiry, skew, and candidate-age checks use absolute local time. | Confirmed dependency; validation was not relaxed. |
| Interactive Invite v3 | Active deadlines use local monotonic elapsed time, but process-local sessions/replay state are not durable. | Existing documented behavior; unchanged. |
| Suspend/resume | Monotonic clock behavior across suspend differs by runtime/platform. | Unverified; no platform test in this stage. |

The previously observed `bad_certificate` remains **unknown**. No paired verifier-side evidence establishes clock skew as its cause. KI-19 and KI-20 remain open unchanged.

## Validation

Resource checks before the full suite showed 22 GiB free on `/`, 3.4 GiB free on the `/tmp` tmpfs, and approximately 1.9 GiB available RAM. The existing persistent Go caches were used; no cache was created or cleared.

Targeted checks passed:

| Check | Result |
| --- | --- |
| Security compatibility, failures, direct TCP/QUIC, and typed failure categories (`internal/node`) | PASS, 0.159 s. |
| Circuit Relay Control, Interactive Invite v3 proof, and Chat over Relay (`internal/node`) | PASS, 0.906 s. The relay proof test confirms `/noise` where an endpoint's `ConnState` exposes it and tolerates the upstream circuit wrapper's omitted field. |
| Peer detail and topology detail rendering (`internal/tui`) | PASS, 0.010 s. |
| Automation `connections` JSON reports TCP `/noise` (`cmd/pornaul`) | PASS, 0.042 s. |
| Final direct QUIC `ConnState` omission and implicit TLS summary regression check | PASS, 0.124 s. |

The full suite passed with `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./...`; `internal/node` completed in 274.963 s, and every package passed. After the full suite, the only Go changes were a comment clarification and an extra direct-QUIC assertion; that assertion was rerun in the targeted test above. `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go vet -p 1 ./cmd/pornaul ./internal/node ./internal/tui` passed with exit code 0.

Race Detector was not run: this change adds no application-owned goroutine, shared state, or synchronization path; concurrency remains inside the existing libp2p Host and is covered by its upstream implementation. No OS clock was changed. No altered-clock, WAN, SSH/VPS, physical Windows, cross-compilation, or real old-binary test was performed. This report records only local source-backed and integration-test evidence.

## Isolated OS-clock validation plan (not run)

Use disposable, isolated Linux and Windows VMs or snapshots only. Preserve strict certificate verification and use fresh test identities/Hosts for each case. Test equal clocks and asymmetric directions at ±5 minutes, ±1 hour, ±24 hours, ±30 days, ±1 year, and ±10 years. At each offset, test direct TCP forced to stock Noise, direct TCP using TLS, and QUIC/TLS; test both dial directions. Record local typed verifier outcomes separately from remote alerts. Then, where a route exists, check authenticated Control, Ping, Invite v3 proof, Recovery, and Relay behavior. Include no-route cases as network failures, not clock results. Restore snapshots rather than changing the primary machine or any production host. This plan is not evidence that a test has passed.

## Upstream source references

- go-libp2p v0.50.0 [`Security` option](https://github.com/libp2p/go-libp2p/blob/v0.50.0/options.go) and [default secure transport registration](https://github.com/libp2p/go-libp2p/blob/v0.50.0/defaults.go).
- go-libp2p v0.50.0 [transport upgrader negotiation and security setup](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/net/upgrader/upgrader.go).
- go-libp2p v0.50.0 [Circuit Relay client invoking the upgrader](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/protocol/circuitv2/client/transport.go) and [circuit `ConnState` behavior](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/protocol/circuitv2/client/conn.go).
- go-libp2p v0.50.0 [QUIC transport configuration](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/quic/transport.go) and [QUIC `ConnState`](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/transport/quic/conn.go).
- go-libp2p v0.50.0 [Noise handshake](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/security/noise/handshake.go), [TLS identity and verification](https://github.com/libp2p/go-libp2p/blob/v0.50.0/p2p/security/tls/crypto.go), and the [libp2p Noise specification](https://github.com/libp2p/specs/blob/master/noise/README.md).
