# Data Plane Architecture Research — v0.6.1

**Status:** research complete; proposed architecture awaits owner review. This report does not authorize v0.6.2 implementation.

**Research date:** 2026-12-07. **Repository baseline:** `dd15c464bc5693af804ea28807507bbe30efd2a8`, tag `connectivity-core-freeze`; work is isolated on `data-plane-v0.6.1-research`.

## 1. Executive summary

The Connectivity Core already provides the foundation the Data Plane needs: one persistent libp2p identity and Host per profile, authenticated direct or relayed peer connections, discovery, Control, and bounded Recovery. It does not provide an authorized user-traffic path. The Data Plane should attach to the existing `Node` lifecycle and must not create another Host or treat route candidates as transit.

**Proposal for review:** one Node-owned Data Plane coordinator; a small transport-adapter interface; and one managed Xray subprocess per node, capable of client and server operation concurrently. The first carrier to prove should be a separate, authenticated libp2p stream for each transport session, bridged to Xray over loopback TCP. This is a PRNL adapter proposal, not an upstream Xray/libp2p feature or a verified implementation. It can reuse an already authenticated direct or relayed Core connection without claiming that an independent Xray TCP endpoint is reachable. A prototype must prove framing, cancellation, backpressure, TCP and UDP behavior, and resource bounds.

An Xray-over-libp2p stream does not make REALITY or XHTTP visible as Internet-edge camouflage: the network-facing carrier remains libp2p. Independent Xray endpoints are a separate option that can expose REALITY/XHTTP on the external path, but require their own verified endpoint reachability, NAT/port policy, and recovery. Do not equate a successful libp2p connection with reachability of such an endpoint.

Full TUN for Linux and Windows remains a v0.6 acceptance requirement. Xray documents TUN inbounds for both systems, but route, DNS, privilege, Wintun distribution, crash restoration, and loop prevention need native proof. TUN activation must be explicit. Keep privileged system changes in a minimal helper rather than elevating the Core.

Official sources reviewed identify Xray-core `v26.11.9` (commit `676eaf66f8f0`) and libXray `v26.11.9` (commit `5a0f7d8`) as current upstream release references. Xray requires Go 1.27 in that tag; PRNL declares Go 1.26.0. A managed subprocess is the preferred starting point because it avoids raising PRNL's Go version and isolates process-level runtime faults from the Core. It does not prevent machine-wide memory pressure. Process supervision, secure generated configuration, API lifecycle, packaging, and native resource use remain prototype questions. No dependency was added or runtime was run.

## 2. Existing PRNL architecture map

The Connectivity Core freeze is the source baseline, not a claim that arbitrary WAN paths or Windows-native runtime are validated. Existing field reports and known limitations remain bounded by [`connectivity-core-final-validation-freeze.md`](connectivity-core-final-validation-freeze.md) and [`known-issues.md`](known-issues.md).

