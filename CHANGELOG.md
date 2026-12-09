# Changelog

## NAT.2 WAN corrective validation — local checkpoint

- Add the transient `-external-stun-only-provider` option so an explicitly authorized STUN run can be restricted to one exact catalogued or configured endpoint. An empty value preserves the existing provider catalog and production defaults; Russian-provider hard-deny and `pornaul-lab` isolation still apply.
- This option is not persisted in profile settings. It is used to scope the current Cloudflare-only WAN validation; no public release is implied.

## Connectivity Core remediations — local checkpoint

- Resolve KI-19's process-local Interactive Invite v3 observation-ID capacity failure by deriving IDs from a fixed-size, process-keyed HMAC over a canonical candidate fingerprint. The v3 wire format and receiver-side session TTL/replay checks remain unchanged; see [KI-19 remediation](docs/audit/remediation-ki-19-observation-identity.md).
- Preserve the known timestamp-free v3 restart/replay limitation and unknown remote observation age. This local checkpoint awaits architecture acceptance and is not a release.

## v0.5.17.7 — Clock Resilience Final Integration & Validation (local checkpoint)

- Audit the complete v0.5.17 branch and document the boundaries between wall time, monotonic elapsed time, serialized timestamps, peer-relative estimates, Invite session deadlines, and strict TLS/QUIC certificate validation.
- Extend the existing research harness with one bounded `local-v3` mode that uses production daemon, Automation CLI, and profile-local IPC commands for pinned and unpinned Invite v3 scenarios. The harness does not implement an Invite parser or connection coordinator.
- Validate local Invite/Accept, no-dial import, explicit responder confirmation, online proof, authenticated Direct paths, Control, bidirectional Ping/Chat, Candidate Update consent, and session-scoped cancellation. Record observed QUIC/TLS and TCP/Noise paths without claiming OS-clock or WAN behavior.
- Record KI-19 through KI-22 gate assessments and the planned Graphify, Connectivity Core audit/remediation/freeze, and v0.6 stages.
- No Go runtime code, dependency, wire schema, TLS verifier, system clock, profile, Network Core policy, or Git history changed in this final-integration stage. This remains a review candidate, not a production release.
- See [Clock Resilience Final Integration & Validation](docs/clock-resilience-final-integration-v0.5.17.7.md).

## v0.5.17.6.1 — Noise-First Security & Genesis Connectivity (local checkpoint)

- Register stock libp2p Noise before TLS on the single Host, making Noise the preferred security protocol for upgraded transports while retaining TLS compatibility. The preference is not a retry after a TLS handshake failure.
- Keep QUIC's built-in TLS 1.3, shared UDP socket, certificate verification, persistent Peer ID, and existing network services unchanged.
- Show negotiated security protocol IDs in existing peer/topology details and Automation `connections` output when the API reports them. For QUIC, show the known implicit TLS 1.3 transport property; leave Circuit Relay protocol IDs unreported where its wrapper hides them.
- Add typed-cause transport failure categories to local Automation connect, ping, and interactive-connect errors. Unknown causes remain unknown; `bad_certificate` is not classified as clock skew.
- Test Noise/TLS negotiation compatibility, wrong expected Peer ID rejection, direct TCP/QUIC Control and Ping, Relay/Interactive Invite v3, Chat, Automation output, and TUI details. Real OS-clock, WAN, physical Windows, and broad historical-binary compatibility remain unverified.
- No dependency, wire schema, TLS verifier, identity, profile, Recovery, Relay, DCUtR, or DHT policy changes. See the [v0.5.17.6.1 report](docs/noise-first-genesis-v0.5.17.6.1.md).

## v0.5.17.5.3 — Interactive Invite v3 TUI, CLI & IPC Integration (local checkpoint)

- Expose the existing v3 Core operations from the TUI and version-explicit Automation CLI/profile-local IPC commands: create/import Invite, explicit Accept, exact responder confirmation or cancellation, status, and signed Candidate Update create/import/send/approve.
- Keep Invite import and Candidate Update import non-dialing; Core consent is still required before checks for unknown responder identity or new Candidate Update addresses. Online proof/transport status and responder receipt-unknown are reported separately; remote candidate age remains unknown.
- Keep v1/v2 defaults and commands, Core validation, local IPC protocol version and limits, and all wire schemas unchanged. Redact v3 tokens from ordinary CLI/TUI output; support complete bounded file/stdin input and exclusive file output. No WAN, Windows runtime, binary build, dependency, or network-core changes.
- Record the bounded 256-entry observation-ID fail-closed behavior and session-only cancellation/independent Recovery semantics as open architecture questions. See [v3 interface integration](docs/interactive-invite-v3-integration-v0.5.17.5.3.md).

## v0.5.17.5.2 — Clock-Independent Interactive Invite v3 Core (local checkpoint)

- Add timestamp-free signed v3 Invite, Accept, Candidate Update, and online Session Proof messages under `/pornaul/interactive-invite/3.0.0`, with separate signature domains, typed Go JSON serialization, exact transcript hashing, strict parsing, and golden vectors. The serialization is not claimed to implement RFC 8785 or cross-language compatibility.
- Add internal Core APIs for explicit Invite import/accept, unknown-responder identity confirmation, candidate update exchange/approval, bounded connectivity checks, and one-way proof completion over an already authenticated existing connection.
- Keep ephemeral replay/session state in process memory; cap local session/candidate/proof work; use local monotonic deadlines and owner-local candidate retention. Network-generation changes cancel checks and stale the local snapshot.
- Preserve Advanced Invite and Interactive Invite v1/v2 formats, strict legacy time checks, defaults, Control, Recovery, IPC, and Chat. No dependency, TUI, Automation CLI, or IPC workflow changed.
- This is a local architecture-review checkpoint, not a public release. OS TLS/QUIC time dependence, cross-platform suspend semantics, restart replay limits, and lack of UI integration remain documented. See [Interactive Invite v3 Core](docs/interactive-invite-v3-core-v0.5.17.5.2.md).

## v0.5.17.5 — Invite & Session Time Resilience (local development checkpoint)

- Keep Advanced Invite v2, Interactive Invite v1/v2, and Candidate Update v2 signed fields, absolute issue/expiry validation, skew limits, candidate freshness, transcript binding, sequence checks, and Peer ID authentication unchanged.
- Anchor already-validated local Interactive Session and candidate lifetimes, one-use Confirm tracking, and terminal retention to process-local monotonic elapsed time. Local sessions remain capped at the existing v1/v2 maximum lifetime; re-signing the same candidate observation cannot renew its local deadline, and per-session candidate deadline storage remains bounded. Interactive v2 rejects a repeated Accept/check sequence while permitting a new bounded attempt after a higher signed candidate-update sequence.
- Classify clock uncertainty, future-issued values, expired Invite/session, stale candidates, and replay with stable errors. When a local jump coincides with a temporal rejection, preserve both the diagnostic and strict original rejection.
- Fix deadline initialization for the legacy Interactive v1 responder's direct session insertion path, exposed by the round-trip integration regression test.
- Add the `invite interactive-v2` TUI command and route Invite/Accept imports through the existing core APIs; preserve legacy v1 commands and the normal two-exchange v2 workflow.
- No Invite or Control wire format, dependency, system clock, TLS verification, absolute timestamp check, or expiry bound changed. Interactive session/replay records remain process-local; after restart, an unexpired signed token may be re-imported if it passes the original validation. See [Invite & Session Time Resilience](docs/invite-session-time-resilience-v0.5.17.5.md).

