# v0.6.3 Symmetric Xray Runtime

Date: 2026-12-07

Branch: `feature/v0.6.3-symmetric-xray-runtime`

Starting checkpoint: `d0fc766a04cdf4eb2ba347dbc1d3d9dc06719d6a`

Connectivity Core freeze: `dd15c464bc5693af804ea28807507bbe30efd2a8`

## Result

The profile-owned Data Plane is now integrated with the existing `Node` lifecycle. A Node creates one symmetric Xray adapter lazily after an explicit start command. Client and server inbounds run in one Xray process. The existing libp2p Host, Peer ID, Recovery, DHT, Control, Chat, and Automation IPC owners remain unchanged.

Data Plane failures stay isolated from the Connectivity Core. Missing Xray, version mismatch, invalid generated config, startup failure, and an unexpected child exit are reported in separate Data Plane status. They do not close the Host or stop discovery, Control, DHT, Recovery, Ping, Chat, or the profile-local Automation IPC endpoint.

## Runtime configuration and boundaries

- The HTTP client inbound and VLESS server inbound bind only to `127.0.0.1`. Each profile receives automatically reserved loopback ports and a fresh synthetic VLESS credential.
- The generated configuration puts a blackhole outbound first as the default. The client inbound has one explicit route to its VLESS outbound, which points only to that same runtime's loopback server inbound.
- A normal Node runtime does not configure an allowed server destination port. Its VLESS server inbound therefore falls through to the blackhole default. The internal synthetic integration constructor can authorize a supplied local test port only, with an exact `127.0.0.1/32`, TCP, and port restriction on the `freedom` outbound. The local HTTP request/response test uses that constructor.
- No public listener, WAN routing, SNI selection, TUN, OS route/DNS/firewall change, internet Exit, multi-hop, or service authorization is implemented. The local HTTP proxy has no user credential and is reachable only from the same machine through loopback; it is a development runtime, not a production service.
- Configuration and synthetic credentials remain in the adapter-owned temporary directory. Runtime status does not expose config, credential, endpoint, file path, subprocess output, or private key data.
- Startup validation and readiness checks are bounded. The start request context bounds validation/startup, while a longer-lived Node context owns the running child. Node shutdown cancels the owner context and then performs bounded stop/reap/cleanup. A stop/restart reuses the profile's single adapter; it does not create a second process.
- The executable is discovered from `PATH` by default, or through the internal `Options.XrayExecutablePath` injection point used for isolated tests. The exact supported version is checked before config validation and launch. Ordinary application startup neither starts nor downloads Xray.

## Automation and TUI

The existing profile-local Automation IPC protocol and server are reused. No second IPC endpoint was added and the local API protocol version is unchanged.

- `pornaul dataplane status --profile NAME` is read-only.
- `pornaul dataplane start --profile NAME` validates and starts that running profile's runtime.
- `pornaul dataplane stop --profile NAME` stops only the child owned by that profile.
- Existing `status` output also includes an additive `DataPlane` snapshot.
- The TUI Overview and Settings show runtime state, client/server state, readiness, Xray version, runtime count, and the last safe error category. Manual commands are `dataplane status|start|stop`.

The diagnostic state distinguishes `disabled`, `unavailable`, `starting`, `ready`, `stopping`, and `failed`. Missing executable and version mismatch map to `unavailable`; invalid config, startup failure, and unexpected exit map to `failed`. The count reflects only the current Node-owned child.

## Profile isolation

Each Node stores its own lazy Data Plane Core and adapter. The adapter chooses distinct ephemeral loopback listeners, owns its private generated config directory, and only signals/reaps its own child. `Node.Close` stops the Data Plane before closing the rest of the Node. Existing profile identity locking remains the authority that prevents two app instances from restoring one named profile.

Tests use generated in-memory identities, task-owned temporary registry paths, a short task-owned local API profile directory, and a task-owned Xray binary. No user profile or identity was read or modified.

## Xray version, integrity, and license review

