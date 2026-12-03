# v0.5.14.2.3 — TUI Cleanup & UX Polish

## Status and scope

This is a cross-platform research candidate on `feature/tui-cleanup-polish`. The topology renderer remains shared by Windows and Linux in `internal/tui`; no Windows-only layout or drawing implementation was added. The v0.5.13.4.2 renderer at `e14c0f6` is the visual baseline. The full Unicode/Braille experience is intended for modern compatible terminals, including Windows Terminal. Windows Terminal is the recommended Windows development and review environment. Classic Windows Console Host retains basic operation through ASCII fallback.

The network core, connectivity policy, invite wire formats, and dependencies were not changed. This stage performed no network research, SSH, STUN, firewall/router changes, VPS2 access, push, merge, or release.

## Changes

- Retained circular Unicode/Braille nodes, bright center markers, dotted Direct and Relay paths, and bright moving indicators in the shared renderer. Removed Relay-path dot thinning so its Unicode path density matches Direct paths.
- Kept adaptive placement/radii, paging, resize handling, collision-aware label and route placement, complete endpoint details, and locally confirmed Relay paths.
- Kept topology animation active by default and added regression coverage for Unicode dotted nodes, equal Direct/Relay dot density, and the default animation state.
- Restored the documented disconnect transition: an inactive peer remains visible for its 900 ms fade, then leaves the default topology view. Its local peer record and stable session number remain; History can show it again.
- Added printable-key fallback when Bubble Tea provides an ASCII key code but an empty `Text` value. Regression checks exercise `Y` for local and remote topology selections and `D` in Settings.
- Simplified the main footer to arrows, Enter, Escape, Y, and Help. Secondary actions remain documented in Help or within their focused workflow.
- Kept Windows glyph-capability detection confined to terminal capability selection. Compatible Windows and Linux terminals use the same Unicode renderer.

## Existing Windows captures

These screenshots are real captures of task-owned test windows using synthetic in-memory state. The topology screenshots were taken in classic Windows Console Host ASCII fallback, and the animation was paused in those captures. They document the fallback and view content; they are not evidence of the intended Unicode/Braille appearance or active animation in Windows Terminal.

| Capture | Description |
| --- | --- |
| [Synthetic 100 peers — page 1](artifacts/tui-cleanup-v0.5.14.2.3/fixture-100-page1-160x50-final.png) | First page of synthetic documentation-address peers in ASCII fallback; paused capture. |
| [Synthetic 100 peers — page 2](artifacts/tui-cleanup-v0.5.14.2.3/fixture-100-page2-160x50-final.png) | Second page, showing page selection and selected-peer details; same fallback limitation. |
| [Synthetic topology — 10 peers](artifacts/tui-cleanup-v0.5.14.2.3/fixture-10-topology-final4.png) | Classic-console topology capture; not the Unicode visual acceptance surface. |
| [Invite Actions](artifacts/tui-cleanup-v0.5.14.2.3/fixture-invite-actions-132x44-final.png) | Synthetic, preloaded Invite Actions panel. No invitation text or token is shown. |
| [Overview](artifacts/tui-cleanup-v0.5.14.2.3/fixture-10-overview-current.png) | Synthetic Overview state. |
| [Peer details](artifacts/tui-cleanup-v0.5.14.2.3/fixture-10-peer-details-current.png) | Synthetic peer detail state. |

The final physical visual review in Windows Terminal and the Linux/Arch Unicode terminal remains for the user. No physical hotkey verification was automated or claimed.

## Disconnect behavior check

`TestTopologyDisconnectFadesThenHidesWithoutRemovingPeer` uses a fake Snapshot transition, not a live network peer. It verifies that the disconnected participant and its Direct edge remain during the 900 ms fade, that the fade keeps animation scheduled while visible, that the peer is hidden after the transition when History is off, and that History can show it again. The peer remains in the local registry with its assigned session identity. Manual live-peer disconnect timing was not measured in this stage.

## Verification

Targeted regression tests passed for code-only `Y`/`D` keys, disconnect fade/history, Unicode dotted nodes, Direct/Relay path density, animation default, and the simplified footer/Help.

The single final full run passed with `GOMAXPROCS=1`, `GOMEMLIMIT=384MiB`, and `go test -p 1 -count=1 -timeout 600s ./...`. All packages passed; `internal/node` completed in 268.494 seconds. `go vet -p 1 ./...` passed. `git diff --check` passed.

Final portable builds were produced sequentially on Windows with Go 1.27.4, `CGO_ENABLED=0`, `-p 1`, `-trimpath`, and stripped symbols:

| Target | File | Bytes | SHA-256 |
| --- | --- | ---: | --- |
| Windows amd64 | `dist/pornaul-v0.5.14.2.3-windows-amd64-final3.exe` | 30,309,888 | `61F2A81324450045268DF687EC67DB1460C772AC9A4CD303EEA7277A23B56709` |
| Linux amd64 | `dist/pornaul-v0.5.14.2.3-linux-amd64-final3` | 29,790,368 | `A4BAA5EFCE01EED90E9FD561926133C7AEF675C04C58CE2F542F761D0FF336A1` |

The Linux binary is a cross-build, not Linux runtime validation. The Windows build was not visually reviewed in Windows Terminal. The earlier mixed-format clipboard safety check remains unchanged: native clipboard integration was not run because the current test cannot preserve all existing Windows clipboard formats. No token was viewed, exported, or copied during this stage.

The task-owned EXE and Linux output remain under ignored `dist/`. The stage is local only; do not push, merge, release, or start a later roadmap stage.