## v0.5.17.1–v0.5.17.4 — Clock Resilience & Time Independence (local development checkpoint)

- Audit time usage across the application and the installed libp2p v0.50.0 TLS/QUIC paths. Classify local elapsed timers, network freshness timestamps, and absolute cryptographic/protocol timestamps; do not treat the earlier TLS `bad_certificate` as a proven clock-skew failure.
- Add an injectable wall/monotonic clock source, deterministic test clock, bounded discontinuity monitor, and local-only clock diagnostics in Settings and Events. Unknown offset, uncertainty, confidence, and synchronization remain explicitly unknown.
- Re-anchor already validated local TTLs to an in-process monotonic base after receipt or restore; preserve original signed/serialized timestamps and existing freshness bounds. Persist a logical route revision high-water to survive wall-clock rollback and restart.
- Add optional `peer-time-observation-v1` over the existing authenticated Control stream. Use four timestamps and local monotonic RTT/processing measurements to compute an ephemeral peer-relative offset with uncertainty, bounded rate/replay protection, freshness, and robust outlier handling. Peer consensus is not trusted UTC.
- Show peer estimate state and provenance in Settings details and emit state-change events. Relay connections remain eligible; observations use only authenticated existing connections and never cause a new dial.
- The .1–.3 checkpoint passed its full suite, Race Detector, vet and Linux/Windows amd64 cross-builds; Windows evidence is cross-build only. The .4 update passed the full Go suite, targeted Race Detector and `go vet`; no separate binary or cross-build was required.
- No system time change, external time service, WAN experiment, crypto relaxation, dependency update, or libp2p fork. The additive Control message extension is documented; existing Control State and Invite message schemas remain unchanged. TLS certificate validity still depends on the OS clock.
- TLS/genesis clock research remains future work requiring separate review. v0.5.17.5.2 adds a Core-only clock-independent Interactive Invite v3; it does not alter the TLS or QUIC clock dependencies. See [the time audit and stage report](docs/time-dependency-audit-v0.5.17.md) and [v3 Core contract](docs/interactive-invite-v3-core-v0.5.17.5.2.md).

## v0.5.16.2 — Simplified Startup UX (development checkpoint)

- Polish profile management with terminal-height-aware paging, PgUp/PgDn and Home/End navigation, and fixed Create/Quit actions. Delete removes only the selected profile after acquiring its OS identity lock; active profiles and identity paths outside the profile folder are protected. Deletion is immediate and documented as destructive.
- Replace the multi-step Bootstrap/Peer startup flow with a profile chooser. Selecting a saved profile starts it directly; a new profile asks only for its name and starts as a persistent Peer with OS-assigned TCP/UDP ports.
- Keep interactive profile selection on ordinary no-argument TTY launch. Preserve no-argument headless resume/network-config behavior and all explicit CLI flags.
- Move Port Mapping and LAN Discovery changes into Settings with an explicit restart confirmation. The same profile restarts only after its Core, IPC endpoint, and identity lock have closed.
- Preserve saved identity paths, settings, entry points, known peer state, and existing profile data. External STUN remains disabled for new profiles; Russian providers are explicitly denied unless allowed later.
- Keep profile switching on `M`; preserve post-start invitation import and connection through the existing dashboard commands.
- No Connectivity Core, discovery, invite wire format, network identity, NAT traversal, Automation CLI, IPC, or headless protocol behavior is changed.
- This is a local feature-branch checkpoint awaiting manual acceptance; it is not merged, pushed, tagged, or released.

## v0.5.15 — Connectivity Core Feature Freeze (research candidate)

- Record the current Connectivity Core architecture, subsystem ownership, protocol IDs and compatibility rules, internal security/privacy review, lifecycle/resource bounds, dependency/licensing status, and Data Plane integration recommendations.
- Consolidate known defects, limitations and unverified scenarios, including the DCUtR integration instability as a public-release blocker. No new network feature, protocol, dependency, or Data Plane component is introduced.
- Update the displayed application and default Core version to `0.5.15`.
- Preserve the user's narrowly scoped Arch Linux ↔ Pornaul VM manual Chat evidence in the v0.5.14.3 report and handoff; do not generalize it to all NATs or untested flows.
- See [Connectivity Core Feature Freeze](docs/connectivity-core-freeze-v0.5.15.md), [architecture](docs/architecture/connectivity-core.md), and [known issues](docs/known-issues.md).

## v0.5.14.3 — P2P Chat & Application Data Proof (research candidate)

- Add `/pornaul/chat/1.0.0` over the existing authenticated and encrypted libp2p Host; one message and its application acknowledgement are exchanged per bounded stream.
- Use a 4 KiB UTF-8 payload limit, 32 KiB frame cap, 12-second stream deadline, bounded concurrency, peer/global rate limits, bounded duplicate suppression, and bounded in-memory conversations.
- Add one-to-one Chat tab with unread indicators, Direct/Relay connection state, a separate composer, clipboard/terminal paste, delivery state, and safe display of remote control characters.
- Add profile-local IPC Automation CLI commands `chat send`, `chat list`, and `chat history`; message contents do not appear in send results or generic diagnostics.
- Advertise Chat Protocol support in the existing Control State. No dependency, second Host/listener, message persistence, offline queue, Xray, VPN, or multi-hop forwarding is added.
- Add the existing Port Mapping, Relay, External STUN, Russian-provider policy, and LAN Discovery choices to Startup Wizard profile configuration; expose restart-only mapping/LAN settings and a path back to the wizard from Settings.
- Persist and restore LAN Discovery per named profile, honoring an explicit `-lan-discovery` override; correct first-run no-argument startup so it does not show the profile-conflict warning.
- Keep Chat selection, composition, ACK/error display, Unicode, and printable-key isolation covered by focused regressions.
- See [Chat Protocol 1.0](docs/chat-protocol.md) and the [stage report](docs/p2p-chat-v0.5.14.3.md) for local, bounded WAN, Race Detector, full-suite, vet, and build results. The one tested Direct QUIC WAN path is not general NAT/CGNAT evidence.

## v0.5.14.2.3 — TUI Cleanup & UX Polish (cross-platform research candidate)

