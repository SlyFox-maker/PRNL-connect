# v0.5.13.3 — Interactive Invite / Accept & Coordinated Connectivity

## Scope and result

Interactive Invite adds a pairwise, out-of-band candidate exchange for two people who can exchange links through a channel they choose. It reuses Advanced Invite v2 candidate collection and validation, the existing libp2p identity and host, shared QUIC sockets, the standard libp2p dial path, Control Protocol, Ping, Registry, and Recovery. It does not need a connected PRNL coordinator to perform the exchange or start its bounded checks.

**Current-stage note:** v0.5.13.4.3 changes the synchronization and freshness policy described below. The initiator's explicit `confirm` command starts its bounded checks while it delivers Confirm; the responder still explicitly reviews and approves the checks. See [Cross-Platform Connectivity & Invite UX v0.5.13.4.3](cross-platform-connectivity-v0.5.13.4.3.md) for the current lifecycle, candidate TTL threshold, and implementation status. The historical v0.5.13.3 section below records the original flow.

This is a signed candidate exchange, not a general NAT traversal guarantee. Candidates are endpoint hints, not proof of reachability. Local loopback tests establish the handshake and libp2p behavior only; they do not establish WAN, NAT, or CGNAT traversal.

## Wire format

The versioned URI forms are:

```text
prnlconnect://session/v1/invite/<unpadded-base64url-canonical-json>
prnlconnect://session/v1/accept/<unpadded-base64url-canonical-json>
prnlconnect://session/v1/confirm/<unpadded-base64url-canonical-json>
```

All envelopes use schema `1`, the fixed Pornaul network ID `pornaul-main`, a 128-bit random session ID, signed Unix-millisecond issue/expiry times, and the current identity's serialized libp2p public key. The canonical JSON structs have fixed field order. Parsers reject unknown JSON fields, trailing/non-canonical JSON, type/path mismatches, URI queries/fragments, malformed base64url, and messages larger than 32 KiB.

Each signed candidate state contains Peer ID, application version, Control/proxy protocols, capabilities, transports, state revision, issuer-local network epoch, diagnostic-mode marker, and up to 16 Advanced Invite v2 candidates. Each candidate preserves its full multiaddress, source, verification claim, transport, IP family, observed/expiry times, network epoch, and socket generation. Candidate addresses are limited to 1 KiB and retain the v2 public-address policy. Direct TCP and QUIC v1 candidates are accepted. Relay candidates must be a public TCP/QUIC Circuit Relay v2 address with one relay Peer ID and the signed destination Peer ID, and must have `relay-reservation` / `active-relay-unverified` provenance. Claims remain unverified at the receiver.

Production candidate collection does not export private, loopback, link-local, documentation, multicast, or other special-use endpoints. The explicit `-relay-diagnostic` path may carry loopback-only candidates; the receiver must also opt into that mode. That test exception is not used to alter production reachability.

## Handshake and signatures

1. **Invite:** A signs its candidate state using the domain `PRNL CONNECT Interactive Invite v1\0`.
2. **Accept:** B validates the Invite and its signature/Peer ID binding, then signs B's current candidate state. Accept contains a digest of the exact serialized signed Invite and names both Peer IDs. `accept` makes no network request.
3. **Confirm:** A verifies the Accept against the exact local Invite and signs an envelope containing and hashing the same Invite/Accept transcript. The Confirm signature uses a separate domain. It is an explicit start-intent and transcript binding, not a clock-synchronization message.
4. Both participants explicitly start. A uses `session start <id>` for its locally issued session. B reviews the Confirm and authorizes checks with `connect-session <confirm-uri>`; the TUI displays the verified identity/candidate summary and requires `Y` or Enter. Headless `connect-session` is itself an explicit command.

Public keys are decoded through libp2p APIs and must derive the exact claimed Peer ID. Invite, Accept, and Confirm use separate signature domains. Accept and Confirm bind the exact previous signed envelope bytes through SHA-256 digests. A successful candidate dial is still accepted only when the libp2p connection authenticates the expected Peer ID.

