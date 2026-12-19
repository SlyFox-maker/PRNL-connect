# PRNL CONNECT

PRNL CONNECT is at the final Connectivity Core validation checkpoint. The application version string remains `0.5.15`; v0.5.17 clock-resilience, Interactive Invite v3, unified invitation UX, and the connectivity lifecycle remediations are engineering stages in the current source history, not a public release. The current freeze report records source review, automated validation, and user-reported physical WAN results as separate evidence classes. The Core is a research candidate, not a production-readiness claim.

The v0.5.17 work adds bounded clock diagnostics and peer-relative time observations, monotonic handling for validated local Invite/session deadlines, and stock libp2p Noise preference for TCP while retaining strict TLS and QUIC behavior. These features do not change the operating-system clock or relax signed expiry checks. TLS and QUIC certificate validity still depends on system time; the cause of the historical `bad_certificate` remains unknown. See the [time dependency audit](docs/time-dependency-audit-v0.5.17.md), [Invite/session time resilience](docs/invite-session-time-resilience-v0.5.17.5.md), and [Noise-first Genesis report](docs/noise-first-genesis-v0.5.17.6.1.md).

The accepted v0.5.17.7 local integration evidence covers bounded production Automation CLI/IPC Invite v3 workflows, Control, Ping, Chat, candidate-update consent, and session cancellation. The later user-reported physical field matrix includes WAN connectivity in both directions between Arch, PRNL Ubuntu, and Windows, a mobile network and another Totalplay home network, plus real-network P2P Chat. Exact binary revision, transports, NAT types, endpoints, RTTs, and route types were not recorded, so no broader guarantees are inferred. See the [Connectivity Core final validation and freeze report](docs/connectivity-core-final-validation-freeze.md).

NAT.7.2 is integrated in `main` at `5be879953761d82b9f2b33cec9c3c05401872068`; ordinary TUI/Automation CLI `invite` and `invite create` create compact signed Invite v7, and `connect <URL>` detects Invite, Accept, and bounded signed follow-ups. The parent Invite lasts 90 minutes; the active connectivity window is at most 120 seconds; each snapshot/candidate/ICE/WebRTC/prediction keeps its independent shorter freshness. Expired hints are not revived or a reason by themselves to recreate the Invite. Fast Path returns Accept over a fresh authenticated contact route; otherwise the existing Interactive Fallback uses signed revision/readiness lifecycle. Consent, full Peer ID review, libp2p authentication, and session proof remain required. Explicit v1–v6 formats remain for compatibility. Corrective source `884e24b` fixes the delayed post-proof revision worker regression; WAN results are from `1424b4d` and do not validate the correction or private-to-private traversal. See the [NAT.7.2 report](docs/reports/nat-7-2-unified-compact-invite.md), English [Invitation Guide](INVITE_GUIDE.md), and [Russian guide](INVITE_GUIDE.ru.md).

The previous v0.5.14.3 stage added bounded one-to-one P2P text messaging on the existing authenticated libp2p Host. Chat works over established direct or relayed connections, uses process-local memory, and does not provide durable history or offline delivery. See the [Connectivity Core architecture](docs/architecture/connectivity-core.md), [Known Issues](docs/known-issues.md), and [Chat Protocol 1.0](docs/chat-protocol.md).

The Chat Protocol is implemented in `internal/chat`; `internal/node` registers it on the existing host and exposes bounded methods to the TUI and local API. The existing profile-local IPC is used for Automation CLI. There is no message storage on disk, no offline queue, no groups, calls, file transfer, Xray, VPN, or multi-hop Data Plane. See the [stage report](docs/p2p-chat-v0.5.14.3.md) for completed checks and limits.

Any reachable Pornaul node can be an entry point for new participants by sharing one of its full listening multiaddresses. The Bootstrap startup choice is a convenient way to create a first entry point, not a privileged DHT role. All nodes support the Control Protocol and Routing Discovery, connect directly when discovered, and check links with libp2p Ping.

Cold Join uses the existing startup invitation and entry-point flow. A new profile can join through any supplied reachable participant, including an ordinary peer. It authenticates the expected Peer ID, synchronizes Control State, bootstraps its DHT routing from the connected peer, and continues normal Discovery and bounded Recovery. An invitation is only a dial hint; at least one usable initial path is required. See [Cold Join Research](docs/cold-join-research.md) and [Portable Network Configuration](docs/network-config.md).

Control Protocol `/pornaul/control/1.0.0` exchanges bounded JSON declarations and limited peer hints. It notifies direct neighbors of role changes and synchronizes missed state periodically. See [control protocol documentation](docs/control-protocol.md), [routing foundation](docs/next-hop-routing.md), and the [future resource reachability design](docs/resource-reachability.md). No proxy traffic or multi-hop forwarding is provided by this stage.

The accepted Connectivity Lab checkpoint includes Control publication correction `76fd5c1c72df41b8d5fff7510a50d40ab09c918d`: public WebRTC listeners remain transport candidates and are excluded from the separate STUN UDP advertisement. This repairs a real Arch↔Ubuntu case where malformed helper metadata caused revision 0 on the receiver. Validated Control exchange and Direct QUIC were confirmed through actual TUI WAN and the authorized operator rollout. The application version remains `0.5.15`; a Participant Details revision is a Control-state revision, while the embedded Git SHA identifies the binary. See the [NAT.8.5.3 report](docs/reports/nat-8-5-3-assisted-wan-cold-join.md) for exact-source evidence, operator builds and remaining limits.

