# PRNL CONNECT Handoff

Updated 2026-12-02 during v0.5.13.6 NAT Behavior Profiling.

## Checkout and stage

- Current branch: `feature/nat-behavior-profiling`.
- Accepted v0.5.13.5 checkpoint is in local and remote `main` at `6fd86bb1853fd6bebc90c65f90041d955ee2e9dd`; the current feature branch starts from this revision.
- The previous `.4.4` branch had no unique commits; it was advanced from `e14c0f6` to the `.4.3` checkpoint before implementation, preserving project history.
- `.4.3` evidence is in `docs/cross-platform-connectivity-v0.5.13.4.3.md`. The audit found no successful Windows↔Pornaul VM Interactive Invite WAN result. That result was not re-tested during checkpointing.
- `.4.4` WAN validation used clean temporary profiles on Arch Linux and Pornaul VM only. Both initiation directions completed Direct QUIC, Control validation, and Ping without Relay or port mapping. Details, manual exchange counts, STUN request counts, limitations, and confirmed defects are in `docs/connection-ux-v0.5.13.4.4.md`.
- Open items carried forward: native Windows runtime and Windows↔VM WAN validation remain unverified. The earlier post-connect `peer-assisted-response-rejected` event cannot be reconstructed because the old event had no validation detail; v0.5.13.6 now records stable local rejection reasons without relaxing security validation.
- A confirmed config bug dropped the saved port-mapping policy on named-profile startup; it is fixed and covered by regression tests. A confirmed CLI bug dropped a signed candidate update returned with a failed connectivity check; the handler now preserves it, `--output FILE` exports it, and JSON without an explicit output redacts token contents.
- WAN runs used the Linux binary after the port-mapping persistence fix but before the candidate-update export fix. The latter did not change the network core; its failed-response/export path was verified through a post-fix local IPC integration test, so the full WAN run was not repeated.
- Scenario A (Arch initiated) used 9 out-of-band files: Invite, Accept, and 7 signed update deliveries before Direct QUIC connected. Scenario B (VM initiated) used only Invite and Accept. Candidate sequence stayed monotonic in the existing session and stale timestamps were never extended. A post-connect peer-assisted response was rejected and remains unexplained; this triggered the explicit external-STUN fallback path.
- Final full Go suite passed after runtime changes with `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 ./...` (exit 0).
- PCP capability probes were limited to the OS-selected default gateway on Arch Linux and Pornaul VM. Arch refused PCP UDP/5351; the VM returned an 8-byte NAT-PMP unsupported-version response to PCP v2 ANNOUNCE. No real PCP MAP request was made. No VPS2, Russian STUN, or manual network configuration was used.
- v0.5.13.5 reuses `internal/portmapping` and keeps the existing policy. PCP v2 ANNOUNCE gates PCP MAP; active PRNL IPv4 TCP/UDP listener leases are finite, at most two hours, renewed and removed through the existing manager. Fallback order is PCP → NAT-PMP → UPnP. `-port-mapping disabled` skips the manager and all mapping protocol discovery.
- The stage report is `docs/pcp-v0.5.13.5.md`. Final checks passed: full Go suite with `-p 1`, targeted port-mapping Race Detector, `go vet -p 1 ./...`, Linux amd64 and Windows amd64 `CGO_ENABLED=0` cross-builds, and `git diff --check`. Automated PCP MAP tests use fake protocol responses only; Windows runtime remains untested.
- v0.5.13.6 adds a local, in-memory bounded profiler and read-only `nat-profile --json`. Current mapping classification requires public endpoints, a matching socket/network generation, a comparable destination matrix, and samples no older than ten minutes. Filtering and asymmetric accessibility remain Unknown. Candidates retain original expiry; profiling may suggest refresh but never extends freshness. Profiling is not propagated through Control, DHT, Registry, or persisted profiles.
- v0.5.13.6 adds a bounded, local NAT behavior profile and reason-coded peer-assisted rejection diagnostics. Focused tests, the full Go suite, targeted Race Detector checks, vet, and Linux/Windows amd64 cross-builds passed. A bounded WAN run used fresh temporary profiles on Arch and Pornaul VM in both invitation directions. Both direct IPv4 QUIC attempts failed with libp2p UDP no-activity/no-active-dial errors; AutoNAT remained Unknown, no Relay or port mapping was used, and peer-assisted observations were not exercised. NAT mapping/filtering class and the old peer-assisted rejection remain unresolved. See `docs/nat-behavior-profiling-v0.5.13.6.md` for exact evidence and boundaries.
- The VM SSH parameters are recorded only in the ignored local file `research-pornaul-vm.local.md`; it is not a tracked project file. v0.5.13.6 task-owned test processes were stopped. Do not use VPS2 or Russian STUN.
- Local commits only are authorized for v0.5.13.6. Do not merge, push, publish, use VPS2, query Russian STUN, or begin v0.5.14.
- Detailed implementation, validation, and limitations are in `docs/connection-ux-v0.5.13.4.4.md`.

## Architecture baseline

