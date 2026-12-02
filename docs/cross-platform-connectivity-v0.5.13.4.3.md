# v0.5.13.4.3 — Cross-Platform Connectivity & Invite UX

## Scope and evidence labels

This stage started from checkpoint e14c0f660e470c19e1ea52d28c672d87e287256c on Windows 10 amd64. The implementation and local validation are recorded at source commit cf42497791e1e5decc3f4f07f3dade425bf72048 on branch feature/v0.5.13.4.3-cross-platform-connectivity-invite-ux. User observations, source findings, local validation, and WAN observations are kept separate. A STUN response is an endpoint observation, not proof that a remote peer can connect.

VPS2 is prohibited for this stage and was not used. The Pornaul VM was used for the bounded WAN checks listed below after local validation. The local SSH key path was resolved without displaying credentials; the key is encrypted and is not currently loaded into the Windows SSH agent.

## User-reported manual experiments

The user reports two successful clean-profile runs from Windows in Russia to Arch Linux in Mexico using Advanced Invite v2. Both established Direct QUIC and Ping was about 270 ms. VPS2 was absent.

The user also reports successful external STUN observation on Windows in Russia. Arch requested a fresh peer-assisted observation after an earlier Identify candidate expired; Windows replied and the later Invite used peer-assisted provenance. No additional external STUN request was observed in that sequence.

Reported failures include Arch to Windows Russia through Advanced Invite; Windows Russia to Windows Mexico through Advanced Invite on clean profiles; repeated Interactive Invite attempts between Windows peers; and Pornaul VM to Windows Russia through a peer-assisted public endpoint. Temporarily disabling the Mexico Windows firewall did not resolve that run. Interactive Invite output included `hole punching attempted; no active dial`, and one exchange outlived candidate TTL. A Linux VM user also reported that SSH clipboard copy failed because no system clipboard backend was available. These observations do not establish a firewall, socket, NAT, or platform root cause.

The preceding v0.5.13.4.2 report separately records Arch↔Pornaul VM Interactive Invite success in both directions after one-sided Advanced Invite dials timed out, with Relay and port mapping disabled and VPS2 absent. It remains path-specific evidence; reachability was Unknown and the test was IPv4-only.

## Source review and confirmed defects

- The QUIC transport and external STUN use `quicreuse.ConnManager`; STUN obtains `SharedNonQUICPacketConn` from the manager used by libp2p's QUIC listeners. The code binds Identify observations to the shared UDP socket by address family and exact local UDP port, with socket generation fixed for that host lifetime. No Windows-specific socket mismatch has been confirmed. A local regression check now compares a live Direct QUIC connection's local socket provenance with the shared STUN socket.
- `AcceptInteractiveInviteContext` previously captured its signing time before local candidate collection, which may perform bounded peer-assisted work. It now timestamps the Accept after collection and checks the remaining lifetime again before signing.
- `StartInteractiveConnection` previously derived peer addresses once and reused them through all retry rounds. It now re-filters candidate addresses before each round and checks that each participant has a candidate with sufficient residual TTL before checks begin.
- Global Control peer-hint sharing previously allowed RFC1918 and IPv6 ULA direct addresses. It now shares only public direct addresses, except explicitly enabled loopback diagnostics. This keeps local mDNS hints out of Control gossip and DHT-derived peer hints.
- Recovery and Interactive Invite use the same host and dialer. Recovery could already be attempting the same peer when an Interactive session began. Recovery now yields that peer's in-flight attempt when the signed Interactive check starts, avoids selecting peers already under Interactive checks, and wakes again when the bounded check ends. It does not create a second Recovery worker or alter libp2p dial backoff.
- No code evidence established that Windows Firewall caused the reported failures. No firewall or system network setting is changed.

## Interactive Invite lifecycle and freshness

The exchange remains signed and transcript-bound: Invite → Accept → Confirm. Accept creation and Confirm review do not dial. The initiator's explicit `confirm` command now starts its own bounded checks while it delivers Confirm. The responder must still review Confirm and explicitly approve `connect-session` (TUI Y/Enter or the headless command). This creates overlapping attempts without a signaling service or precise command timing on both machines.

Direct attempts remain bounded to a 60-second session window, with six 7-second dial rounds and jittered waits. Native libp2p backoff and UDP black-hole suppression remain authoritative; duplicate retries stop when libp2p reports its native dial backoff. Network generation changes still invalidate signed local candidates.

