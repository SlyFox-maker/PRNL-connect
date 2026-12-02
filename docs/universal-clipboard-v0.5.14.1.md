# v0.5.14.1 — Universal Clipboard & Invite UX

## Scope

This stage improves invite copy, export, display, and import workflows. It reuses Bubble Tea, the existing Linux and Windows clipboard backends, the existing safe invite writer, and the profile-local Automation CLI. It adds no dependency and does not change the Connectivity Core, invitation wire formats, or network mechanisms. The stage is a research candidate, not a production release.

## Copy behavior

Native clipboard copy remains the first choice and is considered successful only after PRNL reads back the exact same value:

- Windows: native Unicode clipboard API.
- Linux Wayland: `wl-copy` and `wl-paste` when the Wayland session and both commands are available.
- Linux X11: `xclip` or `xsel` when the X display and tools are available.

If native copy fails for an invitation, the TUI shows a fallback menu. Press `Y` to open the latest invitation's actions (or the local Connect Link actions on Topology), then:

| Key | Action | Result reporting |
|---|---|---|
| `C` | Retry native system clipboard copy | Success appears only after an exact readback. |
| `O` | Send the complete value using Bubble Tea's OSC 52 clipboard command | The UI says the request was queued and asks the user to paste and verify. OSC 52 has no reliable acknowledgement to the application, so PRNL never reports it as confirmed. |
| `F` | Export the latest invitation to a new file | Prompts for a path; an existing file is never overwritten. |
| `V` | Display the complete latest invitation | Requires an explicit action and warns that terminal scrollback may retain visible text. |

For regular copyable addresses, the fallback menu offers verified native copy and OSC 52. OSC 52 does not read the local clipboard. The 8 KiB limit is a conservative application bound because terminal and multiplexer limits vary; oversized values remain complete and can be exported to a file. The URI is never truncated or rewritten for OSC 52.

## SSH terminals and Termius

OSC 52 can carry clipboard writes through a compatible SSH terminal, but support depends on the client, settings, and any terminal multiplexer. Termius' public App Store release history mentions ANSI OSC 52 support, but it does not document a maximum payload size or a clipboard acknowledgement contract. That listing is not evidence that every Termius platform/version or every SSH setup accepts a particular PRNL request. See the [Termius App Store listing](https://apps.apple.com/mo/app/termius-modern-ssh-client/id549039908?platform=ipad).

