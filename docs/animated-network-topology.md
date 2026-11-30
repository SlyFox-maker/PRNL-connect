# Animated Network Topology — v0.5.11.10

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

The local peer is centered and highlighted as `YOU`. Up to nine remote peers are shown on a stable perimeter slot layout, for ten visible nodes including the local node. Session peer numbers keep their existing stable assignments. Additional peers are viewed in pages centered on the selected peer. Layout is deterministic and uses no force simulation or random movement. Resize recalculates bounded coordinates for the current terminal dimensions.

Each rounded node shows its stable number or `YOU`, a short Peer ID, local connection state, available transport, and measured RTT when one exists. The details pane includes the complete Peer ID, roles and capabilities, active connection direction/transport/age, last successful connection, measured RTT and its age when known, reachability provenance, Recovery/backoff state, address source/age, and known addresses. Missing measurements are shown as unknown or unavailable.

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
| `B` / `E` node marker | Bootstrap role / configured entry point, separate from link state |

Moving dots on Direct and Relay edges are decorative activity indicators. PRNL has no packet-level activity metric to drive them, so they do not represent real packet flow. On observed connection-state changes, the node color transitions over a short interval. A Relay-to-Direct color change follows the actual `Snapshot` connection type; it is not triggered by a candidate or a DCUtR attempt alone.

Bubble Tea schedules one cancellable-by-state, one-shot tick chain at about 11.8 frames per second. It runs only while Topology is visible, animation is enabled, and there is an active edge or recent transition. Switching tabs, pausing, disabling animation, or quitting stops scheduling more ticks. The existing one-second Snapshot refresh and network event consumer continue independently. Drawing examines at most ten nodes and the bounded route list; it does not query the network or deep-copy the registry per frame.

## Controls

- `↑` / `↓` select the local node or a known peer.
- `Enter` expands the selected-node details; `Esc` closes the details.
- `+` / `-` zoom the layout; `0` resets to fit/center.
- `Space` pauses or resumes visual animation. Network state still refreshes while paused.
- `V` disables or enables decorative animation.
- `H` shows or hides disconnected and historical peers.
- `P` pings the selected remote peer; `C` connects to it using the existing core action.
- `:` enters the existing command mode; its text input takes precedence over navigation keys.
- `←` / `→`, `?`, `M`, and `Q` retain their application-wide behavior.

On narrow or short terminals, the graph switches to a compact peer list. Set `PRNL_TUI_ASCII=1` (or use `TERM=dumb`) for ASCII boxes and line glyphs. The same TUI runs in a local terminal or over SSH; the headless CLI does not start Bubble Tea and creates no animation timers.

## Validation

The topology tests use deterministic `Snapshot` fixtures for empty, direct, relayed, candidate, active Recovery, retry/backoff, historical, resized, and many-peer states. They verify that no remote-to-remote active link is invented, the selected peer and numbering survive refresh, the canvas is bounded, and pause/disable/tab changes stop animation scheduling. A node integration assertion checks that active connection metadata is populated from libp2p connection statistics.

For this implementation, the following checks passed:

```sh
GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/tui -count=1
GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -race -p 1 ./internal/tui -run 'TestTopology' -count=1 -timeout 180s
GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/node -run '^TestColdJoinThroughOrdinaryPeerAfterBootstrapStops$' -count=1 -timeout 180s
GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 -timeout 600s ./...
GOMAXPROCS=1 GOMEMLIMIT=650MiB GOOS=linux GOARCH=amd64 go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-v0.5.11.10-build-check ./cmd/pornaul
GOMAXPROCS=1 GOMEMLIMIT=650MiB GOOS=windows GOARCH=amd64 go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-v0.5.11.10-build-check.exe ./cmd/pornaul
git diff --check
```

The Linux build was identified as ELF x86-64 (39,975,897 bytes); the Windows cross-build was PE32+ console x86-64 (40,035,328 bytes). Both temporary outputs were removed after inspection. These cross-builds check compilation only. No CPU/RAM benchmark, three-process interactive terminal inspection, WAN test, NAT test, or Windows runtime test is claimed. In particular, automated fixture output is not a substitute for checking animation and readability in a real terminal.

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

For a three-node graph, use existing profiles or an invitation only when the test network already has a usable path. On Arch, start the selected profile and record its printed peer multiaddress. On the VM and VPS2, start separate profiles with the existing invitation (or the TUI Startup Wizard) and connect only through endpoints that are already authorized and reachable. Do not open ports or change automatic-mapping policy for this visual test. Once each process reports its actual connections, inspect its own Topology tab: the view is intentionally different on each node and only shows that node's local links. Do not expect a line between two remote peers unless the selected local node itself has an authenticated connection to both and a route candidate is explicitly shown.

Verify resize, peer selection/details, zoom/reset, `Space`, `V`, `H`, graceful peer stop/restart, and that a disconnected peer remains labeled known/history rather than globally offline. Keep the three test profile names separate from production profiles. Do not delete them automatically; remove them manually only after checking that they contain no data you need.
