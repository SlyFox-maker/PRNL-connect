# v0.5.15 — Connectivity Core Feature Freeze

Status: local freeze candidate on `feature/connectivity-core-freeze`. This stage records and validates the existing architecture; it does not add network features or imply production readiness.

## Accepted v0.5.14.3 manual WAN evidence

The user reports a successful manual Arch Linux (Mexico) ↔ Pornaul VM (Russia) test through Termius. Confirmed only: no-argument launch; a direct remote peer connection; two-way text messaging; Cyrillic display; application delivery acknowledgement; and Chat TUI operation on both machines. The accepted stage record separately reports Direct QUIC over IPv4, Control and bidirectional Ping for its own prior run. No additional claim is made here about which invitation candidate won, initiation in both directions, recovery, DCUtR, Relay, broad NAT/CGNAT behavior, or physical Windows.

No WAN experiment, SSH connection or VPS2 process was used for this freeze.

## Architecture audit

The implementation map, ownership boundaries, subsystem constraints, validation level, protocol identifiers and Data Plane recommendations are recorded in [Connectivity Core Architecture](architecture/connectivity-core.md). Existing Connectivity Core protocols and namespaces were not changed. `internal/node` continues to own one libp2p Host and lifecycle; `internal/control`, `internal/coordination`, `internal/invite` and `internal/chat` remain distinct components; TUI and profile-local IPC consume the Core rather than implementing network policy.

The specific contracts frozen for this stage are:

- Network ID `pornaul-main`, schema 1; DHT prefix `/pornaul`; discovery namespace `pornaul-v0.2`.
- `/pornaul/control/1.0.0`; `/pornaul/connection-coordination/1.0.0`; `/pornaul/chat/1.0.0`.
- Advanced Invite v2 URI/schema and Interactive Invite v1/v2 remain as implemented. Candidate updates are additive signed messages; Invite v1 remains supported.
- Local IPC remains protocol version 1 and local-only. No new listener or public API was introduced.

Protocol framing, limits, authentication, freshness, replay boundaries and compatibility rules are in the architecture record and linked protocol documents. No identifier or signed payload changed.

## Internal security and privacy review

This is a bounded source-and-test review, not a formal independent security audit.

- libp2p secure connections bind a remote Peer ID to the active stream. Control, Chat and coordination handlers validate declared identities against that connection or against signed invitation keys as appropriate.
- Control and coordination messages have fixed size/time limits and bounded request/session state. Chat frames, payload, concurrent handlers, rates, deduplication and process-local history are bounded. Local IPC uses per-profile OS endpoints, bounded JSON, deadlines, concurrency and rate limits.
- Invitation signatures use the existing libp2p key API and bind the public key to Peer ID. Candidate signatures attest to the issuer's statement only; they do not prove reachability. Candidate addresses retain provenance, scope and expiry.
- User Chat content remains out of generic snapshots, Control State, DHT, Registry and routine event diagnostics. It is returned only through an explicit local history request or to the intended remote Chat handler. Invite token contents are kept out of ordinary diagnostics; explicit viewing/export remains an intentional user action.
- Identity keys, profiles, credentials and research access files are not part of the tracked tree. A committed-path and content-pattern check is part of the final validation. The project has no selected top-level LICENSE; no license is assigned by this stage.
- External STUN is subordinate to internal candidates, policy-controlled and bounded; Russian providers require separate permission. No periodic public-provider heartbeat or unnecessary PRNL metadata is intended. NAT profiles and peer-assisted observations remain local/unverified.
- No confirmed critical security or data-integrity defect was found in the reviewed paths. This statement is limited to the reviewed code and existing tests and is not a vulnerability-free claim.

Detailed open findings are in the [Known Issues register](known-issues.md).

## Lifecycle and resource review

The Host owns the cancellable Recovery worker and associated state. Services register on that Host and have bounded worker lifecycles. Chat removes its handler, cancels operations and waits for in-flight handlers/sends before Host shutdown. Coordination cancels sessions and joins its sweep worker. Port Mapping has one manager worker, finite leases, renewal/deletion, network-generation invalidation and shutdown cleanup. Local IPC closes the listener on cancellation and joins bounded handlers. Registry, event, session, candidate, deduplication and Chat histories have caps/expiry.

Existing tests include the 50-cycle circuit recovery regression and component lifecycle/cancellation checks. No new large stress or WAN test was run for this documentation-and-version freeze. Full suite and targeted race validation below are the freeze gate.

## Dependencies and licensing

`go.mod` declares Go 1.26.0 and pins go-libp2p v0.50.0, kad-dht v0.43.0, Bubble Tea v2.2.0, Lip Gloss v2.0.6, and the current direct transport/mapping dependencies. The resolved module graph contains 268 modules in this environment. No dependency was added or upgraded. `THIRD_PARTY_NOTICES.md` and `LICENSES/` are retained; their records cover the existing runtime and the optional Windows Terminal package/notice. The project's own license remains unselected. `go mod verify` is a required stage check.

No `govulncheck`, `osv-scanner` or `go-licenses` executable is installed. No additional scanner was installed and no automated vulnerability-database result is claimed. The absence of a local scanner is a limitation of this review, not evidence that dependencies have no published vulnerabilities.

## Confirmed issues and known limits

One stage metadata defect was confirmed and fixed: the displayed application version, default Core version, and help test expected v0.5.14.3. They now identify v0.5.15. No other critical defect was confirmed. The full register separates fixed defect, known limitation, unverified scenario and future improvement in [known-issues.md](known-issues.md).

