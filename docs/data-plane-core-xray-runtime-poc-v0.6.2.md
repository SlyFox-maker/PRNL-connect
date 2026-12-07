# v0.6.2 Modular Data Plane Core and Xray Runtime PoC

Date: 2026-12-07
Branch: `feature/v0.6.2-modular-dataplane-xray-poc`
Base: `5b0a219971d4719c217e8dcc8800c9dac8b7a875`
Connectivity Core freeze: `dd15c464bc5693af804ea28807507bbe30efd2a8`

## Result

The stage adds an independent transport-neutral Data Plane lifecycle contract and a managed Xray subprocess adapter in `internal/dataplane`. It proves a local HTTP request and response through two automatically configured Xray processes while an existing loopback Connectivity Core pair continues to provide authenticated connectivity, Control, DHT, Ping, and P2P Chat when one Xray process exits.

The module is not registered with `internal/node` or the profile lifecycle. It does not redirect user traffic and does not change Connectivity Core behavior. This is a local integration proof, not a WAN or production Exit proof.

## Architecture and ownership

- `Adapter` defines transport capabilities, validation, start/stop lifecycle, snapshots, and health state without selecting a traffic carrier. A future adapter can use a libp2p stream or an independent connection; neither is required by this interface.
- `dataplane.Core` serializes lifecycle operations for one adapter. It owns no Host, Peer ID, Connectivity Core worker, or Recovery task.
- `XrayAdapter` owns one Xray child process, its bounded wait/cancellation workers, the generated private configuration directory, and cleanup of those resources. It never searches for or stops unrelated Xray processes.
- Runtime state is exposed through a credential-free `Snapshot`: adapter, pinned version, state, health, stable error category, optional process exit code, stdout/stderr byte counts, forced-stop status, and update time. Subprocess output, generated configuration, credentials, and file paths are not returned or logged.
- Startup validates the exact pinned executable and generated configuration with upstream Xray before launching it. Readiness is a bounded loopback listener check. Shutdown first requests a graceful stop, waits for a bounded interval, then terminates only the owned process and reaps it.
- Linux uses `os.Interrupt` with bounded kill fallback. Windows starts Xray in a dedicated console process group and requests `CTRL_BREAK_EVENT`, with bounded process termination as fallback. The Windows path was cross-compiled but not run on physical Windows.
- Temporary runtime directories are task-owned and private; the generated JSON file uses mode `0600`. Failed validation, process exit, context cancellation, and explicit stop all attempt cleanup. Cleanup failures retain ownership state and surface as `stop_failed`.
- `Start(ctx)` uses a profile/node lifetime context, not a short request deadline. Xray validation and startup have separate bounded deadlines.

## Xray version and license review

- Pinned upstream release: Xray `26.11.9`, release commit `676eaf66`.
- Linux x86-64 official asset: `Xray-linux-64.zip`.
- The official release metadata SHA-256 was `b651f7e1d9966ee2c1b1ee1bf8b52c72771824d3065dce96bbc8bcc19ed95f82`; the downloaded archive matched it.
- The archive contains `xray`, `README.md`, `LICENSE`, `geoip.dat`, and `geosite.dat`. The included `LICENSE` identifies Mozilla Public License 2.0; no separate `NOTICE` file is present in the archive. The binary and archive stayed in task-owned `/tmp` and are not part of the repository or a redistributed artifact.
- Xray-core was not added to `go.mod` or `go.sum`. No Go dependency was added or updated.

## Synthetic loopback configuration

