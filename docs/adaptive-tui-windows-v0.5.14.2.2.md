# v0.5.14.2.2 — Adaptive TUI & Network Topology (Windows research candidate)

## Status and scope

This stage continues the Linux TUI work from `b00d745262ea05c534ea4f00e1f2cd5d21ca47f1` on `feature/adaptive-tui-linux`. Windows work is on `feature/adaptive-tui-windows`. It adapts and validates the existing Bubble Tea/Lip Gloss frontend on Windows CMD and PowerShell Console Host. It is not a production release.

No network-core, Connectivity, Recovery, DHT, Relay, NAT traversal, Invite wire-format, or dependency changes were made. No WAN machines, SSH, VPS2, external STUN, Russian STUN, firewall, route, adapter, or router settings were used or changed.

## Changes

- Bump the displayed application version to `0.5.14.2.2`.
- Use ASCII topology art by default in the classic Windows Console Host when no `TERM` or `WT_SESSION` identifies a Unicode-capable terminal. `PRNL_TUI_ASCII=1` forces ASCII and `PRNL_TUI_ASCII=0` forces Unicode. Windows Terminal keeps Unicode when detected.
- Use the compact single-tab navigator until the full tab strip fits. This prevents the tab names from being cut off at 60- and 80-column window sizes.
- Shorten the topology count text, empty-state message, and legend below 94 columns while retaining peer counts and the Direct, Relay, and candidate distinction.
- Make Windows clipboard memory copies vet-safe with `RtlMoveMemory` and keep source/destination slices alive for the duration of the native call. Add a long invitation URI regression case.
- Make Windows local-control pipe input tests write large payloads asynchronously and compare decoded JSON values, so path escaping does not make a semantic-equality check fail. Accept zero-millisecond loopback STUN RTT in the Windows test fixture.

## Windows terminal evidence

The screenshots are real captures of task-owned CMD or PowerShell Console Host windows using `PrintWindow`. Terminal dimensions were checked from the active console configuration; image pixel dimensions vary between CMD and PowerShell hosts. Windows Terminal is not installed on this machine.

| Surface | Console size | Screenshot |
| --- | ---: | --- |
| CMD | 40×15 | [Topology, no peers](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-40x15-zero-peers-ascii.png) |
| CMD | 60×20 | [Topology, no peers](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-60x20-zero-peers-ascii.png) |
| CMD | 80×24 | [Topology, no peers](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-80x24-zero-peers-ascii.png) |
| CMD | 100×30 | [Topology, no peers](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-100x30-zero-peers-ascii.png) |
| CMD | 120×40 | [Topology, no peers; automatic ASCII fallback](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-120x40-zero-peers-ascii-default.png) |
| CMD | 160×50 | [Topology, no peers](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-160x50-zero-peers-ascii.png) |
| PowerShell | 120×40 | [Topology, no peers; ASCII mode](artifacts/adaptive-tui-v0.5.14.2.2/topology-powershell-120x40-zero-peers-ascii.png) |

Additional real-window captures include [Overview in CMD](artifacts/adaptive-tui-v0.5.14.2.2/overview-cmd-120x40-zero-peers.png), [Peer Details](artifacts/adaptive-tui-v0.5.14.2.2/peer-details-cmd-120x40.png), [one connected peer](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-120x40-one-peer.png), [three connected peers](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-120x40-three-peers.png), [selected peer](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-120x40-one-peer-selected.png), [five connected peers](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-120x40-five-peers.png), and [selected topology with three live peers](artifacts/adaptive-tui-v0.5.14.2.2/topology-cmd-120x40-three-peers-selected.png). [PowerShell Overview with Relay state](artifacts/adaptive-tui-v0.5.14.2.2/overview-powershell-120x40-relay.png) is also a real capture.

The 40×15 and 60×20 views keep the compact circular graph, but their footer commands are necessarily clipped to the narrow width. At 80×24 the compact tab strip, count line, empty-state copy, and legend fit. The wider CMD and PowerShell views use the full tab strip.