- Final review reduces the shared Unicode node size by about one third, keeps selected nodes the same size, removes the second selection ring, and shows only peer number and a known IP beside each node. The local node uses a known local listener IP without calling it external; unknown IP labels are omitted.
- Keep visible, label-aware Direct and real Relay paths across resize; use a compact selected-path view when a connection cannot fit in the full graph. Show the selected connection type in its details and explain decorative moving dots in Help.
- Add a Windows-only `PRNL.exe` launcher. Interactive no-argument TTY launch opens Windows Terminal; explicit arguments, headless use, redirected I/O, daemon commands, and automation run the adjacent `pornaul.exe` Core directly.
- Provide an optional portable ZIP kit containing the official Microsoft Windows Terminal unpackaged distribution, its `.portable` marker, upstream license/notice files, the launcher, and the Core. The launcher prefers an available `wt.exe` and falls back to the bundled copy.
- Keep topology drawing, layout, selection, animation, and screen styling in the shared `internal/tui` renderer for Linux and Windows.
- Restore dotted circular nodes, bright center markers, dotted moving connection indicators, selected-route emphasis, adaptive node radii, and label-aware edge routing without reverting paging or collision checks.
- Keep the graph concise with participant numbers, IP endpoints, and confirmed Direct/Relay state; move technical Settings details behind an explicit view.
- Restore dense dotted Relay paths and keep bright moving indicators in the shared Unicode/Braille renderer; animation stays active by default.
- Simplify the main footer to navigation, Enter, Escape, Y, and Help; keep secondary shortcuts documented in Help and focused workflows.
- Add readable application and Automation CLI help, document string port-mapping syntax, and retain parser regression coverage.
- Detect the active Windows Console Host font's required topology glyphs before choosing Unicode by default; explicit ASCII/Unicode overrides remain available. Linux keeps the shared Unicode/Braille renderer.
- No Connectivity Core, Relay Protocol, Discovery, invite-wire, or dependency changes. See the [stage report](docs/tui-cleanup-polish-v0.5.14.2.3.md) and [Windows captures](docs/artifacts/tui-cleanup-v0.5.14.2.3/).

## v0.5.14.2.2 — Adaptive TUI & Network Topology (Windows research candidate)

- Update the displayed application version to `0.5.14.2.2`.
- Add Windows Console Host ASCII fallback, compact tab navigation at narrow widths, and shorter topology copy below 94 columns.
- Fix Windows clipboard native-memory handling and harden Windows local-control and zero-RTT test cases.
- Validate real loopback Direct QUIC and Circuit Relay v2 scenarios. No network-core behavior or dependencies changed.
- Record CMD/PowerShell screenshots, build hashes, verification results, and outstanding Invite Actions/clipboard visual checks in [the Windows stage report](docs/adaptive-tui-windows-v0.5.14.2.2.md).

## v0.5.14.2.1 — Adaptive TUI & Network Topology (Linux research candidate)

- Update the displayed application version to `0.5.14.2.1`.
- Keep the Overview focused on node state, participants, Control/Bootstrap, reachability, Recovery, Relay, and route candidates; retain detailed diagnostics in existing snapshots and detail views.
- Adapt the circular topology graph to terminal dimensions with cell-aware collision checks, concentric peer rings, paging, complete peer endpoints, ASCII fallback, and selected-peer retention across resize.
- Distinguish authenticated Direct and Circuit Relay connections, show relay intermediates only when confirmed by the local connection snapshot, and highlight the selected route without claiming general multi-hop forwarding.
- Add renderer and layout regression coverage. No core, protocol, dependency, or network-behavior changes.
- Record local Direct and Circuit Relay v2 scenarios, validation results, screenshot limitation, and text snapshots in [the Linux stage report](docs/adaptive-tui-linux-v0.5.14.2.1.md).

## v0.5.14.1 — Universal Clipboard & Invite UX (research candidate)

- Update the displayed application version to `0.5.14.1`.
- Keep native clipboard backends for Windows Unicode clipboard, Linux Wayland, and Linux X11. Report native copy success only after an exact clipboard readback.
- Add an explicit OSC 52 copy option for compatible terminals. The request is never reported as confirmed because terminals do not acknowledge clipboard writes; reject invalid UTF-8 or payloads over the conservative 8 KiB limit and offer file export instead.
- Add TUI invitation actions to copy, export to a new file, or view the complete latest URI. Keep token contents out of ordinary TUI output and show them only after an explicit View action.
- Add bounded UTF-8 file import through the TUI and route Advanced Invite, Interactive Invite v1/v2, Accept, Confirm, and Candidate Update through their existing validation/review workflows. A v2 session can emit a signed Candidate Update through `session refresh <session-id>`. Remove at most one final CRLF/LF framing sequence; reject wrapped or malformed content instead of normalizing it.
- Preserve complete Automation CLI stdin/file input and raw stdout output without appending status or JSON to a raw token stream. File export continues to use exclusive creation and restrictive permissions where supported.
- Add no dependency and make no Connectivity Core, invite schema, or network-mechanism changes. Termius, tmux/SSH, and physical Windows clipboard behavior remain runtime-dependent and are not claimed as verified.
- See [Universal Clipboard & Invite UX](docs/universal-clipboard-v0.5.14.1.md).

## v0.5.13.6 — NAT Behavior Profiling (research candidate)

- Add a bounded, in-memory IPv4/IPv6 NAT behavior profile from existing Identify, peer-assisted, Distributed STUN, External STUN, AutoNAT, port-mapping, direct-connection, candidate, and network/socket-generation evidence. No independent probe worker or dependency is added.
- Update the displayed application and Control Protocol version string to `0.5.13.6`.
- Classify mapping behavior only when current observations on the same socket contain a comparable destination matrix. Mark confidence low and retain `unknown` where evidence is incomplete; filtering and asymmetric accessibility remain `unknown` because the existing passive evidence cannot prove those properties.
- Retain up to 128 mapping samples and 32 recent peer-assisted failures. Samples older than 10 minutes, future-dated samples, and samples from a previous network generation remain visible as history but do not contribute to current mapping classification.
- Add read-only `nat-profile --json` to the profile-local Automation CLI and expose the same summary under `diagnostics --json`. The profile is not persisted, broadcast, or added to Registry or Control State.
- Report candidate freshness against its original expiry, local network generation, socket provenance, and later endpoint changes. Never extend TTL or treat an expired candidate as fresh. Use authenticated successful inbound-direct family only as an invite-candidate tie-break after source trust; preserve the existing Recovery and libp2p backoff policy.
- Replace generic peer-assisted response rejection events with bounded structured validation reasons while retaining all identity, direct-connection, timestamp, transport, family, and socket-provenance checks.
- Local tests cover conservative classification, sample expiry, generation changes, freshness, bounded histories, local API diagnostics, and candidate-ranking behavior. WAN validation, including the previously observed `peer-assisted-response-rejected`, remains pending; see [NAT Behavior Profiling](docs/nat-behavior-profiling-v0.5.13.6.md).

## v0.5.13.5 — PCP Support (research candidate)