v0.5.13.4 keeps the single Recovery worker and prioritizes explicit entry points, fresh authenticated state, recent successful endpoints, current hints, and then historical peers with fair retry rotation. Invite generation may query up to three connected Direct peers for a fresh view of the local endpoint. Such observations are process-local, short-lived hints, not reachability proof, and are not gossiped or persisted. v0.5.13.4.1 queries these internal candidates before using any cached external STUN observation. See [Autonomous Recovery v0.5.13.4](docs/autonomous-recovery-v0.5.13.4.md), [Peer-Assisted Endpoint Discovery](docs/peer-assisted-endpoint-discovery.md), and [Genesis Connectivity v0.5.13.4.1](docs/genesis-connectivity-v0.5.13.4.1.md).
The integrated NAT.5 WSS capability includes TLS-protected WebSocket listeners in the standard listener set. Their TLS certificate is generated in memory and cryptographically bound to the node's existing Peer ID using pinned libp2p identity-signing support; no domain, external CA, or manual certificate is needed. TLS verification and libp2p Peer ID authentication are both enforced. Optional WebPKI certificates remain supported. WSS does not make a peer reachable or discover a Relay by itself: an existing reachable PRNL endpoint is still required. This is not a public release, and the documented WAN Relay limitations remain. See [WSS Relay and autonomous identity](docs/circuit-relay.md) and the [NAT.5 report](docs/reports/nat-5-https-wss-relay.md).

The network core can enable or disable Bootstrap and Relay independently at runtime through

See [Portable Network Configuration](docs/network-config.md), [real network testing](docs/real-network-testing.md), [Dynamic Bootstrap and Recovery](docs/dynamic-bootstrap.md), [Network Reachability](docs/network-reachability.md), [Circuit Relay and Admission Control](docs/circuit-relay.md), and [Hole Punching](docs/hole-punching.md). Future work is outlined in the [Roadmap](ROADMAP.md), [detailed roadmap](docs/roadmap.md), and [Glossary](GLOSSARY.md).

Connection coordination runs automatically from Recovery after ordinary dialing fails, when fresh local QUIC candidates and a connected compatible peer are available. The manual `coordinate <number|peer-id>` command remains for diagnosis. Session offers are signed and expire quickly; a coordinator does not establish or guarantee reachability. Overview separates rejected requests from failed sessions and shows candidate filtering reasons. See [Automatic Connectivity](docs/automatic-connectivity.md) and [Connection Coordination](docs/connection-coordination.md).

## Requirements and system dependencies

- Git and Go 1.26.0 or newer to build from source
- Linux amd64; Windows 10/11 amd64 and arm64 portable test builds are provided separately
- A network interface; a reachable entry point is required for initial connection when no direct path exists
- A terminal for the Startup Wizard and dashboard; use `-headless` on servers

Windows Terminal is the recommended Windows environment for the full Unicode/Braille TUI. In the Windows portable kit, double-click `PRNL.exe` to open the interactive wizard in an existing Windows Terminal or the bundled portable version. Run `pornaul.exe` directly for Automation CLI, daemon, headless, redirected, and scripted use. The portable terminal uses its own adjacent settings directory and does not change the system default terminal or another Windows Terminal installation. Classic Windows Console Host remains usable through its ASCII fallback. See [Windows portable terminal notes](docs/windows-portable-terminal-v0.5.14.2.3.md).

## Automatic Port Mapping research policy

In research builds, Automatic Port Mapping is enabled on application startup without a per-launch prompt. The application can request finite PCP, UPnP, or NAT-PMP mappings only for active PRNL IPv4 TCP and UDP/QUIC listeners. PCP is attempted only after a valid PCP v2 ANNOUNCE response; the protocol order is PCP, NAT-PMP, then UPnP. Unsupported gateways and rejected mappings do not stop the node. PRNL does not change the system firewall, enable DMZ, or request permanent leases. Use `-port-mapping disabled` to suppress all mapping discovery and requests.

A router's accepted mapping is displayed as `mapped · unverified`; AutoNAT must independently confirm inbound reachability. Mapping support and WAN/NAT behavior have not been validated across real routers, double NAT, or CGNAT. This default is temporary for research builds; explicit per-profile settings and consent for public distribution remain future work. See [Automatic Port Mapping Research](docs/automatic-port-mapping-research.md).

### Local NAT behavior diagnostics

The profile is available from the profile-local Automation CLI and inside `diagnostics --json`:

```sh
./pornaul nat-profile --profile lab --json
./pornaul diagnostics --profile lab --json
```

Mapping observations are grouped by IP family, transport, active socket identity, and network generation. Current classification uses only globally routable endpoints observed within the last ten minutes; older or prior-generation samples remain marked as history. Mapping labels are low-confidence evidence, not a protocol-level NAT certification. Filtering and asymmetric accessibility remain `unknown` because passive observations cannot distinguish failed inbound checks or filtering behavior. No probe is sent by `nat-profile`; the command is read-only. The profiler never changes candidate expiry, and a candidate's signed original TTL remains authoritative. A later observed endpoint change may recommend refreshing a candidate before use. See the [stage report](docs/nat-behavior-profiling-v0.5.13.6.md) for evidence limits and validation status.

### NAT Inspector and connectivity recording

With a running Core, use `nat test` for a read-only quick snapshot. Invoke `nat test full` once to start a bounded explicit discovery request, then poll with `nat status`; invoking `nat test full` again after a run completes can start another run. Full mode may contact only the configured reviewed External STUN providers and obeys the profile's enabled/deny policy; it is cancellable with `nat cancel`. It does not scan peers or ports, and a listener, STUN mapping, or hairpin result does not prove external reachability.

Detailed events are opt-in and in-memory: `nat record start` and `nat record stop`. `nat export <new-path>` writes a bounded sanitized ZIP only after a privacy notice and will not overwrite an existing file. Review the exported archive before sharing it. Offline analysis is `pornaul nat analyze <bundle.zip>`; it makes no network requests. Identifiers are randomized per recording, while lower-level candidate-policy and causal predictor attribution can remain unknown when libp2p does not expose the needed event. See the [NAT.8.1 report](docs/reports/nat-8-1-nat-inspector.md) for schema, bounds, evidence scope and limitations.

### Connectivity Grand Challenge