The `*-before-ascii-*fix.png` artifacts preserve real pre-fix captures for comparison. They show the unsupported glyphs that prompted the Console Host fallback or the earlier long legend; they are not evidence of the final rendering.

## Local connectivity scenarios

All local test profiles used an isolated task-owned config root and loopback listeners.

- One TUI Bootstrap Core plus four independent peer Cores formed authenticated direct QUIC connections. Automation CLI Ping from the Bootstrap Core to all four peers succeeded at approximately 0.5–0.6 ms. The direct topology captures include one, three, and five connected peers.
- A separate three-Core Circuit Relay v2 scenario confirmed a Relay reservation, authenticated endpoint-to-endpoint circuit, Control synchronization, and bidirectional Ping. Both endpoints had verified reservations at the local relay. Ping completed in approximately 1.137 ms and 1.034 ms. Hole Punching was disabled for that diagnostic path; the scenario used no WAN.
- The final Windows PowerShell screenshot uses a fresh no-peer profile. A separate local invite-UX attempt verified `status --profile ... --json` over the Windows local-control endpoint and observed one live direct peer, but automated letter-key input could not open the Invite Actions panel. Task-owned processes were stopped afterward.

These are loopback results. They do not establish WAN, NAT/CGNAT, router, or Windows-to-remote connectivity.

## Clipboard and Invite Actions

The system clipboard contents were not read or reported. A Windows copy attempt was made while the clipboard was held open; the clipboard sequence number remained `144` before and after, so the attempted copy did not replace its contents. The opt-in system clipboard round-trip test was not run because its current safety harness preserves Unicode text only and cannot restore arbitrary clipboard formats with confidence.

No `C`, `O`, `F`, or `V` Invite Actions choice was executed. `O`, `F`, and `V` were not invoked, and no token was displayed. A final Invite Actions screenshot remains outstanding: arrow-key navigation works through the target console input, but `Y` did not activate the panel through the available console/Windows keyboard injection paths. The existing native CUA helper was unavailable, and no system policy was changed to work around it.

## Verification

- The full Go suite passed earlier in this stage with `GOMAXPROCS=1`, `GOMEMLIMIT=450MiB`, `CGO_ENABLED=0`, `-p 1`, `-count=1`, and a 15-minute timeout. It was not repeated after the last narrow-layout text refinement.
- After the final TUI layout changes, `go test -p 1 -count=1 -timeout 2m ./internal/tui` passed.
- `go vet -p 1 ./...` passed after the final source changes.
- Final Windows amd64 build: `CGO_ENABLED=0`, 41,947,648 bytes, SHA-256 `EDC1A3419132FB2B32C5B01724606249CFFBFB51EBF05B671A38476EC91FFA2E`.
- Final Linux amd64 cross-build: `CGO_ENABLED=0`, 41,573,947 bytes, SHA-256 `7BC80DCE8291A3780FE42E4A53E9515F6F8FDD8E7CF8005DC6A6D9E3BB1A1BA2`. This is a cross-build, not Linux runtime validation.
- The Race Detector was not run; the final code changes are limited to rendering and tests and add no concurrent state.
- No dependency changed. `git diff --check` passed.
- Task-owned build outputs remain in ignored `dist/`, and temporary test profiles remain under the dedicated `%LOCALAPPDATA%\Temp\prnl-adaptive-tui-v051422-windows\config` root. A PowerShell deletion command for an earlier task-owned binary was rejected by the tool's automatic policy with `blocked by policy`; no alternate deletion path was used. All task-owned PRNL processes were stopped, and these local artifacts are excluded from the commit.

## Remaining review items

- Capture the Invite Actions panel through a real `Y` keypress, then review `C/O/F/V` without exposing a token or changing the user's clipboard.
- Capture real-window examples of the synthetic 10-peer view and a larger paginated view. Existing renderer/layout tests cover synthetic peer populations; no synthetic screenshot is presented as a live network.
- Review the preserved screenshots together before authorizing v0.5.14.2.3. This stage does not begin the next roadmap item.
