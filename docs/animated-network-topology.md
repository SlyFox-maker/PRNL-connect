# Animated Network Topology — v0.5.11.10.2

## Scope

The Topology tab is a local terminal view of the state available to one PRNL node. It does not collect the network's global graph, add a protocol, change peer selection, or forward user traffic. Discovery, Recovery, Relay, DCUtR, and Control Protocol continue to operate in the network core.

## Data sources and trust boundaries

The view reads the existing thread-safe `node.Snapshot`:

- `KnownPeers` supplies the local node's peer list and actual connection counters.
- `PeerSummary.ActiveConnections` contains facts sampled from currently authenticated libp2p connections: Direct or Relayed, transport, direction, open time, and local/remote multiaddresses. These details are local snapshot data; they are not included in Control Protocol messages or gossiped.
- `PeerRecord` supplies roles, capabilities, address provenance, revision, last successful connection, address observation time, and a peer-reported reachability claim. A reported claim is labeled unverified.
- Per-peer `Recovery` supplies an active strategy or the next retry time. A backoff is a wait state, not a current attempt.
- `Routes` may supply an explicitly dotted candidate edge between a known Next Hop and destination. Such an edge is not a live connection or a promise of transit.

Only a connection present in the local `KnownPeers` snapshot creates a solid local edge. The graph never infers a B–C edge because A knows both B and C. Remote-reported topology is unavailable and is not requested. DHT entries, Peerstore addresses, Registry records, and stale history alone do not create active edges. Losing a local connection marks that peer as known or historical; it does not claim the peer is globally offline.

## Layout

The local peer is centered and highlighted as `YOU`. By default, only peers with an authenticated active Direct or Relay connection are included; inactive Registry entries remain in the Registry and their stable session numbers are retained. `H` enables History, which includes known and historical peers as well as a peer with an actually running Recovery attempt. Retry backoff by itself is not a running attempt. The heading reports inactive peers hidden while History is off. Active peers are ordered before History entries before page selection, so inactive entries cannot displace them from a visible page. A newly connected peer appears on refresh; a disconnected peer and its former edge fade for 900 ms, then disappear unless History is enabled. Selecting another peer pages through longer lists. This keeps a two-to-five node view compact and leaves enough room for three-line endpoint labels. Session peer numbers keep their existing stable assignments when peers appear, disappear, or are paged. Layout is deterministic and uses no force simulation or random movement. Resize recalculates bounded coordinates for the current terminal dimensions, and a short position transition smooths re-layout.

The Braille graph shows `YOU` for the local node and keeps the existing per-session peer number. Remote IDs use their final seven characters; if two shown IDs share that suffix, the displayed suffix grows until unique. Below each node, Snapshot facts show the active connection IP and port, transport, and measured RTT when space and measurements permit. IPv6 uses compressed notation and a bracketed port. A relayed endpoint is labeled as the Relay server address while the node label remains the destination peer. A disconnected node shows only the last successfully authenticated IP, marked `Historical`; other unverified hints do not become its primary label and missing endpoint data is `Unknown`. `YOU` shows an external IP only for a locally confirmed public address in Snapshot. The details pane retains the full Peer ID and all known multiaddresses, plus roles/capabilities, active connection direction/transport/age, last successful connection, RTT age, reachability provenance, Recovery/backoff state, address source/age, and address status.

## Colors and animation

| Appearance | Meaning |
| --- | --- |
| Green solid line | Authenticated local Direct connection |
| Blue solid line | Authenticated local Circuit Relay connection |
| Teal solid line | Direct and Relay connections both exist |
| Yellow dashed line | A Recovery strategy is currently attempting a connection |
| Gray dotted line | A stale or unverified route candidate only |
| Gray node | Known, disconnected, or historical peer |
| Cyan `YOU` node | Local participant |

Moving dots on Direct and Relay edges are decorative activity indicators. PRNL has no packet-level activity metric to drive them, so they do not represent real packet flow. On observed connection-state changes, the node color transitions over a short interval. A Relay-to-Direct color change follows the actual `Snapshot` connection type; it is not triggered by a candidate or a DCUtR attempt alone.

Bubble Tea schedules one cancellable-by-state, one-shot tick chain at about 11.8 frames per second. It runs only while Topology is visible, animation is enabled, and there is an active edge or recent transition. Switching tabs, pausing, disabling animation, or quitting stops scheduling more ticks. The existing one-second Snapshot refresh and network event consumer continue independently. Drawing examines at most five visible nodes and the bounded route list; it does not query the network or deep-copy the registry per frame. Marker position uses elapsed time, not frame count or line-length-scaled speed. Space freezes the visual clock even if a Snapshot or event redraws the view, then shifts the animation, fade, and layout transition clocks on resume.

