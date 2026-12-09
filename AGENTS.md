# Pornaul Development Guide

## Architecture

- Keep the network core independent of any graphical user interface.
- Keep configuration parsing, persistent identity, libp2p host lifecycle, and the CLI entry point in their current separate packages.
- Keep DHT and routing discovery within the network core; use go-libp2p-kad-dht and libp2p Routing Discovery rather than custom routing protocols.
- Keep the Pornaul DHT protocol prefix and discovery namespace distinct from IPFS Amino and document changes to either value.
- Keep bootstrap peers as connection hints, not as a central authority. Ordinary nodes should continue direct peer connections if a bootstrap node disappears.
- Bound network operations with contexts and keep discovery and reconnect work cancellable. Transient bootstrap failures must not stop the process.
- Prefer the Go standard library and go-libp2p APIs over custom protocol or cryptography implementations.
- Add packages only when they have concrete functionality; do not create placeholders for planned features.
- Keep platform-specific code out unless a platform requires it. Linux and Windows are the initial targets.
- Keep `/pornaul/control/1.0.0` in `internal/control`; document changes to its JSON schema, size limit, and authentication checks in `docs/control-protocol.md`. Do not use control streams for user traffic.
- Keep role transitions in the network core. Treat Bootstrap as an entry-point declaration; any reachable peer may be an entry point. All roles use Control Protocol and discovery. Let the existing libp2p DHT AutoServer policy follow reachability independently of roles; do not replace the DHT on a Bootstrap role change. Report active roles, capabilities, reachability knowledge, and DHT service readiness separately. Preserve the libp2p host, Peer ID, and existing connections.
- Keep the local peer registry, live neighbor state, and route candidates distinct. Third-party hints remain unverified; route claims never grant transit. Bound gossip, path length, revisions, expiry, persistence, and request rates. Persist registry state per identity; restored connections and routes start unverified.
- Restore only validated, fresh registry addresses as dial hints in the libp2p Peerstore. Keep recovery retries cancellable, per-peer, backed off, and bounded in concurrency; successful authenticated direct or relayed connections alone establish live neighbor state. Do not require the original bootstrap when another saved peer is reachable.
- Keep future resource reachability results separate from peer and routing records. Do not distribute user connection history or advertise Exit service before explicit service permission and implementation; see `docs/resource-reachability.md`.
- Keep local AutoNAT observations separate from listening addresses and remote reachability claims. Treat remote claims as untrusted metadata, expire observations, and never classify loopback or private addresses as confirmed public. Do not force production reachability or enable router mapping without a separate task; see `docs/network-reachability.md`.
- Keep Circuit Relay v2 independent of Bootstrap. Relay policy is Auto by default, with explicit Enabled and Disabled overrides; Auto requires confirmed public reachability and conservative local capacity and demand checks. Use libp2p AutoRelay for reservations and verify candidate protocol support. Distinguish policy mode, active role, confirmed reservations, advertised relay addresses, direct connections, and relayed connections. Bound service resources, drain active circuits before automatic shutdown where possible, and never treat a relay candidate as proven multi-hop forwarding; see `docs/circuit-relay.md`.
- Treat public relay paths as bounded dial hints and authenticated circuits as live neighbors. An outgoing relay dial does not require a local reservation. Do not gossip loopback or private diagnostic circuit paths; use them only as local test hints. Wake bounded Recovery when new peer hints arrive or a circuit closes.
- Use libp2p DCUtR and its event tracer for direct upgrades. Treat an ordinary Direct connection and a tracer-confirmed hole-punch success as different facts. Preserve Relay as a fallback, keep diagnostic loopback behavior opt-in, and never force production reachability to make a test pass; see `docs/hole-punching.md`.

## Cross-Platform First

Linux and Windows are equal target platforms. Design every feature, architecture change, defect fix, and refactor for both from the start.