Confirm was retained after reviewing the two-message alternative. Invite and Accept alone exchange sufficient candidate data, but this workflow requires a separate explicit decision after reviewing the imported transcript and must prevent candidate import from starting any dial. Confirm carries that decision from the initiator and lets the responder inspect the same verified transcript. It does not make manual delivery synchronous and does not guarantee simultaneous-open success.

## Local session lifecycle

The bounded local states include `awaiting accept`, `awaiting confirm`, `ready to connect`, `awaiting local confirmation`, `checking direct candidates`, `connected direct`, `already connected directly`, `connected via relay`, `relay fallback retained`, `waiting for fresh candidates`, `unreachable`, `expired`, `cancelled`, and `rejected`.

No session state, full URI, signature transcript, or session token is persisted or gossiped. Duplicate identical Invite import returns the already-created Accept; a conflicting use of the same session ID is rejected. Confirm is one-use within the lifetime of the current process. Session entries are capped at 32 total and 4 non-terminal sessions per peer, with terminal entries retained for at most five minutes. A running attempt is limited by the existing two-slot node dial semaphore, and a second active Interactive session to the same peer is rejected. No background session worker or Recovery loop is created.

Invite lifetime is at most 10 minutes. Candidate expiry is reported separately from session expiry; the UI shows the earliest candidate expiry countdown. Delayed messages are allowed only while both signed session and relevant candidate expiries remain valid. A 2-minute clock-skew allowance is used for signed timestamps; it is not a clock synchronization mechanism. If candidates expire or the local network generation changes, the current session fails closed and the user must create a fresh Invite/Accept exchange. Candidate updates/trickling are not implemented.

Replay suppression is local and in-memory. The signed expiry prevents replay after expiry and the live process rejects a used Confirm. A process restart loses the in-memory used-session cache, so replay of a still-unexpired, previously retained signed transcript is not globally prevented. The short expiry and explicit user authorization remain required boundaries; this is not a reusable credential.

## Connectivity checks and handoff

The initiator/responder use the existing host's libp2p dialer. Direct QUIC candidates are tried before direct TCP candidates. Calls use `WithForceDirectDial` and the existing `WithSimultaneousConnect` mechanism, so these attempts do not silently use a relay and are not raw UDP probes. The same host and shared UDP listener are used; no second socket, transport stack, signaling server, or DHT namespace is created.

Checks are bounded to a 28-second overall window, at most three direct rounds, 7 seconds per dial, and short jittered waits between rounds. Cancellation, node shutdown, candidate expiry, and local network-generation changes terminate the attempt. A native libp2p `ErrDialBackoff` stops duplicate application retries rather than bypassing the native backoff. QUIC transport selection and black-hole behavior remain libp2p-owned; PRNL does not disable native black-hole suppression.

If direct checks fail and the signed state has a fresh public Relay candidate, PRNL may attempt that candidate once through ordinary `Host.Connect` without `WithForceDirectDial`. A successfully authenticated relayed connection is separately reported as `connected via relay`; it still must pass Control Protocol state reception and libp2p Ping. An already working relay connection is preserved when direct checks fail. A successful Direct connection is not labeled a DCUtR success; only the existing libp2p DCUtR tracer can establish that fact.

On a successful connection, normal connection callbacks update live neighbor state, exchange Control State, add eligible authenticated endpoint history, and wake existing Recovery. Imported candidate claims do not become reachability evidence. Interactive messages and their candidate lists never enter DHT, Peer Registry persistence, or Control gossip. Existing streams/connections are not forcibly closed.

The issuer's `network_epoch` and `socket_generation` are carried as source metadata. The epoch is not comparable across participants. This libp2p host uses a fixed shared-UDP socket generation for its lifetime and does not replace the listening socket in place; local network-generation changes invalidate locally issued sessions. A remote generation value is not proof that a recipient can reach that candidate.

## TUI and headless commands

In the TUI, press `:` to open command input. The system clipboard is used for links where available; raw invitation values are not added to TUI output/event history.