### v0.5.11.10.2 rendering and manual Connect Link

The missing visible motion was a rendering issue, not a missing animation tick: the earlier Braille indicator added the same dot bit in the same color as the static line, so there was no visible distinction. In addition, edges were painted before nodes and labels, which could overwrite indicator cells. The current renderer emits a bright cell marker on the edge's time-based phase after static drawing, and blocks marker placement inside node and label regions. The 85 ms tick remains a single one-shot chain; it does not perform network work or recompute layout for each frame.

If no confirmed local endpoint is available, press `Y` on `YOU` to enter `invite <public-ip> <tcp-port|-> <quic-port|->`. Use `-` for an unavailable transport. For example, `invite 8.8.8.8 4001 4002` shows the IPv4 syntax and `invite 2001:4860:4860::8888 - 4402` shows a QUIC-only IPv6 link; replace the example address with the public address of the local host and ports that actually reach active listeners. The command rejects private, loopback, shared-address, documentation, benchmarking, and reserved ranges, and invalid ports. Supplied endpoints are marked Unverified and are not added to Reachability or Advertised Addresses. They remain hints until an authenticated connection confirms the endpoint.

## Controls

- `↑` / `↓` select the local node or a known peer.
- `Enter` expands the selected-node details; `Esc` closes the details.
- `+` / `-` zoom the layout; `0` resets to fit/center.
- `Space` pauses or resumes visual animation. Network state still refreshes while paused.
- `V` disables or enables decorative animation.
- `H` shows or hides disconnected and historical peers.
- `P` pings the selected remote peer; `C` connects to a selected peer. On `YOU`, `C` opens the existing manual command field with `connect ` ready for a Connect Link.
- `Y` copies a bounded `prnlconnect://` Connect Link for the selected local node or peer when Snapshot contains an allowed endpoint.
- `:` enters the existing command mode; its text input takes precedence over navigation keys.
- `←` / `→`, `?`, `M`, and `Q` retain their application-wide behavior.

On narrow or short terminals, the graph switches to a compact peer list. Set `PRNL_TUI_ASCII=1` (or use `TERM=dumb`) for ASCII node markers and line glyphs. The same TUI runs in a local terminal or over SSH; the headless CLI does not start Bubble Tea and creates no animation timers.

## Validation

The v0.5.11.10.1 automated tests cover URI encoding/decoding and rejection, separate TCP/QUIC ports, IPv4/IPv6 and Relay paths, Peer ID mismatch, legacy multiaddress input, CLI and Startup Wizard handling, both directions of TCP/QUIC endpoint fallback through `Node.Connect`, endpoint provenance labels, suffix collision expansion, stable peer numbers, a local-plus-two-peers render fixture, canvas clipping, label/line masking, ASCII fallback, responsive sizing, animation timing, pause/disable, and selection stability. They use local fixtures and loopback libp2p nodes; they do not establish WAN/NAT/CGNAT behavior.

Verification completed for this candidate:

```sh
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 ./internal/config -run 'ConnectURI|BootstrapPeerFlag' -count=1
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 ./internal/tui -run 'Topology|ConnectCommandImports|WizardPeerFlowAccepts' -count=1
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 ./internal/node -run '^TestConnectFallsBackAcrossTransportAddressesFromOneInvitation$' -count=1 -timeout 90s
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 ./internal/tui -run 'Topology|ConnectCommandImports|WizardPeerFlowAccepts' -count=1 -timeout 180s
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 ./internal/node -run '^TestConnectFallsBackAcrossTransportAddressesFromOneInvitation$' -count=1 -timeout 180s
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -timeout 600s ./...
```

All commands passed. The Snapshot fixture includes `YOU` and two remote participants, including an IPv4 QUIC connection and a compressed IPv6 TCP connection; terminal rendering was inspected. This is not a test with three running CLI processes. The full suite used the existing Go caches and `-p 1`; the node package completed in 241.612 seconds.

Linux amd64 built with `CGO_ENABLED=0`, `-p 1`, and `-trimpath` as a statically linked ELF (39,972,679 bytes). Windows amd64 cross-compilation succeeded as a PE32+ console binary; its import table contains only `kernel32.dll`, a Windows system library. The temporary Windows binary was removed after inspection. `git diff --check` passed. The Linux binary is kept outside Git at `dist/PRNL-Connect-v0.5.11.10.1-linux-amd64`; SHA-256: `e471f4eb8184fb2177bbf6fe466fbcec2de00d62eefb4647fcb0951685231c0d`.

