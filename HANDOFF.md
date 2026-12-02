# PRNL CONNECT Handoff

Updated 2026-12-02 for the v0.5.13.4.3 checkpoint audit and the upcoming v0.5.13.4.4 Connection UX & Automation CLI stage.

## Checkout and stage

- Branch: feature/v0.5.13.4.3-cross-platform-connectivity-invite-ux.
- Stage implementation and local validation commit: cf42497791e1e5decc3f4f07f3dade425bf72048.
- Final transferred branch revision reviewed for this checkpoint: 4c4432c46dd56c27a57f62fa321a38cdaa5ce444.
- The stage is a research candidate, not a production release. The user authorized a checkpoint-only fast-forward merge and push for v0.5.13.4.3; no tag or release is authorized.
- The detailed evidence and limitations are in docs/cross-platform-connectivity-v0.5.13.4.3.md.
- PCP and later roadmap stages have not started.

## Architecture and implemented mechanisms

The GUI-independent network core in internal/node owns the libp2p host, DHT and Routing Discovery, role transitions, reachability observations, one bounded Recovery worker, peer registry, live-neighbor state, and route candidates. Configuration and persistent identity remain in internal/config and internal/identity. The authenticated, bounded Control Protocol remains in internal/control at /pornaul/control/1.0.0. Bubble Tea and Lip Gloss stay in internal/tui and consume core snapshots and events.

Bootstrap is an entry-point declaration, not a central authority or DHT mode. All roles use Control Protocol and discovery. DHT AutoServer follows reachability independently of roles. Peer registry hints, authenticated live neighbors, and route candidates are separate; a route candidate does not grant transit or user traffic forwarding. Recovery retries are cancellable, bounded, and backed off. Restored hints begin unverified.

The existing connectivity mechanisms include AutoNAT, Circuit Relay v2/AutoRelay policy, DCUtR with tracer events, peer-assisted endpoint observation, optional external STUN, signed Advanced Invite v2, Interactive Invite, connection coordination, and optional local mDNS discovery. External STUN is disabled by default and remains a last-resort local candidate source. A response or signed candidate is not proof of reachability.

## v0.5.13.4.3 implementation

Commit cf42497 contains the cross-platform fixes and Invite UX work: live QUIC shared-socket provenance checks; mDNS transport filtering; Interactive Invite Accept timestamps taken after collection; candidate freshness checks before each dial round; explicit Confirm-started checks; yielding of same-peer Recovery attempts; filtering of private Control hints; opt-in mDNS LAN hints; and token show/export commands with create-only export behavior.

The commit also fixes Windows-specific TUI compilation/test issues and isolates config tests by setting both APPDATA and XDG_CONFIG_HOME to test-owned temporary directories. The dependency notice and license for the exact miekg/dns version are included.

The final TUI commit makes full command diagnostics scrollable and wraps long lines on Overview. The transferred Windows test record predates that rendering change; the final branch revision passed the Linux full suite, focused Race Detector coverage for Interactive/Recovery and mDNS-hint concurrency, and `go vet`, as recorded in the stage report.

## Local validation and artifact

- Go 1.27.4 windows/amd64; go.mod declares Go 1.26.0 with no toolchain directive.
- Git 2.54.0 and native Windows OpenSSH are available.
- Full Windows suite passed with go test -p 1 ./...; cmd/pornaul was rerun after the version update and passed.
- go vet -p 1 ./... reports two unsafeptr warnings at the Windows GlobalLock pointer boundary. All other vet analyzers pass with -unsafeptr=false.
- Race Detector was not run because gcc/C tooling is absent.
- Windows candidate: dist/pornaul-v0.5.13.4.3-windows-amd64.exe, 41,172,992 bytes, SHA-256 8B7C21D8A547FE0B33968A812C72DAF17D16951205D69F50EE649B6CDEE2C81C. It was built with CGO_ENABLED=0 from source commit cf42497 with vcs.modified=false.
- Linux amd64 candidate was cross-compiled on Windows because the VM has no Go installation; the transferred copy matched SHA-256 4E266B00DA99F94333ED1724D61A1A2DC70009D94BB6E0B615EAD9525BFA4E49.
- Persistent caches are GOPATH %USERPROFILE%/go, GOCACHE %LOCALAPPDATA%/go-build, and GOMODCACHE %USERPROFILE%/go/pkg/mod. Heavy work used GOMAXPROCS=1, GOMEMLIMIT=450MiB, and package parallelism 1. C: stayed above 5 GB free; RAM was low.

## WAN evidence

The user-reported Windows Russia-to-Arch Advanced Invite v2 successes, peer-assisted STUN observations, cross-platform failures, earlier Arch-to-VM Interactive Invite success, and long-outage recovery case remain path-specific evidence in the stage report.

In the current bounded run, Windows Reachability was Unknown and default Advanced Invite v2 had no eligible public candidate. External STUN Auto with Russian providers denied produced an invite. The VM had no selected IPv6 route, Reachability Unknown, and finite NAT-PMP mappings marked unverified. No PCP, firewall, route, or adapter changes were made. The VM reported a QUIC UDP receive-buffer limit warning; no sysctl was changed.

The VM accepted and verified fresh Windows Advanced Invite claims after explicit approval, but the initial connection failed; bounded Recovery continued and later reported libp2p dial backoff. No authenticated connection, Control sync, Ping, or confirmed reachability was established. The TUI truncated the full dial error, so no root cause is claimed. Reverse Invite and Interactive Invite were not completed in this continuation.

The audit found no final successful Windows↔Pornaul VM Interactive Invite WAN run in this checkout. The earlier Arch↔Pornaul VM result belongs to v0.5.13.4.2 and is not evidence for this platform pair. This missing result is documented; it was not recreated during the checkpoint review.

VPS2 was not accessed. Russian STUN providers were denied. No firewall, route, adapter, or router settings were changed. Do not infer general NAT/CGNAT behavior from these observations.

## SSH and task cleanup

The SSH key referenced by the local Pornaul access instructions exists in the Windows .ssh directory but is an encrypted OpenSSH private key. It is not loaded into the current ssh-agent; a new SSH invocation failed public-key authentication. Do not paste credentials or passphrases into chat. Unlock the key locally with the user's chosen SSH-agent workflow before continuing the remaining VM checks and remote cleanup.

The task's Windows and VM TUI nodes were asked to quit; the local candidate process count is zero and the existing remote TUI SSH session closed. The local task temp directory remains under %TEMP% (11 task files, about 41 MB), and the remote /tmp task directory may also remain. Automatic command review blocked deletion despite checking the exact task-owned path and stopped process. The Windows candidate in dist must be retained.

## Important profile isolation incident

An initial Windows package test set XDG_CONFIG_HOME but not APPDATA. Windows Go code used APPDATA and may have written or updated the active-profile marker and test settings under %APPDATA%/pornaul. The profile contents were not read, backed up, restored, or deleted, so exact changes are unknown. Later test helpers set both environment variables to a test-owned temporary directory. Review the active profile before relying on it.

## Boundaries and next work

Keep research-access.local.md and research-vps2.local.md ignored and out of reports, source, commits, and publications. Do not use VPS2, PCP, firewall/router changes, or Russian STUN providers. The v0.5.13.4.3 checkpoint may be merged and pushed under the user's latest instruction; v0.5.13.4.4 work must remain local unless separately authorized. The Windows↔Pornaul VM Interactive Invite result is absent from the available WAN evidence and was not repeated during the checkpoint audit.