| Area | Current owner and relevant contract |
| --- | --- |
| Entry points and profiles | `cmd/pornaul` parses CLI/configuration and starts one named profile. Profile identity locking and local API prevent a second Core instance for the same profile. TUI consumes Core snapshots and commands; it does not own network policy. |
| Identity and Host lifecycle | `internal/identity` loads the persistent key. `internal/node.Node` owns one libp2p Host, lifecycle context, DHT, Control, Chat, network monitor, Recovery workers, Relay and hole-punching configuration. `StartWithOptions` establishes these services; `Node.Close` cancels and closes them. |
| Discovery and roles | DHT and Routing Discovery are Core-owned. Bootstrap is an entry-point declaration; roles, capabilities, reachability, and DHT readiness remain distinct state. Role transitions do not replace the Host or DHT. |
| Local network observation | The Network Monitor in the Core tracks interface/route generations and cancels or invalidates generation-scoped work. Libp2p AutoNAT v1/v2 supplies reachability observations; listening addresses, Identify observations, and remote claims remain separate from confirmed public reachability. |
| Address and candidate collection | Internal STUN observes the Host's shared QUIC socket; External STUN is a bounded policy-controlled fallback. Port Mapping and peer-assisted/Identify/observed addresses retain their own provenance. Invite candidate collection validates shape, identity, scope and freshness but still produces hints, not proof of reachability. |
| Peer knowledge | Persistent peer Registry, authenticated live neighbors, and route candidates are separate. Restored hints start unverified. A route candidate is not a live neighbor and does not grant transit. |
| Connection and Recovery | The Host negotiates authenticated transports; AutoRelay/Circuit Relay v2, DCUtR, and bounded per-peer Recovery are Core-owned. Direct and relayed connections remain separate facts; direct connectivity is not automatically a confirmed hole-punch success. Recovery dials validated hints and establishes live-neighbor state only after normal authenticated connection. |
| Control and local automation | `/pornaul/control/1.0.0` carries bounded coordination state, not user bytes. `internal/localapi` uses profile-local Unix sockets on Linux and named pipes on Windows. Automation attaches to the running profile through IPC. |
| Invite and session workflows | Advanced Invite and Interactive Invite v1/v2/v3 reuse the existing candidate collector and production Core verification. TUI and Automation CLI route operations through Core APIs/profile IPC; they are not independent signature validators or connection coordinators. Session freshness/replay limits are documented separately from long-lived peer state. |
| Application traffic today | P2P Chat is an authenticated application stream on the existing Host, not a generic tunnel. `proxy_protocols` is currently empty. No TUN, proxy, Exit, or generic user Data Plane exists. |
| Clock, state and observability | `networkclock` provides local wall/monotonic diagnostics and does not correct OS time or trust peer time. Node snapshots/events expose separate network facts. Secrets, raw invite values, and private identity material are excluded from normal diagnostics. Context cancellation and bounded worker/resource patterns are established project requirements. |
| Test infrastructure | `scripts/research_harness.py` starts isolated profiles via the production Automation CLI/IPC path or observes already-running profiles read-only. Future Data Plane tests must reuse it rather than creating a parallel Core, Invite parser, or connection coordinator. |

Graphify query results were used to navigate component ownership; all conclusions above were checked in `internal/node`, `internal/control`, `internal/localapi`, the architecture/control/relay/reachability documents, and the Core freeze contract. Graph edges are navigation hints, not runtime proof.

Architecture references: [Connectivity Core map](architecture/connectivity-core.md), [Control contract](control-protocol.md), [network reachability](network-reachability.md), [Circuit Relay](circuit-relay.md), [hole punching](hole-punching.md), [P2P Chat](p2p-chat-v0.5.14.3.md), [Interactive Invite v3](interactive-invite-v3-core-v0.5.17.5.2.md), and [research harness](automated-test-infrastructure-v0.5.16.1.md).

## 3. Connectivity Core integration boundary

**Keep in the frozen Core:** persistent identity and Host; authenticated peer IDs; discovery and candidate validation; direct/relay connectivity; Control; Recovery; profile-local IPC; Core role, reachability, and DHT state.

**Add only after approval:** a Data Plane coordinator owned by `internal/node`, with its own cancellable runtime/session lifecycle and additive snapshot state. It consumes authenticated peer state and explicit service permission from the Core. It must not replace or wrap a second Host, alter DHT or Relay policy, or start a parallel Recovery worker. Runtime failure reports Data Plane unavailable while Core, Control, Chat, and Recovery continue.

Control remains metadata and coordination only. If peer capability advertisement needs a new optional field, keep it additive and versioned. A dedicated Data Plane setup protocol can negotiate a session on a separate authenticated stream. User payloads and transport credentials do not enter Control state, DHT records, Registry, route gossip, events, or local API logs. A service grant must be explicit and bound to the authenticated Peer ID; a capability claim never supplies consent.

## 4. Xray upstream capabilities and compatibility

Research is pinned to official XTLS sources available on 2026-12-07:

