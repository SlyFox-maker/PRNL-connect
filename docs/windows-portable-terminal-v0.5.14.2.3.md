# Windows Portable Terminal for v0.5.14.2.3

## Distribution choice

The Windows distribution is a plain ZIP kit containing `PRNL.exe` (the launcher), `pornaul.exe` (the unchanged Core entry point), and the official unpackaged Windows Terminal files in `terminal/`. The launcher is a small Go program with no added module dependencies. This kit avoids an installer, archive extraction at runtime, executable packing, and downloads during ordinary startup.

The launcher opens a new terminal window only when it receives no arguments and both standard input and output are interactive terminals. It first looks for `wt.exe` on `PATH`; if none is available or starting it fails immediately, it tries the bundled `terminal/wt.exe`. It asks Windows Terminal to open a new window and tab, use the launcher's current directory, and run the adjacent `pornaul.exe` Core.

Explicit arguments are passed directly to the Core with the current working directory and inherited standard streams. The same direct path is used for redirected or non-interactive input/output, so headless, Automation CLI, daemon, JSON, and scripted use does not start a terminal or a second launcher. If neither terminal starts, the launcher reports the error and runs the Core in its current console.

Run `PRNL.exe` by double-click for the interactive wizard. Run `pornaul.exe` directly for command-line and automation use. Keep the kit in a writable folder if the bundled terminal is used: Portable mode stores its settings and runtime state next to its executable and does not share settings with another Windows Terminal installation.

## Official Windows Terminal source

- Microsoft Learn documents the unpackaged ZIP and Portable mode at [Windows Terminal distribution types](https://learn.microsoft.com/en-us/windows/terminal/distributions). Portable mode stores settings in an adjacent `settings/` directory, is enabled with an adjacent `.portable` marker, and requires Windows 10 version 2004/build 19041 or newer. The test system is Windows 10 build 19045.
- The official [Microsoft Terminal releases](https://github.com/microsoft/terminal/releases) page marks `v1.25.3131.0` as the latest stable release. Preview `v1.26` is not used.
- The pinned x64 asset is [`Microsoft.WindowsTerminal_1.25.3131.0_x64.zip`](https://github.com/microsoft/terminal/releases/download/v1.25.3131.0/Microsoft.WindowsTerminal_1.25.3131.0_x64.zip), 12,126,938 bytes, SHA-256 `273d6f1502eca1b5bd95c43f5d4d7ec72cc503df340102f8659717e5bead3437`.
- Windows Terminal command syntax is documented at [Using command line arguments for Windows Terminal](https://learn.microsoft.com/en-us/windows/terminal/command-line-arguments). The launcher uses `-w new nt -d <working-directory> <Core path>`.
- Microsoft Terminal is distributed under MIT. The exact release-tag [`LICENSE`](https://github.com/microsoft/terminal/blob/v1.25.3131.0/LICENSE) and the archive's `NOTICE.html` are copied without editing into `LICENSES/` and into the portable ZIP. The release notice includes third-party notices for bundled components. See [Third-Party Notices](../THIRD_PARTY_NOTICES.md).

The packaging script verifies the pinned archive SHA-256 before extraction, checks for the official `wt.exe` and `WindowsTerminal.exe` files, adds the Portable marker, and refuses to overwrite its output archive. The archive is downloaded only while building the distribution, never by `PRNL.exe` at run time.

From the repository root, after building the two Windows executables into a new task-owned output directory, create the portable ZIP with:

```powershell
.\scripts\package-windows-portable.ps1 `
  -CoreExecutable .\dist\<task-output>\pornaul.exe `
  -LauncherExecutable .\dist\<task-output>\PRNL.exe `
  -OutputArchive .\dist\<task-output>\PRNL-connect-windows-portable.zip
```

The output archive must not already exist. The script checks at least 5 GB free on its temporary and output drives, verifies the pinned SHA-256 before extraction, validates key entries after packaging, and removes only its GUID-named temporary work directory.

## Produced v0.5.14.2.3 artifacts

The final task-owned output directory is `dist/v0.5.14.2.3-final4/`:

| Artifact | Bytes | SHA-256 |
| --- | ---: | --- |
| `pornaul.exe` (Windows amd64 Core) | 30,304,768 | `9DA1F9B6BEF914A878FEA97F8EDC63B2933C16AFD5670FE08676A9C99A20536F` |
| `PRNL.exe` (Windows amd64 launcher) | 2,039,808 | `16FD880FA1F5A66B8CB58B4C43501C6AB908B8C17646A25430C47011CAF7F57A` |
| `pornaul-linux-amd64` (Linux amd64 cross-build) | 29,786,272 | `0121AB02CEAC0AD2E13DC4209A8418196AA7E7EF2BB98F19D0FF49A005D86C7C` |
| `PRNL-connect-windows-portable.zip` | 24,806,602 | `AA17EE794BE068B5DE372E7843F4EFC6A77D7AF3E7C1D1F798C5FAEC17F5F75B` |

The kit contains 409 ZIP entries, including both executables, the complete pinned Terminal tree, `.portable`, `NOTICE.html`, the release license, all project `LICENSES/`, `THIRD_PARTY_NOTICES.md`, and `README.txt`. The bundled Terminal input archive was rechecked against its published SHA-256. The workstation's PowerShell Execution Policy rejected direct execution of the packaging `.ps1`; that policy was not changed. The archive was assembled and inspected with built-in PowerShell and `tar` operations instead.

## Boundaries and limitations

- The full Windows Terminal fallback is unavailable on Windows releases below build 19041. In that case an installed `wt.exe` may still be used; otherwise the Core uses the current console fallback.
- The console-subsystem launcher can briefly appear while dispatching a double-click launch. If terminal startup fails, its console remains for the Core fallback and displays a readable diagnostic.
- The bundled terminal's adjacent `settings/` folder is created on first launch. The launcher does not edit another Windows Terminal installation's settings or the system default terminal.
- This ZIP is a user-owned portable distribution, not an installer or automatic updater. New Terminal releases require a separately reviewed version and archive hash.
- The Windows Unicode/Braille visual review of this newly bundled fallback remains for the user. The renderer itself is shared with Linux; the launcher is Windows-only.
