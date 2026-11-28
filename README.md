# PRNL CONNECT

PRNL CONNECT is a peer-to-peer networking project. Version 0.4 adds Dynamic Bootstrap Recovery to the Bubble Tea and Lip Gloss dashboard. It restores usable saved peer addresses, retries through ordinary peers when the initial bootstrap is unavailable, and reports recovery state without implementing traffic forwarding. The network core remains independent of the terminal frontend.

Any reachable Pornaul node can be an entry point for new participants by sharing one of its full listening multiaddresses. The Bootstrap startup choice is a convenient way to create a first entry point, not a privileged DHT role. All nodes support the Control Protocol and Routing Discovery, connect directly when discovered, and check links with libp2p Ping.

Control Protocol `/pornaul/control/1.0.0` exchanges bounded JSON declarations and limited peer hints. It notifies direct neighbors of role changes and synchronizes missed state periodically. See [control protocol documentation](docs/control-protocol.md), [routing foundation](docs/next-hop-routing.md), and the [future resource reachability design](docs/resource-reachability.md). No proxy traffic or multi-hop forwarding is provided by this stage.
The network core can enable or disable the Bootstrap declaration at runtime through `EnableRole` and `DisableRole`. Peer remains active; Relay and Exit are unavailable. A role change increases the control state revision and emits a `role-changed` event. Remote peers receive an update or can request the current state with `ControlState`. The DHT stays in libp2p `ModeAutoServer` and follows reachability independently of the Bootstrap declaration.

See [Dynamic Bootstrap and Recovery](docs/dynamic-bootstrap.md) for the v0.4 retry and address policy. Future work is outlined in the [Roadmap](docs/roadmap.md), including the [Distributed Load Balancing and Admission Control design](docs/load-balancing.md).

## Requirements

- Go 1.26 or newer
- Network access on the selected listen ports
- A terminal for the wizard and interactive dashboard; use `-headless` for servers or redirected input/output

## Build

Linux/macOS:

```sh
go build -buildvcs=false -o pornaul ./cmd/pornaul
```

Windows PowerShell:

```powershell
go build -buildvcs=false -o pornaul.exe ./cmd/pornaul
```

## Startup wizard

Run with no arguments in a terminal to open the startup wizard. No network node starts until the configuration is confirmed.

```sh
./pornaul
```

Choose a profile name first. Each profile keeps its own identity and settings in the user config directory at `pornaul/profiles/<name>/`. Existing profiles offer their saved configuration or a new setup. Bootstrap defaults to TCP port `4001` and allows another port. Peer Node uses TCP port `0`; the operating system assigns a free port, shown in the listening multiaddresses. Paste the bootstrap multiaddress with Ctrl+Shift+V, Ctrl+V, or Shift+Insert when supported. The address must end in `/p2p/<peer-id>`.

After a successful bootstrap startup, use Up/Down on Overview to select a listening address, then press `Y` to copy that exact full multiaddress, including the Peer ID, to the system clipboard. The list labels addresses as Loopback, LAN, Virtual Interface, or Public when the local interface can be identified; otherwise it shows Unknown. No address is chosen automatically for copying. The selected full address is shown below the list. A success message appears only after the clipboard is read back and matches the selected address. On Linux, PRNL CONNECT uses `wl-copy` and `wl-paste` under Wayland, or `xclip` or `xsel` under X11 when installed. On Windows it uses the native Unicode clipboard. If none is available, the interface reports a copy or paste error instead of claiming success.

Confirmed settings are saved per profile in `pornaul/profiles/<name>/last-run.json`. Enter the same profile name to reuse them. A profile cannot run in two processes simultaneously. `M` returns to the wizard after stopping the node; `Q` exits.

## Dashboard navigation

- `←` / `→` — switch Overview, Peers, Routes, DHT, Events, and Settings tabs
- `↑` / `↓` — move through the current list; Page Up/Down moves by a page
- `Tab` / `Shift+Tab` — switch focus between the tab strip and page content
- `Enter` — open peer or route details; toggle the selected implemented role in Settings
- `P` — ping the selected participant with libp2p Ping
- `A` — ping all connected participants
- `C` — connect to the selected participant using known addresses
- `Y` — copy the bootstrap address on Overview or the peer address in details
- `Esc` — return from details/help or leave tab focus
- `?` — show keyboard help
- `:` — open the manual command prompt
- `M` — stop the node and return to the startup wizard
- `Q` — stop the node and quit

Overview shows known and directly connected peers, route candidate count, local roles, Control Protocol readiness and revision, and recovery status. Recovery shows the number of usable candidates, the last connection error, and the next retry time. The Peers table distinguishes connected, indirect, previously known, and historical peers. Enter shows full Peer ID, version, roles, capabilities, protocols, transports, addresses, source, revision, and last update. Known addresses are not presented as active connections.

Routes lists destination, next hop, local transport, plane, hops, cost, and status. Multiple alternatives can appear for one destination. Enter opens the path vector, expiry, source, and full IDs. `direct` means a verified direct Control Plane connection; `candidate` is unverified reachability information; `unavailable` has no usable next-hop connection; `stale` has expired. No route candidate forwards multi-hop traffic in v0.3.4. Peers, Routes, Events, and detail views scroll with the selection and resize with the terminal.