NAT.8.2 measured the standard Invite v7 Core across a frozen 45-row L0–L9 laboratory matrix and authorized Arch↔Ubuntu NAT-to-public controls. The independent-IX L2 cohort passed authenticated Direct QUIC; peer-only L2 controls did not reach candidate generation. Results remain profile-specific: no aggregate traversal percentage or individual predictor causality is claimed, and WAN results are not private-to-private evidence. See the [NAT.8.2 report](docs/reports/nat-8-2-connectivity-grand-challenge.md), [frozen manifest](docs/reports/nat-8-2-grand-challenge-manifest.json), and [sanitized result ledger](docs/reports/nat-8-2-grand-challenge-results.jsonl). NAT.8.3 remains on its isolated feature branch. The responder's bounded v7 observation preparation is corrected and H07 passed authenticated Direct QUIC both ways. Matched H08 timed out both ways with N+1 selected on both peers; the responder predicted-dial stage skip reason remains unknown. Final source `5d0db43` also fixes coordinator freshness starvation before ICE fallback and passes targeted grant/Direct/proof/Ping, full Go, vet, Race, and Linux/Windows cross-build gates. Final Graphify checks are current. Exact-source Arch↔Ubuntu WAN controls produced an Arch→Ubuntu timeout with a one-sided partial Direct QUIC observation and an inconclusive reverse runner outcome; these are recorded without claiming private-to-private success. NAT.8.3 is ready for operator manual validation, not merge or Freeze R3. The standard 5 GiB disk guard is restored. See the [NAT.8.3 report](docs/reports/nat-8-3-final-connectivity-improvements.md) and [roadmap](docs/roadmap.md#nat83-required-scope-existing-stage-in-progress).

No extra system package is required to build or run the core. Linux clipboard integration is optional: install `wl-clipboard` for Wayland (`wl-copy`, `wl-paste`) or `xclip`/`xsel` for X11. Windows uses the native clipboard.

## Install from a clean clone

Linux amd64:

```sh
git clone https://github.com/SlyFox-maker/PRNL-connect.git
cd PRNL-connect
go build -o pornaul ./cmd/pornaul
./pornaul
```

On the first TTY launch, PRNL CONNECT opens a short profile chooser. Select an existing profile to start its Core immediately, or create one by entering only a profile name. A new profile starts as an ordinary Peer with a persistent identity, OS-assigned TCP, WSS, and UDP/QUIC listener ports, and the existing safe per-profile defaults; no Bootstrap address, invitation, network connection, or manual port is required to open the dashboard. Bootstrap is an optional entry-point role that can be enabled later in Settings. Any reachable participant can be shared as an entry point. A manually forwarded port is not required for ordinary peers when outbound, Relay, or DCUtR connectivity provides a path. At least one reachable entry point or Relay is still necessary when no direct path exists.

## Build and run on Windows

```powershell
git clone https://github.com/SlyFox-maker/PRNL-connect.git
cd PRNL-connect
go build -o pornaul.exe ./cmd/pornaul
./pornaul.exe
```

Previously recorded Windows artifacts remain versioned and unchanged. The v0.5.15 stage report records the newly built cross-platform candidates and exact hashes after validation. A successful Windows cross-build is not physical Windows runtime evidence. See [Windows portable testing](docs/windows-portable-testing.md). Do not distribute this research candidate as a production release.

## Startup wizard

With no arguments in an interactive terminal, PRNL CONNECT always shows the profile chooser. Selecting an existing profile starts that profile immediately. **Create new profile** asks only for a name, then starts a regular Peer using a persistent identity and OS-assigned TCP/UDP ports. No Bootstrap/Peer mode screen, endpoint prompt, port selection, or network settings are shown before the dashboard. A node with no known peers still opens and runs Discovery and Recovery normally. In headless or redirected operation, PRNL resumes the most recently used saved profile or consumes the documented `network.json` invitation; it never opens an interactive menu.

```sh
./pornaul
```

Profiles keep separate identity, settings, and Registry under the user config directory at `pornaul/profiles/<name>/`. Existing settings, identity paths, known peer addresses, and Recovery state are reused without a forced migration. If a profile is already running, the chooser omits it and lets you select another or create one. Press `M` from the dashboard to stop the current node cleanly and switch or create a profile; `Q` exits.

The profile chooser adapts its page size to the terminal height. Use `↑`/`↓` to move, `PgUp`/`PgDn` to change pages, and `Home`/`End` to jump to the first or last profile. **Del immediately deletes the selected profile without a confirmation prompt**, including its identity, settings, and local Registry/state. A profile with an active identity lock cannot be deleted. For safety, deletion is refused if the identity path resolves outside that profile's folder or through a symbolic link. This is destructive and cannot be undone.

The Settings tab is the place to manage configuration after startup. Bootstrap role, Relay policy, Distributed STUN, External STUN, Russian-provider allow/deny policy, Port Mapping, and LAN Discovery are available there. Live controls apply immediately and save to the selected profile. Port Mapping and LAN Discovery changes show a confirmation; accepting closes the Core, releases its IPC endpoint and identity lock, then restarts the same profile with the saved value. Cancelling restores the running configuration. External STUN stays disabled for new profiles, and Russian providers remain denied unless separately allowed. Existing invitations can be imported after startup with `network import [path]`, or connected through the existing invite commands; they are no longer a Startup Wizard step.

After enabling the Bootstrap role in Settings, use Up/Down on Overview to select a listening address, then press `Y` to copy that exact full multiaddress, including the Peer ID, to the system clipboard. The list labels addresses as Loopback, LAN, Virtual Interface, or Public when the local interface can be identified; otherwise it shows Unknown. No address is chosen automatically for copying. The selected full address is shown below the list. A success message appears only after the clipboard is read back and matches the selected address. On Linux, PRNL CONNECT uses `wl-copy` and `wl-paste` under Wayland, or `xclip` or `xsel` under X11 when installed. On Windows it uses the native Unicode clipboard. If none is available, the interface reports a copy or paste error instead of claiming success.

