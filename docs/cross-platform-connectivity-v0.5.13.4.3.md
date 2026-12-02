# v0.5.13.4.3 — Cross-Platform Connectivity & Invite UX

## Scope and evidence labels

This stage starts from checkpoint `e14c0f660e470c19e1ea52d28c672d87e287256c` on Windows 10 amd64. The branch is `feature/v0.5.13.4.3-cross-platform-connectivity-invite-ux`. User observations below are reported evidence; source review and local test results are kept separate. A STUN response is an endpoint observation, not proof that a remote peer can connect.

VPS2 is prohibited for this stage and was not used. No remote machine has been contacted as part of the implementation work documented here. The Pornaul VM is reserved for the bounded WAN matrix only after local validation and a safe Windows SSH-key path check.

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

Validation is pending. The Windows machine has Go 1.27.4 amd64 installed from the official Go distribution; the module declares Go 1.26.0 and no `toolchain` directive. Persistent caches are configured at `%LOCALAPPDATA%\go-build` and `%USERPROFILE%\go\pkg\mod`, with `%USERPROFILE%\go` as GOPATH. The module cache is currently empty, so the first Go validation will also download the pinned modules into that persistent location. At the latest resource check C: had 19.56 GiB free, physical memory available was 0.48 GiB, free system virtual memory was 2.85 GiB, and the 12 GiB pagefile was using about 1.8 GiB. Do not start compilation at this resource level; recheck after more memory is available. Then use `GOMAXPROCS=1`, `-p 1`, and a conservative `GOMEMLIMIT`, and run heavy commands sequentially.

Targeted tests, full `go test ./...`, `go vet ./...`, Linux/Windows amd64 builds, and WAN tests have not yet been run. The target Windows executable must be created only after checking a task-owned output path does not already exist. `gcc` is not available and `CGO_ENABLED=0`, so the Windows Race Detector cannot run without a C toolchain; the stage request says not to install heavy extra tools when they are absent.

## Remaining evidence and limits

- Run targeted regression tests for candidate freshness, recovery yielding, private hint filtering, LAN address scope, clipboard fallback, create-only export, and shared QUIC socket provenance when Windows memory permits.
- Run the complete local suite and vet sequentially with constrained parallelism, then Linux and Windows amd64 builds with `CGO_ENABLED=0`.
- If resources permit, run only the authorized Windows Mexico↔Pornaul VM WAN matrix, using the same source commit and clean temporary profiles for Advanced and Interactive Invite separately. Verify SSH key path existence without printing credentials. Do not contact VPS2 or Russian STUN providers.
- Capture actual runtime multiaddresses, transport, family, candidate provenance, connection type, and Ping. Report STUN response separately from Direct connectivity.
- The user's reported paths, DCUtR integration instability, WAN IPv6, broad NAT/CGNAT behavior, long-outage recovery, and physical Windows/Russia behavior remain unverified by this stage's implementation.
