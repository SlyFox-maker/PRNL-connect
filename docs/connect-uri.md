# PRNL Connect Invitations

## Purpose

`prnlconnect://` is a versioned invitation format for supplying a peer identity and multiple libp2p dial-address hints in one copyable value. It is not a network transport, protocol ID, credential, or proof that any endpoint is reachable.

The current form is:

```text
prnlconnect://invite/v1/<peer-id>?transport=auto&addr=<encoded-multiaddress>&addr=<encoded-multiaddress>
```

The separately versioned `prnlconnect://invite/v2/<base64url-payload>` form is an Advanced Invite. It carries a canonical JSON envelope signed by the existing libp2p identity, with bounded public candidates and signed provenance/freshness claims. The parser verifies the signature and public-key-to-Peer-ID binding. A signature does not establish that an endpoint is reachable. V2 candidates are inserted only as local unverified Registry/Peerstore hints and use the existing Recovery and libp2p dial path. The TUI requires review/confirmation before an interactive `connect` imports and dials one. Details are in [Advanced Invite v2](advanced-invite-v2.md).

The separate `prnlconnect://session/v1/{invite|accept|confirm}/<base64url-payload>` forms implement the signed, short-lived Interactive Invite handshake. Unlike v2's one-sided hints, the recipient returns a signed Accept bound to the exact Invite; the initiator may then issue a transcript-bound Confirm. Importing or accepting these messages does not dial. Both participants must explicitly start a bounded attempt. Details, CLI/TUI commands, session limits, and WAN status are in [Interactive Invite v0.5.13.3](interactive-invite-v0.5.13.3.md).

Each `addr` value is a complete libp2p multiaddress ending in the invited peer's `/p2p/<peer-id>`. It can represent IPv4 or IPv6, TCP or UDP/QUIC v1, and a supported Circuit Relay path. Every address is explicit, so TCP and QUIC can use different ports. A relay path names both the Relay peer and the final invited peer.

`transport=auto` means PRNL passes the validated endpoint set to the existing libp2p host dial operation. Libp2p's configured dial ranker, transport support, and existing Recovery behavior select among usable paths. PRNL does not create a second transport manager or promise that a particular endpoint will work.

## Validation and limits

- The URI is limited to 8 KiB and 16 unique endpoints; each decoded address is limited to 1 KiB.
- The peer ID in the path must match the peer ID on every address.
- Only supported portable TCP, QUIC v1, and Circuit Relay addresses accepted by the current network address policy are allowed. Local-only, unspecified, multicast, link-local, and unsupported bare UDP endpoints are rejected.
- Unknown query parameters, duplicate endpoints, malformed paths, unsupported versions, and a transport value other than `auto` are rejected.
- The format contains no keys, passwords, tokens, local paths, profile state, or Registry history.
- Addresses remain untrusted dial hints. A connection becomes live only after libp2p authenticates the remote identity against the expected peer ID.

V1 remains unchanged and unsigned for compatibility. V2 has its own schema, signature, size/freshness limits, and strict public IP-only candidate policy. Do not treat its signed reachability claims as local reachability evidence or export the full invitation through DHT, Control State, or the public Peer Registry.

The URI and ordinary full libp2p multiaddresses remain supported. `network.json` is unchanged and can still contain multiple entry points.

## Use

- In the Startup Wizard's Peer Node field, paste either one full multiaddress or a `prnlconnect://` invitation.
- In the running TUI, press `:` and enter `connect <multiaddress-or-link>`. For a link, PRNL validates and adds all of its endpoints to the current local peer registry, then invokes the existing `Node.Connect` path for the invited peer.
- On the Topology tab, select `YOU` and press `C` to open the command field with `connect ` ready for an invitation. Press `Y` to copy a Connect Link for the local node when Snapshot contains confirmed public or confirmed relay endpoints. If none is available, `Y` opens the manual `invite <public-ip> <tcp-port|-> <quic-port|->` command. Select a peer and press `Y` to copy a link from its active authenticated endpoint and any retained successfully authenticated endpoint.
- The existing `-bootstrap-peer` CLI flag accepts either a full multiaddress or a quoted Connect Link. A `network.json` file remains available through `-network-config`.
- `invite` and `invite v1` create the standard v1 link; `invite v2` creates and copies a signed Advanced Invite. `connect <v2-link>` opens a signature/candidate review and asks for acceptance. The Startup Wizard accepts either version in the Peer Node invitation field. The explicit `-bootstrap-peer '<v2-link>'` option is also supported for headless use.

Diagnostic-only local addresses are not exported as Connect Links. A manually supplied public IP and listener port can be added as an Unverified hint; it is not promoted into Reachability or advertised state. Replace the format examples with an address that belongs to the local host and ports that actually reach active listeners. No OS-level URI handler is installed; links are accepted inside PRNL only.

## Current limits

This format does not add an invitation server, peer-name exchange, global registry, custom transport negotiation, or a new network protocol. It cannot make an unreachable endpoint reachable. When no direct endpoint works, a valid relay path or another existing recovery path is still required.