Confirmed settings are saved per profile in `pornaul/profiles/<name>/last-run.json`. Choose a profile from the list to reuse it; its identity and state are preserved. A profile cannot run in two processes simultaneously. `M` cleanly stops the node and reopens the profile chooser; `Q` exits.

The Settings tab exposes implemented runtime roles and connectivity policies. Port Mapping and LAN Discovery require a Core restart, which can be confirmed directly in Settings; PRNL closes the existing Core and reopens the same profile. Relay resource limits, custom External STUN endpoints, and diagnostic switches remain profile/CLI configuration options; diagnostic-only controls are intentionally not part of the ordinary profile chooser.

### Portable network invitation

A `network.json` invitation carries only compatible network identifiers and full entry-point multiaddresses. The separate `prnlconnect://` format has two versions: v1 carries bounded multiaddress hints, while Advanced Invite v2 adds an expiring envelope signed by the issuer's existing libp2p identity. V2 claims are still unverified dial hints and never carry private keys, credentials, profile data or local paths. See [Connect URI](docs/connect-uri.md) and [Advanced Invite v2](docs/advanced-invite-v2.md). Network configuration details are in [network-config.md](docs/network-config.md).

### Interactive Invite without a connected coordinator

Two participants can use either the legacy v1 exchange or the signed v2 session. The v2 session lasts up to 90 minutes and gives 20 minutes for each manual action; candidates retain their original TTL and the connectivity window remains 60 seconds. If the candidate set goes stale, a newly signed update is bound to the Invite/Accept transcript and has its own sequence and expiry. Where no authenticated shared signaling path exists, that update needs one additional out-of-band transfer. The TUI exposes `invite interactive-v2` → `accept` → `session connect`; existing v1 commands remain available. After signed validation, active local session and candidate deadlines use monotonic time, while imported absolute issue/expiry checks remain strict. No timestamp is extended. See [Interactive Invite v1/v2 and the Automation CLI](docs/connection-ux-v0.5.13.4.4.md), the [time resilience report](docs/invite-session-time-resilience-v0.5.17.5.md), and the [v1 protocol report](docs/interactive-invite-v0.5.13.3.md).

### Profile-local Automation CLI

Every running named profile exposes a local-only control endpoint: a private Unix Domain Socket on Linux or an owner-restricted Windows Named Pipe. Requests use a versioned, size-limited JSON protocol with deadlines, a concurrency limit, and a rolling per-profile rate limit. Shutdown cancels in-flight local requests and waits for their handlers. The API does not open a public port. Commands connect to the existing profile process; `daemon start` starts one foreground process from a saved profile and holds the existing identity lock.

```sh
./pornaul daemon start --profile lab
./pornaul status --profile lab
./pornaul status --profile lab --json
./pornaul status summary --profile lab
./pornaul peers --profile lab --json
./pornaul connections --profile lab --json
./pornaul ping <PEER_ID> --profile lab
./pornaul invite --profile lab --output invite.txt
./pornaul invite accept --profile peer-b --input invite.txt --output accept.txt
./pornaul invite connect --profile lab --input accept.txt --output candidate-update.txt
./pornaul invite update --profile peer-b --input candidate-update.txt
# Alternative: refresh candidates for an existing v2 session.
./pornaul session refresh <V2_SESSION_ID> --profile lab --output fresh-update.txt
./pornaul wait peer-connected <PEER_ID> --profile lab --timeout 2m
./pornaul diagnostics --profile lab --json
./pornaul events --profile lab --json
./pornaul daemon stop --profile lab
```

`status summary` returns a bounded identity/address-free overview. If the full `status` snapshot exceeds the local IPC response limit, the CLI automatically falls back to this summary. `connections` also marks whether a live connection has a validated remote Control state cached locally.

### P2P Chat

The v0.5.14.3 research chat sends one-to-one UTF-8 text over the existing authenticated libp2p connection. It works over Direct TCP/QUIC and Circuit Relay v2. Message history is bounded, remains in memory for the current Core process, and is never included in routine diagnostics. `Delivered` means the remote Chat Protocol stored the message and acknowledged it; it does not mean a person read it. A message sent while the participant is unavailable fails and can be retried after the existing Recovery reconnects.

In the Chat tab, use Up/Down to select a participant and press Enter to open the conversation; press Enter again to compose, then Enter to send. Escape cancels composition or closes the conversation. Unicode input and paste are supported. `Delivered` indicates an application ACK; `Failed` shows the sending error. Chat owns printable input while composing so network hotkeys do not intercept message text.

```sh
./pornaul chat send <PEER_ID> --profile lab --message "Hola — Привет"
printf 'message from stdin' | ./pornaul chat send <PEER_ID> --profile lab --input -
./pornaul chat list --profile lab
./pornaul chat history <PEER_ID> --profile lab
```

`chat history` returns content only because the caller explicitly requested it. JSON `chat send` responses contain delivery metadata but not the message body. The TUI has a separate **Chat** tab; press Enter to open a conversation, Enter again to compose, Enter to send, and Esc to leave composition. Message input keeps printable keys out of global navigation, and displayed terminal control characters are sanitized. This stage is an application-data proof, not an offline-capable messenger.

`invite` and `invite create` select compact signed Invite v7, now integrated in `main` at `5be8799`. Use explicit `invite v1`–`v6` and `invite create v1|v2|v3` for compatibility/protocol-specific formats; the TUI's short `invite v3` remains its one-way Advanced Invite v2 workflow. `connect <URL>` accepts the signed Invite, Accept, candidate revision, readiness, or acknowledgement formats with explicit identity confirmation where required. `--input -` reads a complete value from stdin. `--output -` writes the complete value to stdout; file export creates a new file and refuses to overwrite an existing one. `invite accept` and `invite connect` retain their explicit legacy command behavior. JSON responses include full errors and a request ID; exit codes are 0 success, 2 usage, 3 daemon unavailable, 4 operation failure, and 5 timeout. `daemon start` is foreground so service managers or a terminal can own its process lifetime.