`NewLocalPair` creates a client HTTP-proxy inbound plus VLESS outbound and a VLESS inbound plus `freedom` outbound in two separate runtime instances. It generates a temporary random credential and automatically allocates distinct loopback inbound ports. The only permitted server-side `freedom` exception is TCP to `127.0.0.1` on the exact local test destination port. This narrow rule is required because current Xray defaults block private destinations received from a VLESS inbound; the [upstream Freedom documentation](https://xtls.github.io/en/config/outbounds/freedom.html) describes this safety policy and explicit allow rules.

The VLESS transport uses upstream RAW configuration with transport security disabled solely for this private loopback test. The generated credentials are synthetic, kept inside the private config files, and never included in diagnostics. No user-authored JSON is involved.

## Local evidence

The actual Xray v26.11.9 executable was used. Tests confirmed:

- Upstream config validation accepts the generated pair; an intentionally invalid inbound is classified as `configuration_invalid` and its task-owned config directory is removed.
- Both Xray processes start and reach readiness. A POST carrying synthetic test bytes traverses the client HTTP proxy, VLESS connection, and server `freedom` outbound to the local HTTP service; the expected response returns to the client.
- Runtime config files are private on Linux, and the credential is not passed in process arguments. A forced unexpected exit is recorded as `process_exited`, and its runtime config is removed.
- After that exit, the existing authenticated Core peer remains connected and passes Control state, libp2p Ping, and P2P Chat checks; its DHT mode/service readiness remains unchanged.
- Cancelling the client runtime context stops the owned process, removes its config, and releases its loopback listener. The server is then explicitly stopped and its listener is released.
- The tests wait for the per-runtime cancellation watcher to exit after process failure or context cancellation. After the tests, no Xray test process or `pornaul-dataplane-xray-*` directory remained.

This local test does not establish WAN reachability, public Exit safety, production credential lifecycle, or platform-native Windows behavior.

## Validation

All Go commands ran sequentially with the persistent Go caches and low parallelism.

- `PORNAUL_XRAY_EXECUTABLE=/tmp/pornaul-v0.6.2-xray-v26.11.9-5b0a219/xray GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/dataplane -count=1 -timeout 180s` — PASS.
- `PORNAUL_XRAY_EXECUTABLE=/tmp/pornaul-v0.6.2-xray-v26.11.9-5b0a219/xray GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -race -p 1 ./internal/dataplane -count=1 -timeout 240s` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go vet -p 1 ./internal/dataplane` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go build -p 1 ./internal/dataplane` — PASS (Linux amd64).
- `GOMAXPROCS=1 GOMEMLIMIT=700MiB go build -p 1 -o /tmp/pornaul-v0.6.2-xray-v26.11.9-5b0a219/pornaul-linux-amd64 ./cmd/pornaul` — PASS; ELF x86-64, 43,696,674 bytes.
- `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=500MiB go test -p 1 -c -o /tmp/pornaul-v0.6.2-xray-v26.11.9-5b0a219/dataplane.test.exe ./internal/dataplane` — PASS; PE32+ AMD64, 39,881,216 bytes. This cross-compiles the Windows-specific adapter and its tests; it is not runtime evidence.
- `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=500MiB go build -p 1 -o /tmp/pornaul-v0.6.2-xray-v26.11.9-5b0a219/pornaul-windows-amd64.exe ./cmd/pornaul` — PASS; PE32+ AMD64, 43,933,696 bytes. The application does not yet import the standalone Data Plane module.
- `git diff --check` — PASS.
- Full Go suite — NOT RUN; the focused package tests and lifecycle Race Detector cover this scoped PoC stage.
- Physical Windows runtime — NOT RUN.
- WAN harness, SSH, STUN, firewall, DNS, route, and TUN operations — NOT RUN.

## Graphify

- `python -B scripts/graphify_project.py --check` — PASS; 269 scoped inputs (175 Go, 91 Markdown, 3 Python).
- `python -B scripts/graphify_project.py build` — PASS; `graph.json`, `GRAPH_REPORT.md`, and the generated `graph.html` were refreshed.
- `python -B scripts/graphify_project.py --freshness` — CURRENT; all 269 working-tree inputs match the graph.

## Remaining work before a usable Data Plane

The next stage has not started. Before treating this PoC as product functionality, a separately authorized stage must integrate Data Plane lifecycle with the existing Core owner, establish explicit local Exit consent and authenticated per-peer authorization, implement the required Linux and Windows TUN lifecycle with fail-closed setup and restoration, protect Core/Recovery and transport sockets from routing loops, and validate shutdown/recovery on native Windows. Stream-backed and independent connection adapters remain open design options.

No production Xray dependency, credential lifecycle, WAN transport negotiation, public Exit service, TUN, system route/DNS/firewall change, GUI, Android work, push, merge, tag, or release is included in this checkpoint.