External STUN candidates keep their existing 120-second TTL. Invite, Accept, Confirm/review, and connection start require at least one signed candidate on each relevant side to have 65 seconds remaining. The 65-second threshold covers the current bounded attempt schedule with a small margin. A candidate's expiry is never extended by re-signing. If a signed candidate set is too old, `session refresh` creates a new Invite and the user repeats the exchange with a new Accept and Confirm. It does not mutate the old transcript. Session status reports the latest expiry among remaining candidates, meaning at least one candidate can remain usable until that time.

## Clipboard and SSH token handling

The TUI retains only the latest generated invitation token in process memory. Advanced Invite, Interactive Invite, Accept, Confirm, and standard Connect Links share this behavior. A clipboard failure now points to explicit commands:

```text
invite show latest             # TUI: scroll with PgUp/PgDn or arrows; close with Esc
invite export latest <path>
```

Headless mode supports the same commands. Token display is explicit; token export creates a new file and refuses to overwrite an existing file. File mode is requested as `0600` where the operating system supports it; on Windows, access control follows the destination directory's inherited ACL. Tokens are not written automatically to application logs, profile files, or registry state. A user who explicitly displays a token may still expose it to terminal or SSH scrollback.

OSC 52 was considered but not added: terminal and SSH clipboard support cannot be inferred reliably here, and explicit show/export works even when terminal clipboard escape sequences are unsupported. Existing system clipboard copy remains available as the first option.

## LAN Discovery

`-lan-discovery` opts into libp2p mDNS using the service name `_pornaul-connect._udp`; it is disabled by default. The implementation uses libp2p's in-module mDNS service ([API documentation](https://pkg.go.dev/github.com/libp2p/go-libp2p/p2p/discovery/mdns)) and the existing Recovery worker. A callback stores at most 64 peers for two minutes and at most eight candidate addresses per peer. It accepts only TCP or QUIC addresses on RFC1918/ULA subnets that match a current up local interface; loopback, link-local, multicast, public addresses, unsupported transports, and mismatched peer identities are rejected.

LAN hints are held in memory, rechecked against current interfaces when used, and never written to the peer registry or shared globally. Authenticated libp2p connection setup remains the identity check. VPN adapters and multiple private interfaces are considered by subnet matching; multicast filtering, host firewalls, wireless client isolation, and OS routing can still prevent discovery or connection. No firewall or adapter setting is changed. Bluetooth, Wi-Fi Direct, and physical mesh are out of scope.

## Validation status

The Windows environment uses Go 1.27.4 windows/amd64; go.mod declares Go 1.26.0 and has no toolchain directive. Git 2.54.0 and native Windows OpenSSH are available. Persistent caches are GOPATH %USERPROFILE%/go, GOCACHE %LOCALAPPDATA%/go-build, and GOMODCACHE %USERPROFILE%/go/pkg/mod. All Go work reused these locations. Builds and tests were run sequentially with GOMAXPROCS=1, GOMEMLIMIT=450MiB, and package parallelism 1. C: remained above the 5 GB minimum, with about 11 GB free after builds; available RAM was constrained to roughly 0.5–0.8 GB during the heaviest work.

The full Windows suite passed with go test -p 1 ./... after Windows profile-isolation and platform-specific test fixes. The command package was rerun after the version update and passed. The test helpers set both APPDATA and XDG_CONFIG_HOME to a test-owned temporary directory. A later source commit added scrollable full command-output rendering to the TUI; the final branch revision is covered by the Linux validation below, but was not rerun on a Windows runtime.

Standard go vet -p 1 ./... reports two unsafeptr warnings in internal/tui/clipboard_windows.go, where Win32 GlobalLock returns unmanaged memory through uintptr. The remaining analyzers pass with go vet -p 1 -unsafeptr=false ./.... The Windows Race Detector was not run because no C compiler is installed.

The Windows amd64 candidate is dist/pornaul-v0.5.13.4.3-windows-amd64.exe (41,172,992 bytes), SHA-256 8B7C21D8A547FE0B33968A812C72DAF17D16951205D69F50EE649B6CDEE2C81C. Go build metadata records Go 1.27.4, windows/amd64, CGO_ENABLED=0, source revision cf42497791e1e5decc3f4f07f3dade425bf72048, and a clean source tree. This task-owned output path did not exist before the build.