For the latest invitation, press `Y` to open **Copy / Export / View** actions. `C` retries native clipboard copy and reports success only after exact readback; `O` sends a bounded OSC 52 request but clearly reports that the terminal cannot confirm it; `F` prompts for a new, non-overwriting file path; `V` displays the complete URI only on request. Native copy failure opens the same fallback menu. Wayland uses `wl-copy`/`wl-paste`; X11 uses `xclip` or `xsel`; Windows uses the native Unicode clipboard. In an SSH session, OSC 52 may work if the client and any multiplexer forward it, but file export or Automation CLI remains the dependable fallback. Use `invite import <path>` to load a full token into the existing TUI review flow. Ctrl+Shift+V/Ctrl+V requests system clipboard paste in active text fields; normal terminal bracketed paste is also accepted.

Automation CLI supports file and stdin import plus file and raw stdout export. For example, `invite --output invite.txt` creates the current v7 format without overwriting a file; use `invite create v1|v2|v3` or explicit `invite v4|v5|v6` for legacy/protocol-specific formats. `connect --input invite.txt --confirm-peer <FULL_PEER_ID> --output next.txt` reads and writes a complete signed value after identity review. Exchange each returned value with the other participant and continue using the same `connect <URL>` command; no separate coordination command is introduced. `--input -` / `--output -` connect the CLI to scripts or pipes without adding JSON/status text to the raw token stream. See [Universal Clipboard & Invite UX](docs/universal-clipboard-v0.5.14.1.md) for clipboard examples and SSH terminal limits.

For headless automatic startup, `network.json` can be placed in one of these locations (checked in order): the selected profile directory, the `default` profile directory, the application config directory, beside the executable, or the current working directory. On Linux the shared config location is `~/.config/pornaul/network.json`; on Windows it is `%APPDATA%\pornaul\network.json`. A valid invitation with no saved profile creates the persistent `default` Peer profile with OS-assigned listening ports. In interactive mode, create/select a profile first, then import the file from the running TUI. One-off command-line launches without `-profile` do not replace the selected profile. Legacy unnamed settings are left on disk and are not automatically started.

From the running TUI, press `:` and use `network export [path]` to create an invitation or `network import [path]` to add its entry points to the current profile and Recovery Manager. Import without a path reads the selected profile's `network.json`. Export without a path creates `network.json` in the current directory and refuses to overwrite an existing file. Export omits local diagnostic, loopback, wildcard, and link-local addresses. Every included address remains a dial hint; it is not a guarantee that the endpoint is reachable.

### Connect a new participant

On an existing participant, press `:` and run `network export network.json`. Transfer that file to the new device. For an interactive launch, run `./pornaul`, create or select a profile, then import the file from the dashboard with `network import network.json`. For a headless launch, place the file in a documented discovery location and run `./pornaul`; PRNL creates the persistent `default` Peer profile if needed, selects free listening ports, and starts Recovery and Discovery. The invitation contains entry points, not credentials or a guarantee of reachability. Keep at least one entry point or Relay reachable for initial connection when no direct route exists.

### Headless Linux VPS

To create a first entry point on a VPS, start a named headless profile:

```sh
./pornaul -headless -bootstrap -profile bootstrap -listen /ip4/0.0.0.0/tcp/4001
```

Copy the full multiaddress printed at startup and share it only with intended participants. For a peer, place an invitation as `network.json` and run `./pornaul` in a non-interactive service context, or explicitly launch a named headless profile:

```sh
./pornaul -headless -profile peer -network-config ./network.json -listen /ip4/0.0.0.0/tcp/0
```

The OS chooses the peer's listening port. A normal participant requires no manually forwarded inbound port when a suitable outbound, Relay, or DCUtR path exists. The `Auto` Relay policy is the default; it may provide Relay Service only after the local reachability, peer-demand, and resource checks pass. Startup recovery reuses the named profile's Peer ID, settings, and saved peer hints after restart. An unavailable bootstrap does not stop recovery through another known peer. These mechanisms cannot provide initial connectivity when every known entry point and Relay is unavailable.

Research builds currently enable finite automatic router port mapping by default. PCP capability results are included in `diagnostics --json` under `snapshot.PortMapping.protocol_capabilities`. To prevent all PCP/UPnP/NAT-PMP discovery and mapping requests for a run, explicitly pass `-port-mapping disabled`; this does not change firewall or router configuration and is useful for controlled diagnostics.

## Dashboard navigation

- `←` / `→` — switch Overview, Peers, Chat, Routes, DHT, Events, Topology, Settings, and Connectivity Lab tabs
- `↑` / `↓` — move through the current list; Page Up/Down moves by a page
- `Tab` / `Shift+Tab` — switch focus between the tab strip and page content
- `Enter` — open peer or route details; toggle the selected implemented role in Settings
- `P` — ping the selected participant with libp2p Ping
- `A` — ping all connected participants

In **Connectivity Lab**, press `S` for the bounded Full Connectivity Test, `C` to cancel, Enter or `D` for stage evidence, `P` to select an existing authenticated peer, `I` to import an Invite through the standard consent-reviewed `connect <URL>` flow, `Y` to copy the sanitized report, or `X` to export a private, non-overwriting ZIP. The report keeps local tests separate from WAN evidence and marks mechanisms `NOT RUN` or `UNKNOWN` when a participant, signed candidate, or controlled topology is missing. See [Connectivity Lab](docs/connectivity-lab.md) for its stages and evidence limits.
- `C` — connect to the selected participant; on `YOU` open the invitation input
- `Y` — copy the selected Overview address or a Topology Connect Link
- `Esc` — return from details/help or leave tab focus
- `?` — show keyboard help
- `:` — open the manual command prompt
- `M` — stop the node and return to the profile chooser
- `Q` — stop the node and quit