- Keep shared behavior behind common interfaces. Add separate platform-specific implementations only where an OS API requires them; do not duplicate business or network logic.
- Assess filesystem semantics, path resolution, process lifecycle, sockets, interfaces, routing, IPC, identity locks, and clipboard behavior on both platforms.
- Avoid hard-coded system paths, use portable temporary-directory APIs, account for case-sensitive and case-insensitive profile/file names, and close resources correctly on both systems.
- Do not assume Linux evidence proves Windows behavior or weaken shared security guarantees for compatibility.
- Add regression tests for affected platform behavior. Run relevant common and platform-specific tests, and cross-build Linux and Windows at architecture checkpoints.
- Cross-compilation is not native runtime evidence. Report physical Windows runtime as `NOT RUN` unless actually performed.
- Preserve the existing risk-based test policy; do not require the full suite or physical testing on both operating systems after every small change. Apply this policy to future Data Plane, Xray, VPN, and GUI work as well.

## Security and identity

- Never commit private keys, runtime state, or generated binaries.
- Never print private key material or include it in errors.
- Preserve node identity across restarts by loading the configured key file.
- Keep identity storage private on platforms that support restrictive file permissions.
- Handle filesystem, parsing, startup, and shutdown errors explicitly.

## Code and documentation

- Write source comments and project documentation in English.
- Keep public APIs small and focused on current requirements.
- Add tests for identity persistence, configuration, node startup and shutdown, peer discovery, direct connectivity, and Ping when those areas change.
- Tests that save settings, identities, registries, or profiles must redirect the platform user-config directory to a test-owned temporary directory. Never let automated tests read or modify production profiles.
- Run `gofmt` on changed Go files. Choose validation by risk and scope; do not rerun the full suite after every small change:
  - Documentation-only changes: `git diff --check` and the required Graphify freshness/update workflow.
  - Small, local behavior changes: the focused regression test(s) for the changed behavior.
  - Component changes: tests for the affected package(s).
  - New or changed concurrent shared state: targeted Race Detector tests covering the changed lifecycle and synchronization.
  - Cross-component lifecycle or IPC changes: bounded integration tests through the production API/IPC path.
  - Security, identity, or protocol changes: targeted security/replay/freshness regressions for the affected invariants.
  - Architecture acceptance or release gates: full `go test -p 1 ./... -count=1`, `go vet -p 1 ./...`, relevant Race/integration checks, and required platform cross-builds, subject to the resource limits below.
  - Add tests or validation infrastructure only where existing coverage does not already prove the required behavior. For a confirmed defect within the authorized stage, reproduce it where practical, make the smallest suitable fix, add or extend a regression test, and rerun the failing scenario. Do not defer a material confirmed defect to Freeze without a documented technical blocker.
  Record the exact commands and results. Reuse passing evidence only when it applies to the exact unchanged code; never present cached or historical evidence as a new run.
- For Connectivity Core, NAT traversal, transport selection, Recovery, and Genesis changes, follow the permanent [Laboratory-First Connectivity Validation workflow](docs/laboratory-first-validation-workflow.md). Each small network-behavior checkpoint gets component analysis, targeted tests, relevant isolated-lab scenarios and regressions, and a comparable prior-checkpoint comparison when available. Do not run the complete lab matrix after every small change. Documentation-only and non-network-behavior changes do not require Core lab experiments.
- At major NAT.2, NAT.3, and later stage checkpoints, run the expanded relevant lab regression matrix and compare stable checkpoints, then complete the full Go suite, `go vet`, required targeted Race Detector checks, and Linux/Windows builds, subject to the resource gates below. Record connection success, time, Direct/Relay outcomes, and failure categories. Verify lab-interface compile-time isolation. A lab PASS is not evidence of success on the public Internet.
- Real-world field validation is a separately authorized gate for major checkpoints. Use standard `pornaul`/`pornaul.exe`; WAN, SSH, real servers, and user devices require explicit approval for the particular run. Keep field results distinct from isolated-lab evidence and hypotheses.
- Do not implement features outside the currently authorized stage. VPN/SOCKS5, public REST APIs, GUI, Android integration, PCP, and later roadmap work require separate tasks.
- Keep the profile-local control API in `internal/localapi`: Linux Unix Domain Sockets and Windows Named Pipes only; never bind a public network listener. Scope each endpoint to one named profile and its single already-running Core instance.
- Require private local endpoint permissions, a versioned bounded JSON protocol, finite request deadlines, a small concurrent request limit, and a per-profile rate limit. Do not log request payloads, invite tokens, credentials, or private key material.
- Automation CLI commands must use the running node through local IPC. `daemon start` restores an existing named profile and remains protected by the existing identity lock; it must not create a second host or Recovery worker for that profile.
- Keep Interactive Invite v1 wire compatibility. Interactive Invite v2 separates session lifetime (90 minutes maximum), each manual action deadline (20 minutes), candidate TTL, and the existing 60-second connectivity check window. Candidate refreshes are separately signed, transcript-bound, sequenced updates; never change timestamps or already-signed messages. If no authenticated shared signaling path exists, document the extra out-of-band update exchange required.

