# NAT.6.5 — Independent WebRTC Traversal

## Disposition

**RESEARCHED / DEFERRED.** No production source, Invite wire format, configuration default, dependency, or laboratory backend was changed. The pinned Go stack already provides WebRTC Direct, but its reachability model only adds a plausible unmeasured case: a client behind NAT dialing a publicly reachable WebRTC Direct listener when a network allows WebRTC traffic but blocks QUIC. It does not provide an independent two-private-peer traversal flow in the pinned Go implementation, and it does not alter the mapping behavior already exercised by NAT.6 ICE-assisted QUIC.

No new authenticated PRNL network condition was demonstrated. This is not a WebRTC transport failure and no Core regression was found. Do not report the stage as `IMPLEMENTED`, a NAT pass, or evidence that WebRTC improves general NAT traversal.

## Scope and invariants

- Base checkpoint: `4de1ba036aa5a7a0968a7cf29141e796f3888fb8`.
- Branch/worktree: `feature/nat-6-5-independent-webrtc`, `/home/sly/PRNL Connect-nat65`.
- Preserve PRNL Peer ID as the authenticated identity; retain signed candidate ownership, consent, Invite proof, candidate freshness/provenance, generation binding, deadlines, cancellation, and resource limits.
- Keep QUIC, TCP, WSS, Relay, DCUtR, and shared-socket ICE paths unchanged. Do not enable NAT.6.4.1 predictors in a standard build.
- No WAN, public endpoint, external STUN/TURN, or third-party service was used.
- Freeze tags, Data Plane refs, and the root worktree's user-owned `.vscode/` were not changed.

## Pinned implementation audit

Project dependencies are `go-libp2p v0.50.0`, `pion/ice/v4 v4.0.10`, and `pion/webrtc/v4 v4.1.2` (already in the resolved module graph; no dependency was added). The pinned `go-libp2p` default transport set registers `p2p/transport/webrtc.New`; its transport protocol is `/webrtc-direct`. PRNL profile defaults do not configure a WebRTC listener.

The pinned implementation is WebRTC Direct:

- The listener binds its own UDP `net.PacketConn`; it creates a Pion UDP mux over that socket. The source explicitly says the IP/port must be exclusive and cannot be multiplexed with QUIC or WebTransport.
- The listener is ICE-lite and waits for a remote full ICE agent. A dial address must already include a concrete UDP endpoint and the DTLS certificate hash (`/certhash`). This is a reachable-listener protocol, not symmetric NAT↔NAT signaling.
- After ICE/DTLS/SCTP, libp2p performs a Noise handshake with the expected Peer ID. The certificate fingerprint binds the WebRTC handshake; Noise remains the peer-identity authentication. This preserves the correct identity model, but only after a valid candidate/address is supplied.
- Listener and dial paths reserve SCTP receive memory through the libp2p resource manager. Adding a listener also adds a UDP socket; CPU, memory, and latency cost were not benchmarked here.

The official libp2p private-to-private WebRTC specification is a different transport lifecycle. It exchanges SDP and trickle ICE candidates over an authenticated Relay signaling stream. The pinned Go transport package implements WebRTC Direct, not the `/webrtc-signaling/0.0.1` private-to-private transport. The libp2p specification says TCP/QUIC hole punching is more efficient for non-browser peers. Therefore, private-to-private WebRTC would require new transport/signaling/session lifecycle work; using Relay for that signaling would be Relay-assisted Direct, not infrastructure-free Genesis.

## PRNL integration audit

The current production path cannot carry or select WebRTC Direct candidates:

- `internal/node/transportFor` does not classify `/webrtc-direct`.
- `inviteTransport` does not emit it, and signed Interactive candidate validation accepts only TCP, QUIC, and Relay candidate types.
- Interactive Invite v5's ICE extension gathers only UDP host/server-reflexive candidates that map to signed QUIC endpoints. Its nomination checks and authenticated upgrade are specifically ICE-assisted QUIC.
- The current NAT.6.1 dispatcher owns the shared non-QUIC socket and routes PRNL STUN and ICE Binding messages. It does not route WebRTC DTLS/SCTP payloads. Pion's ICE UDP mux alone does not provide the full DTLS/SCTP demultiplexing needed to turn the existing QUIC socket into a WebRTC transport.

