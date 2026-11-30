# Portable Network Configuration

`network.json` is an invitation to join the currently supported Pornaul network. It is portable and can be copied to another device. It is not a local profile and contains no identity key, joining-node Peer ID, local path, Relay policy, resource limit, credential, or diagnostic option.

## Schema version 1

```json
{
  "schema_version": 1,
  "network_id": "pornaul-main",
  "dht_protocol_prefix": "/pornaul",
  "discovery_namespace": "pornaul-v0.2",
  "control_protocols": [
    "/pornaul/control/1.0.0"
  ],
  "entry_points": [
    "/ip4/198.51.100.7/tcp/4001/p2p/<ENTRY_PEER_ID>"
  ]
}
```

Replace the documentation address and placeholder ID with a real full libp2p multiaddress. Schema version, network ID, DHT prefix, discovery namespace, and Control Protocol list must match this application. The current build supports the `pornaul-main` network only; configuration for another namespace is rejected rather than partially applied. Files are limited to 64 KiB and 32 entry points. Unknown JSON fields are rejected, which also prevents credentials or local-only settings from being silently accepted.

Each entry point must be a full multiaddress ending in `/p2p/<peer-id>` and contain a usable IP address, a nonzero port, and a transport supported by this build: TCP or QUIC v1. Relay circuit addresses are accepted when their relay hop uses TCP or QUIC v1. A bare UDP address is rejected because it does not identify a libp2p transport. Loopback, wildcard, link-local, malformed, and self addresses are not imported as portable endpoints. Private LAN IPs are allowed for invitations intended to stay on that LAN. Entry points are hints: import never marks a peer connected or publicly reachable.

## Discovery and startup

With no command-line arguments, Pornaul first loads the active saved local profile. It then checks for `network.json` in this order:

1. The selected profile directory: `<user-config>/pornaul/profiles/<profile>/network.json`.
2. The `default` profile directory when no profile has been selected: `<user-config>/pornaul/profiles/default/network.json`.
3. The shared application config directory: `<user-config>/pornaul/network.json`.
4. The directory containing the executable.
5. The current working directory.

On Linux, `<user-config>` is normally `~/.config`; on Windows it is `%APPDATA%`. A valid invitation with no saved local profile creates profile `default`, stores its identity under `<user-config>/pornaul/profiles/default/identity.key`, listens on an OS-assigned TCP port, and starts the existing discovery and recovery workers. An existing profile is not switched to a different `network_id` implicitly. Invalid or incompatible invitations cause a clear startup error; they are not overwritten.

When neither saved settings nor an invitation exists, TTY startup opens the existing Startup Wizard. The wizard can import a file by path or create a new Bootstrap/Peer setup. Non-TTY/headless startup does not open a prompt; it reports that local configuration or an invitation is required. Existing flags still bypass the wizard. `-network-config <path>` explicitly imports the file for that invocation. A command-line launch without a named `-profile` is treated as one-off and does not replace the selected profile. Legacy unnamed last-run settings remain untouched but are not auto-started.

## TUI import and export

Press `:` and enter one of:

```text
network import [path]
network export [path]
```

Import without a path reads `network.json` in the selected profile's application config directory. Import validates the complete file, stores all valid entry points through the existing Peer Registry and Peerstore, and wakes Recovery. These remain unverified hints until normal libp2p authentication succeeds. Relay reservations, AutoNAT observations, direct connections, and route status continue to be determined by the network core.

Export without a path creates `network.json` in the current directory. Export refuses to overwrite an existing file. It gathers endpoints from authenticated live connections and current confirmed public/AutoRelay state, suppressing local diagnostic paths and loopback, wildcard, and link-local addresses. A local peer with no suitable endpoint may be unable to export an invitation; it must not claim an unavailable endpoint as public. Inspect and share exported files only with intended participants.

Local identity, resource limits, Relay Auto/Enabled/Disabled mode, and the persistent peer registry remain in the local profile. Restarting reuses those local files and re-attempts eligible saved peers with the existing bounded recovery policy. Restored connections and routes remain unverified until re-established.