- Upstream release: [XTLS/Xray-core v26.11.9](https://github.com/XTLS/Xray-core/releases/tag/v26.11.9), signed release tag `676eaf6`.
- Linux amd64 asset tested: `Xray-linux-64.zip`; official release SHA-256 and downloaded archive SHA-256 both equal `b651f7e1d9966ee2c1b1ee1bf8b52c72771824d3065dce96bbc8bcc19ed95f82`.
- The archive contains `xray`, `README.md`, `LICENSE`, `geoip.dat`, and `geosite.dat`. The included license is Mozilla Public License 2.0; this archive has no separate `NOTICE` file. The source repository identifies the same [MPL 2.0 license](https://github.com/XTLS/Xray-core/blob/v26.11.9/LICENSE).
- No Go dependency or redistributable binary was added to the repository. The tested archive and extracted executable stayed in a task-owned directory and were removed after validation.
- Future delivery options are: continue discovering a system-managed executable (lowest redistribution burden, but no file provenance beyond exact version); publish a separately versioned per-platform runtime component beside the app (predictable artifact and offline installation, with per-platform hash/signature and license/data-file obligations); or provide an explicitly user-initiated installer/update step (requires an authenticated manifest, hash/signature validation, rollback/update policy, and offline behavior). This stage keeps system discovery, exact version validation, no auto-download, and no redistribution. Before bundling, verify every platform archive, preserve applicable upstream license/notices and required data files, publish a trusted integrity manifest, and complete the repository's transitive licensing review.

## Validation evidence

The Linux amd64 v26.11.9 executable was downloaded from the official release asset URL in a task-owned directory, SHA-256 checked against the release metadata, and confirmed with `xray version`. No other Xray executable was used.

- `GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-v063-artifacts/go-tmp PORNAUL_XRAY_EXECUTABLE=/home/sly/.cache/prnl-v063-artifacts/xray-linux/xray go test -p 1 ./internal/dataplane ./internal/node ./internal/tui ./cmd/pornaul -count=1` — PASS; all four affected package suites passed. `internal/node` completed in 272.234 seconds.
- The four package suites above ran before adding the final Node-level unexpected-exit test and its test-only process shim. That newly added test is covered by the separate final-code normal and Race Detector runs below; the full Node package suite was not repeated after that test-only addition.
- `GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-v063-artifacts/go-tmp PORNAUL_XRAY_EXECUTABLE=/home/sly/.cache/prnl-v063-artifacts/xray-linux/xray go test -race -p 1 ./internal/dataplane ./internal/node -run 'TestSymmetricXrayLocalE2E|TestUnavailableXrayDoesNotAffectConnectivityCore' -count=1` — PASS.
- Final-code rerun: `GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-v063-artifacts/go-tmp PORNAUL_XRAY_EXECUTABLE=/home/sly/.cache/prnl-v063-artifacts/xray-linux/xray go test -race -p 1 ./internal/dataplane ./internal/node -run 'TestSymmetricXrayLocalE2E|TestUnavailableXrayDoesNotAffectConnectivityCore|TestNodeOwnsOneSymmetricXrayPerProfile' -count=1` — PASS.
- Final-code Node lifecycle regression: `GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-v063-artifacts/go-tmp PORNAUL_XRAY_EXECUTABLE=/home/sly/.cache/prnl-v063-artifacts/xray-linux/xray go test -p 1 ./internal/node -run TestUnexpectedXrayExitLeavesConnectivityCoreOperational -count=1 -v` — PASS. It starts real local Cores and Xray, forces only the test-owned Xray child to exit, then confirms Control, DHT, Ping, and Chat still work.
- Final-code lifecycle race check: `GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-v063-artifacts/go-tmp PORNAUL_XRAY_EXECUTABLE=/home/sly/.cache/prnl-v063-artifacts/xray-linux/xray go test -race -p 1 ./internal/node -run TestUnexpectedXrayExitLeavesConnectivityCoreOperational -count=1` — PASS.
- Final-code vet rerun, including the Node test shim: `GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-v063-artifacts/go-tmp go vet -p 1 ./internal/dataplane ./internal/node ./internal/tui ./cmd/pornaul` — PASS.
- The actual Xray checks passed symmetric config validation, loopback HTTP request/response, exact test-port restriction, invalid-config classification and cleanup, unexpected process-exit classification and cleanup, profile start/stop/restart, two-profile listener isolation, and Node shutdown cleanup.
- The no-Xray Node/Automation tests passed while Control state, DHT service, authenticated connection, Ping, and P2P Chat remained usable. The Automation state check used the existing local IPC server/client.
- Linux build: `GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-v063-artifacts/go-tmp go build -p 1 -o /home/sly/.cache/prnl-v063-artifacts/pornaul-linux-amd64 ./cmd/pornaul` — PASS; ELF x86-64, 43,842,683 bytes, SHA-256 `42bc200056900ebd9f3826473785796cfdfff91fa372882dd2f9e1741d3ca914`.
- Windows cross-build: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-v063-artifacts/go-tmp go build -p 1 -o /home/sly/.cache/prnl-v063-artifacts/pornaul-windows-amd64.exe ./cmd/pornaul` — PASS; PE32+ AMD64, 44,063,744 bytes, SHA-256 `e73276724e3aaf9eea8056bca894dbfc886012da406ade52b44b01697485a86d`. Physical Windows runtime: NOT RUN.
- Windows test-source cross-builds: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-v063-artifacts/go-tmp go test -p 1 -c -o /home/sly/.cache/prnl-v063-artifacts/node.test.exe ./internal/node` and the corresponding `... -o /home/sly/.cache/prnl-v063-artifacts/dataplane.test.exe ./internal/dataplane` — PASS; both outputs are PE32+ AMD64 test executables. They were not run on Windows.
- Full repository suite: NOT RUN. All four affected package suites passed before the final test-only addition, and the new Node lifecycle integration passed separately in normal and Race Detector runs. This is a scoped development checkpoint, not a release gate.
- WAN harness, SSH, STUN, external probes, TUN, OS routing/DNS/firewall changes: NOT RUN.

## Graphify

Graphify was current at task start (269 inputs) and used for scoped architecture navigation. Final workflow: `python -B scripts/graphify_project.py --check` — PASS (273 scoped inputs); `python -B scripts/graphify_project.py build` — PASS (273 files, 4,141 nodes, 11,356 edges, 193 communities; Graphify 0.9.53); `python -B scripts/graphify_project.py --freshness` — CURRENT (all 273 inputs match working-tree SHA-256).

## Remaining gates

This checkpoint proves only the local synthetic runtime integration. It does not implement production credential negotiation, explicit per-peer Exit authorization, user traffic routing, full Linux/Windows TUN, traffic loop prevention, WAN connectivity, public Exit, multi-hop, or a runtime installer. Those remain separately authorized work. Physical Windows runtime is unverified.