Physical Windows terminal/clipboard behavior, three-process terminal rendering, WAN/NAT/CGNAT behavior, and runtime behavior on Windows remain unverified and require tester confirmation.

### v0.5.11.10.2 verification

The v0.5.11.10.2 configuration and Topology regression tests passed, including manual invitation address/port validation, History-off filtering and hidden counts, active-peer ordering, stable session numbers, disconnect fade, IPv4 label width, animation tick lifecycle, pause/resume freeze, and multiple evenly spaced markers on a long edge. Targeted Race Detector runs passed for `internal/config` and `internal/tui`. The full suite passed with `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -timeout 600s ./...` both before and after the pause-clock fix; the uncached `internal/node` pass completed in 241.745s. The final full-suite rerun used cached packages after the change was confined to TUI timing. All checks reused the existing Go caches.

A real local process/PTY check used three independent CLI profiles under a temporary `XDG_CONFIG_HOME`: one headless Bootstrap and two Peer processes configured to use it, all with loopback TCP/QUIC listeners on OS-assigned ports. The Topology TUI reached the graph over a 120×40 PTY and rendered active connection indicators. The captured ANSI cursor positions for bright markers changed between frames. A separate deterministic renderer test confirms the movement with the same unchanged Snapshot at two timestamps. Space pause/resume, `V` disable/enable, and a resize to 90×32 completed while both Peer processes stayed alive; all processes were stopped and temporary profiles were removed. This confirms visible local rendering and lifecycle only, not WAN/NAT/CGNAT behavior. The initial harness had selected `tcp/0` from the configured-address output instead of the active-address section; the corrected harness used the reported active listener port and completed the PTY check.

The final Linux amd64 build was a statically linked ELF with `CGO_ENABLED=0`. The Windows amd64 cross-build was a PE32+ console executable with `CGO_ENABLED=0`. The single temporary output path was reused sequentially and removed after inspection. `git diff --check` passed. This does not verify running the application on physical Windows, and does not establish public reachability or real NAT/CGNAT traversal.

## Manual inspection on Arch, Linux VM, and VPS2

Use a working tree containing the same committed `feature/real-network-stabilization` source on each Linux machine. This branch remains local and unpushed; the user must make this commit available on B and C by an already approved method before running the commands there. Build on each machine:

```sh
GOMAXPROCS=1 GOMEMLIMIT=650MiB go build -p 1 -buildvcs=false -trimpath -o pornaul ./cmd/pornaul
```

For a local UI-only smoke test on each machine, start an isolated profile on loopback (use a different profile name on each):

```sh
./pornaul -profile topology-arch -listen /ip4/127.0.0.1/tcp/0 -listen /ip4/127.0.0.1/udp/0/quic-v1
```

Use `topology-vm-local` and `topology-vps2-local` on B and C (use `topology-arch-local` on A). Each instance has its own identity and OS-assigned loopback ports and should show `YOU` with no remote peers. This smoke test checks launch, keyboard controls, resize, and compact rendering, but cannot show a multi-peer graph.

For a connected three-machine display, first make an existing, authorized `network.json` invitation available on each machine. Start the isolated profiles with the invitation:

```sh
./pornaul -profile topology-arch -network-config ./network.json
```

Use `topology-vm` and `topology-vps2` on B and C. The default peer listeners use OS-assigned ports. Use only the network invitation and reachable entry points already approved for the manual test. This stage does not add or change port-mapping policy. The view on each machine is local: it only shows links that machine actually has. A three-node deployment may therefore show different edges on A, B, and C. No line between two remote peers is implied by one node knowing both.

For a three-node graph, use existing profiles or an invitation only when the test network already has a usable path. On Arch, start the selected profile and copy either a confirmed Connect Link with Topology `Y` or the existing `network.json`. On the VM and VPS2, start separate profiles with that invitation (or paste it in the TUI Startup Wizard) and connect only through endpoints that are already authorized and reachable. Alternatively, paste a link into `connect <prnlconnect-uri>` or pass a quoted link to `-bootstrap-peer`. Do not open ports or change automatic-mapping policy for this visual test. Once each process reports its actual connections, inspect its own Topology tab: the view is intentionally different on each node and only shows that node's local links. Do not expect a line between two remote peers unless the selected local node itself has an authenticated connection to both and a route candidate is explicitly shown.

Verify resize, peer selection/details, zoom/reset, `Space`, `V`, `H`, graceful peer stop/restart, and that a disconnected peer remains labeled known/history rather than globally offline. Keep the three test profile names separate from production profiles. Do not delete them automatically; remove them manually only after checking that they contain no data you need.
