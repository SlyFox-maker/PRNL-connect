# PRNL CONNECT Handoff

Prepared on 2026-12-01 after the project moved from Arch Linux to Windows; updated for the v0.5.13.4.3 implementation stage.

## Checkout and current stage

- Repository branch: `feature/v0.5.13.4.3-cross-platform-connectivity-invite-ux`.
- Checkout commit: e14c0f6, v0.5.13.4.2 External STUN Provider Diversity.
- The v0.5.13.4.2 work is a research candidate, not a production release.
- The active stage is v0.5.13.4.3 Cross-Platform Connectivity & Invite UX. User requirements and the latest manual experiment report were supplied; this branch contains the in-progress implementation.
- Preserve the preparation changes in `.gitignore`, `AGENTS.md`, and this handoff. No commits or push have been made for this stage.

## Architecture and implemented mechanisms

The network core is in internal/node and owns the libp2p host, DHT and Routing Discovery, Recovery, the per-identity peer registry, live neighbor state, route candidates, and reachability observations. Configuration and identity live in internal/config and internal/identity. The authenticated, bounded Control Protocol is in internal/control at /pornaul/control/1.0.0. The Bubble Tea and Lip Gloss terminal interface is in internal/tui and consumes core snapshots and events rather than making network decisions.

Bootstrap is an entry-point role, not a central authority or a DHT mode. All roles use discovery and the Control Protocol. The DHT remains in libp2p ModeAutoServer and follows reachability independently of role changes. Peer registry hints, authenticated live neighbors, and route candidates are separate. A route candidate does not provide multi-hop user traffic.

The current connectivity implementation includes AutoNAT v1/v2 observation, Circuit Relay v2 and AutoRelay policy, DCUtR using the libp2p tracer, bounded single-worker Recovery, persistent peer registry hints, signed Advanced Invite v2, Interactive Invite, connection coordination, peer-assisted endpoint observation, and optional external STUN. External STUN is disabled by default, is a last-resort candidate source over the shared QUIC UDP socket, and produces local observed-unverified hints rather than reachability proof.

Interactive Invite is a signed, user-mediated Invite/Accept/Confirm exchange. Existing TUI and headless commands include invite interactive, accept, confirm, session start, connect-session, session status, session refresh, and session cancel. Importing Invite or Accept alone does not dial. On this stage branch, the initiator's explicit Confirm starts its bounded checks while the responder must still review and explicitly approve `connect-session`. Tokens can be explicitly shown or exported if clipboard is unavailable.

## WAN research and manual evidence

Keep provider response, candidate creation, authenticated connection, and confirmed reachability as separate facts. A STUN response alone is not proof that another peer can dial the observed endpoint.

The v0.5.13.4.1 Genesis report records earlier limited tests involving Arch Linux, the Pornaul VM, and a clean third profile. Those runs included a finite NAT-PMP mapping, Cloudflare external-STUN fallback for one participant, a peer-assisted invitation, and one short Recovery restart. The report describes those results as observations for the tested paths only; they do not establish general NAT/CGNAT behavior or long-term recovery.


The user reports two clean-profile Advanced Invite v2 successes from Windows Russia to Arch Mexico, both Direct QUIC with Ping around 270 ms, and successful Windows external STUN followed by peer-assisted observation without another external request. Reported failures include the reverse Arch→Windows direction, Windows↔Windows Advanced Invite, repeated Windows Interactive Invite attempts with `hole punching attempted; no active dial` and candidate expiry, and Pornaul VM→Windows Russia despite a peer-assisted public endpoint. Temporarily disabling the Mexico Windows firewall did not fix that run. The Linux VM SSH clipboard had no system clipboard backend. These observations do not establish causes; details are in the [v0.5.13.4.3 report](docs/cross-platform-connectivity-v0.5.13.4.3.md).

The most recent earlier manual WAN run, in the v0.5.13.4.2 report, used fresh profiles on Arch Linux and the Pornaul VM, with VPS2 absent, port mapping disabled, and Relay disabled. A one-sided Advanced Invite dial timed out in each direction. A fresh Interactive Invite exchange then established Direct QUIC in both directions, with Control State and successful Ping. Reachability remained Unknown. The VM had no selected IPv6 route, so the run was IPv4-only. The recorded command-to-event times include manual CLI/SSH exchange time and are not pure dial durations. This result applies only to the named paths and does not generalize to other NAT or CGNAT types.