```text
invite interactive                   # create/copy signed Invite
accept <interactive-invite-uri>      # validate, create/copy Accept; no dial
confirm <interactive-accept-uri>     # create/copy transcript-bound Confirm; no dial
session start <session-id>           # explicit start for the initiating node
connect-session <confirm-uri>        # review Confirm, then TUI asks for Y/Enter
session status                       # local state, candidate/session countdown, last error
session refresh                      # create a new Invite with newly collected candidates
session cancel <session-id>          # cancel only this attempt; does not close established connections
help
```

The headless process provides the same exchange and explicit start operations through stdin. Example process sequence:

```text
help
invite interactive
accept <INTERACTIVE_INVITE_URI>
confirm <INTERACTIVE_ACCEPT_URI>
connect-session <INTERACTIVE_CONFIRM_URI>
session start <SESSION_ID>
session status
session cancel <SESSION_ID>
exit
```

Copy each complete `INTERACTIVE_*_URI` line to the other participant through a user-selected out-of-band channel. Do not send tokens through DHT or Control Protocol. Candidate links disclose the addresses included in their signed payload; share them only with the intended person. `session refresh` creates a different session and does not mutate a previously issued Invite.

## Automated checks

The local tests cover signed Invite/Accept/Confirm round-trip, domain-separated identity binding, exact transcript/session binding, tampering, malformed/canonical JSON, expiry and clock skew, public/loopback/Relay address scope, candidate expiry with a fake clock, duplicate Invite behavior, no dial before explicit start, QUIC and TCP direct establishment between two independent local nodes, authenticated Control State and Ping, used-Confirm replay rejection, cancellation, retained existing Relay after direct failure, TUI review/approval, and the actual headless command workflow with the wire URIs.

These loopback tests do not demonstrate NAT traversal or WAN hole punching. Their local diagnostic exception is explicit and limited to loopback candidates.

## Verification results

The source at `a696470705bbb29798d72aff82d1c29b040c91b2` passed the full suite after the final code change:

```text
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -count=1 -timeout 600s ./...
PASS
```

Targeted Race Detector checks for Interactive session validation, concurrency, cancellation, and result events passed:

```text
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 -run 'TestInteractiveResultEventKindRequiresPostConnectValidation|TestInteractiveInvite|TestInteractiveSessions|TestInteractiveNetworkGeneration|TestInteractiveDirectFailure' ./internal/node
PASS
```

The final `go vet` and platform builds were run after the WAN exercise:

```text
GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./...
PASS
```

Linux amd64 was built with `CGO_ENABLED=0`, `GOTOOLCHAIN=local`, `GOPROXY=off`, `GOMAXPROCS=1`, `GOMEMLIMIT=600MiB`, `go build -p 1 -buildvcs=false -trimpath`. Its SHA-256 is `5e97d736fbcf507c2b5d9d8e2cd1acb2003d772491ddce13b305f04af361b2a0`. The independently built VM/VPS2 Linux amd64 binaries were identical to each other (`f0977e9b3b6ac8c248e6da23a645ad66a354c978b498a47d3a7db6b90d32c8c5`).

Windows amd64 cross-compilation passed with `CGO_ENABLED=0`, `GOOS=windows`, `GOARCH=amd64`, `GOMAXPROCS=1`, `GOMEMLIMIT=450MiB`, `go build -p 1 -buildvcs=false -trimpath`. The artifact was a PE32+ x86-64 console executable; its import table contains only `kernel32.dll`. Its temporary SHA-256 was `9b3f465ddd36216d6eb697cf42c025feac1bc072c63edb7fca0470bb594b0fa7`. It was not executed on Windows. The temporary output was removed after inspection.

`git diff --check` passed on the documentation changes. No dependency, firewall, router, or system-network change was made. Full tests and Race Detector were not repeated after the WAN experiments because source code did not change.

## WAN evidence matrix

The required A/B/C experiments are recorded separately from unit/integration results. `NOT TESTED` means no experiment was run; it must not be read as failure or success. Each result must include source commit, build identity, profile cleanliness/registry status, C availability, candidate sources/count, actual transport/family, Direct/Relay status, authenticated Peer ID, Control/Ping evidence, and failure reason. A public VPS connection alone is not proof of NAT traversal.