- [Xray-core releases](https://github.com/XTLS/Xray-core/releases), [v26.11.9 tag](https://github.com/XTLS/Xray-core/tree/v26.11.9), [tag `go.mod`](https://github.com/XTLS/Xray-core/blob/v26.11.9/go.mod), [tag license](https://github.com/XTLS/Xray-core/blob/v26.11.9/LICENSE).
- [libXray releases](https://github.com/XTLS/libXray/releases), [libXray repository/README](https://github.com/XTLS/libXray), [v26.11.9 module file](https://github.com/XTLS/libXray/blob/v26.11.9/go.mod), [v26.11.9 license](https://github.com/XTLS/libXray/blob/v26.11.9/LICENSE).

Xray-core `v26.11.9` is the current stable upstream release found during this research; its tag resolves to commit `676eaf66f8f0` and its module declares Go 1.27. libXray release `v26.11.9` resolves to `5a0f7d8`; that tag's module declares Go 1.27.3 and pins an Xray pseudo-version corresponding to the same Xray release. PRNL's current `go.mod` declares Go 1.26.0. Embedding either package therefore requires an explicit Go toolchain decision and module-graph compatibility review.

Xray supports inbound and outbound configuration in one runtime. Its documented [API](https://xtls.github.io/en/config/api.html) exposes handlers for adding/removing inbounds and outbounds, users, and routing rules. These APIs do not document a generic atomic reload of every configuration field; assume full runtime replacement for unsupported static changes until an exact-version prototype proves otherwise. The API uses gRPC and must be bound to loopback only. Documented API guidance is not evidence that Xray API itself provides authentication or safe cross-platform ACLs.

Upstream documents CGO-disabled Linux and Windows builds in its [README](https://github.com/XTLS/Xray-core/blob/v26.11.9/README.md). That is build guidance, not a native runtime test for PRNL or proof that every optional platform feature is CGO-free. The README describes Wintun as an optional Windows TUN component. Xray can run client and server configuration concurrently in one instance; symmetric operation is a plausible runtime shape, subject to local lifecycle and resource proof.

Documented protocol families include VLESS, REALITY, XHTTP (the internal configuration names it SplitHTTP), and VLESS Encryption. The exact pairing must be generated and checked against the pinned release rather than inferred from client share links. A share link is a client provisioning format, not a network negotiation protocol or proof that two PRNL nodes agree on a safe profile.

## 5. Embedded, subprocess, and libXray comparison

| Approach | Benefits | Costs and unresolved risks | Research recommendation |
| --- | --- | --- | --- |
| Embed Xray-core | No child process or config-file boundary; direct Go APIs; potentially simple in-process adapter. | Current upstream requires Go 1.27; large dependency/MVS and license surface; runtime faults and memory pressure share the Core process; Xray's generic hot-reload is incomplete. | Keep as an alternative if the project accepts a Go version lift and proves failure isolation/resource limits. Not the first prototype. |
| Managed Xray subprocess | Separate process boundary; can ship a pinned CGO-disabled executable; Core's Go 1.26 module graph stays separate; runtime start/stop is process-scoped. | A separate process does not prevent machine-wide memory pressure. Need secure generated config delivery, child process supervision, API protection, packaged binary/update policy, platform-specific shutdown, and artifact/license accounting. | Preferred prototype, not final decision. One runtime process per PRNL node, with both client/server configuration. |
| libXray wrapper | Structured invoke API and run/stop helpers for Xray; Go-facing integration. | README describes it as mobile/client-oriented, API stability is not guaranteed, compatibility tracks latest Xray, and current Go requirement is 1.27.3. CGO/mobile-oriented surfaces need separate validation. | Not preferred for the desktop/Linux+Windows Core path. Revisit only if a concrete wrapper need justifies its extra compatibility layer. |

The [Xray API](https://xtls.github.io/en/config/api.html) supports selected live changes, not a universal config transaction. Candidate runtime policy: apply supported user/inbound/outbound changes via APIs; validate a new immutable config before replacing the runtime for other changes; keep the old runtime serving until the new instance is ready where duplicate binds permit; otherwise report the service unavailable during a bounded restart. Atomic handover and credential revocation behavior require a PoC.

## 6. Proposed Data Plane architecture and adapter model

Keep the first implementation small:

1. **Node-owned Data Plane coordinator:** starts/stops adapters under the existing Node context, tracks desired/applied revision and bounded session status, and exposes sanitized snapshots.
2. **Transport adapter interface:** a narrow lifecycle plus peer-session operation (prepare, open, close, status); no package per concept until concrete need appears. Xray is the first adapter.
3. **Xray runtime manager:** supervises one child per Node and owns generated configuration/API access. It does not own PRNL identity, network discovery, peer authorization, or TUN policy.
4. **Platform TUN backend/helper:** creates/tears down the OS device and applies only explicitly approved route/DNS changes. Linux and Windows implementations sit behind a shared lifecycle contract.

Configuration, peer authorization, and endpoint/profile revisions remain owned by PRNL. Session routing consumes a selected eligible Exit peer, not a general route candidate. Diagnostics distinguish desired state, applied runtime revision, session state, and TUN/system state.

The exact interface names and package placement are intentionally not frozen by this research. Avoid separate managers for credentials, SNI, endpoints, recovery, or diagnostics until state ownership and real behavior require them.

## 7. Connectivity integration options

| Carrier | Connectivity properties | Costs / limitations |
| --- | --- | --- |
| Independent Xray TCP/REALITY/XHTTP connection | Xray can use its native transport and expose the intended external TLS/HTTP profile. | Does not reuse the Host's QUIC socket, Relay circuit, or authenticated stream; it requires a separately reachable endpoint, NAT and port policy, authentication-to-PeerID binding, and its own recovery. A working libp2p path proves none of those. |
| Existing libp2p connection with a dedicated stream | Reuses existing authenticated peer identity and whatever direct or relayed path the Host has. No public listener for each Xray session is needed. Keeps Core connection/recovery ownership intact. | Xray does not natively speak libp2p. A PRNL bridge must map each carrier TCP connection to a bounded stream and back. XHTTP's multiple connections and logical UDP behavior need proof. Relay is not yet a measured sustained-data carrier. |
| Send user traffic over Control | Superficially reuses an existing stream. | Explicitly forbidden by the project Control contract; mixes metadata and payload, risks Core starvation and protocol incompatibility. Reject. |

**First-carrier hypothesis:** a PRNL-owned bridge accepts Xray's loopback TCP side and opens a new, separately versioned libp2p Data Plane stream to the expected authenticated Peer ID. The remote bridge accepts only an authorized peer/session and connects that stream to a loopback Xray inbound. Each TCP connection maps to one bounded stream; stream close, process cancellation, or Peer ID mismatch closes the paired socket. This outer stream provides the underlay path; Xray remains responsible for its configured inner VLESS/profile semantics. This bridge is Pornaul code and is not claimed to be an upstream Xray transport.

This is a testable design, not a confirmed interoperable setup. Verify Xray outbound dialing to a local bridge while preserving the configured remote server name, inbound behavior behind the remote bridge, flow control, half-closes, concurrent sessions, reconnection, and TCP/UDP tests. When carried inside libp2p, REALITY/XHTTP do not disguise the outer Internet-facing libp2p transport. Independent Xray transport may be added as another adapter only after endpoint reachability is independently established and safely advertised.

## 8. Automatic configuration and credentials

PRNL must derive config from local identity, authenticated Peer IDs, explicit service grant, locally held server secrets, peer-specific credentials, supported capabilities, and a versioned profile. Configuration changes have a monotonically increasing local revision and a hash that excludes secret values from diagnostics. Never share one global profile or VLESS credential across unrelated peers.

Use the existing authenticated libp2p identity to bind the setup handshake to expected peer IDs. It does not replace Xray's own server/client credentials. Generate server-only secrets locally. Exchange only the minimum client-side material needed for the authorized peer, over a new authenticated setup stream after consent, never via DHT, ordinary Control snapshots, invites, logs, or share-link output. A peer capability declaration is untrusted until bound to the authenticated session and validated against a local allowlist.

Candidate lifecycle: create unique per-peer/per-direction VLESS user credentials; store them with the profile under platform-appropriate private ACLs (evaluate OS secret storage rather than assume it); add the new user before rotation; confirm peer revision; retire the old user and close old sessions; on revocation remove runtime authorization and cancel sessions. On restart, reconcile desired state from the profile and authenticated peers, revalidate freshness, and rebuild the runtime without exposing secrets. Behavior for interrupted two-phase rotation and active-session revocation must be tested.

Generated Xray config is private runtime state. Keep it in a private task/profile-owned location with cleanup and restrictive permissions, or use a safer supported API-delivery path if proven. Do not place credentials in CLI arguments, general logs, snapshots, diagnostics, docs, test output, or Graphify inputs.

## 9. Transport profiles, REALITY, SNI, and capability negotiation

REALITY's [server configuration](https://xtls.github.io/en/config/transports/reality.html) has a target and allowed `serverNames`; a client chooses a compatible `serverName` and matching public profile parameters. This is an explicitly paired profile, not a global SNI rule. Xray does not automatically negotiate a mutually safe REALITY profile for arbitrary peers. PRNL would need an authenticated profile offer/ack bound to Peer IDs, direction, revision, expiry, and network generation. It should negotiate only a locally allowed profile and never scan unrelated public targets. The upstream docs warn that invalid REALITY requests are forwarded to the configured target; a reachable public inbound can therefore be abused as a port forwarder. Keep it closed until consent and admission checks are active, restrict the target, and bound fallback resources.

Keep profile candidates peer- and direction-specific. Cache only validation results tied to the peer/profile revision, endpoint, network generation, and expiry. Invalidate on profile change, network generation change, endpoint change, credential revocation, or expired evidence. Validation must use only consented/authorized endpoint candidates and have explicit timeout, concurrency, and request-rate bounds. Failure to agree means no session; do not downgrade authentication.

Upstream [transport configuration](https://xtls.github.io/en/config/transport.html) defines transport settings per inbound/outbound. At tag `v26.11.9`, XHTTP/SplitHTTP source accepts `auto`, `packet-up`, `stream-up`, and `stream-one`; its configuration includes XPadding and a nested `xmux` group (`maxConcurrency`, `maxConnections`, reuse/request/keepalive bounds), verified in [tag source](https://github.com/XTLS/Xray-core/blob/v26.11.9/infra/conf/transport_method.go). This XHTTP `xmux` is distinct from VLESS's generic outbound `multiplex`. Padding/obfuscation affects traffic shape; it is not authentication or a cryptographic guarantee. The exact Xray client/server pair and all mode-specific options must be validated from the pinned tag.

VLESS Encryption supports an `mlkem768x25519plus` hybrid handshake; that should be described separately from its static authentication mechanism. ML-KEM static server authentication, when selected, is not implied merely by using the hybrid ephemeral exchange. Separately, REALITY supports an optional ML-DSA-65 seed/verification pair; its use depends on compatible target certificate properties and client support. The Xray docs say ML-KEM support is guaranteed only for the Chrome, Firefox, and Safari fingerprints, so fingerprint choice is a compatibility input. The VLESS `native` option is a traffic-appearance setting, not a separate encryption primitive. VLESS 0-RTT may use a previous ticket to skip a handshake; default initial policy should be 1-RTT until replay/idempotency behavior is explicitly tested. Do not weaken TLS, replay, or authentication checks for compatibility. See [VLESS outbound](https://xtls.github.io/en/config/outbounds/vless.html), [VLESS inbound](https://xtls.github.io/en/config/inbounds/vless.html), and [REALITY](https://xtls.github.io/en/config/transports/reality.html).

Transport offers should record protocol and exact supported profile fields, not only a generic "Xray" bit. Do not confuse share-link field availability, third-party client support, Xray-core acceptance, and a property actually negotiated by a running peer session.

## 10. Linux/Windows TUN, routing, and traffic separation

Xray's [TUN inbound documentation](https://xtls.github.io/en/config/inbounds/tun.html) covers Linux and Windows. It includes MTU/gateway controls and platform-specific route/DNS settings. Windows Wintun, route setup and WFP leak filtering have separate runtime/package requirements. Linux TUN creation and route changes require device access and network administration privileges; some Linux paths may accept an already-open TUN file descriptor. This does not justify running the whole Core elevated.

Recommended privilege model for evaluation: normal-user Core and Xray subprocess; a small, versioned, profile-scoped helper only for opening/configuring the interface and applying/restoring explicitly approved routes or DNS. The helper must not hold identity keys or Xray credentials. It must authenticate local IPC, validate bounded route requests, record exactly what it changes, and restore state on normal stop. Crash recovery must reconcile stale route/interface state. Whether to ship a helper or use an OS-supported unprivileged descriptor remains an owner decision and requires a Linux/Windows PoC.

Keep four flows explicit: (1) local user packets entering TUN; (2) traffic a node accepts for an authorized remote Exit peer; (3) Core discovery/control/recovery/Chat; (4) Xray transport and bridge sockets. A node may provide Exit service without routing its own user traffic into TUN. Core and transport sockets need explicit route exceptions or binding so they cannot recurse into the tunnel. Xray `autoOutboundsInterface` can influence Xray's outbound socket selection; it does not automatically exempt PRNL's libp2p sockets.

For Linux and Windows separately, prove IPv4 and IPv6 routes, DNS behavior, MTU, route restoration, process crash/restart, sleep/resume, helper failure, leak/fail-closed behavior, and no route loops. Xray's TUN documentation warns that a forced kill can leave DNS pointing into the tunnel on some Linux resolver setups, requiring manual repair; PRNL must provide independent crash recovery instead of relying on normal process exit. Windows Wintun redistribution has a separate license constraint; the Xray repository identifies its optional prebuilt driver as PBL-licensed. Confirm exact binary and notice terms before packaging. Cross-compilation alone is not native TUN validation.

TUN activation must require an explicit user action, give a clear selected Exit peer, and fail closed if routes/DNS cannot be safely installed. Shutdown and failure must remove only task/profile-owned changes. Preserve the prior system state. Do not change this host's routes, DNS, firewall, or install a driver during this research stage.

## 11. Clock resilience

PRNL's `networkclock` separates local wall and monotonic measurements and treats peer observations as untrusted diagnostics; it does not rewrite OS time or certify UTC. This does not transfer to the Xray subprocess. TLS certificate checks and REALITY validity/`maxTimeDiff` can depend on wall time. Xray's VLESS docs describe VLESS itself as independent of system time, but 0-RTT/session resumption and replay behavior still need exact-version assessment; do not assume PRNL's monotonic session deadlines cover them. Process-local monotonic deadlines do not make remote handshake time checks monotonic or durable across restart.

Keep OS certificate and replay checks strict. Start with 1-RTT. In a later isolated prototype, test wrong wall time, correction while running, suspend/resume, restart and expiry for the exact pinned Xray settings. Report Xray-specific failures separately; do not reinterpret existing Core `bad_certificate` observations as proof of a Xray clock cause. See [Clock Resilience integration](clock-resilience-final-integration-v0.5.17.7.md) and [time dependency audit](time-dependency-audit-v0.5.17.md).

## 12. Resource, dependency, and license considerations

Xray footprint is not measured here. Measure executable size, idle memory, startup peak, per-session memory, TUN overhead, and concurrency on Linux and Windows before choosing default limits. An upstream [Xray issue #7568](https://github.com/XTLS/Xray-core/issues/7568), opened 2026-12-04, reports packet-up XHTTP memory growth/OOM in a constrained 256 MiB OpenWrt VM under concurrent uploads. This is an upstream-reported case, not an independently reproduced universal defect; it reinforces the need to cap concurrency and measure modes.

Xray-core is MPL-2.0; inspect and preserve the exact tag's [license and notices](https://github.com/XTLS/Xray-core/blob/v26.11.9/LICENSE). Its license contains an incompatible-with-secondary-licenses notice, so distribution implications need legal review and must not be guessed. libXray is MIT with XTLS copyright notice in its [license](https://github.com/XTLS/libXray/blob/main/LICENSE). Xray's optional bundled Wintun material is identified as PBL; verify the precise redistribution terms and artifacts before shipping it. No license is selected or changed for Pornaul.

Embedding brings Xray's full transitive module graph into PRNL and may move shared dependency versions through Go MVS. A subprocess keeps that graph/build independent but adds a managed binary and its own notices. Any authorized integration must inventory exact resolved direct and transitive runtime licenses, copy required notices verbatim, record exact versions/authors/repositories/purpose, and verify reproducible Linux/Windows packaging. No `go.mod`, `go.sum`, binary, or license manifest changed in v0.6.1.

## 13. Rejected alternatives and known risks

- **Control stream as tunnel:** violates the Control contract and risks Core starvation; reject.
- **Route candidate as multi-hop Exit:** route knowledge is unverified and does not authorize transit; reject. Multi-hop remains outside v0.6.
- **Direct Xray listener as the only carrier:** a Core connection does not prove that the separate TCP port is reachable through NAT. Keep only as a separately validated adapter.
- **Global VLESS UUID/SNI/profile:** breaks per-peer revocation and assumes universal compatibility; reject.
- **SOCKS-only milestone:** fails the agreed full-TUN v0.6 objective.
- **Run the whole Core as root/Administrator:** expands privilege to identity, networking, IPC, and application code; use a narrow helper candidate instead.
- **Assume REALITY/XHTTP hide libp2p:** they cannot provide external camouflage when their bytes are inside the libp2p carrier.
- **Assume Relay is ready for sustained traffic:** current Relay policy/resource contracts target bounded connectivity. Sustained tunnel fairness, bandwidth and per-peer byte caps must be designed and measured before relay-carried Exit traffic.

Other risks: the stream bridge is custom glue and may add CPU/memory and head-of-line blocking; UDP-over-stream behavior and datagram boundaries are unproven; XHTTP opens several sockets and can multiply bridge/session state; external endpoints may be unreachable even when libp2p is connected; Xray API is not a universal hot-reload transaction; Windows driver/package and native route restoration are unproven; profiles can accidentally bind duplicate ports; process/config cleanup may leak secrets if crash handling is incomplete.

## 14. Unresolved technical questions and minimum PoCs

| Question | Minimum later proof |
| --- | --- |
| Can the proposed bridge carry the pinned Xray VLESS handshake and maintain peer/session binding? | Two isolated test Nodes, a fixed test profile and local byte counters; assert expected authenticated Peer ID, stream protocol, clean cancellation, and no user payload on Control. |
| Does the same path support TCP and the intended VLESS UDP encoding without unacceptable head-of-line behavior? | Controlled loopback TCP and UDP endpoints; verify datagram loss/order semantics, throughput/latency and backpressure. |
| Should Xray use a child process or embedding after lifecycle is proven? | Measure startup, idle/session RSS, restart/fault isolation, API changes and packaging for the pinned binary. Compare only if project accepts Go 1.27. |
| Can a new config/runtime replace an active one safely? | Exact-version test for add/remove user, active stream revocation, API errors, port conflict, rollback and restart. |
| Which Linux/Windows privilege-helper contract is supportable? | Disposable Linux namespace/VM and Windows VM: TUN lifecycle, routes/DNS/WFP, fail-closed and cleanup after forced process termination. |
| Can Relay carry sustained Data Plane traffic? | Separately authorized, rate/byte-bounded Relay-only trial after defining admission, bandwidth, stream and fairness limits. |
| Which REALITY/XHTTP/VLESS Encryption combinations are genuinely interoperable? | Generate synthetic credential pairs from exact tag, validate in two Xray instances, and capture only sanitized negotiated-profile/revision metadata. |
| What time drift is supported without weakening verification? | Isolated test clock and pinned Xray binaries; record exact TLS/REALITY/VLESS failures and restart/suspend behavior. |

No PoC above ran in v0.6.1. Use the existing research harness for future Connectivity/Core experiments. Do not create a second Invite parser, Core, Host, or connection coordinator in test scripts.

## 15. Minimal first end-to-end prototype plan

After separate v0.6.2 authorization, progress in bounded steps:

1. Start two disposable production Cores using the approved local test harness and temporary profiles; confirm expected Peer IDs and an authenticated direct connection.
2. Start pinned CGO-disabled Xray subprocesses with generated loopback-only VLESS profiles and synthetic peer credentials. Keep all configuration/keys in task-owned private storage.
3. Bridge one Xray TCP session over a new authenticated libp2p stream to the remote loopback Xray inbound. Verify a local controlled TCP echo/service through the selected Exit; verify logs, snapshots and Control contain no payload or credentials.
4. Exercise cancellation, peer disconnect/reconnect, Xray crash/restart, credential revocation, bounded concurrency and cleanup. Add a controlled UDP test only after TCP semantics pass.
5. Prove the Linux and Windows TUN helper lifecycle in disposable environments, including route/DNS rollback, fail-closed, IPv4/IPv6 and Core-socket exclusion. Then run end-to-end TUN → chosen Exit over the approved carrier on both native platforms.
6. Evaluate advanced REALITY/XHTTP, profile/SNI negotiation and VLESS Encryption as separate paired profiles; do not add them to the default until compatibility, replay, resource, and recovery evidence is recorded.

These are future test instructions, not completed validation or permission to run WAN/system changes now.

## 16. Proposed v0.6 sequence

The original .6.2–.6.12 list describes useful checkpoints. The following ten-step order combines related work and brings platform TUN constraints into the design before full runtime integration. The sequence is a proposal, not an authorization or a new release commitment.

1. **v0.6.1 — Architecture & Research:** complete this report and owner review.
2. **v0.6.2 — Data Plane Core contract:** Node-owned coordinator, lifecycle/snapshot contract, fake adapter/fault cases; no Xray dependency or system TUN changes.
3. **v0.6.3 — Cross-platform TUN lifecycle proof:** Linux/Windows helper contract, privilege boundary, routes/DNS/cleanup/fail-closed proof. Resolve driver/distribution choice before product integration.
4. **v0.6.4 — Managed symmetric Xray runtime:** pinned subprocess, local-only API, generated private config, client and server in one runtime, fault isolation and resource measurements.
5. **v0.6.5 — Credentials and peer negotiation:** per-peer credentials, consent binding, profile revisions, rotation/revocation, additive capabilities and authenticated setup stream.
6. **v0.6.6 — First Data Plane carrier:** bounded libp2p-stream bridge prototype and direct-path local TCP/UDP evidence; Relay only after separate quotas/admission are accepted.
7. **v0.6.7 — Full Exit + TUN path:** explicit selected Exit and end-to-end TUN → Exit on Linux and Windows, with traffic separation and cleanup evidence.
8. **v0.6.8 — Advanced Xray profiles:** paired REALITY, XHTTP/XPadding/XMUX, VLESS Encryption, hybrid ML-KEM-768+X25519, optional ML-DSA-65, 1-RTT-first behavior and peer-specific profile/SNI validation.
9. **v0.6.9 — Autonomous recovery:** runtime/session/profile invalidation on peer, endpoint, network-generation and process changes; bounded retry and credential-safe reconciliation.
10. **v0.6.10 — Validation & freeze:** Linux/Windows native TUN, security, replay/clock, resource, direct/relay-policy, shutdown/upgrade and packaging gates; document known issues.

Multi-hop forwarding, traffic aggregation, resource accessibility cache, distributed balancing, advanced admission control, Android, GUI, and generalized VPN policy remain outside v0.6.

## 17. Proposed acceptance criteria for v0.6.2

Before code starts, the owner must accept this report's architecture boundary. The .6.2 deliverable should then satisfy all of the following:

- A single Data Plane coordinator is owned by the existing Node and uses its lifecycle context. No second Host, identity, DHT, or Recovery worker is created.
- A small adapter contract has a concrete fake implementation used to verify start, stop, cancellation, repeated close, adapter failure, and state snapshot behavior. No placeholder package or per-concept manager is added.
- Data Plane desired/runtime/session state is distinct from roles, Control capability declarations, reachability knowledge, and DHT readiness.
- Only authenticated Peer IDs plus explicit local service permission can reach an adapter session. Route candidates and remote capability claims cannot grant Exit/transit or trigger user-traffic forwarding.
- The existing Control stream and DHT carry no user payload or credentials. Any setup protocol is separately versioned, bounded, cancellable, and redacted.
- Session setup deadlines, pending and active concurrency, per-peer rate, and shutdown behavior have concrete limits and regression coverage. Failures leave Control, Chat, and Core Recovery operating.
- Duplicate `daemon start` for a named profile still attaches to its already-running Core; it does not create a second Host, coordinator, Xray process, or Recovery worker.
- No Xray dependency, process, generated production configuration, route/DNS change, driver, TUN, or full Go suite is part of .6.2 unless separately authorized. TUN safety proof remains an early .6.3 gate.

## 18. Decisions reserved for owner review

The report recommends, but does not decide: (1) managed subprocess versus accepting a Go 1.27 embedded runtime; (2) the authenticated libp2p stream bridge as the first carrier and its supported UDP semantics; (3) Relay limits and eligibility for user traffic; (4) the scope, persistence, and UX for the already-required local Exit permission; (5) helper design and Wintun packaging/licensing; and (6) which advanced profiles are required for the initial stable default. The baseline requirements for owner consent, peer authentication, and resource limits remain in force. v0.6.2 must not start until the owner separately approves that stage and any required system/runtime PoCs.

## 19. Research scope and validation

Onboarding covered the repository's `AGENTS.md`, README, HANDOFF, ROADMAP, Known Issues, Connectivity Core freeze, invite guide, architecture/control/reachability/relay/chat documents, Clock Resilience documents, Graphify integration, relevant lifecycle and IPC source, module versions, and Git baseline/history. Graphify was checked before source navigation; architecture conclusions were then verified against production source and contracts.

This is source/documentation research only. No production implementation, Go dependency, test, full Go suite, build, WAN experiment, SSH, external STUN probe, Xray runtime, driver install, route/DNS/firewall operation, credential/profile access, merge, push, or release was performed. The upstream sources support the stated capabilities, but do not prove PRNL integration, Xray resource footprint, native Windows runtime, safe helper behavior, or the proposed bridge. Those remain explicit later PoCs.