- Extend the existing `internal/portmapping` automatic mapper with a small standard-library PCP v2 ANNOUNCE/MAP implementation; add no Go dependency or independent mapping manager.
- Update the application and default Control Protocol version string to `0.5.13.5`.
- Probe only the OS-selected IPv4 gateway. Use PCP only after a valid ANNOUNCE response, then map active PRNL IPv4 TCP/UDP listeners with finite leases capped at two hours. Reuse each mapping nonce for renewal/deletion, honor PCP error lifetimes, attempt bounded cleanup after ambiguous responses, and preserve fallback to NAT-PMP then UPnP.
- Expose detected PCP/NAT-PMP/UPnP capability and sanitized reasons through the existing core Snapshot and `diagnostics --json`. Mapping responses remain `mapped · unverified`; `-port-mapping disabled` sends no mapping-protocol probes.
- Controlled gateway probes found no PCP responder on the tested Arch default gateway; Pornaul VM returned a NAT-PMP version-0 unsupported-version response to PCP v2 ANNOUNCE. No PCP MAP request was sent. Fake tests cover the unobserved MAP lifecycle; see [PCP Support](docs/pcp-v0.5.13.5.md).
- Existing WAN/Windows runtime limits remain. The `peer-assisted-response-rejected` result remains unexplained and is reserved for NAT Behavior Profiling. This is not a production release; do not infer PCP or NAT/CGNAT support across other networks.

## v0.5.13.4.2 — External STUN Provider Diversity (research candidate)

- Add the complete reviewed provider catalog: Cloudflare, Google, STUNProtocol, and the three XCALLY regional endpoints are the bounded automatic fallback; Flashdance, Twilio, Nextcloud, Telnyx, FreeSWITCH, and sip.us are available only to an explicit one-shot/manual request because general third-party use terms were not confirmed; SIPNET is a separately permitted, last-priority Russian provider. XCALLY is one operator group. Retain explicit custom providers, with Russian classification and hard deny.
- Prefer recently successful providers only within their international or Russian group. Reset that preference on a network-generation change. Keep per-provider failure cooldowns, the existing 8-probe/8-second operation bounds, shared QUIC sockets, minimal Binding requests, cancellation, and early stop after sufficient observations.
- Keep External STUN disabled by default and preserve old profile behavior. Internal PRNL/Identify/peer-assisted candidates still suppress external requests. Do not treat returned endpoints as reachability confirmation.
- Add provider selection, Russian hard-deny, alias deduplication, fallback, budget, cooldown, early-stop, and legacy-profile regression coverage. No dependency was added.
- Availability results were not repeated during this catalog update. Earlier limited checks from Pornaul VM returned valid responses from 12 endpoints, including SIPNET; Google timed out there but had previously returned valid responses from Arch. IPv6 was not probed from the VM because it had no IPv6 default route. These checks are not proof of inbound reachability. See the full provider table and evidence in [External STUN Provider Diversity](docs/external-stun-providers-v0.5.13.4.2.md).
- Bidirectional clean-profile validation on Arch and Pornaul VM, with VPS2 absent, port mapping disabled, and Relay disabled: in both directions a one-sided Advanced Invite dial timed out, while Interactive Invite/Accept/Confirm established authenticated Direct QUIC; Control State and Ping succeeded both ways. Only Cloudflare was queried (A: 2 requests on Arch and 1 on VM; B: 1 each), with no request count increase in the five seconds after connection. Reachability remained Unknown; IPv6 and broader NAT/CGNAT behavior were not established. Runtime addresses and ports are documented with public IP literals redacted in the provider report.
- This remains a research candidate, not a production release. Real NAT/CGNAT behavior is not generalized; DCUtR instability remains a release blocker.

## v0.5.13.4.1 — Genesis Connectivity & External STUN Fallback (research candidate)

- Add explicit `disabled`, `auto`, and `manual` external STUN policies, defaulting to disabled for new and existing profiles. Auto fallback runs only when local/AutoNAT/mapping/Identify/Distributed STUN/Relay candidates and a fresh query to connected Direct peers produce no eligible candidate.
- Reuse the existing Pion STUN Binding implementation and the exact shared QUIC UDP socket. Keep results local, short-lived, network/socket-generation bound, and `observed-unverified`; do not infer reachability, persist raw observations, or publish them through Control State, DHT, Registry, or gossip.
- Use Cloudflare as the sole built-in provider. Google and Russian providers require explicit custom configuration; Russian providers additionally require opt-in, run last, and can be hard-denied. Bound requests, provider count, concurrency, cooldowns and cancellation; stop after each socket family has a fresh result and cancel in-flight fallback on authenticated P2P connection.
- Preserve signed Invite v2 JSON structure while distinguishing `identify`, `peer-assisted`, and `external-stun` candidate provenance in its existing signed source field. Record actual selected sources and keep Interactive Invite/Accept candidate refresh cancellable and asynchronous in TUI.
- Add controlled local fake-STUN, policy, provenance, profile persistence, address validation, and TUI coverage. Public STUN availability is not part of automated tests. Limited WAN Genesis succeeded on the tested paths: one peer used Cloudflare-observed candidates, the receiver already had a finite NAT-PMP mapping, peer-assisted observations later admitted a clean third peer without further external requests, and one Recovery restart succeeded. This does not generalize to NAT/CGNAT. WAN DCUtR, broad automatic Relay/STUN behavior, IPv6 ingress, and long-term recovery remain unverified; the known DCUtR instability remains a public-release blocker. See [Genesis Connectivity v0.5.13.4.1](docs/genesis-connectivity-v0.5.13.4.1.md).
- No dependency, push, merge, tag, or release is included.

## v0.5.13.3 — Interactive Invite / Accept & Coordinated Connectivity

- Add a signed, short-lived, out-of-band Invite → Accept → Confirm handshake on `prnlconnect://session/v1/`, bound to the persistent libp2p identities, exact prior messages, participants, and `pornaul-main` network.
- Reuse Advanced Invite v2 candidates and the existing host, shared QUIC sockets, dial semaphore, libp2p dialer, Control Protocol, Ping, Registry, and Recovery. Try bounded direct QUIC/TCP attempts, respect native dial backoff, retain an existing Relay path, and use a fresh signed public Relay candidate as a separately reported fallback.
- Add local-only bounded session state, candidate/session expiry countdowns, cancellation, network-generation invalidation, replay rejection for the running process, and TUI/headless workflows. No invitation token or session state is persisted or gossiped.
- Add tests for message binding, replay/tampering/expiry, address policy, local TCP/QUIC integration without a third Pornaul peer, cancellation, network changes, Relay retention, TUI approval, and actual headless command exchange.
- Local integration tests are not WAN/NAT evidence. One controlled WAN comparison used the same single Identify-derived TCP/IPv4 candidate: v1 did not connect within 35 seconds; a clean v2 receiver authenticated the peer and Ping succeeded after C had stopped. Interactive WAN checks remain inconclusive because A/B already had a connection before message exchange; cold profiles without C produced no Invite URI. No general NAT claim is made, and DCUtR, Auto STUN/Relay, DHT Recovery, PCP, and NAT-profile blockers remain open.
- No dependency was added. No merge, push, tag, or release is performed by this change.