Overview shows known and directly connected peers, route candidate count, local roles, Control Protocol readiness and revision, recovery status, and AutoNAT global/IPv4/IPv6 reachability with the last observed update. Each listening address shows its own check status; `unknown` does not imply that the address is unusable on a local network. Recovery shows the number of usable candidates, the last connection error, and the next retry time. The Peers table distinguishes connected, indirect, previously known, and historical peers. Enter shows full Peer ID, version, roles, capabilities, protocols, transports, addresses, source, revision, and last update. Known addresses are not presented as active connections.

The Network Inspector also shows Distributed STUN policy, whether the service is active or waiting for evidence, the shared QUIC UDP socket, known providers, unverified observations, and bounded request/probe counters. New interactive profiles use OS-assigned TCP and UDP ports. The `-bootstrap` CLI default remains port 4001; enabling the Bootstrap role in Settings keeps the profile's existing listeners. Repeated `-listen` flags accumulate, and each flag may also contain comma-separated addresses. The Overview distinguishes configured addresses from active listeners and reports partial TCP/QUIC startup. Set `-stun-mode auto` (default), `-stun-mode enabled`, or `-stun-mode disabled`; Settings cycles these modes at runtime. Auto can serve once a local UDP/QUIC endpoint is confirmed publicly reachable; it does not require a pre-existing STUN provider. Enabled is explicitly unverified until externally observed. A STUN response only reports the address seen by one provider; it is not proof of reachability and does not punch through NAT. Private, loopback, and link-local endpoints are not announced. See the [Distributed STUN guide](docs/distributed-stun.md).

External STUN is a separate opt-in last resort (`-external-stun-mode auto|manual`); it defaults to disabled. Auto tries the reviewed Cloudflare, Google, STUNProtocol, and XCALLY endpoints sequentially under one shared cap of eight Binding probes. Working endpoints with product-specific or unconfirmed third-party terms are in the optional/manual catalog and are contacted only after an explicit `stun external` request. Russian SIPNET is last, off by default, and requires the separate `-external-stun-allow-russian` permission; `-external-stun-deny-russian` is a hard deny. Provider answers are temporary unverified observations, never reachability proof. After an authenticated P2P connection, outstanding external requests are cancelled. The full endpoint catalog, prior response measurements, sources, and policy are in the [provider evidence report](docs/external-stun-providers-v0.5.13.4.2.md).

For a one-shot local STUN Binding check between already connected QUIC peers, start both with `-stun-diagnostic` and enable answering on the target with `-stun-mode enabled`. In the initiating TUI, press `:` and run `stun <peer-number|peer-id>`. The diagnostic uses only the selected connected peer's authenticated ControlState UDP/QUIC addresses and marks the result unverified. This opt-in test does not change AutoNAT or public-address policy.

Overview shows Relay Service status and policy mode, current/max reservations and circuits served to other peers, refusal counts, Resource Manager usage, and relay addresses currently advertised by libp2p. A separate `Inbound via Relay` row reports the local client reservation state: `Ready` means libp2p currently advertises at least one confirmed reservation address that passes the signed-Invite endpoint policy; it is a usable candidate for an Invite attempt, not proof that another peer can reach it. `Unavailable` means no such active route is currently confirmed; `Unknown` means AutoRelay state has not yet been observed; `Not required` means public reachability is currently confirmed. The service reservation counter is not the number of reservations this node holds on other Relays. Peers marks active connections as Direct or Relayed; Routes marks a one-circuit connection as `relayed`, without implying multi-hop forwarding. Relay policy is Auto by default; use `-relay-mode enabled` (or legacy `-relay`) to force service on, or `-relay-mode disabled` to forbid it. Settings cycles Auto, Enabled, and Disabled independently of Bootstrap. Auto requires confirmed public reachability, local headroom, and a conservative indication of network need; on loopback it normally stays inactive. Configure `-relay-max-reservations` (default 128), `-relay-max-circuits` (16 global), `-relay-circuits-per-peer` (4), `-relay-reservation-ttl` (`1h`), `-relay-circuit-duration` (`2m`), and `-relay-circuit-bytes` (131072 per direction). These limits require a restart to change. See the [Relay guide](docs/circuit-relay.md).

Live Relay policy changes in Settings apply to the current process and are saved with the profile for the next run.