The [tmux clipboard guide](https://github.com/tmux/tmux/wiki/Clipboard) describes its `set-clipboard` setting, terminal `Ms` capability, and terminal-specific enablement. A tmux or SSH layer may suppress an OSC 52 sequence; chained SSH sessions add more points where it can be filtered. Microsoft documents OSC 52 clipboard writes through PowerShell's [`Set-Clipboard -AsOSC52`](https://learn.microsoft.com/powershell/module/microsoft.powershell.management/set-clipboard?view=powershell-7.4), while still requiring terminal support. These sources show that the mechanism is available in some environments, not that a given terminal has accepted a PRNL write.

When OSC 52 is not confirmed by pasting into the destination application, use the explicit file export, copy from the TUI's requested full-token view, or Automation CLI. No remote clipboard-read request is sent, since that would expose the local clipboard contents to the remote process. Termius and physical Windows clipboard behavior were not runtime-tested for this stage.

## Import and token handling

### TUI

- `Ctrl+Shift+V` / `Ctrl+V` requests a system clipboard paste in active text fields through the native clipboard backend. Standard terminal paste events, including Bubble Tea bracketed-paste messages, are inserted as complete text.
- `invite import <path>` reads one bounded UTF-8 token file and sends it through the existing review/validation flow. Advanced Invite, Interactive Invite v1/v2, Accept, Confirm, and Candidate Update retain their existing validators and approval steps.
- `session refresh` without an ID retains the existing behavior of creating a new Invite. `session refresh <v2-session-id>` creates and copies a transcript-bound signed Candidate Update for that existing session, so it can also be viewed or exported with the same latest-invitation actions.
- File import removes at most one terminal `LF` or `CRLF` used as file framing. It rejects invalid UTF-8, embedded or repeated line endings, surrounding whitespace, and oversized input rather than silently normalizing signed content.
- `invite show latest` and `V` display the whole token only after an explicit request. Ordinary command history and diagnostic output redact token payloads.

### Automation CLI

The existing profile-local IPC protocol accepts full token inputs from a file or stdin and exports them to a new file or raw stdout. File/stdin import removes at most one final `LF` or `CRLF`; it rejects embedded/repeated line breaks, surrounding whitespace, invalid UTF-8, and over-limit input rather than changing the signed value. Example exchange:

```sh
./pornaul invite create --profile alpha --output invite.txt
./pornaul invite accept --profile beta --input invite.txt --output accept.txt
./pornaul invite connect --profile alpha --input accept.txt --output response.txt
./pornaul invite update --profile beta --input response.txt
```

For scripts, `--input -` reads stdin and `--output -` writes just the complete token and one framing newline to stdout. In raw-output mode PRNL suppresses the JSON/status response, including when `--json` is also supplied. An unsuccessful operation reports its error to stderr and does not claim a token was written. File output uses exclusive creation and mode `0600` where supported. Tokens are never written to ordinary logs; choose a file destination or a raw pipe explicitly.

Examples of raw streams:

```sh
./pornaul invite create --profile alpha --output - | ./pornaul invite accept --profile beta --input - --output accept.txt
./pornaul invite connect --profile alpha --input accept.txt --output - > response.txt
```

The Automation CLI uses the already-running local Core for the selected profile. It does not start another host or open a public listener.

## Verification

Executed checks:

- `GOMAXPROCS=1 GOMEMLIMIT=450MiB GOTMPDIR=/var/tmp/prnl-v5141/g go test -p 1 -count=1 ./...` — PASS. The existing `internal/node` integration suite took 265.994 seconds; no network behavior was changed.
- `PRNL_CLIPBOARD_INTEGRATION=1 ... go test -p 1 -run '^TestSystemClipboardRoundTrip$' -count=1 ./internal/tui` — PASS on this Wayland desktop. The integration test saved the prior clipboard value, verified an exact copy/readback, and restored the original value.
- Targeted `internal/tui`, `internal/invite`, and `cmd/pornaul` tests — PASS, including long Unicode paste, file path with spaces and Unicode, invalid/wrapped/repeated-newline input rejection, all invite-message routing, redaction, stdin framing, and raw stdout.
- Linux amd64 `CGO_ENABLED=0` build — PASS; temporary binary was removed after inspection.
- Windows amd64 `CGO_ENABLED=0` build — PASS. `llvm-readobj` identified PE32+ AMD64 and Windows CUI. The static import table contains only `kernel32.dll`; the existing native clipboard code dynamically loads `user32.dll`, a Windows system library. No third-party runtime DLL is imported.
- `git diff --check` — PASS. `go.mod`, `go.sum`, `THIRD_PARTY_NOTICES.md`, and `LICENSES/` are unchanged; no dependency was added.

Windows executable:

- Path: `dist/pornaul-v0.5.14.1-universal-clipboard-windows-amd64.exe`
- Size: 42,688,512 bytes
- SHA-256: `37c5cc46052467402d62c49f0bd0965a3111a04b082dfedc6395cf52ce6de690`
- Build: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -trimpath -buildvcs=false`; source package version is `0.5.14.1`. The Linux amd64 CGO-disabled build also passed; its temporary binary was removed.

Race Detector and `go vet` were not run: this stage changes CLI/TUI workflow code, adds no concurrent core state or network worker, and the complete test suite plus both target builds passed. Physical Termius and native Windows runtime behavior remain unverified; cross-compilation does not prove either runtime. The known DCUtR release blocker, NAT/CGNAT evidence limits, and all v0.5.14 connectivity findings are unchanged.