### Connectivity validation and research harness

- For ordinary, explicitly authorized WAN validation, use the standard headless Core and existing Automation CLI/IPC directly from the local shell and the approved SSH session. Run Invite/Accept, verify the exact authenticated Peer ID and session proof, inspect connection path/transport, then test Control and Ping before Chat; exercise Recovery and diagnostics when the stage requires them and prerequisites are met. If a CLI/IPC command fails, diagnose that command's readiness, arguments, input framing/size, exit status, and sanitized stderr directly. Do not add a harness layer around a failing CLI command or expand the WAN harness without a demonstrated need.
- Use `scripts/research_harness.py` for bulk, repeatable, matched, comparative, and isolated-lab studies rather than writing one-off frameworks. It supports isolated local runs (`local-suite`, `local-v3`), checking already-running named profiles without restarting them (`existing`), bounded authorized WAN CLI scenarios (`wan`, `wan-v3`), and the existing Linux test-only throughput worker (`wan-stream`).
- Establish automated test connections through the verified production Automation CLI/IPC Invite flow in the harness. Do not write an alternative Invite parser, serializer, signature validator, or independent connection coordinator in research scripts or future application tests; pass complete Invite values through the supported CLI file/stdin interface and consume its structured JSON result.
- The harness may check bounded file framing and emit a non-authoritative summary of already-created candidate metadata, but the production Core parser remains the only semantic/signature validator; diagnostic summaries must never change the candidate set or connection decisions.
- Use temporary profile/config roots for new experiments. The `existing` mode must be read-only for profile state and must never restart the supplied Cores. Do not use production profiles for automated tests.
- Keep `existing` as the independent application-test mode: verify the supplied Peer IDs and already-authenticated connection, then test the requested protocol/application on those running Cores without creating a second Core, Host, Invite, or connection. Check the required application protocol through its existing API/IPC before measuring it. Future development-only application tests should plug into this mode; use test-only stream workers only when no ordinary application API is appropriate.
- Wait for the harness readiness conditions (IPC, listeners, initialized network monitor, stable generation); do not replace readiness with arbitrary sleeps or extend candidate TTLs. Keep Core readiness distinct from presence of usable invitation candidates.
- Require authenticated expected Peer ID, actual connection path/transport, Control, and Ping before running an application test. Report application as `SKIPPED` when connectivity was not confirmed.
- Keep machine-readable output sanitized: do not log raw Invite/Accept/Confirm/Candidate Update values, credentials, Peer IDs, full external addresses, or private identity data. Unknown errors must remain `unknown`; only map errors to a category when the actual code/message supports it.
- Respect an explicit per-task WAN attempt budget across separate invocations; each mode's `--attempts` is only a per-invocation cap. Do not repeat a WAN attempt after setup failure unless the authorized budget allows it. `wan-stream` uses test-only code and is not a production protocol.
- When a task explicitly authorizes WAN validation and supplies access instructions, Codex may execute the approved scenario without asking the user to type each CLI command. Resolve the SSH alias locally and match host, restricted user, port, and identity selection to the supplied instructions; verify the account on the approved device. Use only the named devices, task-owned temporary profiles, and the authorized attempt budget. The reviewed built-in non-Russian External STUN catalog is an allowed on-demand connectivity mechanism for an otherwise authorized test; Russian providers require a separate explicit opt-in, and arbitrary providers, gateway probes, scans, and unrelated endpoints remain out of scope. Never use sudo or other accounts/servers, or stop or modify user processes, profiles, identities, firewall, or routes. Request user participation only for unavailable authorized access, physical actions, required UI review, a major architecture checkpoint, or additional approval for a new/potentially dangerous action. Existing approval remains limited to its stated scope; this workflow itself grants no WAN authorization.