Public-release blockers remain DCUtR integration instability, incomplete representative NAT/CGNAT validation, candidate-refresh usability/freshness limitations, and unverified latest-version physical Windows runtime. Data Plane blockers are missing future per-hop transport/session authorization, Transit/Exit services, resource-based egress selection, end-to-end service policy and VPN integration. None are implemented in this freeze.

## Data Plane readiness recommendation

The current one-to-one Chat stream is a bounded application proof, not a generic tunnel or multi-hop forwarding system. Keep it separate from future user-traffic transport. Before v0.6 code, define a narrow per-next-hop transport-session API and adapter lifecycle; retain Control Protocol for capability/authorization coordination only; use explicit per-hop consent, admission, deadlines, revocation and resource bounds; never put credentials or user traffic in DHT, peer gossip or generic diagnostics; preserve end-to-end protection across a relay; and let future resource routing consult separate Resource Reachability and Quality state. Details are recorded in [Connectivity Core Architecture](architecture/connectivity-core.md). No Data Plane code was added.

## Validation results

All checks below were executed sequentially with persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=384MiB`, and `-p 1` where applicable. At preflight, `/` had 22 GiB free, `/tmp` had 3.4 GiB free, available RAM was about 1.2 GiB, and swap had about 5.1 GiB free. The Go toolchain was `go1.27.3-X:nodwarf5 linux/amd64`.

| Check | Result |
|---|---|
| Formatting | `gofmt -w cmd/pornaul/main.go cmd/pornaul/help_test.go internal/node/node.go internal/node/node_test.go` passed. |
| Full Go suite | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 -count=1 -timeout 900s ./...` passed; `internal/node` took 267.277 seconds. |
| Targeted Race Detector — protocol, identity, IPC and mapping | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -race -p 1 -count=1 -timeout 480s ./internal/chat ./internal/control ./internal/coordination ./internal/identity ./internal/invite ./internal/localapi ./internal/portmapping` passed. |
| Targeted Race Detector — Core integration | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -race -p 1 -count=1 -timeout 420s -run '^(TestChatProtocolThroughRelayCircuit|TestChatIdentitySurvivesCoreRestartAndRecovery|TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure|TestRecoveryDialsCircuitWithoutOwnReservation)$' ./internal/node` passed in 190.802 seconds. The long 50-cycle stress test was not rerun. |
| Static analysis | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go vet -p 1 ./...` passed with no diagnostics. |
| Module integrity | `GOMAXPROCS=1 GOMEMLIMIT=384MiB go mod verify` reported `all modules verified`. No dependency was added or updated. |
| License and notice audit | All 120 unique external modules used by project build packages matched exact-version rows in `THIRD_PARTY_NOTICES.md`. 133 notice-linked Go license/NOTICE files matched their exact-version module-cache copies byte-for-byte; 2 separately packaged Windows Terminal license/notice files remain present and documented. No project-level license was found or selected. |
| Secret/path review | No tracked sensitive-looking filenames, private-key/API-token patterns in the tracked working tree, or matching historical Git diffs were found. Research access files, identity/profile state, registry, logs, caches and binaries remain excluded from Git. |
| Whitespace | `git diff --check` and `git diff --cached --check` passed. |
| Linux amd64 | `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=384MiB go build -p 1 -buildvcs=false -trimpath -o ./pornaul ./cmd/pornaul` passed. `file` identifies a statically linked x86-64 ELF; `ldd` reports “not a dynamic executable”. `./pornaul -h` prints `PRNL Connect v0.5.15`. Root output and versioned artifact are byte-identical. |
| Windows amd64 | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=384MiB go build -p 1 -buildvcs=false -trimpath -o dist/pornaul-v0.5.15-windows-amd64.exe ./cmd/pornaul` passed. `file`/LLVM identify PE32+ AMD64, Windows console subsystem; only `kernel32.dll` is statically imported. This is a cross-build, not a physical Windows runtime test. |

Both binaries were built from source commit `a8438d3582e2086c008a92fe07d8561e7bfbacd0`; the final documentation-only commit does not change executable code.

| Artifact | Size | SHA-256 |
|---|---:|---|
| `/home/sly/PRNL Connect/pornaul` | 42,656,468 bytes | `9ff82c17719728ed6d74f14c2291d4e11ec0a380518b465880d3bfd94aacb587` |
| `dist/pornaul-v0.5.15-linux-amd64` | 42,656,468 bytes | `9ff82c17719728ed6d74f14c2291d4e11ec0a380518b465880d3bfd94aacb587` |
| `dist/pornaul-v0.5.15-windows-amd64.exe` | 42,935,808 bytes | `119442b2b8031e79116c8e9fe4545a3974c53bfd9bd135ca6d5280730498bd65` |

`govulncheck`, `osv-scanner` and `go-licenses` were unavailable in the environment. No security scanner was installed and no vulnerability-database result is claimed. The build outputs are ignored by Git. The previous `dist/pornaul-v0.5.14.3-linux-amd64` artifact (42,623,047 bytes) was not overwritten. No physical Windows runtime test, WAN test, SSH connection, VPS2 use, or network setting change was performed.

## Stage decision

v0.5.15 is a locally validated documentation and engineering checkpoint at source commit `a8438d3` with a final documentation commit following it. It is not a public production release and does not close the known WAN, DCUtR or Windows runtime blockers. v0.5.16 is explicitly development-only throughput/stress research; it requires a separate user task and is not started by this checkpoint.