## v0.5.13.2 — Advanced Invite v2 (research candidate)

- Add `prnlconnect://invite/v2/<base64url-json>` without changing v1. The fixed schema signs canonical JSON with a domain-separated signature from the running persistent libp2p identity and binds its public key to the Peer ID.
- Collect up to 16 of the issuer's own bounded public IPv4/IPv6 TCP, QUIC v1 and current Relay candidates from current local reachability, Identify, Distributed STUN, finite port-mapping and listener state. Preserve source, claim, expiry, network epoch and socket generation; reject local/special-use/unsupported endpoints. These signed claims are not reachability proof.
- Add v2 import through `connect`, the Startup Wizard and explicit `-bootstrap-peer`; TUI review requires acceptance before import/dial. Copy `invite v2` links without logging the full URI. Hints stay local and use the existing Registry, Peerstore, libp2p dialer and Recovery worker.
- Add v1 compatibility, canonicalization, signature/tamper/key binding, clock/expiry/freshness, address policy, collector, Registry persistence, ephemeral-config, CLI, TUI and Wizard tests.
- Automated checks and controlled Arch–VM–VPS2 WAN results are recorded in [Advanced Invite v2](docs/advanced-invite-v2.md). V2 invitations established the tested direct TCP and QUIC paths and passed Ping/Control exchange; IPv6, C-to-B, cold join with C stopped, and WAN v1 comparison remain untested. The previous intermittent DCUtR integration-test instability remains unresolved and release-blocking; no NAT/CGNAT generalization is claimed.

## v0.5.12 — Connectivity Stabilization candidate

- Record the user's five reported WAN recovery checks on Arch Linux, Pornaul VM, and VPS2 as user-reported manual results; do not generalize them to other NAT/CGNAT networks.
- Extend the existing 50-cycle Circuit Relay recovery stress test with bounded heap, goroutine, FD/socket, connection/stream, Registry, route, Recovery-candidate, and Relay-capacity samples, including a sample after explicit shutdown. No production networking behavior or dependency changed.
- Verification passed: full `go test -p 1 -count=1 -timeout 600s ./...`, `go vet -p 1 ./...`, targeted Race Detector runs for node/control/coordination/identity/config/TUI/portmapping/STUN, and static Linux amd64 plus Windows amd64 cross-builds with `CGO_ENABLED=0`.
- The 10 warm-up plus 50 measured circuit-expiry/recovery cycles passed with stable connections/resources and no goroutine accumulation. Short headless/TUI Overview RSS/FD/CPU observations are recorded in [Connectivity Stabilization Report](docs/connectivity-stabilization-report.md); active Topology process overhead was not measured.
- The intermittent DCUtR integration setup failure remains unresolved and release-blocking. WAN follow-up, physical Windows runtime, real gateway mappings, and general NAT/CGNAT claims remain unverified. This is a local candidate, not a release.

## v0.5.11.10.2 — Topology & Connect Link Bugfix (research)

- Show only the local node and authenticated active Direct/Relay peers by default. History is off until `H`; active peers retain priority, selection pages after filtering, disconnected nodes fade for 900 ms, and hidden inactive peers are counted without changing Registry or peer numbers. Recovery-attempt targets are visible in History while an attempt is active; retry backoff alone is not animated.
- Keep IPv4 endpoints intact whenever label spacing permits and render moving markers after the static edge, node, and label passes. The old Braille motion bit used the same glyph and tone as the static line, and the edge pass also ran before node/label painting; ticks advanced but their marks were visually indistinguishable or overwritten. Bright markers now move on an elapsed-time phase, skip nodes and label regions, and remain time-based across frame delays. The existing single 85 ms Bubble Tea tick chain remains topology-only and does not poll the network.
- Add `invite <public-ip> <tcp-port|-> <quic-port|->`; pressing `Y` on `YOU` opens the manual form when there is no confirmed local endpoint. It accepts only public address ranges and available transport ports, makes one Connect Link, labels it Unverified, and does not promote it into Reachability or advertised state.
- Add regression coverage for history filtering, stable counters and priority, disconnect fading, IPv4 label width, rendered indicator motion, and manual invitation validation. PTY and automated verification results are recorded in [Animated Network Topology](docs/animated-network-topology.md).
- Verification: targeted configuration and Topology tests passed; targeted Race Detector tests passed for `internal/config` and `internal/tui`; the full `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -timeout 600s ./...` suite passed before and after the pause-clock fix (the uncached `internal/node` pass took 241.745s). A three-process loopback PTY run showed changing marker cursor positions between frames, survived resize, pause/resume and V toggles, and shut down cleanly. Linux amd64 static ELF and Windows amd64 PE32+ console builds passed. WAN/NAT behavior and a physical Windows runtime remain unverified.

## v0.5.11.10.1 — Topology Polish & Universal Connect (research)

- Replace the rectangular topology layout with a compact 2×4 Braille canvas, rounded node markers, masked line interiors/labels, a small-network layout, a responsive compact view, and the existing ASCII fallback.
- Show each stable session peer number with the last seven Peer ID characters; expand the suffix only where IDs collide. Show the active connection endpoint, transport, and measured RTT when Snapshot provides them. Relay labels identify the relay server endpoint; disconnected peers use only a last authenticated address labeled Historical. Unknown remains explicit, and the local external IP is shown only for a Snapshot-confirmed public address.
- Add bounded versioned `prnlconnect://` invitation encoding/decoding for a Peer ID and multiple validated TCP, QUIC v1, IPv4/IPv6, or Relay endpoint hints. Startup Wizard and `connect` accept links while retaining legacy multiaddresses and `network.json`; `-bootstrap-peer` also accepts a quoted link.
- Add a Topology `Y` Copy Connect Link action and let `C` on `YOU` open the existing command input. Endpoint hints go through the current registry and Node.Connect/libp2p dial ranker; no parallel transport manager or new network protocol is introduced.
- Add URI validation and round-trip tests, CLI and wizard invitation tests, topology label/rendering and selection tests, and local TCP/QUIC alternate-endpoint integration coverage. `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -timeout 600s ./...` passed; the `internal/node` package completed in 241.612s. Targeted Topology and endpoint-fallback Race Detector tests passed. Linux amd64 built as a static ELF; Windows amd64 built as PE32+ console and imports only the Windows system `kernel32.dll`. `git diff --check` passed. The Linux test binary is `dist/PRNL-Connect-v0.5.11.10.1-linux-amd64` (39,972,679 bytes; SHA-256 `e471f4eb8184fb2177bbf6fe466fbcec2de00d62eefb4647fcb0951685231c0d`). The Snapshot render fixture was visually inspected in a terminal. No physical Windows runtime, WAN/NAT/CGNAT, or three-process visual test was run.
- This remains a local research candidate. Tests do not claim WAN/NAT/CGNAT behavior or physical Windows terminal behavior.