- Standard Pornaul CLI defaults keep internal PRNL STUN in Auto mode and enable External STUN Auto fallback. External requests are on demand when the current eligible internal candidate set is insufficient, use the existing bounded sequential probe budget and cooldowns, and stop before another provider probe when a sufficient internal invite candidate appears. External observations remain unverified and do not establish reachability. Russian catalog/custom providers are excluded unless `-external-stun-allow-russian` is explicitly set; `-external-stun-deny-russian` takes precedence. Users can turn the fallback off with `-external-stun-mode disabled`. Existing saved per-profile choices are preserved. Explain that an external STUN operator sees the request's source public IP/UDP endpoint and timing; no Peer ID or PRNL/application payload is sent in the Binding request. Do not include those endpoint observations in logs or reports unless required and sanitized.
- For authorized persistent Linux WAN research, fetch the exact allowed branch/tag over Git, verify the full checkpoint is contained in that ref, checkout the exact SHA in a task-owned remote repository, and build standard `pornaul` natively. Store binaries under the full commit SHA and reuse only after verifying SHA-256 plus Go `vcs.revision` and `vcs.modified=false`. Reuse the restricted account's existing Go module/build caches; keep temporary build data on persistent disk and enforce the documented RAM/CPU/disk gates. Avoid transferring compiled binaries over SSH; do so only when Git/native build is technically unavailable and the task explicitly permits that necessity. Manage test Cores and sessions with the ordinary headless Automation CLI over local IPC. Keep temporary profiles under per-run task-owned directories. Cleanup may remove only that run directory after its Cores stop; preserve the research repository, SHA-keyed builds, and Go caches.
- Stop only harness-owned processes and remove only task-owned temporary profiles/artifacts. Preserve user profiles, identities, registries, persistent Go caches, and unrelated processes.
- For harness checks, run Python with `-B` to avoid `__pycache__`; use disk-backed task-owned temp storage and existing Go caches. Stage instructions and reusable commands are documented in `docs/automated-test-infrastructure-v0.5.16.1.md`.

## Resource discipline

- Check free space on every filesystem used by the build or tests before resource-intensive work. Do not start resource-intensive builds when the relevant disk filesystem has less than 5 GB free; stop work if space becomes critically low.
- Check RAM, swap, and tmpfs usage before resource-intensive work. Reduce Go compilation and test parallelism when these resources are constrained.
- Reuse the existing persistent Go build cache and module cache reported by `go env GOCACHE GOMODCACHE GOPATH`. Do not create a new GOPATH or duplicate module/build caches in `/tmp` for each run.
- Do not place persistent Go caches on a memory-backed `/tmp`. Check `GOTMPDIR` and `TMPDIR` before changing temporary build locations.
- Do not automatically clear persistent Go caches; doing so forces a full dependency rebuild.
- Remove only temporary binaries and test/build directories created for the current task after verification. Never remove identity keys, configuration, source files, user data, or another project's artifacts.
- Use one deliberate output path for temporary binaries and remove it after verification; do not accumulate duplicate build outputs.
- Run cross-compilation at the end of a development stage, not after every small interface change. Run the Race Detector when a change introduces a concrete concurrency risk or at a required stage gate, not after every edit.
- Measure cache and artifact sizes before cleanup; obtain permission before deleting shared caches or any data whose ownership or purpose is unclear.