Thus a production path would need, at minimum, signed/versioned WebRTC endpoint semantics and candidate validation, automatic listener eligibility/advertisement, and Core selection/fallback. A private-to-private transport would additionally need SDP/ICE signaling and a data-channel transport lifecycle. Reusing an existing `/webrtc-direct` listener with the QUIC socket is explicitly unsupported by the pinned implementation. Silently labeling a WebRTC address as QUIC or inserting it into v5 ICE candidates would violate transport provenance and path verification.

## Connectivity comparison

| Method | Current path | Expected network scope | Evidence in this checkpoint |
|---|---|---|---|
| QUIC | Existing authenticated Direct Genesis | Public routes and supported NAT paths | Existing project baseline; not rerun |
| TCP | Existing Direct TCP / DCUtR | TCP-reachable paths; cold TCP candidate discovery remains a NAT.7 follow-up | Existing project baseline; not rerun |
| WSS | TCP/WebSocket path to an existing Relay endpoint | Requires reachable WSS Relay listener; Relay is not Direct | Existing NAT.5 evidence; not rerun |
| ICE-assisted QUIC | Pion ICE checks on the shared socket, then authenticated QUIC | Candidate/mapping combinations already validated by NAT.6.2/6.3 | Existing project baseline; not rerun |
| WebRTC Direct | Full ICE client to public ICE-lite listener, DTLS/SCTP, then libp2p Noise | Plausible for one publicly reachable endpoint; may differ under protocol-specific UDP filtering | Pinned library smoke test only; no PRNL Invite or NAT evidence |
| WebRTC private-to-private | SDP/trickle ICE over Relay signaling, then direct WebRTC | Two private peers, conditional on signaling Relay and ICE success | Not implemented by pinned Go transport; not run |

WebRTC uses UDP and ICE; it does not remove destination-dependent mapping or filtering. No evidence here shows an advantage on EIM/APDF, ADM/APDM, nested NAT, or two-private-peer cases. A protocol-specific policy that blocks QUIC while permitting WebRTC is a testable hypothesis, not a general traversal gain. WebRTC Direct would still need a public listener candidate. A Relay-signaled private-to-private path could be tested later as a separate Relay-assisted method, with Direct final path distinguished from Relayed fallback.

## Test and lab disposition

| Requested scenario | Result | Reason |
|---|---|---|
| Pinned libp2p WebRTC Direct v2 smoke | PASS, library-only | Ran `GOMAXPROCS=2 GOMEMLIMIT=1100MiB go test -p 1 github.com/libp2p/go-libp2p/p2p/transport/webrtc -run '^TestTransportWebRTC_v2Dial$' -count=1`; it verifies the pinned library's loopback ICE, DTLS, Noise, and bidirectional stream path. This is not PRNL Core or NAT evidence. |
| Public↔Public PRNL Invite | NOT RUN | PRNL doesn't advertise/validate WebRTC candidates; existing matched QUIC path already covers this topology. |
| Public↔NAT in both Invite orientations | NOT RUN | A meaningful result requires the Core to carry a signed `/webrtc-direct` endpoint and the lab process to listen on that transport. Current Invite validation excludes it. |
| EIM/APDF↔EIM/APDF | NOT RUN | Same candidate/signaling blocker; no reason to repeat the validated ICE-assisted QUIC baseline. |
| UDP allowed, QUIC unavailable | NOT RUN | A plausible differentiating case, but no current PRNL candidate flow can select WebRTC. A raw endpoint dial would not prove Invite proof or Core integration. |
| QUIC and ordinary TCP unavailable; WebRTC allowed | NOT RUN | No in-scope signed WebRTC candidate/selection path; no unsupported transport was injected. |
| Destination-dependent / nested NAT | NOT RUN | No evidence that WebRTC Direct changes NAT mappings; the private-to-private variant would require the absent signaling transport. |
| Wrong identity, cancellation, timeout, disconnect, cleanup | NOT RUN for PRNL WebRTC | No PRNL WebRTC session lifecycle was created. Pinned libp2p library tests are not PRNL lifecycle tests. |

