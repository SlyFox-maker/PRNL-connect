# v0.5.14.3 — P2P Chat & Application Data Proof

Status: implementation and scoped validation completed on `feature/p2p-chat-application-data`. This is a research-stage application-data proof, not a production messenger. The stage is not merged, pushed, or released.

## Implemented scope

- Added `/pornaul/chat/1.0.0` in `internal/chat`, using the existing libp2p Host and its authenticated encrypted connections.
- Added bounded length-prefixed JSON messages and application acknowledgements. The authenticated remote Peer ID is the sender identity; sender identity is not trusted from a wire field.
- Added 4 KiB UTF-8 payload validation, a 32 KiB frame cap, deadlines, a bounded stream semaphore, per-peer/global rate limits, a bounded 30-minute deduplication cache, and process-local bounded history.
- Added Core wrappers and stream-handler shutdown before Host shutdown. Chat contents are not added to Snapshot, generic Events, Control State, Registry, DHT, or normal diagnostics.
- Advertised Chat Protocol support through the existing Control State capability/protocol declaration.
- Added a Chat TUI tab with peer selection, unread counts, history, delivery status, a separate text-composition mode, paste handling, and terminal-control sanitization. Other tabs keep their existing network behavior.
- Added `chat send`, `chat list`, and `chat history` to the existing profile-local Automation CLI. It sends through the existing IPC/Core instance; it does not start another Core or listener.
- No Go dependency, Windows portable Terminal package, or Connectivity Core mechanism was changed.

Protocol details are in [Chat Protocol 1.0](chat-protocol.md).

## Validation

| Check | Result |
|---|---|
| Chat framing, UTF-8, IDs, payload limits, deduplication, rate limits, bounded history, sanitization, close behavior | Passed: `go test ./internal/chat` |
| Direct message and application ACK between independent local libp2p Hosts | Passed over local TCP and QUIC; UTF-8 payloads and replies matched |
| Three independent local peers and conversation isolation | Passed; conversations remained keyed to the authenticated remote Peer ID |
| Circuit Relay v2-only message, Control, Ping, and relay endpoint non-termination | Passed: A↔C used only Relay circuits through B; Relay had no Chat history for either endpoint |
| Same-identity restart and existing Recovery reconnect | Passed: Peer ID and listener ports were retained by the test fixture; Chat succeeded after Recovery |
| TUI composer/navigation/paste and CLI parser/input | Passed: targeted TUI and CLI tests; an actual daemon IPC `chat.list` request returned an empty in-memory list |
| WAN Arch ↔ Pornaul VM, using temporary profiles and the existing authorized research access | Passed for this specific path: v2 Interactive Invite, Direct IPv4 QUIC, no Relay or port mapping, Ping and application messages in both directions |
| Targeted Race Detector, full Go suite, vet, Linux/Windows amd64 builds | Results recorded below after the final stage gate |

### WAN application-data proof (2026-12-03)

- Used new temporary profiles under task-owned `/tmp` directories on Arch and Pornaul VM. Each profile generated a separate identity; the normal user profiles were not read or changed. VPS2 was not used. The temporary Core processes were stopped through `daemon stop`; profile directories, invitation files, the partial transfer, and the temporary VM binary were removed afterward.
- Port Mapping and Relay were disabled on both nodes. Russian external STUN providers were explicitly denied. Arch's External STUN fallback used Cloudflare only: two minimal observations were recorded, one per available address family, both marked **observed · unverified**. The captured VM status before invitation acceptance showed zero external STUN requests; a post-connection request counter was not captured. The observed endpoints were not treated as reachability proof.
- Arch created an Interactive Invite v2, VM accepted it, and Arch imported the Accept. This required two invitation-file exchanges. The authenticated connection appeared about 47 seconds after invite creation. The exact winning invitation candidate provenance was not captured, so no claim is made that Cloudflare's observed endpoint was the candidate dialed.
- The live connection snapshots on both participants reported **Direct · QUIC · IPv4**, one Direct connection and zero Relay connections. This is evidence for this specific Arch-to-public-VM path, not a general NAT/CGNAT result. It does not demonstrate two symmetric NAT peers reaching each other or DCUtR.
- Ping succeeded in both directions at approximately 263–267 ms RTT. Arch sent a 51-byte UTF-8 Chat payload and received an application acknowledgement; VM's explicit Chat history matched it byte-for-byte. VM replied with a 41-byte UTF-8 payload, also acknowledged, and Arch's explicit history matched it byte-for-byte. Message contents were not printed in diagnostics. Delivery used `chat send` over each existing profile-local IPC endpoint; `chat history` was requested explicitly and parsed to emit only exact-match status.
- No WAN Relay, direct TCP, Recovery restart, or independent VM-initiated connection was tested in this run. Local Relay and Recovery integration are covered by the automated tests above. No Windows runtime test is implied.

