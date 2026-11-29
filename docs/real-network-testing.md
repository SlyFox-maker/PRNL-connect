# Real Network Testing Plan

These scenarios verify production libp2p behavior across actual interfaces. A local loopback test, a successful Ping, or an AutoNAT `Unknown` state does not prove NAT/CGNAT traversal. Do not open firewall/router ports, enable UPnP/NAT-PMP, or change VPS firewall rules as part of these checks.

## Prepare an invitation

Use a reachable existing Pornaul participant as an initial entry point. It may be a Bootstrap node, an ordinary peer with a currently usable endpoint, or a confirmed Relay path. Any peer can be an entry point. A running application cannot guarantee first contact when every known entry point and relay is unavailable.

1. On an existing participant, inspect **Overview** for current reachability and active paths. Confirm that the endpoint you intend to share is not loopback, wildcard, or a local diagnostic address.
2. If the network is already connected, press `:` and run `network export /path/to/network.json` (PowerShell paths may use `C:\Users\...\network.json`). Export creates a new file and refuses to overwrite an existing one.
3. Inspect `network.json`. It should contain schema/network/protocol identifiers and full `/p2p/<peer-id>` entry points only. Do not hand-edit in an identity key or diagnostic option.
4. Copy the invitation to the new device. It can be placed beside the executable, in the current working directory, or in the application's config directory. For an existing profile, it can be placed in that profile's config directory.

If no usable endpoint is available for export, the file is not created. Obtain a current full multiaddress from a reachable participant and use the Startup Wizard or the TUI `network import` command. Do not replace `Unknown` reachability with a guessed public address.

## Two computers on one LAN

1. Start a Bootstrap Node on computer A with the Startup Wizard. Keep the default port `4001` unless it is occupied.
2. Join computer B using the Bootstrap multiaddress shown by A. Confirm both appear as directly connected and run Ping from **Peers**.
3. On B, export an invitation with `network export network.json` and transfer the file to a clean profile/device on the same LAN.
4. Place the invitation beside the binary and run `./pornaul` (Linux/macOS) or `./pornaul.exe` (Windows PowerShell). With no local profile, the app should create an identity and choose its listening port automatically.
5. Confirm the new device connects to a listed endpoint, receives peers through Discovery, and can Ping B. Stop A and verify existing B/new-device connectivity if a still-live direct or relay path exists.

LAN entry points may contain private addresses and are useful only within that network. They are not public reachability claims.

## Two computers on different networks

1. Ensure the invitation includes at least one endpoint that has been proven reachable from the other network, or a participant with an active Relay reservation.
2. Copy `network.json` to computer B's application config directory or place it beside the executable.
3. Run with no arguments. Check **Overview** for Recovery candidates and the latest connection reason; check **Peers** for Direct or Relayed status and **Events** for reservation, Recovery, and DCUtR changes.
4. Ping the connected participant and confirm Control Protocol state exchange. Observe whether libp2p upgrades Relayed to Direct; do not label an ordinary direct dial as a DCUtR success.
5. Stop the original entry point. Existing direct connections should continue; relayed paths continue only while their Relay and destination reservation remain usable. A later restart requires at least one still-available saved endpoint.

## Home computer and VPS

1. Use an already reachable endpoint as the invitation source. A VPS participant can join using outbound connections and does not need a manually opened inbound port.
2. Put `network.json` beside the VPS binary or in its user config directory; run `./pornaul` in a terminal or as a service with a TTY-less process. No wizard opens in headless operation.
3. Confirm the VPS identity/profile and peer registry are in its normal persistent user config directory. On restart, it should reuse the same Peer ID and restore saved peers as unverified hints.
4. If the VPS has public reachability, Auto Relay may volunteer only after libp2p AutoNAT reports the required state, a peer is connected, resources have headroom, and local policy conditions are met. `Auto` does not infer public reachability from “VPS”.

## Initial automatic Relay formation

To test the first Relay in a network with no existing active Relay, keep Relay policy set to `Auto` on a participant with sufficient resources and an existing authenticated peer connection. The participant must receive a current positive libp2p reachability result and have at least one confirmed public address; the local policy requires two eligible observations before activation, then applies cooldown and jitter. The peer can be an ordinary participant and does not need a Bootstrap role. A production host is never forced to `Public`, and unknown reachability leaves Auto Relay inactive. Use an independently reachable peer on another network as an AutoNAT observer where possible. If no suitable observer is connected or the address cannot be dialed back, this scenario cannot confirm first-Relay formation; do not substitute loopback flags or guessed public addresses. Local tests cover the eligibility decision only, not public reachability or NAT traversal.

## Mobile Internet and possible CGNAT

1. Connect the mobile device to the same network using a portable invitation with at least one currently reachable peer or Relay endpoint.
2. Do not open ports on the handset or change router settings. Observe `Network Reachability`, IPv4 and IPv6 separately. `Unknown` is a valid result if AutoNAT observers cannot provide evidence.
3. Verify the actual connection type. A successful `Relayed` connection demonstrates a working Relay path for that test; it does not prove every network can be traversed. DCUtR is confirmed only by its tracer success event.
4. Disable the current relay endpoint only during an agreed test window and confirm that Recovery tries another known candidate. Restore a reachable endpoint before testing restart recovery.

## Ordinary peer with no inbound port forwarding

1. Start a normal Peer Node with an invitation and leave inbound firewall/router settings untouched.
2. Confirm its outbound entry-point connection. If there is no direct path to a second peer, verify that the destination has a reservation on an available Relay and that an outgoing circuit is attempted.
3. If neither Direct, Relay, nor another usable route exists, the app should show the last dial reason and bounded retry time. It must not report a connected peer from a saved address alone.

## Direct/Relay transitions and entry-point loss

1. In normal mode, observe `Direct`, `Relayed`, or mixed links in **Peers**, route status in **Routes**, and DCUtR/Relay events. Existing streams are left to libp2p during an upgrade.
2. For an isolated local relay-only diagnostic, use the documented flags in [Circuit Relay](circuit-relay.md#local-circuit-only-diagnostic). Diagnostic paths must not appear in exported invitations or production reachability status. `-relay-only` intentionally prevents DCUtR.
3. Stop one entry point while keeping another reachable. Recovery should continue through the second candidate without requiring a manual `connect` command.
4. Restart an existing profile and confirm its Peer ID is unchanged. Registry addresses are only hints; successful authenticated re-dial is required before a peer becomes live.

## Results to record

For each real-network run, record application version, OS, transport, network type, whether the peer had a public address, local/remote IPv4 and IPv6 reachability states, entry-point list (redact sensitive addresses before sharing), observed Direct/Relayed state, DCUtR tracer result, Ping RTT, Recovery errors/backoff, and whether the initial endpoint was stopped. Clearly separate a local test from a real NAT/CGNAT observation. Never include identity keys or profile directories in a report.