| Scenario | Invite v1 | Advanced Invite v2 | Interactive | Current evidence / status |
|---|---|---|---|---|
| Clean receiver, C stopped before dial; sender had one fresh candidate learned from C | **FAIL** — no authenticated target connection within 35 seconds; the detailed dial error was not retained. | **PASS (one run)** — the clean receiver authenticated the invited peer and standard Ping succeeded. | **INCONCLUSIVE** — a separate A/B run had already observed a peer connection before Invite/Accept. | Both baseline tokens used the same A candidate set. At collection it contained one IPv4/TCP Identify observation marked `observed-unverified`. C was stopped before either clean receiver started. The v2 run imported only the signed invite's direct candidate; the selected connection multiaddress was not emitted by headless diagnostics, so transport/family are candidate-based inference rather than runtime-confirmed telemetry. No hole-punch or general NAT claim follows. |
| A/B both connected to C to gather observations, then C stopped | No separate v1 attempt in this run | No separate v2 attempt in this run | **INCONCLUSIVE** — A/B connection event was observed before manual exchange. | Relay policy was Disabled on the three test processes, but the event did not record whether the already-existing A/B path was direct or used a third-party relay. Interactive connectivity checks were deliberately not started against an already-connected pair. This is evidence that the required precondition could not be maintained with normal Discovery/Recovery active, not an Interactive success. |
| Cold A/B, fresh profiles, no C, old registry, or imported observations | **BLOCKED** — no candidate URI was available; the v1 path was not invoked separately. | **BLOCKED** — no candidate URI was available; the v2 path was not invoked separately. | **BLOCKED** — neither cold process returned an Invite URI. | Both processes started with new task-owned profiles and no entry point. The candidate collector returned no usable Invite output. The harness did not retain the exact error line; the code path reports `no eligible public candidate` when the shared collector has no permitted candidate. No addresses were invented or copied from an earlier profile. |
| Reverse initiation | NOT TESTED | NOT TESTED | NOT TESTED | No second WAN handshake was run. |
| Recovery handoff/restart after an Interactive success | Existing WAN history only | Existing v2 baseline result above; restart not tested | NOT TESTED | No Interactive session reached a valid precondition and completed a new connection, so no Interactive Recovery handoff is claimed. |
| IPv6 A↔C | NOT TESTED | NOT TESTED | NOT TESTED | The captured A candidate was IPv4 only; no IPv6 WAN path was attempted. |

### Reproducibility and build identity