### Final automated and build results

All stage-gate commands used the existing persistent Go caches and sequential resource limits (`GOMAXPROCS=1`, `GOMEMLIMIT=384MiB`, `-p 1`). The Go toolchain was `go1.27.3-X:nodwarf5 linux/amd64`; no dependency was added or changed.

| Check | Result |
|---|---|
| Targeted Chat, TUI, and Automation CLI tests | Passed: `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 -count=1 -timeout 180s ./internal/chat ./internal/tui ./cmd/pornaul` |
| Targeted Relay and same-identity Recovery integration tests | Passed: `go test -p 1 -count=1 -timeout 240s -run 'TestChatProtocolThroughRelayCircuit|TestChatIdentitySurvivesCoreRestartAndRecovery' ./internal/node` |
| Chat Race Detector | Passed: `go test -race -p 1 -count=1 -timeout 300s ./internal/chat` |
| Relay/Recovery Chat Race Detector | Passed: `go test -race -p 1 -count=1 -timeout 360s -run 'TestChatProtocolThroughRelayCircuit|TestChatIdentitySurvivesCoreRestartAndRecovery' ./internal/node` |
| Complete Go test suite | Passed: `go test -p 1 -count=1 -timeout 600s ./...`; `internal/node` completed in 266.664 seconds |
| Static analysis | `go vet -p 1 ./...` completed with no diagnostics |
| Source formatting and whitespace | `gofmt` applied to changed Go files; `git diff --check` passed |
| Linux amd64 | Passed CGO-disabled build: `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -p 1 -buildvcs=false -trimpath -o dist/pornaul-v0.5.14.3-linux-amd64 ./cmd/pornaul`; ELF x86-64, statically linked; 42,623,047 bytes; SHA-256 `9b9beb8111523a519440c6a8a3f915252dd039f2d731ed8a2234d7d75ccc045a` |
| Windows amd64 | Passed CGO-disabled cross-build: `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -buildvcs=false -trimpath -o dist/pornaul-v0.5.14.3-windows-amd64.exe ./cmd/pornaul`; PE32+ AMD64, Windows CUI, only `kernel32.dll` import; 42,905,088 bytes; SHA-256 `4d18bb606e3d3b72b4ad2cc0889aeaa4b676d68c955493d0296691bf6563f64f` |

The Windows executable is a cross-build only; it has not been launched on physical Windows in this stage. Both binaries are local ignored build artifacts under `dist/` and are not staged for Git.

Local automated tests will not be presented as proof of NAT/CGNAT traversal. WAN evidence must record the actual endpoint transport and connection kind.

## Limits

- One-to-one text only; no groups, files, voice/video, push notifications, persistent storage, offline delivery, or human-read receipt.
- Outgoing messages fail if the peer cannot be reached; Recovery remains the existing Core mechanism. The user can explicitly retry after reconnection.
- History is lost when the Core process stops.
- Relay confidentiality follows the libp2p secure circuit design; this stage does not provide a separate application-level cryptographic protocol or audit arbitrary relays.
- Native Windows runtime is not implied by a successful cross-build.
- This WAN check used one Arch-to-public-VM direct QUIC path. It does not establish general NAT/CGNAT reachability, independent cold-join behavior, recovery after WAN restart, or WAN Relay operation.