## v0.5.11.10 — Animated Network Topology (research)

- Add a separate Bubble Tea/Lip Gloss Topology tab with a deterministic, bounded node layout, rounded labels, connection lines, responsive compact mode, and ASCII fallback.
- Draw solid edges only for authenticated local Direct/Relayed connections; show active Recovery as dashed and route candidates as dotted, explicitly non-forwarding paths. Do not infer remote-to-remote connectivity from DHT, Registry, or Peerstore knowledge.
- Add selected-node details for existing roles, capabilities, connection metadata, RTT age, reachability provenance, recovery timing, and address source/age. Extend the local Snapshot with metadata from active libp2p connections; do not propagate it.
- Add a single low-rate Bubble Tea animation tick chain only while Topology is active and visual motion is useful. Pause/disable affects rendering only; the existing one-second snapshots and network event handling continue.
- Add deterministic fixtures for direct/relay/candidate/recovery/history states, resize, large lists, stable selection, animation controls, and edge-trust boundaries. See [Animated Network Topology](docs/animated-network-topology.md).
- This research stage does not include a global topology protocol or Data Plane. WAN/NAT behavior and Windows terminal runtime remain untested. Local profile and visual inspection instructions are in the topology guide.
- Verification passed: full `go test ./...`, full TUI package tests, targeted Topology race tests, and the cold-join-through-ordinary-peer node integration test. Linux amd64 build identified as ELF x86-64; Windows amd64 cross-build identified as PE32+ console x86-64. `git diff --check` passed. Builds used temporary outputs that were removed. No three-process visual inspection, resource benchmark, WAN/NAT test, or Windows runtime test was performed.

## v0.5.11.9 — Cold Join (research)

- Verify first entry through any reachable ordinary participant; Bootstrap is not required after a network has formed.
- Cover a fresh identity and empty registry joining after the original Bootstrap stops, receiving authenticated Control State, restoring DHT routing, discovering another participant, and successfully pinging it.
- Cover bounded IPv6-to-IPv4 entry fallback, no-entry-point waiting, inviter disconnection, restart using saved participant history, and Cold Join through a Relay circuit without a local reservation.
- Reject unsupported bare UDP entry points during portable invitation validation and Recovery candidate selection; continue to accept TCP, QUIC v1, and supported TCP relay circuits.
- Preserve existing identity checks, address provenance, network namespace, retry/backoff policy, and bounded DHT/Recovery workers. No new protocol or dependency.
- Local tests use isolated loopback peers only; they do not validate WAN, NAT, CGNAT, gateway mappings, or general relay reachability.
- See [Cold Join Research](docs/cold-join-research.md).

## v0.5.11.8 — Long-Term Recovery (research)

- Retain bounded Peer ID and peer-history records independently from address freshness; invalid or expired endpoints no longer cause the peer record to be discarded.
- Track the observation time of a peer's current address list separately from general metadata. Repeated identical indirect hints do not renew endpoint freshness.
- Keep existing address lifetimes: seven days for general/local authenticated address hints, 24 hours for successful endpoints and authenticated-neighbor hints, 30 minutes for DHT hints, and five minutes for Peerstore-only hints.
- Let stale historical identities use the existing bounded DHT `FindPeer` path when a routing table is available, including records whose previous address has expired. Keep one Recovery worker, the per-peer five-minute lookup cooldown, and the batch limit of eight; cold lookup selection no longer starves peers beyond the first batch.
- Show address observation time separately in peer details. Preserve startup UDP port preference and finite UPnP/NAT-PMP mapping behavior without claiming an external mapping survives network changes.
- Add age-boundary and migration tests, duplicate-hint regression coverage, cold-candidate ordering coverage, and a two-node local six-day historical endpoint reconnect/Ping test.
- No WAN, NAT/CGNAT, new gateway, or public-network experiment was run. No dependency or protocol schema change.
- See [Long-Term Recovery Research](docs/long-term-recovery-research.md).

## v0.5.11.7 — Distributed Entry Points (research)

- Allow a returning profile to use a fresh saved peer hint received from an authenticated neighbor as a bounded alternative entry point, even if it has never connected to that peer directly.
- Keep the hint historical and unverified. Existing provenance and address-scope checks still gate dialing, the target Peer ID must authenticate, and existing bounded Recovery/backoff performs fallback without a new worker or global peer score.
- Add a local three-node integration test where A learns B through C, C stops, and A restarts and recovers through B with its saved identity and registry.
- Document existing mechanisms, the restart eligibility defect and fix, P2P system comparisons, local validation, and WAN limitations in [Distributed Entry Points Research](docs/distributed-entry-points-research.md).
- No new dependency, Control Protocol schema change, NetworkID change, WAN test, or public reachability claim.

## v0.5.11.6 — Persistent Rendezvous (research)

- Reuse the existing Kademlia `FindPeer` path after ordinary Recovery dialing fails; do not add a custom DHT record, protocol, signed-record format, or central rendezvous service.
- Persist up to eight source-labeled, unverified routing address hints per peer for at most 30 minutes for DHT results and five minutes for Peerstore-only candidates. Enforce the existing Smart Recovery address policy before storing or dialing them; identical results do not refresh their TTL.
- Limit address refresh to a five-minute per-peer cooldown and at most eight historical lookup candidates in the existing Recovery worker. Preserve libp2p's dial backoff and identity authentication.
- Re-advertise the existing Discovery namespace after material local address changes with debounce, jitter, and a minimum publish interval; retain the normal advertisement refresh.
- Show the latest address refresh result and its cooldown in peer details. Keep historical, indirect, and active-connection addresses distinct.
- Add a local three-node regression test for endpoint change, recovery through a reachable DHT peer, and continued A-B connectivity after the helper stops. Shared-DHT WAN retesting is blocked because automatic discovery cannot be confined to A/B/C; no WAN result is claimed.
- See [Persistent Rendezvous Research](docs/persistent-rendezvous-research.md) for the DHT audit, design alternatives, trust boundaries, and validation limits.

## v0.5.11.5.1 — Connectivity Bugfix (research)

- Tie the port-mapping manager to the node lifecycle so cancellation stops its worker and triggers best-effort cleanup of only its owned finite leases.
- Treat the first network snapshot as a baseline rather than a network change; this avoids invalidating and recreating mappings that were already established during host startup.
- Re-evaluate a coordinator's cached target rejection when the target receives materially changed dial hints, with a per-pair cooldown that duplicate or rapidly changing hints cannot bypass.
- Include connection transport, direction, age, stream count, and limited status in disconnect diagnostics. libp2p's disconnect notification does not provide the close cause, so logs explicitly avoid inventing one.
- Keep AutoNAT `Unknown` when no current incoming reachability evidence exists; a mapping, outbound connection, or Identify observation is not treated as proof.
- Add regression tests for the confirmed lifecycle, baseline, hint-cache, and disconnect-diagnostic cases. WAN retesting is blocked because this shared DHT automatically discovers and dials peers outside the authorized A/B/C test set.
- See [Connectivity Bugfix v0.5.11.5.1](docs/connectivity-bugfix-v0.5.11.5.1.md) for findings and validation boundaries.