A Linux amd64 binary was cross-compiled on Windows because the VM has no Go installation. It is 40,997,583 bytes with SHA-256 4E266B00DA99F94333ED1724D61A1A2DC70009D94BB6E0B615EAD9525BFA4E49; the transferred copy matched. No Go installation or persistent cache was created on the VM.

## Bounded WAN observations

The Windows node ran in a task-owned profile. A read-only network audit found IPv4 and IPv6 Internet routes and no firewall profile enabled at audit time; no firewall, route, adapter, or system setting was changed. With ordinary production defaults, Reachability was Unknown and Advanced Invite v2 had no eligible public candidate. Restarting with external STUN Auto and the Russian-provider deny option produced an Advanced Invite. This records successful candidate creation through the configured fallback, not inbound reachability.

The Pornaul VM ran the same cross-compiled candidate with its own task-owned profile. It had no selected IPv6 route. Startup reported finite NAT-PMP mappings as mapped but unverified; no PCP was used. QUIC startup warned that the UDP receive buffer could be raised only to 416 KiB versus the requested 7168 KiB; no sysctl was changed. The VM snapshot remained Reachability Unknown.

A fresh Windows Advanced Invite was delivered through the already-established VM TUI session. The VM verified the signature and candidate claims; after explicit approval, its initial connection failed and bounded Recovery continued. The dashboard later showed libp2p dial backoff. The TUI truncated the full dial error even at the available terminal width, so the underlying transport error was not captured. No authenticated connection, Control synchronization, or Ping was established. This result applies only to this tested Windows-to-VM path and candidate set.

A subsequent new SSH invocation failed public-key authentication because the encrypted Windows key was not unlocked in ssh-agent. The prior TUI session remained available for the attempt above. The reverse VM-to-Windows Invite path and Interactive Invite were not completed in this continuation. No VPS2 access or Russian STUN provider use occurred.

## Profile isolation incident

An initial Windows package test run set XDG_CONFIG_HOME but not APPDATA. Windows Go code used APPDATA and may have written or updated the active-profile marker and test settings under %APPDATA%/pornaul. Those profile contents were not read, backed up, restored, or deleted, so the exact changes cannot be established. Later test helpers set both environment variables to a test-owned temporary directory. The user should review the active profile before relying on it.

## Remaining evidence and limits

- Cross-platform WAN validation is incomplete: the reverse Invite direction and Interactive Invite were not run in this continuation because the SSH key is encrypted and not unlocked in the current agent.
- No confirmed public reachability, WAN DCUtR success, Relay reservation/fallback, IPv6 ingress, or broad NAT/CGNAT behavior was established.
- The direct dial failure's full libp2p error was truncated by the TUI output renderer; no root cause is claimed.
- The user's prior Windows/Russia and Arch/VM observations remain path-specific and do not establish general behavior.
- The reported one-hour cold-start recovery case, long-term recovery, and physical Windows/Russia behavior remain unverified by this stage.
- PCP, firewall/router changes, VPS2, and Russian STUN providers remain out of scope.

## Final checkpoint audit — 2026-12-02

The transferred branch was reviewed against `e14c0f660e470c19e1ea52d28c672d87e287256c`. It contains the implementation and documentation commits from this stage and the final TUI diagnostics rendering fix at `4c4432c46dd56c27a57f62fa321a38cdaa5ce444`. The worktree was clean before this audit. The TUI fix keeps all command output in the Overview scroll area and hard-wraps long diagnostic lines instead of truncating them.

On that final source revision, the following checks passed on Linux with the persistent Go caches and constrained parallelism:

- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -count=1 -timeout 600s ./...`
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 ./internal/node -run 'Test(InteractiveCheckCancelsRecoveryDialForSamePeer|LANDiscoveryFiltersToPrivateAddressesOnLocalSubnets|LANDiscoveryRejectsPeersWithoutMatchingLocalSubnet|ExpiredLANHintIsRemovedBeforeRecoveryDial)$' -count=1 -timeout 180s`
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./...`
- `git diff --check`

The latest successful Windows-to-Pornaul-VM Interactive Invite WAN result is **not present** in the transferred documentation. The current v0.5.13.4.3 VM attempt accepted the Windows-signed candidate but did not establish an authenticated connection, Control synchronization, or Ping; the report says the reverse direction and Interactive Invite were not completed. The separate v0.5.13.4.2 Arch-to-VM and VM-to-Arch Interactive Invite successes are not Windows-to-VM evidence. No WAN experiment was repeated during this audit, and no result is inferred.
