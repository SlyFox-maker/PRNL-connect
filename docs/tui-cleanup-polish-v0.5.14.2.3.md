# v0.5.14.2.3 — TUI Cleanup & UX Polish

## Status and scope

This is a cross-platform research candidate on `feature/tui-cleanup-polish`. The topology renderer remains shared by Windows and Linux in `internal/tui`; no Windows-only layout or drawing implementation was added. The v0.5.13.4.2 renderer at `e14c0f6` is the visual baseline. The full Unicode/Braille experience is intended for modern compatible terminals, including Windows Terminal. Windows Terminal is the recommended Windows development and review environment. Classic Windows Console Host retains basic operation through ASCII fallback.

The network core, connectivity policy, invite wire formats, and dependencies were not changed. A Windows-only launcher was added outside the Core so double-click starts the TUI in Windows Terminal; direct Core CLI/headless use remains unchanged. No WAN research, SSH, STUN, firewall/router changes, or VPS2 access was performed. Git integration is documented in `HANDOFF.md`.

## Changes

- Retained circular Unicode/Braille nodes, bright center markers, dotted Direct and Relay paths, and bright moving indicators in the shared renderer. Removed Relay-path dot thinning so its Unicode path density matches Direct paths.
- Reduced the maximum shared node radius from 13 to 8.5 canvas pixels (about 35%), capped compact nodes at 6, and made selected nodes the same size with no duplicate selection ring. Selected state remains visible through color, bold labels, route emphasis, and details.
- Simplified labels beside nodes to the stable peer number and a known IP only. The local node may show a known listening IP without calling it external; unknown IP labels are omitted. Connection kind, transport, RTT, and endpoint remain in selected-peer details.
- Kept adaptive placement/radii, paging, resize handling, collision-aware label and route placement, complete selected endpoint details, and locally confirmed Relay paths. ASCII routes are expanded after path simplification so they remain visibly continuous. If an active route cannot fit around the full graph labels, the renderer falls back to a compact active-path view.
- Kept topology animation active by default and added regression coverage for Unicode dotted nodes, equal Direct/Relay dot density, and the default animation state.
- Moved the decorative moving-dot explanation from the permanent topology footer to Help.
- Restored the documented disconnect transition: an inactive peer remains visible for its 900 ms fade, then leaves the default topology view. Its local peer record and stable session number remain; History can show it again.
- Added printable-key fallback when Bubble Tea provides an ASCII key code but an empty `Text` value. Regression checks exercise `Y` for local and remote topology selections and `D` in Settings.
- Simplified the main footer to arrows, Enter, Escape, Y, and Help. Secondary actions remain documented in Help or within their focused workflow.
- Kept Windows glyph-capability detection confined to terminal capability selection. Compatible Windows and Linux terminals use the same Unicode renderer.
- Added `PRNL.exe`, a small Windows-only dispatcher. A no-argument interactive launch prefers an available `wt.exe`, then the bundled portable Windows Terminal; explicit CLI arguments, redirected I/O, daemon, headless, and automation invocations execute adjacent `pornaul.exe` directly. The Core remains separately available.
- Added an optional portable ZIP packaging script pinned to the official Microsoft Windows Terminal `v1.25.3131.0` x64 unpackaged ZIP. It checks the upstream archive hash before extraction and includes the `.portable` marker and upstream license/notice files. The launcher downloads nothing and does not alter default-terminal or system settings.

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

The user reports manually reviewing the TUI in Windows Terminal and launching the portable launcher with four real local peers, then accepting v0.5.14.2.3. Linux/Arch visual review remains available after returning to that environment. The acceptance message notes that small visual imperfections remain but does not itemize them; they are deferred without inferred fixes. No physical hotkey verification was automated or claimed.

## Disconnect behavior check

`TestTopologyDisconnectFadesThenHidesWithoutRemovingPeer` uses a fake Snapshot transition, not a live network peer. It verifies that the disconnected participant and its Direct edge remain during the 900 ms fade, that the fade keeps animation scheduled while visible, that the peer is hidden after the transition when History is off, and that History can show it again. The peer remains in the local registry with its assigned session identity. Manual live-peer disconnect timing was not measured in this stage.

## Verification

Targeted regression tests passed for code-only `Y`/`D` keys, disconnect fade/history, Unicode dotted nodes, Direct/Relay path density, animation default, equal selected/unselected node radii, simplified number/IP labels, known local listener IP display, reliable compact-path fallback across resize sizes, the simplified footer/Help, and the Windows Terminal launcher dispatch rules.

The single final full run passed with `GOMAXPROCS=1`, `GOMEMLIMIT=384MiB`, and `go test -p 1 -count=1 -timeout 600s ./...`. All packages passed; `internal/node` completed in 269.328 seconds. `go vet -p 1 ./...` and `git diff --check` passed.

Final portable builds were produced sequentially on Windows with Go 1.27.4, `CGO_ENABLED=0`, `-p 1`, `-trimpath`, `-buildvcs=false`, and stripped symbols:

| Target | File | Bytes | SHA-256 |
| --- | --- | ---: | --- |
| Windows amd64 Core | `dist/v0.5.14.2.3-final4/pornaul.exe` | 30,304,768 | `9DA1F9B6BEF914A878FEA97F8EDC63B2933C16AFD5670FE08676A9C99A20536F` |
| Windows amd64 launcher | `dist/v0.5.14.2.3-final4/PRNL.exe` | 2,039,808 | `16FD880FA1F5A66B8CB58B4C43501C6AB908B8C17646A25430C47011CAF7F57A` |
| Linux amd64 cross-build | `dist/v0.5.14.2.3-final4/pornaul-linux-amd64` | 29,786,272 | `0121AB02CEAC0AD2E13DC4209A8418196AA7E7EF2BB98F19D0FF49A005D86C7C` |
| Windows portable kit | `dist/v0.5.14.2.3-final4/PRNL-connect-windows-portable.zip` | 24,806,602 | `AA17EE794BE068B5DE372E7843F4EFC6A77D7AF3E7C1D1F798C5FAEC17F5F75B` |

The Linux binary is a cross-build, not Linux runtime validation. The user has since manually reviewed the Windows Terminal view and launched the portable launcher with four real local peers; this follow-up was reported by the user and was not repeated here. The portable archive contains 409 entries and the expected Core/launcher, Windows Terminal binaries, `.portable` marker, upstream notices/licenses, and project notices; the upstream Windows Terminal ZIP SHA-256 was checked before packaging. Direct execution of the packaging `.ps1` was denied by the workstation's PowerShell Execution Policy, which was left unchanged; the output was assembled and inspected with built-in PowerShell and `tar` commands. The earlier mixed-format clipboard safety check remains unchanged: native clipboard integration was not run because the current test cannot preserve all existing Windows clipboard formats. No token was viewed, exported, or copied during this stage.

The task-owned EXE and Linux output remain under ignored `dist/`. The accepted source is transferred to `main` by fast-forward; no release is made and P2P Chat remains deferred.