Hole Punching is enabled by default and can be disabled with `-no-hole-punch`. Overview shows tracer-confirmed DCUtR attempts, successes, and failures. Peers distinguishes Direct, Relayed, and mixed connections and shows the last DCUtR result in details. A Direct connection alone is not reported as successful hole punching. For the three-terminal loopback upgrade test, use `-hole-punch-local-test` with explicit relay diagnostic flags; see the [exact commands and limitations](docs/hole-punching.md#explicit-local-dcutr-test).

For a local circuit-only test, start both peers with `-relay-diagnostic -relay-force '<relay direct multiaddress>' -relay-only '<relay Peer ID>'`. This allows direct connections to the Relay but blocks direct connections between test participants. These flags are disabled by default and are not saved in profiles. The [step-by-step diagnostic guide](docs/circuit-relay.md#local-circuit-only-diagnostic) explains the three-terminal test and why local reachability may remain `Unknown`.

Recovery now tries known circuit paths automatically when Direct fails or a limited circuit expires. The source peer does not need its own reservation; the destination must have one. Public relay paths in ControlState and bounded peer hints are dial candidates, while local forced diagnostic paths remain local and are never advertised as public. Manual `connect` remains available when no peer identity or usable path is known.

Routes lists destination, next hop, local transport, plane, hops, cost, and status. Multiple alternatives can appear for one destination. Enter opens the path vector, expiry, source, and full IDs. `direct` means a verified direct Control Plane connection; `relayed` means a verified connection carried by one Circuit Relay; `candidate` is unverified reachability information; `unavailable` has no usable next-hop connection; `stale` has expired. No route candidate provides general multi-hop forwarding or a user Data Plane. Peers, Routes, Events, and detail views scroll with the selection and resize with the terminal.

In Settings, use Up/Down to select **Bootstrap** and Enter to enable or disable that role while the node runs. The base Peer role cannot be disabled. Role changes are asynchronous, preserve Peer ID and existing connections, and do not force a DHT mode change. Technical identity and network fields remain read-only; Port Mapping and LAN Discovery can be changed from Settings with a confirmed Core restart. Events include indirect discoveries, state changes, route additions, and withdrawals; history is bounded.

Topology uses a shared Braille canvas with rounded nodes and a local-only graph. It shows stable peer numbers and available endpoint IPs without repeated `IP` or `DIRECT` labels. The local `YOU` node may show a known local listening IP; an unknown IP is omitted and a local address is not labeled external. Green solid paths identify authenticated Direct connections; blue dotted paths identify actual Relay circuits. Selected peer details include connection type and transport. Routes avoid labels and unrelated nodes; if a path cannot fit during resize, the view switches to a compact active-path layout. Animation is active by default; moving dots are decorative indicators, as explained in Help. History starts OFF, and `H` toggles inactive Registry entries without changing the Registry or stable peer numbers. Active peers keep priority when paging. Disconnected nodes fade briefly, then remain hidden unless History is on. `Y` copies a bounded `prnlconnect://` invitation; if no confirmed local endpoint exists, `Y` opens `invite <public-ip> <tcp-port|-> <quic-port|->`. Those manually supplied endpoints are Unverified hints and are not added to Reachability. `C` on `YOU` still opens the manual connect field. Link invitations contain endpoint hints, not credentials or reachability proof. Use `↑`/`↓` to select nodes, `Enter`/`Esc` to open/close details, `+`/`-` to zoom, `0` to fit, `Space` to pause, `V` to toggle animation, and `H` to show/hide history. If Unicode glyphs are unavailable, set `PRNL_TUI_ASCII=1`; smaller terminals switch to a compact path view. See [Animated Network Topology](docs/animated-network-topology.md) and [Connect Link format](docs/connect-uri.md).

Manual commands remain available after pressing `:` and Enter: `help`, `status`, `peers`, `connections`, `peer <number|peer-id>`, `ping <number|peer-id>`, `ping all`, `connect <multiaddress-or-prnlconnect-link>`, `invite [v1|v2]`, `invite <public-ip> <tcp-port|-> <quic-port|->`, `coordinate <number|peer-id>`, `network import [path]`, `network export [path]`, `dht`, `clear`, and `exit`. `invite` or `invite v1` copies the standard Connect Link; `invite v2` copies a signed Advanced Invite after showing its candidate summary. `connect <v2-link>` requires confirmation before importing and dialing. V2 inserts only fresh hints into the existing Recovery path; it does not guarantee a direct path. The `connect` command saves a new entry point for recovery even if its first dial fails. `coordinate` exchanges signed candidates through up to three currently connected peers advertising the coordination capability, then attempts direct QUIC; it does not alter Recovery policy. Press Esc to leave command mode without submitting.

The dashboard adapts to terminal size and keeps the PRNL CONNECT color palette. Use Ctrl+C to stop the process if needed.

## Three-node manual discovery test

Build the binary, then start the profile chooser in one terminal:

```sh
./pornaul
```

In the running dashboard, open Settings, select Bootstrap, and press Enter to enable the entry-point role. The profile keeps its automatically assigned ports. On Overview, use Up/Down and `Y` to copy a full listening multiaddress. In two other terminals run:

```sh
./pornaul
```

Create separate profiles (`peer-a` and `peer-b`) by entering only their names. In each running dashboard, press `:` and run `connect <entry-multiaddress>` with the copied address. No mode or address is required during startup. Ports are assigned automatically. Allow up to 30 seconds for discovery. On each peer, check Overview for the other two known participants, active Control Protocol, and route candidate count. On Peers, inspect each entry's knowledge state and open details with Enter; select the other participant and press `P`, or press `A` to ping every connected participant. Routes should show direct entries for connected neighbors and may show unavailable or stale entries after a neighbor stops. Open a route to inspect full IDs and expiry; these entries do not forward traffic. Check Events for discovery, control-state, and route events. In Settings on one peer, select Bootstrap and press Enter; confirm the role and revision update on the other peer while Peer IDs and direct connections remain stable. Stop the original bootstrap node with `Q` and verify the participant connection remains available. Restart the same profile while another participant is offline to inspect historical peer knowledge.

To test recovery, stop the original bootstrap, keep `peer-b` running, then stop and restart `peer-a` with its saved profile. Verify that `peer-a` reconnects through `peer-b` without the original bootstrap. Overview shows recovery candidates and any retry error. If every saved address is unavailable, press `:`, enter `connect <current-full-multiaddress-with-peer-id>` from an available peer, and check that discovery resumes. Peer ports are assigned automatically and may change on restart; at least one saved address must remain reachable for automatic recovery. The command supplies a new address when none remains reachable, without resetting identity or replacing the profile.

### Local connection coordination test

For a reproducible three-process headless test using temporary identities and no manual command, build once and run:

```sh
go build -o pornaul ./cmd/pornaul
scripts/test-automatic-connectivity.sh ./pornaul
```

The script starts C, B, and A, blocks ordinary A–B dialing, waits for automatic Recovery coordination, checks Ping, and removes only its own temporary test files. Manual v0.5.9 testing confirmed this flow completes without entering the `coordinate` command. It is a loopback test, not a WAN/NAT test.

Start the coordinator C in one terminal; local loopback tests require `-relay-diagnostic` on all three processes so each endpoint accepts only the loopback candidate class:

```sh
./pornaul -profile coord-c -bootstrap -relay-diagnostic -listen /ip4/127.0.0.1/tcp/0 -listen /ip4/127.0.0.1/udp/0/quic-v1
```

Start A and B in separate terminals with distinct profiles and reciprocal diagnostic blocks. Substitute the printed C address and each participant's full Peer ID:

```sh
./pornaul -profile coord-a -bootstrap-peer '<C-multiaddress>' -listen /ip4/127.0.0.1/tcp/0 -listen /ip4/127.0.0.1/udp/0/quic-v1 -relay-diagnostic -relay-block-direct '<B-peer-id>'
./pornaul -profile coord-b -bootstrap-peer '<C-multiaddress>' -listen /ip4/127.0.0.1/tcp/0 -listen /ip4/127.0.0.1/udp/0/quic-v1 -relay-diagnostic -relay-block-direct '<A-peer-id>'
```

For the automatic v0.5.9 scenario, do **not** run `coordinate`. Wait for A and B to learn one another through DHT or an authenticated hint. Their ordinary A–B direct dials are blocked by the reciprocal diagnostic gates; Recovery should report the direct failure and then automatically coordinate through C. Verify A–B becomes Direct over QUIC, check Peer details for `Last success coordinated-quic`, and run `ping <B-number|B-peer-id>`. After connection, stop C and confirm A–B remains connected. The diagnostic direct block is lifted only for the selected peer and a loopback address during the signed, bounded coordination dial. Do not use `-relay-only`, which intentionally forbids direct dials. Restart without diagnostic flags for ordinary operation. This loopback check validates protocol flow only and does not prove NAT or CGNAT traversal. For message fields, limits, and security behavior, see the [coordination protocol guide](docs/connection-coordination.md).

The manual `coordinate <number|peer-id>` command remains available to diagnose a specific attempt; regular operation no longer requires it. `stun <number|peer-id>` remains diagnostic-only under `-stun-diagnostic`.

Windows PowerShell uses the same flow with `.\pornaul.exe`, one process per window. The profile chooser is independent in each window.

## CLI flags and headless mode

Supplying existing CLI flags bypasses the wizard. The existing `-listen`, `-identity`, `-bootstrap`, and `-bootstrap-peer` options remain available. A peer defaults to ephemeral TCP/UDP ports (`/tcp/0`, `/udp/0`); `-bootstrap` defaults to port 4001. `-listen` may be repeated to add addresses. `-network-config <path>` imports a portable invitation. `-lan-discovery` opts into private-subnet mDNS discovery and is disabled by default. `-headless` disables the wizard and dashboard; non-terminal input/output also selects headless operation automatically. With no saved settings or invitation, a no-argument headless start exits with setup instructions instead of waiting on an interactive prompt.

```sh
./pornaul -headless -bootstrap -profile bootstrap -listen /ip4/0.0.0.0/tcp/4101
./pornaul -headless -profile peer -listen /ip4/0.0.0.0/tcp/0 -bootstrap-peer "/ip4/203.0.113.10/tcp/4101/p2p/BOOTSTRAP_PEER_ID"
```

Windows PowerShell:

```powershell
.\pornaul.exe -headless -bootstrap -profile bootstrap -listen /ip4/0.0.0.0/tcp/4101
.\pornaul.exe -headless -profile peer -listen /ip4/0.0.0.0/tcp/0 -bootstrap-peer "/ip4/203.0.113.10/tcp/4101/p2p/BOOTSTRAP_PEER_ID"
```

The DHT protocol prefix is `/pornaul`; the Routing Discovery namespace is `pornaul-v0.2`. Every node uses libp2p `ModeAutoServer`: it serves DHT requests when reachability is unknown or public, and switches to client behavior when libp2p reports private reachability. A Bootstrap role change does not switch modes or restart discovery. DHT routing-table contents are not persisted. The local Peer Registry is saved per identity; restored addresses enter the libp2p Peerstore as hints, but no connection or route is restored as verified. Any reachable participant can be an entry point. See [Portable Network Configuration](docs/network-config.md) for `network.json` locations, validation, and profile behavior.

## Tests and cross-compilation

```sh
df -h .
GOMAXPROCS=2 go test -p 1 ./...
GOOS=linux GOARCH=amd64 GOMAXPROCS=2 go build -p 1 -buildvcs=false -o /tmp/pornaul-linux-amd64 ./cmd/pornaul
GOOS=windows GOARCH=amd64 GOMAXPROCS=2 go build -p 1 -buildvcs=false -o /tmp/pornaul-windows-amd64.exe ./cmd/pornaul
rm /tmp/pornaul-linux-amd64 /tmp/pornaul-windows-amd64.exe
```

Use the existing `GOCACHE` and `GOMODCACHE`. Run the Race Detector only when investigating a concurrency risk and after checking disk and memory headroom.

## Local architecture navigation

Graphify is an optional local development tool, not an application dependency. The project-local Codex skill is in `.agents/skills/graphify/`. Install the compatible isolated tool with `uv tool install graphifyy==0.9.53`, then build and verify the scoped local graph:

```sh
python -B scripts/graphify_project.py --check
python -B scripts/graphify_project.py build
python -B scripts/graphify_project.py --freshness
GRAPHIFY_QUERY_LOG_DISABLE=1 graphify query "<architecture question>" --graph graphify-out/graph.json
```

The builder indexes only its reviewed source/document allowlist. It uses local AST and Markdown structure extraction; it does not run semantic/LLM extraction or publish repository contents. Generated graph, interactive `graph.html`, and cache files remain ignored. Graphify's HTML embeds the graph locally but loads its visualization library from a pinned CDN URL with SRI; graph data is not sent to that service, but the page is not fully offline if the library is uncached. See [Graphify integration](docs/graphify-integration.md) and [AGENTS.md](AGENTS.md) for the exclusion policy and update workflow.

## Third-party software

See [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) for dependency versions, project repositories, licenses, and copied upstream license/notice files.
