# Windows Portable Test Build

The intended unsigned v0.5.10 test executables target Windows 10/11:

- `dist/PRNL-Connect-v0.5.10-windows-amd64.exe` for x64 systems.
- `dist/PRNL-Connect-v0.5.10-windows-arm64.exe` for ARM64 systems.

The amd64 executable is built. The arm64 build is pending because free disk space fell below the 5 GB threshold in `AGENTS.md` during the amd64 cross-compilation; do not distribute this as a complete two-architecture package yet. Each executable is built with `CGO_ENABLED=0` as a Windows console program. The binary does not bundle an identity, profile, network invitation, credential, SSH value, or other user data. The current amd64 package includes `THIRD_PARTY_NOTICES.md` and `LICENSES/`; distribute these notices with it. Pornaul's own license has not been selected.

## Run

Copy the executable for the computer's architecture to a writable folder and double-click it. No administrator permission or Go installation is required. The first interactive launch opens the Startup Wizard. Choose Bootstrap Node to create a network, or Peer Node and paste the full Bootstrap multiaddress. Use `Ctrl+Shift+V` or `Ctrl+V` in text fields to request a paste from the system clipboard. On Overview, select an address and press `Y` to copy its full multiaddress. Verify the copied value by pasting it into another application.

Use `Q` to stop a running node cleanly. The same Windows user profile will retain its Pornaul identity and settings under:

```text
%APPDATA%\pornaul\profiles\<profile>\
```

Do not copy `identity.key`, `network-state.json`, or the whole profile directory between test computers. Relaunching the same profile should preserve its Peer ID and preferred local UDP/QUIC port. A changed NAT mapping is still possible even when the local port remains the same.

## Manual checks

For each architecture, test on a physical Windows machine in a network different from the other participants:

1. Double-click the executable and create or select a dedicated profile in the Startup Wizard.
2. Connect to the existing test network. Confirm the expected Peer ID, listening addresses, and peer connection type.
3. Test long multiaddress paste into the Bootstrap field with both paste shortcuts. Test address copy with `Y` and verify it in Notepad or another application.
4. Exit with `Q`, relaunch the same profile, and confirm that Peer ID and the active local UDP/QUIC port are unchanged.
5. Check that a second simultaneous process cannot use the same profile, then exit the first process and confirm the profile can be started again. Windows releases the OS file lock when its owning process exits.
6. Observe automatic Recovery without manually issuing Ping, Connect, or Coordinate. Record peer details and Events before trying manual commands.

Record whether each connection is Direct or Relayed. In peer details, note `Last success` (`direct`, `coordinated-quic`, or `circuit-relay`) and the selected transport. Capture coordination, relay, DCUtR, peer-discovery, and Recovery Events. These results apply only to the tested machines and network paths; a successful run does not establish compatibility with every NAT or CGNAT.

## Verify checksums

From PowerShell in the folder containing the executable:

```powershell
Get-FileHash .\PRNL-Connect-v0.5.10-windows-amd64.exe -Algorithm SHA256
Get-FileHash .\PRNL-Connect-v0.5.10-windows-arm64.exe -Algorithm SHA256
```

Compare the output with `dist/SHA256SUMS.txt` from the build package. Keep the executable and third-party notices together. Do not disable Microsoft Defender or Windows Firewall to run this test.
