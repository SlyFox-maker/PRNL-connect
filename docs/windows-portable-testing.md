# Windows Portable Test Build

This guide covers the unsigned v0.5.13.4.3 amd64 candidate on Windows 10/11. The intended task-owned artifact is `dist/PRNL-Connect-v0.5.13.4.3-windows-amd64.exe`. It must be built with `CGO_ENABLED=0` after local tests and resource checks; no artifact for this stage is recorded yet. The old v0.5.10 paths below are historical and must not be treated as current test binaries.

Build only after `AGENTS.md` resource checks pass. Use a new output path and refuse to overwrite an existing executable. The portable binary must not bundle an identity, profile, network invitation, credential, SSH value, or other user data. Distribute `THIRD_PARTY_NOTICES.md` and `LICENSES/` with a test binary. Pornaul's own license has not been selected.

## Run

Copy the executable for the computer's architecture to a writable folder and double-click it. No administrator permission or Go installation is required. The first interactive launch opens the Startup Wizard. Choose Bootstrap Node to create a network, or Peer Node and paste the full Bootstrap multiaddress. Use `Ctrl+Shift+V` or `Ctrl+V` in text fields to request a paste from the system clipboard. On Overview, select an address and press `Y` to copy its full multiaddress. Verify the copied value by pasting it into another application.

Use `Q` to stop a running node cleanly. The same Windows user profile will retain its Pornaul identity and settings under:

```text
%APPDATA%\pornaul\profiles\<profile>\
```

Do not copy `identity.key`, `network-state.json`, or the whole profile directory between test computers. Relaunching the same profile should preserve its Peer ID and preferred local UDP/QUIC port. A changed NAT mapping is still possible even when the local port remains the same.

LAN discovery is disabled by default. To test mDNS on an isolated private LAN, start both peers with `-lan-discovery`; no public Bootstrap or external STUN is needed for that local check. Interface matching and multicast restrictions can affect results. Do not change firewall or adapter settings as part of this manual procedure.

## Manual checks

For each test binary, use a dedicated profile and record the actual connection addresses and transport:

1. Double-click the executable and create or select a dedicated profile in the Startup Wizard.
2. Connect to the existing test network. Confirm the expected Peer ID, listening addresses, and peer connection type.
3. Test long multiaddress paste into the Bootstrap field with both paste shortcuts. Test address copy with `Y` and verify it in Notepad or another application.
4. Exit with `Q`, relaunch the same profile, and confirm that Peer ID and the active local UDP/QUIC port are unchanged.
5. Check that a second simultaneous process cannot use the same profile, then exit the first process and confirm the profile can be started again. Windows releases the OS file lock when its owning process exits.
6. On a LAN with no Bootstrap, start both peers with `-lan-discovery`; record whether each sees the other and whether the authenticated connection is Direct. Repeat with mDNS disabled as a control.
7. In the TUI, exercise `invite interactive` → `accept` → `confirm` → responder `connect-session`. Confirm starts the initiator's bounded checks; responder approval remains explicit. Record candidate freshness and the actual connection path.
8. Exercise `invite show latest` and `invite export latest <path>` for Advanced Invite, Interactive Invite, Accept, and Confirm. Verify no token appears before an explicit show, an existing export file is not overwritten, and clipboard failure gives usable fallback instructions. Test from a headless SSH session when available.
9. Observe automatic Recovery without manually issuing Ping, Connect, or Coordinate. Record peer details and Events before trying manual commands.

Record whether each connection is Direct or Relayed. In peer details, note `Last success` (`direct`, `coordinated-quic`, or `circuit-relay`) and the selected transport. Capture coordination, relay, DCUtR, peer-discovery, and Recovery Events. These results apply only to the tested machines and network paths; a successful run does not establish compatibility with every NAT or CGNAT.

## Verify checksums

From PowerShell in the folder containing the executable:

```powershell
Get-FileHash .\PRNL-Connect-v0.5.13.4.3-windows-amd64.exe -Algorithm SHA256
```

Compare the output with `dist/SHA256SUMS.txt` from the build package. Keep the executable and third-party notices together. Do not disable Microsoft Defender or Windows Firewall to run this test.