The GUI-independent network core in `internal/node` owns the libp2p host, DHT and Routing Discovery, role transitions, reachability observations, one bounded Recovery worker, peer registry, live-neighbor state, and route candidates. Configuration and persistent identity remain in `internal/config` and `internal/identity`. The authenticated, bounded Control Protocol remains in `internal/control` at `/pornaul/control/1.0.0`. Bubble Tea and Lip Gloss stay in `internal/tui` and consume core snapshots and events.

Bootstrap is an entry-point declaration rather than a central authority or DHT mode. All roles use Control Protocol and discovery. Peer registry hints, authenticated live neighbors, and route candidates remain separate; route candidates do not grant transit or user-traffic forwarding. Recovery retries are cancellable, bounded, and backed off. Restored hints begin unverified.

Connectivity mechanisms include AutoNAT, Circuit Relay v2/AutoRelay policy, DCUtR with tracer events, peer-assisted endpoint observation, optional external STUN, Advanced Invite v2, Interactive Invite, connection coordination, and optional local mDNS discovery. External STUN is disabled by default and remains a last-resort local candidate source. A response or signed candidate is not proof of reachability.

## v0.5.13.4.3 checkpoint audit

The transferred branch changes were reviewed against `e14c0f6`, then checkpointed by commit `8f98810c42d90381746a3fbf6e2160aec8e0909b` and fast-forwarded to `main`. The audit preserved the user-supplied Windows↔Arch WAN evidence and noted its boundaries. The available report has no successful Windows↔Pornaul VM Interactive Invite run; the recorded VM attempt failed before authenticated Control/Ping. No result was invented or repeated during checkpointing.

## v0.5.13.4.4 implementation and WAN validation complete

- Additive signed Interactive Invite v2: maximum 90-minute session, 20-minute manual-action windows, explicit responder Accept, distinct candidate expiry, unchanged 60-second connectivity window, transcript-bound signed updates, and replay protection. Invite v1 remains supported.
- Profile-local IPC: Linux Unix Domain Socket and owner-only Windows Named Pipe. Automation commands call the existing Core and hold the existing identity lock; they do not create another host or Recovery worker.
- Non-PTY CLI covers daemon start/stop/status, status/peers/connections, connect/disconnect/ping, Invite v1/v2 exchange, session update/status/cancel/refresh, wait for peer connection, diagnostics/events, and STUN status/request.
- Local diagnostics include local and signed remote candidate provenance/freshness, network and UDP socket generations, session stage/error/backoff and Control/Ping validation, plus actual endpoints for established connections. For a failed libp2p multi-address dial, the API does not identify the individual candidate attempted; the export reports the full candidate set and underlying error without asserting an exact failed endpoint.
- IPC shutdown closes in-flight connections on cancellation and joins bounded request handlers before returning.
- Tests use isolated temporary profile/config directories and loopback-only listeners with STUN, Relay, and router mapping disabled.
- The v0.5.13.4.4 WAN validation is limited to Arch Linux↔Pornaul VM. Native Windows Named Pipe runtime and Windows↔Pornaul VM WAN validation remain open. VPS2 was not used.
- The post-fix `go test -p 1 ./...` passed with limited parallelism. New focused coverage validates profile port-mapping persistence and candidate-update delivery/redaction across local IPC.
- The EXE size reduction from 42,451,456 to 30,104,064 bytes comes from stripping debug/symbol data: Go metadata for both builds reports Go 1.27.3, Windows amd64, CGO disabled, and trimpath. The earlier PE has 15 sections including seven `.zdebug_*`/GDB sections and symbols visible to `go tool nm`; the newer PE used `-ldflags='-s -w'`, has 8 sections, and no symbols. Application dependencies, console subsystem, and system import are unchanged.
- Code fix commit: `08a6287edd22295c1fa76fb177226cc73f1ddb1d` (`fix: preserve candidate updates and profile mapping policy`). A new portable Windows build from that code commit is `dist/pornaul-v0.5.13.4.4-windows-amd64-cli-fix.exe`, 30,104,064 bytes, SHA-256 `3e743153190240d9c3d3753f5b2dd7c2994bbd53368495320ff6a4289dbda8ad`. `file` and `llvm-readobj` confirm PE32+, AMD64, Windows console subsystem; the only statically listed import is `kernel32.dll`, a Windows system library. Built with `CGO_ENABLED=0`, `GOOS=windows`, `GOARCH=amd64`, `-p 1`, `-trimpath`, and stripped symbols. This is a Linux cross-build; it is not Windows runtime validation. The original `.4.4` EXE was not overwritten.
- Code and documentation were committed locally only. No merge, push, or release was performed.

## Resource and access boundaries

Use the existing persistent Go caches from `go env`; do not create a duplicate cache in `/tmp`. Before expensive checks, require at least 5 GB free on the build filesystem and inspect RAM, swap, and tmpfs. Current checks used `GOMAXPROCS=1`, `GOMEMLIMIT=450MiB`, and `-p 1`. Keep `research-access.local.md` and `research-vps2.local.md` ignored and out of source, commits, build artifacts, and reports. This stage prohibits VPS2, Russian STUN providers, NAT Behavior Profiling, and system firewall/router changes. PCP work does not alter host or router configuration.