### Windows development environment

- Before resource-intensive work, check free space on every Windows drive used for source, caches, temporary files, and outputs. Keep at least 5 GB free on each relevant filesystem.
- Check available physical memory and paging-file usage before builds or tests. When memory is constrained, set GOMAXPROCS=1, use Go's -p 1 flag, and set a conservative GOMEMLIMIT based on currently available memory; do not run builds, tests, vet, or cross-compilation concurrently.
- Reuse one persistent Go cache setup. Check go env GOCACHE GOMODCACHE GOPATH before changing paths. The standard per-user locations are %LOCALAPPDATA%\go-build for GOCACHE, %USERPROFILE%\go for GOPATH, and %USERPROFILE%\go\pkg\mod for GOMODCACHE.
- Set CGO_ENABLED=0 for portable Windows builds unless a task explicitly requires CGO.
- Use a task-owned output path and verify that it does not already exist before writing a binary. Never overwrite user binaries, profiles, identity keys, or runtime state.
- Keep generated binaries, build outputs, and temporary files outside user profile data directories where practical; keep Go caches in the configured persistent locations. Remove only artifacts created for the current task after verification.

## Terminal frontend

- Keep the Bubble Tea and Lip Gloss terminal frontend in `internal/tui`; do not import terminal UI libraries from the network core.
- Keep topology drawing, animation, layout, selection, and screen styling in one shared cross-platform renderer for Linux and Windows. Add platform-specific code only for terminal capabilities or operating-system APIs; do not create a Windows-only design. Preserve Linux Unicode and Braille rendering, with ASCII fallback only where needed.
- Keep no-argument TTY startup in the interactive startup wizard; explicit CLI flags bypass it and headless runs never open it.
- Keep keyboard navigation primary and manual commands opt-in. Settings may toggle only implemented runtime roles; startup configuration remains read-only. Preserve peer and route selection across snapshots.
- Persist only confirmed startup settings in the user config directory. Never persist identity key material there; reuse the configured identity path.
- Keep headless operation available for non-interactive servers and redirected input/output.
- Keep the dashboard and command text in English, maintain resize behavior, and distinguish peerstore/routing knowledge from active connections.
- Keep peer numbering stable within one process, event history bounded, background UI operations context-cancellable, and all peer pings on libp2p Ping.
- Keep automation and diagnostics independent of PTY and clipboard. Invite input must accept a complete value from a file or stdin; token exports must not overwrite existing files.
- Recommend Windows Terminal for Windows TUI development and visual review. Preserve basic classic Console Host operation with ASCII fallback; the full Unicode/Braille design is shared with compatible Windows and Linux terminals.

## Backward Connectivity Compatibility

- At every major Connectivity Core, NAT traversal, transport selection, Recovery, or Genesis checkpoint, preserve established working connection methods when adding new capabilities. New strategies are additive; they must not silently disable, replace, or starve existing Direct, Relay, DCUtR, entry-point, or Recovery paths.
- Compare the candidate checkpoint with the preceding stable freeze using the same supported test matrix. For cross-version acceptance, test both software-version placements and both Interactive Invite initiator directions where the pair supports them. Require authenticated Peer ID, completed session proof, Direct/Relay classification, Control, Ping, Chat, and Recovery checks appropriate to the stage.
- Keep the previous stable binaries and source reference available for comparison and rollback until the new checkpoint passes its separately approved validation gate. Stop and document any lost previously working path before accepting the checkpoint. An intentional compatibility break requires separate explicit review and a migration/rollback plan.
- Current NAT.2 compatibility record: the matched mixed-version Direct-only matrix is 3/4, not a full PASS. NAT.2 Ubuntu Invite → Freeze R2 Arch did not establish an authenticated path; Relay was disabled for that matrix. Carry this cell and the separately observed legacy Freeze R2 responder-state overwrite after a late retry into the mandatory NAT.8.2 Grand Challenge. Do not alter Freeze R2 or imply that this deferred matrix has passed; see `docs/nat-2-wan-incident.md` and `docs/roadmap.md`.