## v0.5.11.5 — Automatic Port Mapping (research)

- Enable temporary research-build automatic mapping by default at the application configuration layer; core API callers remain disabled unless they explicitly opt in. Public-release consent and per-profile settings are deferred.
- Add a libp2p `NATManager` adapter for bounded, finite UPnP IGD and NAT-PMP leases on active IPv4 TCP and UDP/QUIC listeners. Never retry a rejected finite lease as permanent; PCP is not implemented.
- Feed only globally routable mapped IPv4 addresses into libp2p host address management. Keep gateway mapping acceptance separate from AutoNAT reachability confirmation and show mapped endpoints as unverified.
- Re-evaluate mappings after Network Generation changes, retain existing Recovery/Relay paths, bound retries and mapping count, and best-effort remove only verified PRNL-owned mappings at listener close or shutdown.
- Add fake-gateway tests for listener scope, finite leases, fallback, foreign mapping protection, generation refresh, and cleanup. No real gateway request or WAN test was performed.
- Document current support and manual WAN test plan in [Automatic Port Mapping Research](docs/automatic-port-mapping-research.md).

## v0.5.11.4 — IPv6 Direct (development)

- Keep IPv4 and IPv6 listeners independent, preserving IPv4-only operation; add local IPv6-only and dual-stack TCP/QUIC startup and connection coverage.
- Use libp2p v0.50.0's default dial ranker for its bounded IPv6/IPv4 QUIC and TCP fallback schedule; do not add a competing Happy Eyeballs implementation or override recently successful endpoints.
- Validate IPv6 coordination candidates with the same public-address policy as libp2p. Reject IPv4-mapped, link-local, multicast, unspecified, ULA (unless in a locally observed ULA prefix), and documentation-only IPv6 addresses.
- Permit same-LAN ULA coordination only when the candidate falls inside a locally observed physical-interface ULA prefix; do not make arbitrary private ranges dialable.
- Classify IPv4-mapped Identify observations distinctly and normalize mapped addresses to IPv4 for local diagnostics. Keep observed addresses separate from AutoNAT-confirmed reachability.
- Show OS-selected IPv4 and IPv6 routes independently in Overview/headless output, and show active peers' actual connection transport and IP family in details.
- Preserve saved IPv6 QUIC ports, current Network Generation invalidation, IPv4 behavior, identity, and existing connections.
- IPv6 loopback tests are local transport tests, not WAN proof. This environment has IPv6 loopback only and no IPv6 default route; real IPv6 reachability remains untested.

## v0.5.11.3 — Network Change Detection (development)

- Add a cancellable, bounded local network snapshot monitor driven by the existing Reachability worker; poll interface/address state and OS-selected IPv4/IPv6 routes without external health-check services or emitted UDP datagrams.
- Debounce stable changes, ignore common virtual/container interface churn unless it supplies the selected route, and treat a long process pause as an unconfirmed recheck rather than proof of network loss or recovery.
- Introduce a local Network Generation. Previous AutoNAT evidence, Identify observations, STUN observations, and coordination candidates become stale for current decisions while persisted peer history remains intact.
- Reuse existing Recovery, STUN probe queue, relay policy, and Control State synchronization. Do not close live connections, reset libp2p dial backoff, recreate the host, or replace listeners.
- Show local route state, generation, last change/reason, recovery notification, and reachability reassessment in Overview and headless status. Continue to label route selection separately from Internet reachability.
- Add debounce, route/interface change, long-pause, generation invalidation, provider-backoff, Recovery wake, and TUI tests.
- No dependency, firewall, router, route, port-forwarding, or public-IP service changes. No WAN testing was performed for this candidate; QUIC migration is not claimed.

## v0.5.11.2 — Smart Recovery (development)

- Keep a single bounded Recovery worker and preserve per-peer exponential backoff while allowing a genuinely new endpoint to bring that peer forward, subject to a 15-second per-peer hint cooldown.
- Filter automatic dial hints by provenance: explicit configuration, recent authenticated success, fresh authenticated peer state, and publicly routable endpoints remain usable; indirect private and unvalidated DNS hints are not dialed automatically. Opt-in diagnostics permit only localhost or private addresses scoped to a local non-container interface.
- Keep explicit user `Connect` and `Ping` working for a selected peer by granting a temporary, bounded allowlist for that dial only; automatic Recovery continues to apply its stricter hint policy.
- Add a small libp2p dial-ranker preference for unique, recent authenticated endpoints while retaining the default transport ranker, Happy Eyeballs behavior, per-address dial backoff, and UDP black-hole detection.
- Rank compatible connected coordinators by recent successful coordination, fresh authenticated peer state, then stable Peer ID order. Continue to suppress coordinator-target pairs that recently reported they could not reach the target.
- Include bounded candidate rejection reasons when no local QUIC candidate can be used. No new transport, discovery service, topology poll, or dependency was added.
- Add regression coverage for address provenance, successful endpoint preference, endpoint updates during backoff, coordinator ordering, and existing recovery paths.
- This development candidate has not received new WAN validation; see [Smart Recovery research](docs/smart-recovery-research.md). Prior WAN results remain specific to their reported machines and conditions, and intermittent DCUtR integration-test startup failures remain an independent stabilization concern.

## v0.5.9 — Automatic NAT Traversal & Recovery (development)

- Make the existing Recovery worker the single owner of per-peer connection attempts and retry state.
- After ordinary libp2p dialing fails, automatically try bounded QUIC coordination through currently connected compatible peers with fresh eligible candidates; no manual `coordinate` command is needed for routine recovery.
- Keep ordinary libp2p dialing first so it can choose Direct TCP, Direct QUIC, or a usable Relay address. Existing Relay links are not delayed or closed for coordination.
- Wake Recovery when local addresses, AutoNAT reachability, or fresh STUN observations change; retain existing bounded provider probes, candidate TTLs, socket reuse, and libp2p DCUtR/AutoRelay behavior.
- Report per-peer last successful strategy, selected transport, current attempt, next retry, error, and coordination session in Snapshot and Peers details.
- Set displayed application and default Control Protocol version to v0.5.9.
- Add a local integration test that blocks ordinary A–B dialing and proves Recovery coordinates A and B through C without a manual command.
- Record successful manual execution of the three-process CLI scenario: A and B coordinated through C and Ping succeeded with no manual `coordinate` command.
- Keep real WAN/NAT/CGNAT testing and unresolved DCUtR test stabilization as v0.5.10 work; the latter blocks release until its cause is understood.

## v0.5.8 — Automatic Connection Coordination (development)