In Settings, use Up/Down to select **Bootstrap** and Enter to enable or disable that role while the node runs. The base Peer role cannot be disabled. Role changes are asynchronous, preserve Peer ID and existing connections, and do not force a DHT mode change. The displayed startup configuration remains read-only. Events include indirect discoveries, state changes, route additions, and withdrawals; history is bounded.

Manual commands remain available after pressing `:` and Enter: `help`, `status`, `peers`, `connections`, `peer <number|peer-id>`, `ping <number|peer-id>`, `ping all`, `connect <full-multiaddress-with-peer-id>`, `dht`, `clear`, and `exit`. The `connect` command saves a new entry point for recovery even if its first dial fails. Press Esc to leave command mode without submitting.

The dashboard adapts to terminal size and keeps the PRNL CONNECT color palette. Use Ctrl+C to stop the process if needed.

## Three-node manual discovery test

Build the binary, then start the bootstrap node in one terminal:

```sh
./pornaul
```

Choose **Bootstrap Node** and port `4101`. On Overview, use `Y` to copy its full listening multiaddress. In two other terminals run:

```sh
./pornaul
```

For each participant choose a separate profile (`peer-a` and `peer-b`), select **Peer Node**, paste the bootstrap multiaddress, then confirm. Ports are assigned automatically. Allow up to 30 seconds for discovery. On each peer, check Overview for the other two known participants, active Control Protocol, and route candidate count. On Peers, inspect each entry's knowledge state and open details with Enter; select the other participant and press `P`, or press `A` to ping every connected participant. Routes should show direct entries for connected neighbors and may show unavailable or stale entries after a neighbor stops. Open a route to inspect full IDs and expiry; these entries do not forward traffic. Check Events for discovery, control-state, and route events. In Settings on one peer, select Bootstrap and press Enter; confirm the role and revision update on the other peer while Peer IDs and direct connections remain stable. Stop the original bootstrap node with `Q` and verify the participant connection remains available. Restart the same profile while another participant is offline to inspect historical peer knowledge.

To test recovery, stop the original bootstrap, keep `peer-b` running, then stop and restart `peer-a` with its saved profile. Verify that `peer-a` reconnects through `peer-b` without the original bootstrap. Overview shows recovery candidates and any retry error. If every saved address is unavailable, press `:`, enter `connect <current-full-multiaddress-with-peer-id>` from an available peer, and check that discovery resumes. Peer ports are assigned automatically and may change on restart; at least one saved address must remain reachable for automatic recovery. The command supplies a new address when none remains reachable, without resetting identity or replacing the profile.

Windows PowerShell uses the same flow with `.\pornaul.exe`, one process per window. The wizard prompts separately in each window.

## CLI flags and headless mode

Supplying existing CLI flags bypasses the wizard. The existing `-listen`, `-identity`, `-bootstrap`, and `-bootstrap-peer` options remain available. `-headless` disables the wizard and dashboard; non-terminal input/output also selects headless operation automatically.

```sh
./pornaul -headless -bootstrap -listen /ip4/0.0.0.0/tcp/4101 -identity data/bootstrap.key
./pornaul -headless -listen /ip4/0.0.0.0/tcp/4102 -identity data/participant.key -bootstrap-peer "/ip4/203.0.113.10/tcp/4101/p2p/BOOTSTRAP_PEER_ID"
```

Windows PowerShell:

```powershell
.\pornaul.exe -headless -bootstrap -listen /ip4/0.0.0.0/tcp/4101 -identity data/bootstrap.key
.\pornaul.exe -headless -listen /ip4/0.0.0.0/tcp/4102 -identity data/participant.key -bootstrap-peer "/ip4/203.0.113.10/tcp/4101/p2p/BOOTSTRAP_PEER_ID"
```

The DHT protocol prefix is `/pornaul`; the Routing Discovery namespace is `pornaul-v0.2`. Every node uses libp2p `ModeAutoServer`: it serves DHT requests when reachability is unknown or public, and switches to client behavior when libp2p reports private reachability. A Bootstrap role change does not switch modes or restart discovery. `Snapshot.DHTServing` reports whether the DHT request handler is currently registered; `Snapshot.Reachability` remains `unknown` because this application does not independently measure reachability. DHT and discovered-peer state are not persisted. Peer registry and route candidates are saved at `pornaul/profiles/<name>/network-state.json` for named profiles or `<identity path>.network.json` without a profile. Restored addresses enter the libp2p Peerstore, but no live connection or route is restored as verified. To join through an ordinary peer, pass its full multiaddress as `-bootstrap-peer` or paste it into the Peer Node wizard field. The CLI permits `-bootstrap` and `-bootstrap-peer` together when a node both advertises the Bootstrap role and joins through another entry peer.

## Tests and cross-compilation

```sh
df -h .
GOMAXPROCS=2 go test -p 1 ./...
GOOS=linux GOARCH=amd64 GOMAXPROCS=2 go build -p 1 -buildvcs=false -o /tmp/pornaul-linux-amd64 ./cmd/pornaul
GOOS=windows GOARCH=amd64 GOMAXPROCS=2 go build -p 1 -buildvcs=false -o /tmp/pornaul-windows-amd64.exe ./cmd/pornaul
rm /tmp/pornaul-linux-amd64 /tmp/pornaul-windows-amd64.exe
```

Use the existing `GOCACHE` and `GOMODCACHE`. Run the Race Detector only when investigating a concurrency risk and after checking disk and memory headroom.

## Third-party software

See [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) for dependency versions, project repositories, licenses, and copied upstream license/notice files.
