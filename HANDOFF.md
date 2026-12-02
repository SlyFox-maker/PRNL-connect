# PRNL CONNECT Handoff

Updated 2026-12-02 for v0.5.13.4.4 Connection UX & Automation CLI.

## Checkout and stage

- Current branch: `feature/connection-ux-automation-cli`.
- Base checkpoint: v0.5.13.4.3 at `8f98810c42d90381746a3fbf6e2160aec8e0909b`, already fast-forwarded to local and remote `main`.
- The previous `.4.4` branch had no unique commits; it was advanced from `e14c0f6` to the `.4.3` checkpoint before implementation, preserving project history.
- `.4.3` evidence is in `docs/cross-platform-connectivity-v0.5.13.4.3.md`. The audit found no successful Windows↔Pornaul VM Interactive Invite WAN result. That result was not re-tested during checkpointing.
- `.4.4` changes are local and remain uncommitted until the stage gate completes. No merge, push, release, PCP, or later roadmap stage is authorized.
- Detailed implementation, validation, and limitations are in `docs/connection-ux-v0.5.13.4.4.md`.

## Architecture baseline

The GUI-independent network core in `internal/node` owns the libp2p host, DHT and Routing Discovery, role transitions, reachability observations, one bounded Recovery worker, peer registry, live-neighbor state, and route candidates. Configuration and persistent identity remain in `internal/config` and `internal/identity`. The authenticated, bounded Control Protocol remains in `internal/control` at `/pornaul/control/1.0.0`. Bubble Tea and Lip Gloss stay in `internal/tui` and consume core snapshots and events.

Bootstrap is an entry-point declaration rather than a central authority or DHT mode. All roles use Control Protocol and discovery. Peer registry hints, authenticated live neighbors, and route candidates remain separate; route candidates do not grant transit or user-traffic forwarding. Recovery retries are cancellable, bounded, and backed off. Restored hints begin unverified.

Connectivity mechanisms include AutoNAT, Circuit Relay v2/AutoRelay policy, DCUtR with tracer events, peer-assisted endpoint observation, optional external STUN, Advanced Invite v2, Interactive Invite, connection coordination, and optional local mDNS discovery. External STUN is disabled by default and remains a last-resort local candidate source. A response or signed candidate is not proof of reachability.

## v0.5.13.4.3 checkpoint audit

The transferred branch changes were reviewed against `e14c0f6`, then checkpointed by commit `8f98810c42d90381746a3fbf6e2160aec8e0909b` and fast-forwarded to `main`. The audit preserved the user-supplied Windows↔Arch WAN evidence and noted its boundaries. The available report has no successful Windows↔Pornaul VM Interactive Invite run; the recorded VM attempt failed before authenticated Control/Ping. No result was invented or repeated during checkpointing.

## v0.5.13.4.4 implementation in progress

- Additive signed Interactive Invite v2: maximum 90-minute session, 20-minute manual-action windows, explicit responder Accept, distinct candidate expiry, unchanged 60-second connectivity window, transcript-bound signed updates, and replay protection. Invite v1 remains supported.
- Profile-local IPC: Linux Unix Domain Socket and owner-only Windows Named Pipe. Automation commands call the existing Core and hold the existing identity lock; they do not create another host or Recovery worker.
- Non-PTY CLI covers daemon start/stop/status, status/peers/connections, connect/disconnect/ping, Invite v1/v2 exchange, session update/status/cancel/refresh, wait for peer connection, diagnostics/events, and STUN status/request.
- Local diagnostics include local and signed remote candidate provenance/freshness, network and UDP socket generations, session stage/error/backoff and Control/Ping validation, plus actual endpoints for established connections. For a failed libp2p multi-address dial, the API does not identify the individual candidate attempted; the export reports the full candidate set and underlying error without asserting an exact failed endpoint.
- IPC shutdown closes in-flight connections on cancellation and joins bounded request handlers before returning.
- Tests use isolated temporary profile/config directories and loopback-only listeners with STUN, Relay, and router mapping disabled.
- Implementation commit: `db1cefb239096264e1d6fc5a13572d94e0f343e4`; artifact/doc checkpoint: `51b421b`. Full `go test -p 1 ./...`, targeted Race Detector, `go vet -p 1 ./...`, and source diff checks passed. Linux amd64 static ELF and Windows amd64 portable EXE builds passed from the implementation commit. The PE import table lists `kernel32.dll`; go-winio lazily loads standard Windows system libraries for ACL operations. Windows EXE SHA-256: `a9d94e8ab7956fcb66e5a2a67771336c2291dfb973304cb503ce8236b0b78b1f`.
- The current execution environment is Linux. Physical Windows Named Pipe runtime validation and Windows↔Pornaul VM WAN validation have not been performed. No `.4.4` WAN result is claimed. VPS2 was not used.

## Resource and access boundaries

Use the existing persistent Go caches from `go env`; do not create a duplicate cache in `/tmp`. Before expensive checks, require at least 5 GB free on the build filesystem and inspect RAM, swap, and tmpfs. Current checks used `GOMAXPROCS=1`, `GOMEMLIMIT=450MiB`, and `-p 1`. Keep `research-access.local.md` and `research-vps2.local.md` ignored and out of source, commits, build artifacts, and reports. This stage prohibits VPS2, Russian STUN providers, PCP, and system firewall/router changes.