## Manual WAN preparation and Startup UX follow-up

The post-acceptance review added a Startup Wizard options step for the existing per-profile Port Mapping mode, Relay policy, External STUN mode, Russian-provider allow/deny policy, and LAN Discovery flag. Existing values are loaded when configuring a named profile and saved after confirmation. The confirm screen keeps the signed-invite reachability warning visible on compact terminal heights. Profile-local settings persistence now includes `EnableLANDiscovery`; `-profile` restores it unless an explicit `-lan-discovery` flag overrides the saved value.

Settings continues to apply Bootstrap/Relay role and Distributed/External STUN policy changes live. It now shows Port Mapping and LAN Discovery as restart-required values and directs users through `M` → select the same profile → **Configure this profile**. Those two settings are intentionally not mutated in a running Core. Relay limits, custom External STUN provider endpoints, and diagnostic switches remain CLI-only; no diagnostic controls were exposed in the ordinary wizard.

Chat behavior received targeted regression coverage for participant selection, composition cancellation, Unicode, terminal-control sanitization, application-ACK delivery, and explicit Failed status. No WAN test was repeated for this UX/configuration change. The user will perform the next manual WAN run after receiving the refreshed Linux binaries.

### Startup UX validation and manual launch

- A real no-argument TTY launch, isolated with a task-owned `XDG_CONFIG_HOME` and empty working directory, opened the Startup Wizard and exited cleanly with `Q`. This check exposed and fixed a false “identity already in use” warning on normal first launch; the conflict message remains exclusive to identity-lock recovery.
- Passed after the final source change: `GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 -count=1 -timeout 600s ./...`. `internal/node` completed in 266.617s. The focused `internal/config`, `internal/tui`, and `cmd/pornaul` tests also passed before the final CLI wizard-routing fix; the full suite passed after it. No Race Detector or `go vet` was needed because no concurrent network/core logic changed.
- Arch Linux amd64 root binary was built with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=384MiB go build -p 1 -buildvcs=false -trimpath -o ./pornaul ./cmd/pornaul`. It is a statically linked ELF x86-64, 42,657,300 bytes, SHA-256 `6f3a4d4491841c22a2dac99adb477a8459d277e8bb9899a6e1b1e2a0f47a9e19`, version `0.5.14.3`. The prior versioned `dist/pornaul-v0.5.14.3-linux-amd64` remains unchanged (42,623,047 bytes; SHA-256 `9b9beb8111523a519440c6a8a3f915252dd039f2d731ed8a2234d7d75ccc045a`).
- Pornaul VM reported `x86_64`; its existing binaries were kept untouched and identified as v0.5.11.10, v0.5.9, and v0.5.0. The current binary was transferred once by the previously used gzip-over-SSH stream into the new directory `/home/prnl-research/prnl-manual-v0.5.14.3/`, mode `0700`; the executable is mode `0700`, 42,657,300 bytes, and its SHA-256 exactly matches the Arch build above. The VM Core was not started and no VM user profile was read or modified.
- Manual launch commands:

  ```sh
  # Arch Linux, from the project root
  ./pornaul

  # Pornaul VM, from Termius
  cd /home/prnl-research/prnl-manual-v0.5.14.3
  ./pornaul-v0.5.14.3-linux-amd64
  ```

  With an existing saved profile, no-argument startup resumes it; on a first TTY launch the wizard appears. Use `M` in the dashboard, then choose the same profile and **Configure this profile** to alter startup-only settings. No WAN experiment was run as part of this follow-up. VPS2, Russian STUN, system network changes, and remote Core startup were not used.

### User-reported manual WAN acceptance

After this preparation, the user manually confirmed an Arch Linux (Mexico) ↔ Pornaul VM (Russia) WAN run through Termius. Confirmed outcomes were: no-argument application launch, a direct connection between the remote participants, bidirectional text messaging, Cyrillic rendering, application delivery acknowledgements, and Chat TUI operation on both machines. The user did not provide details for additional scenarios; this record makes no claims about transport, Relay, NAT type, recovery, throughput, or broader network coverage.