No isolated PRNL Lab scenario was launched. Running the existing Invite harness would exclude the unsupported candidate and yield a non-diagnostic timeout; extending the lab to inject unvalidated transport candidates would bypass the production candidate policy and would not answer whether a legitimate PRNL Invite can establish the path. A test-only WebRTC signaling/transport implementation would itself be the missing architecture, not a minimal test of an existing Core path.

## Cost, security, and recommendation

- **Dependencies:** no added dependency; Pion WebRTC is already transitively pinned.
- **Socket ownership:** the stock Direct listener uses a separate, exclusive UDP socket. Current dispatcher integration is STUN-only and cannot safely carry WebRTC data on the QUIC socket.
- **Security:** certificate hash in a signed/validated address plus libp2p Noise Peer ID authentication is compatible with PRNL identity. TLS trust alone does not authenticate PRNL. Do not disable fingerprint or Noise validation.
- **Budgets:** pinned transport uses libp2p resource-manager scopes and bounded in-flight listener setup; PRNL dial budgets/selection do not currently include this transport. No resource benchmark was run.
- **Latency / CPU / memory / socket delta:** `NOT MEASURED`; the upstream smoke test is not a benchmark.
- **Decision:** defer production integration. The only supported native Go mode requires a public listener and transport-specific signed addressing, while the broader private-to-private mode is absent from the pinned Go stack and requires a new signaling/data transport lifecycle. The potential QUIC-filtered public↔NAT case does not yet justify changing Invite compatibility and default socket/resource behavior without a matched PRNL Lab result.

If a later task reopens this method, start with one tightly scoped test-only Public↔NAT case that blocks only QUIC's destination port while preserving ordinary UDP and allows `/webrtc-direct`. Require a signed candidate, expected Peer ID, target Invite proof, Control/Ping/Chat and cleanup, and matched QUIC baseline. Do not start with a full NAT matrix. For two-private-peer WebRTC, require separate approval and design a Relay-signaled full-ICE experiment; keep it distinct from WebRTC Direct and ICE-assisted QUIC.

## Validation record

- Production Core source changed: **No**.
- New PRNL tests or harness code: **No**.
- Pinned libp2p test above: **PASS** (loopback library smoke only).
- `git diff --check`: recorded after documentation edits.
- Graphify: regenerated once after documentation edits; freshness **CURRENT**. Scope: 380 inputs, 5,963 nodes, 16,038 edges, 244 aggregated communities; graph JSON 8,310,857 bytes and HTML 288,856 bytes.
- PRNL Lab matrix, full Go suite, Race, vet, Linux/Windows build, WAN, physical Windows runtime: **NOT RUN**; no production source or dependency changed, and no PRNL WebRTC candidate path exists to validate.

## References

- RFC 8445 — [Interactive Connectivity Establishment](https://www.rfc-editor.org/rfc/rfc8445).
- RFC 8831 — [WebRTC Data Channels](https://www.rfc-editor.org/rfc/rfc8831.html), SCTP over DTLS over ICE/UDP.
- RFC 8835 — [Transports for WebRTC](https://www.rfc-editor.org/rfc/rfc8835.html).
- libp2p — [WebRTC Direct specification](https://github.com/libp2p/specs/blob/master/webrtc/webrtc-direct.md), public ICE-lite endpoint, certificate-hash multiaddr and subsequent Noise authentication.
- libp2p — [WebRTC private-to-private specification](https://github.com/libp2p/specs/blob/master/webrtc/webrtc.md), SDP/trickle-ICE signaling over an authenticated Relay connection.
- Pinned sources: `github.com/libp2p/go-libp2p@v0.50.0/p2p/transport/webrtc/{transport.go,listener.go,transport_test.go}` and `github.com/pion/webrtc/v4@v4.1.2`.