The limited provider checks recorded in the 4.2 report found valid responses from twelve endpoints on the Pornaul VM; Google timed out there but had previously answered from Arch. Those checks do not establish provider availability guarantees. No public provider requests were repeated for the catalog update.

## Known issues and validation limits

- Intermittent DCUtR integration-test instability remains a public-release blocker. A normal Direct connection must not be reported as a tracer-confirmed hole-punch success.
- WAN DCUtR, automatic Relay behavior across broader paths, broad AutoNAT behavior, IPv6 ingress, PCP, NAT profiling, and general NAT/CGNAT traversal remain unverified.
- The v0.5.13.4 WAN evidence does not establish the reported one-hour cold-start recovery case or long-term recovery.
- Earlier invite tests document limitations in cold candidate collection, candidate freshness, user-mediated delivery, and the absence of trickle updates or full ICE checks.
- Physical Windows keyboard, clipboard, profile-lock, and network behavior still needs manual confirmation. `docs/windows-portable-testing.md` has been updated for the v0.5.13.4.3 candidate.
- The v0.5.13.4.3 implementation adds freshness gates and post-collection Accept timestamps, retries only while candidates remain fresh, makes Confirm start the initiator's bounded checks, yields the same peer's Recovery attempt, filters private Control hints, and provides opt-in mDNS LAN hints and explicit token fallback/export. These changes are not yet validated by tests/builds.
- At the latest resource check, C: had 19.56 GiB free, physical RAM available was 0.48 GiB, free system virtual memory was 2.85 GiB, and the pagefile was using about 1.8 GiB of 12 GiB allocated. The persistent module cache is currently empty. Do not start compile-heavy validation at this resource level; recheck after the machine has more available memory. The stage report records the pending validation matrix.
- No v0.5.13.4.3 executable has been built yet. Create only a new task-owned output path after local tests pass; do not overwrite any existing binary.

## Windows development environment

The machine is Windows 10 Home, 64-bit, build 19045. Git 2.54.0 and the Windows OpenSSH client tools are available.

The repository declares Go 1.26.0 in go.mod and has no separate toolchain directive. Go 1.27.4 windows/amd64 was installed from the official go.dev distribution after verifying the published SHA-256 checksum. The installation is under %LOCALAPPDATA%\Programs\go, and its bin directory was added to the persistent user PATH. New terminals should resolve go; existing terminals may need to be reopened.

Persistent Go environment:

- GOPATH: %USERPROFILE%\go
- GOCACHE: %LOCALAPPDATA%\go-build
- GOMODCACHE: %USERPROFILE%\go\pkg\mod

These are the only configured Go cache locations. They were initially absent and created for this setup. No dependency download, build, test, or vet operation has been run in this Windows checkout. The module cache remains empty.

Before the Go download, C: had about 24.18 GB free. At the latest check, C: had 19.56 GiB free, physical memory was 7.24 GiB total with 0.48 GiB available, free system virtual memory was 2.85 GiB, and the pagefile was using about 1.8 GiB of 12 GiB allocated. Treat memory as severely constrained and do not start compilation until a later check shows adequate headroom. Follow the Windows resource rules in AGENTS.md: retain at least 5 GB free, run heavy operations sequentially, use GOMAXPROCS=1, -p 1, and a conservative GOMEMLIMIT when memory is low, reuse these persistent caches, and set CGO_ENABLED=0 for portable Windows builds. No C compiler is currently available for the Windows Race Detector.

## Local credentials and operating boundaries

The root files research-access.local.md and research-vps2.local.md contain real credentials. They are ignored by .gitignore along with research-*.local.md. Do not display, copy into documentation, stage, commit, or publish their contents. Their SSH instructions use Unix-style paths that may need Windows-specific path resolution before any separately authorized access.

No research machine has been contacted for v0.5.13.4.3. The Pornaul VM is permitted only for the bounded WAN matrix after local validation, with Windows SSH-key path verification and clean temporary profiles. VPS2 is prohibited for this stage. Russian STUN providers, PCP/NAT behavior profiling, Xray/Data Plane work, and push are not authorized.

## Source documents

- AGENTS.md, README.md, ARCHITECTURE.md, ROADMAP.md, and docs/roadmap.md
- docs/cross-platform-connectivity-v0.5.13.4.3.md
- docs/external-stun-providers-v0.5.13.4.2.md
- docs/genesis-connectivity-v0.5.13.4.1.md
- docs/autonomous-recovery-v0.5.13.4.md
- docs/peer-assisted-endpoint-discovery.md
- docs/interactive-invite-v0.5.13.3.md
- docs/windows-portable-testing.md