## Third-party dependencies and licensing

- When adding or updating any Go dependency, update `THIRD_PARTY_NOTICES.md` with the resolved version, upstream author/copyright holder, official repository, license, and Pornaul purpose.
- Verify metadata against the exact resolved module version's original `LICENSE`, `COPYING`, `NOTICE`, and module metadata. Do not guess license or authorship information.
- Copy applicable upstream license and NOTICE files verbatim into `LICENSES/`, preserving copyright and required notices. Account for transitive runtime dependencies as well as direct imports.
- Do not choose or add a license for Pornaul itself without a separate agreement.

## Graphify development workflow

- Graphify is an optional local development aid, not a runtime dependency. The project-local Codex skill is `.agents/skills/graphify/SKILL.md`; use it and the scoped builder `python -B scripts/graphify_project.py` only. Do not run Graphify's full-corpus extraction, URL/clone, global graph, watcher, MCP, labeling, or hosted-service commands on this repository.
- The builder reads only Git-tracked or eligible untracked Go files under `cmd/` and `internal/`, the named research-harness/builder Python files, the project-local Graphify skill, an explicit root-document allowlist, and Markdown under `docs/` except `docs/artifacts/` and this generated integration report. It rejects symlinks, out-of-root paths, oversized inputs, and high-confidence secret patterns. `.graphifyignore` is additional defense, not the scope boundary. User profiles, keys, credentials, registry/runtime state, logs, archives (including `docs.zip`), binaries, build outputs, caches, virtual environments, temporary data, and pre-existing Graphify data are excluded.
- The supported path uses Graphify's local Go/Python AST and Markdown structural extractors, deterministic graph assembly, and local clustering. Do not use semantic/LLM extraction or send repository content to an external provider. No external telemetry/API, persistent daemon, watcher, or hook is part of this workflow.
- **Graphify-first is required** for locating an implementation, architecture/dependency/impact analysis, cross-component debugging, refactoring, stage preparation, architecture audits, and context recovery. If a current graph exists, run `python -B scripts/graphify_project.py --freshness` and use a scoped `GRAPHIFY_QUERY_LOG_DISABLE=1 graphify query "<question>" --graph graphify-out/graph.json` before broad searches or source reads. Use `path` or `explain` only for a concrete follow-up. Read only the relevant source/tests and accepted contracts after that. A simple edit to a known file/symbol may use targeted source search without graph lookup; stale/unavailable graphs also fall back to targeted source navigation after the status is recorded.
- Never load the entire graph into context or treat inferred edges as proven runtime dependencies; production source, tests, security invariants, `AGENTS.md`, and accepted architecture contracts win.
- After a logically complete change set touching indexed files, run `python -B scripts/graphify_project.py --check`, then `python -B scripts/graphify_project.py build`, then `python -B scripts/graphify_project.py --freshness`. The builder hashes current working-tree contents (including eligible untracked files), rejects unsafe scope, incrementally reuses Graphify's per-file AST cache, refreshes Markdown structure, and regenerates `graph.json`, `GRAPH_REPORT.md`, and Graphify's interactive `graph.html` from the same graph/communities. Rebuild once per completed change set, not after every save. No concurrent Graphify builds. If update fails or is incomplete, mark the graph STALE, state the exact reason, and use targeted source navigation; never present stale relationships as current.
- Task completion criteria include: implementation complete; required tests and resource-policy checks handled; documentation updated; Graphify refreshed and freshness verified whenever indexed inputs changed; and any Git checkpoint matched to the actual tree. In final reports include `Graphify used: YES/NO/NOT REQUIRED`, `Graphify update: PASS/FAIL/NOT REQUIRED`, and `Graph freshness: CURRENT/STALE/UNAVAILABLE`. If Graphify was not used for an architecture or cross-component task, explain why. If no indexed files changed, update is NOT REQUIRED.