- Add a versioned `/pornaul/connection-coordination/1.0.0` protocol over authenticated libp2p streams.
- Add bounded expiring candidate management and endpoint-signed offers tied to both Peer IDs and a random session ID.
- Allow any already-connected peer that reaches both endpoints to relay offers and relative schedules; no required central coordinator is introduced.
- Use the existing libp2p QUIC UDP socket for bounded simultaneous direct QUIC attempts. Existing Relay and DCUtR behavior remains independent and unchanged.
- Add explicit TUI `coordinate <number|peer-id>` command and compact coordination diagnostics.
- Allow explicitly diagnostic loopback candidates with `-relay-diagnostic` while continuing to reject private candidates unless `-stun-diagnostic` is enabled; constrain the temporary direct-block exception to that peer and loopback addresses; expose candidate rejection reasons and distinguish rejected requests from failed sessions.
- Keep session data out of public Control State, DHT, and propagated registry state. Automatic Recovery strategy selection and real WAN/NAT validation remain deferred.
- Display application version v0.5.8.
- Manual local CLI verification confirmed three-process coordination through C, direct QUIC and Ping between A and B, and continued A–B connectivity after C stopped. This is not WAN/NAT/CGNAT validation.
- Track the intermittent DCUtR integration-test timeout, reproduced on the v0.5.7 baseline, as a separate v0.5.10 stabilization task; see `docs/dcutr-test-stabilization.md`.

## v0.5.7 — Distributed STUN Service (development)

- Add RFC-compatible STUN Binding service/client over the existing libp2p QUIC UDP socket using go-libp2p's QUIC reuse demultiplexer; no additional socket or public STUN vendor is required.
- Add Auto, Enabled, and Disabled response policy, bounded packet and rate handling, provider candidate validation, transaction/source matching, and cancellable probes.
- Extend Control State with an optional bounded STUN candidate declaration while preserving compatibility with older peers.
- Show service policy, shared socket, providers, observations, and counters in Overview; allow runtime policy changes in Settings.
- New Peer profiles listen on both TCP and QUIC by default; saved profiles and explicit listen settings are preserved.
- STUN observations remain unverified and separate from AutoNAT, routing, and reachability. No ICE, synchronized hole punching, router mapping, Relay changes, or user traffic forwarding is included.
- Default ordinary CLI peers to OS-assigned TCP and UDP ports while retaining Bootstrap port 4001; repeated `-listen` flags now accumulate.
- Report configured versus active listener addresses and partial TCP/QUIC startup diagnostics.
- Remove the circular Auto STUN provider prerequisite: a confirmed public UDP/QUIC endpoint can activate the first provider.
- Add an opt-in `-stun-diagnostic` command for one-shot Binding probes to a selected connected peer, with results explicitly marked unverified.
- Display application version v0.5.7.

## v0.5.0 — NAT Traversal Preview

This release combines internal implementation stages v0.5.1 through v0.5.5. NAT traversal has been exercised locally, but operation across real NAT and CGNAT networks still requires external testing and is not guaranteed.

- Integrate libp2p AutoNAT v1 global reachability and AutoNAT v2 per-address observations for IPv4 and IPv6.
- Add Circuit Relay v2 and libp2p AutoRelay with Direct and Relayed path visibility.
- Enable libp2p Hole Punching/DCUtR by default, report tracer-confirmed outcomes, and preserve Relay fallback.
- Add a local Automatic Relay Role policy with Auto, Enabled, and Disabled modes, cooldown, hysteresis, and jitter.
- Apply Relay Admission Control and Resource Management limits for reservations, circuits, duration, data, and process resources.
- Recover expired circuits through the bounded Recovery Manager, with alternative relay candidates and backoff.
- Add strict portable `network.json` invitations, import/export, and automatic startup from a saved profile or invitation.
- Persist profile identity, Relay policy, resource limits, and known peer hints; restore hints without treating them as active connections.
- Preserve diagnostics for local Relay-only testing without using them to force production reachability.

### Internal development history

#### v0.5.5 — NAT Traversal Integration & Zero-Configuration Startup

- Add bounded, strict `network.json` invitations with network/schema/protocol metadata and validated full entry-point multiaddresses. The format excludes identity, secrets, local paths, per-device identity, and diagnostics.
- Discover invitations in profile/application config locations, beside the executable, or in the working directory. Keep the Startup Wizard for first-run setup and headless startup UI-free.
- Restore imported entry points through the existing Peer Registry, Peerstore, and bounded Recovery Manager.
- Add TUI `network import` and `network export`; exports omit local diagnostic, loopback, wildcard, and link-local endpoints and do not overwrite existing files.
- Persist Relay policy/resource settings in the selected profile, including runtime Relay policy changes.
- Prevent one-off unnamed CLI settings from replacing the active profile and route identity conflicts to the Startup Wizard.

#### v0.5.4 — Relay Resource Management & Admission Control

- Recover known peers through validated circuit paths without requiring a source reservation; accept public relay paths in bounded Control peer hints and keep private diagnostic paths local.
- Add Auto (default), Enabled, and Disabled Relay policy modes. Auto uses conservative reachability, resource, and neighbor checks with hysteresis, cooldown, and jitter; automatic shutdown drains active circuits.
- Use libp2p reservation, per-peer circuit, duration, data, and process resource limits. Add configurable reservation TTL, per-peer/global circuit caps, and resource diagnostics.
- Verify capacity refusals, slot release and readmission, 50 repeated circuit recoveries, and alternative Relay selection in local tests.

#### v0.5.3 — Hole Punching & Direct Connection Upgrade

- Enable libp2p DCUtR by default, with `-no-hole-punch` for diagnosis and a bounded local loopback test mode.
- Use the libp2p event tracer for DCUtR attempt, success, and failure counters; distinguish confirmed hole-punch success from ordinary direct dials.
- Show mixed direct and relay connections, upgrade status, direct route candidates, and relay fallback in snapshots, TUI, and headless events.
- Retain validated relay addresses as recovery hints when direct addresses replace them; keep existing relay streams under libp2p control.

#### v0.5.2 — Circuit Relay & AutoRelay

- Add an explicit local Relay diagnostic mode with forced, renewed reservations and an application-level direct-connection gate for circuit-only tests.
- Add Circuit Relay v2 service and libp2p AutoRelay candidate selection from authenticated peer state.
- Support relay multiaddresses in registry and recovery, and Control Protocol streams over limited relay connections.
- Show served reservations, used relay addresses, direct/relayed peer connections, and admission events in TUI and headless diagnostics.

#### v0.5.1 — AutoNAT & Reachability Detection

- Consume libp2p AutoNAT v1 global and AutoNAT v2 per-address reachability events.
- Track independent IPv4 and IPv6 observations with a bounded, expiring, thread-safe manager.
- Expose local reachability in snapshots, headless output, and the TUI Overview and Events views.
- Exchange validated reachability declarations over the existing Control Protocol and propagate changed state to direct neighbors.
- Keep remote reachability claims in peer and neighbor records as untrusted metadata.

## v0.4.0 — Dynamic Bootstrap & Recovery

- Restore usable saved peer addresses and reconnect through alternative peers with bounded retries.