The experiments used source commit `a696470705bbb29798d72aff82d1c29b040c91b2` and the same dependency files on all three machines (`go.mod` SHA-256 `b060a01629c9d680fcbdc725828350d31a036a8e943526b3a333a89c1b6634f6`; `go.sum` SHA-256 `793504381f2ad51894f01b0adc533bac3b6b1b3ac2b47d524abf0247e3b52b8f`). The Arch binary SHA-256 was `5e97d736fbcf507c2b5d9d8e2cd1acb2003d772491ddce13b305f04af361b2a0`. The VM and VPS2 binaries were byte-identical to one another at `f0977e9b3b6ac8c248e6da23a645ad66a354c978b498a47d3a7db6b90d32c8c5`. They were built on their respective machines with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64`, `GOMAXPROCS=1`, `GOMEMLIMIT=600MiB`, `GOTOOLCHAIN=local`, `GOPROXY=off`, `go build -p 1 -buildvcs=false -trimpath`. The local toolchain was Go `1.27.3`; both remote toolchains were Go `1.27.4`. Dependency versions matched; the Go patch versions differed.

The WAN run used unique temporary profiles with no pre-existing peer registry. The v1 and v2 baseline receivers were started only after C had exited. Candidate links were constructed from the real candidate state emitted by A: v1 through `config.FormatConnectURI`, and v2 through the repository's Advanced Invite signing/formatting API using A's existing identity. The helper ran locally, did not create candidates or dial, and was removed. The P2P dial and Ping were performed by PRNL/libp2p, independently of SSH. Relay policy was explicitly `disabled` for these test processes; no system firewall, router, or service settings were changed. Temporary profiles and remote run directories were removed after confirming zero processes using the task binary. Existing user profiles and the unrelated local PRNL process were not touched.

The C bootstrap process was sent the normal `exit` command before baseline receivers started. Its headless `Status: stopped` line was not captured before SSH EOF, so the harness did not classify the stop command itself as graceful; a later process check confirmed zero running instances of that task binary before temporary directories were removed.

These results apply only to the tested addresses, profiles, and network state. The Interactive Invite WAN check is still inconclusive; a single v2 baseline success does not establish that v2 is generally better than v1 or that Interactive Invite traverses NAT.

## User-reported long-outage regression case

**USER-REPORTED OBSERVATION on v0.5.11.10.2:** Arch and a physical Windows peer had previously been Direct-connected. Both applications were stopped for about one hour. They did not automatically recover while VPS2 was off. Arch restored a local UPnP mapping, but the gateway-facing IPv4 remained private; Recovery kept reporting direct dial failures/backoff. After VPS2 started, the peers automatically established Direct, which stayed up after VPS2 stopped again. The exact failing path, successful recovery mechanism, and whether a public NAT mapping expired are unknown.

For this stage, candidate freshness and invalidation are covered by fake-clock/local tests. Those tests do not simulate or prove real NAT mapping expiry. Keep the physical outage procedure as a v0.5.13.4 Autonomous Recovery regression scenario.

## v1/v2/Interactive comparison

| Scenario | v1 | v2 | Interactive | Actual path | Evidence | Limitation |
|---|---|---|---|---|---|---|
| Existing network file/entry point | Simple unsigned address hints | Signed, source-labelled candidate hints | Not needed unless the participants can exchange out of band | Depends on candidate dial | Existing v1/v2 behavior and tests | Address hints do not prove reachability. |
| Pairwise exchange without a live coordinator | One-sided hint only | One signed issuer candidate set | Signed Invite, Accept, Confirm and explicit starts | Interactive: not established. v1 failed once; v2 authenticated and Ping succeeded once after C stopped. | Controlled run used one fresh IPv4/TCP Identify candidate learned by A through C; clean receivers had no prior registry. | Exact v1 dial cause and selected v2 multiaddress were not retained. One sample is not a comparative success rate or proof of hole punching. |
| Relay path | May contain a relay link | Can include bounded current relay candidate | Direct-first checks, then fresh signed relay fallback | Existing relay retention tested locally; new advertised fallback WAN not yet run | Node tests | Candidate reservation claims are unverified at the recipient. |
| Cold start without any known path | Cannot create a route | Cannot create a route | Can exchange what local candidate data is available | No result yet | None for v0.5.13.3 WAN | It cannot fabricate an external endpoint or guarantee traversal. |

The run produced one v1 failure and one v2 authenticated connection on the same advertised candidate, with C stopped and separate clean receivers. It does not establish a causal v2 advantage: v1's detailed dial error and v2's selected runtime multiaddress were not captured, and the sample size is one. Interactive Invite did not get a valid WAN attempt because the A/B pair had already connected during ordinary Discovery/Recovery. Cold Interactive collection was blocked by the lack of eligible candidates.

## Remaining release blockers and limits

The existing blockers remain open and are not cleared by Interactive Invite:

- Intermittent DCUtR integration-test instability and WAN DCUtR upgrade.
- Automatic STUN activation and WAN Distributed STUN Binding.
- Automatic Relay activation and broader Relay reservation/fallback WAN testing.
- DHT-based Recovery, long-term recovery, and Network Change Detection WAN validation.
- Controlled WAN Connection Coordination, especially independent NAT candidates and candidate attribution.
- PCP support and NAT behavior profiling.

Interactive Invite also remains limited by user-mediated delivery, candidate freshness, lack of trickle updates/ICE checks, per-process replay state, small local test topology, and unverified WAN/IPv6/CGNAT behavior. It does not implement PCP, new transports, full ICE, automatic Recovery after the current session expires, Xray, Exit services, or VPN/Data Plane behavior. Do not begin v0.5.13.4 or later work from this stage without a separate task.
