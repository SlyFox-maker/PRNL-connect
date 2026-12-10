# v0.5.16.1 — Automated Test Infrastructure Stabilization

**Status:** local development checkpoint on `feature/automated-test-infrastructure`. This is not a release. The Core version remains `0.5.15`; no dependency or wire-format change was made.

## Findings

### External STUN startup race

The first successful network-monitor poll establishes a network generation. On startup, that generation change invalidates work scoped to the previous generation and refreshes local candidates. The External STUN request counter increments immediately before the provider `Probe` call. Therefore, a zero request count in the earlier benchmark means the fallback was cancelled before reaching `Probe`; it does not mean a provider received and ignored a request.

This was not limited to the test harness. Invite creation can be called through the production Core API/Automation CLI while the initial monitor poll is still pending. Previously, candidate collection could begin in that window and lose its external fallback to the initial generation update. The minimal fix adds a cancellable readiness signal to the Core: invite candidate collection waits for the first usable network-monitor baseline, and that baseline is signalled only after the initial candidate refresh. No fixed sleep, TTL extension, reachability override, or production STUN policy change was introduced. Cancelled calls remain cancelled and cannot fall through to the local diagnostic candidate path.

### Interactive Invite parse failure

The third bounded WAN attempt used the test-only throughput agent. Its 1,516-byte invite file arrived at the VM with a matching SHA-256, and its candidate summary showed one IPv4 QUIC candidate sourced from External STUN. The VM then returned `invite-parse-error`; the agent had persisted only the coarse category `other`, not the parser's safe reason. A matching file hash proves byte-for-byte transfer, not valid framing, schema, signature, candidate state, or clock validity. The failure could not be reconstructed from the retained safe data. No specific cause is claimed.

The separate production Automation CLI Interactive Invite v2 path succeeded in both WAN initiation directions. This discrepancy leaves a test-agent-vs-production-CLI difference as an open investigation, not evidence that the production parser is faulty. The test-only error classifier now maps known parser/validation messages to bounded categories and leaves unknown errors as `unknown`; it never emits the raw URI or error text. This improves the next authorized run but does not retroactively diagnose the failed run.

## Implementation

- Added an initial network-baseline readiness signal to `internal/node`. It is closed once after the initial monitor poll and candidate refresh, and waits respect both caller and node cancellation.
- Advanced and Interactive Invite candidate creation waits for this readiness signal. Diagnostic loopback candidates are not substituted after cancellation or deadline expiry.
- Added `internal/node/network_readiness_test.go` for baseline ordering, monitor readiness, cancellation, and diagnostic fallback cancellation.
- Added bounded test-agent error categorization for Invite schema/encoding/framing/signature/expiry/freshness/session/type/network/identity and resource errors. Unknown failures remain unknown. This is test-only code; the benchmark protocol remains absent from normal Core binaries.
- Added `scripts/research_harness.py` and dependency-free helper tests. The harness uses Automation CLI and profile-local IPC for Core operations, isolated profiles for new runs, bounded readiness and cleanup, and sanitized JSONL. It also supports checking an already-running named profile pair without restarting either Core, and a single test-only WAN stream-agent run.
- Added three machine-readable result files. They contain no Peer IDs, raw invite URI, endpoint addresses, credentials, or identity material.

## Local validation

The local suite ran five sequential, isolated two-Core cycles from fresh temporary profiles. All five reached an authenticated **Direct QUIC** connection; Control synchronization, bidirectional libp2p Ping, and bidirectional acknowledged Chat passed in every cycle. Chat payloads were 3,025 bytes per direction with verified hashes. Candidate Update was skipped in each run because candidates already passed the normal freshness checks. All harness-owned cores and temporary profiles were removed; no process was left running.

A separate test-only local streaming measurement transferred 1 MiB in each direction's single-stream case over Direct TCP and QUIC and verified byte count and SHA-256. TCP measured 182.31 MiB/s (5 ms); QUIC v1 measured 81.84 MiB/s (12 ms). These are loopback measurements only. RSS was about 34.7 MiB after TCP and 37.5 MiB at the QUIC peak; goroutines fell from 129 to 123 and 138 to 131 respectively. The throughput protocol remains test-only and is not exposed by ordinary Core IPC.

The `existing` harness mode was also exercised against a separately started and already connected local Core pair. It verified the supplied identities, authenticated connections, Control synchronization, bidirectional Ping and Chat, without restarting either Core. Harness-owned profiles and processes were cleaned up.

The harness helper suite passed 8 tests. Targeted Node tests passed for the initial baseline signal, started-node readiness, cancellation behavior, and structured WAN error classification. Targeted Race Detector tests for the baseline/cancellation path passed. Existing Interactive Invite v2 parser/signature/freshness tests passed.

The first full-suite attempt exposed two stale/brittle test fixtures: the synthetic Identify observations were inserted before the newly required initial baseline, and one local API test's `t.TempDir()` path exceeded the Unix socket length limit because Go includes the long test name in that directory. The Invite fixture now waits for the baseline and asserts the active network generation; the local API fixture uses its own short temporary directory with test cleanup. These are test-only changes and do not alter runtime behavior.

## WAN validation

### Permanent authorization and execution workflow

WAN runs require explicit approval for the specific task; this document is not standing permission to connect to a real device. For ordinary approved runs, operate the headless standard Cores through production Automation CLI/IPC directly in the local shell and the approved SSH session. Sequentially perform Invite/Accept, verify expected authenticated Peer ID and session proof, inspect the actual connection path/transport, then check Control and Ping before Chat; exercise Recovery and diagnostics when required by the stage and when prerequisites are met. Diagnose a failed CLI/IPC command directly from readiness, arguments, input framing/size, exit status, and sanitized stderr; do not add wrapper layers around the command. Use the research harness for bulk, repeatable, matched, comparative, and lab scenarios. Do not extend the WAN harness unless a demonstrated requirement cannot be met by direct CLI operations or the existing harness.

Resolve SSH aliases locally first, compare host/user/port/key selection with the supplied instructions, and verify that the authenticated remote account is the restricted account on the approved device. Use only the approved devices, one explicitly scoped endpoint, task-owned profiles/identities, and the task's finite attempt budget.

Do not use sudo, another account/server, gateway checks, port scans, or unrelated network endpoints. The standard reviewed non-Russian External STUN catalog is available to an otherwise authorized WAN scenario through the normal on-demand fallback; Russian providers require a separate explicit opt-in. Do not stop or change user processes, profiles, identities, firewall, routes, or system settings. Stop on target/account mismatch, identity mismatch, missing consent, or a setup failure that exhausts the approved retry budget. Classify setup failures as `INCONCLUSIVE`/`NOT_RUN`, not as a connectivity failure. Preserve sanitized evidence and remove only task-owned temporary data. Manual participation is needed only for unavailable approved access, physical action, UI review, a major architecture checkpoint, or additional approval for a new/potentially dangerous action. Laboratory-first validation remains required and is not replaced by WAN testing or regression tests.

The `wan-v3` mode uses standard Core binaries, explicit External STUN/Relay/port-mapping settings, complete signed Invite/Accept files, exact Peer ID checks, and structured session/Control/Ping/Chat evidence. The target host is supplied explicitly and must match the resolved SSH alias. Do not store SSH host secrets or credentials in the repository or result JSONL. Use only the reviewed built-in non-Russian automatic catalog unless the task explicitly authorizes a narrower or additional provider; Russian providers require separate opt-in.

### Git-native remote Linux builds

For an explicitly authorized remote Linux build, use Git rather than transferring a compiled executable. Fetch the approved `refs/heads/...` or `refs/tags/...` ref and checkout the exact 40-character checkpoint SHA in the persistent task-owned `$HOME/prnl-connectivity-research/repository`. Verify that the SHA is contained in the fetched ref and that the detached worktree is clean. Build standard `pornaul` natively from that checkout. Transfer a binary only if Git/native building is technically unavailable and that specific workaround is permitted by the task.

The persistent root contains the source repository, `builds/<full-commit-SHA>/pornaul`, a disk-backed `go-tmp`, and individual `runs/<run-id>/config` directories. A root marker prevents accidental reuse of an unrelated directory. Temporary run directories contain only test profiles/identities and can be removed after task-owned Cores stop; the repository, SHA-keyed binaries, existing Go build/module caches, and their contents must be preserved. A cached binary is reused only after `go version -m` confirms the exact `vcs.revision`, `vcs.modified=false`, and its SHA-256 is measured. SSH commands start in the remote home directory, so explicitly `cd` into the exact detached repository before invoking Go; use the installed Go binary's absolute path when the restricted non-login shell does not include it in `PATH`. Builds use the repository's normal module graph, existing `GOCACHE`/`GOMODCACHE`, `GOMAXPROCS=1`, `GOMEMLIMIT=384MiB`, and `go build -p 1`. Check `MemAvailable`, swap, memory PSI, process pressure, and OOM counters; there is no fixed 1 GiB RAM gate. Run builds and experiments sequentially, reduce parallelism under pressure, and stop only task-owned work if pressure becomes critical. Require 5 GiB free on each source/build/cache filesystem; keep caches/build temp on persistent disk and reject tmpfs caches. Do not clear caches or change the remote toolchain automatically.

For each run, use a short task-owned `XDG_CONFIG_HOME` and short profile name/path so the resolved Unix-domain socket stays below the OS path limit. Validate this before daemon startup. Check PID and IPC readiness immediately before and after every significant CLI operation from a separate shell/SSH invocation. Record exit status and sanitized logs, check panic/fatal output and available OOM counters, and distinguish process/IPC setup failures such as `daemon_unavailable` from connectivity outcomes. Keep the local headless Core in its dedicated foreground process session while issuing CLI calls from other shell invocations; keep the approved remote wrapper detached and exit-recording. Verify survival across separate shell/SSH invocations, and treat deliberate end of the owning local session as a controlled process-lifecycle test.

Use the same Git/native-build workflow for Freeze R2, NAT.2.5, and later authorized checkpoints, selecting their exact source ref and full SHA. Record the checkpoint, build-versus-reuse, Go version, binary hash, cache reuse, and resource snapshot in sanitized task notes; never include Git credentials, raw build logs, profile identities, or invitation contents. Manage Cores through their ordinary `daemon start`/`daemon stop` and Automation CLI commands over IPC. A build/setup failure is `INCONCLUSIVE` and must be diagnosed before any WAN connectivity conclusion.

Only Arch Linux and the authorized Pornaul VM were used. VPS2 and Russian External STUN providers were not used. Port Mapping, Relay, Distributed STUN, and Hole Punching were disabled. External STUN was configured as automatic fallback with Russian providers denied; Cloudflare was the only provider queried.

Two production Automation CLI Interactive Invite v2 runs succeeded:

| Initiator | Result | Transport/path | External STUN | RTT samples |
|---|---|---|---|---|
| Arch | PASS | authenticated Direct QUIC; Control and Ping both directions; Chat acknowledged both directions | one Cloudflare request per participant; no additional requests after the application exchange | 258.61 / 266.66 ms |
| Pornaul VM | PASS | authenticated Direct QUIC; Control and Ping both directions; Chat acknowledged both directions | one Cloudflare request per participant; no additional requests after the application exchange | 257.57 / 268.36 ms |

Each side generated one observed-unverified IPv4/QUIC External STUN candidate. This observation alone was not treated as proof of reachability; the authenticated Direct connection is the actual connectivity evidence for this pair and run. Candidate Update was unnecessary. Chat transferred 3,011 bytes each way with verified hashes. The recorded ~16.6 second application duration includes sequential Automation CLI/SSH orchestration and is not a throughput measurement.

One further test-only WAN stream-agent attempt produced an invite but stopped at remote parsing. No Accept, authenticated connection, Ping, or stream transfer followed. The connection-attempt cap has been reached; no further WAN attempt was made. WAN 1 MiB and 10 MiB stream throughput is **INCONCLUSIVE / not measured**. The earlier test-agent startup/setup failure (missing local test token) was cleaned up before any Core or P2P attempt and is separately recorded. All remote workers, task profiles, and task directories were stopped/removed; the long-lived user process was not touched.

## Reuse commands

All Go checks should reuse the configured persistent caches from `go env GOCACHE GOMODCACHE GOPATH`, use the task's disk-backed `GOTMPDIR`, and limit parallelism. Do not run these commands against production profiles.

Five isolated local CLI cycles:

```sh
GOMAXPROCS=1 GOMEMLIMIT=384MiB \
  python -B scripts/research_harness.py local-suite \
  --binary /path/to/pornaul \
  --results /path/to/local-results.jsonl \
  --runs 5
```

Check an already-running pair without restarting it:

```sh
GOMAXPROCS=1 GOMEMLIMIT=384MiB \
  python -B scripts/research_harness.py existing \
  --binary /path/to/pornaul \
  --config-root /path/to/user-config-root \
  --profile-a profile-a --peer-a <expected-peer-a> \
  --profile-b profile-b --peer-b <expected-peer-b> \
  --results /path/to/existing-results.jsonl
```

Bounded WAN CLI test (only with explicit task authorization; use temporary profiles and the authorized explicit SSH key path held locally):

```sh
GOMAXPROCS=1 GOMEMLIMIT=384MiB \
  python -B scripts/research_harness.py wan \
  --binary /path/to/pornaul --results /path/to/wan-results.jsonl \
  --ssh-host <authorized-host> --ssh-user <authorized-user> \
  --ssh-port <authorized-port> --ssh-key "$PRNL_RESEARCH_KEY" \
  --attempts 1
```

The command caps one invocation at three full attempts. Keep the total attempts across invocations within the separately authorized budget. WAN stream-agent tests are Linux-only and compile the existing `_test.go` worker; they do not add a runtime protocol:

```sh
env GOMAXPROCS=1 GOMEMLIMIT=384MiB GOTMPDIR=/var/tmp/prnl-gotmp \
  go test -c -p 1 -o /var/tmp/prnl-throughput-agent.test ./internal/node
python -B scripts/research_harness.py wan-stream \
  --test-binary /var/tmp/prnl-throughput-agent.test \
  --results /path/to/wan-stream-results.jsonl \
  --ssh-host <authorized-host> --ssh-user <authorized-user> \
  --ssh-port <authorized-port> --ssh-key "$PRNL_RESEARCH_KEY"
```

`wan-stream` performs one test-agent attempt per invocation; enforce the overall WAN attempt budget manually. Never put tokens or raw Invite values in shell history or logs. The harness JSONL is designed to contain only bounded classifications, hashes, aggregate counts and pass/skip states.

Results: [five-cycle local JSONL](automated-test-infrastructure-v0.5.16.1.jsonl), [existing-connection mode JSONL](automated-test-infrastructure-v0.5.16.1-existing.jsonl), [WAN CLI JSONL](automated-test-infrastructure-v0.5.16.1-wan.jsonl), and [WAN stream-agent JSONL](automated-test-infrastructure-v0.5.16.1-wan-throughput.jsonl).

## Checks and boundaries

The Core version remains `0.5.15`. No dependencies, wire formats, invite validators, TTLs, libp2p resource limits, router/firewall settings, or network policies were changed. Linux and Windows amd64 builds are required because production Go code changed; a Windows cross-build is not Windows runtime validation. Local TCP/QUIC throughput is not WAN throughput. The WAN success covers one Arch↔VM path only, not all NAT/CGNATs. The test-agent parse reason, WAN bulk throughput, Windows runtime, and future v0.6/Xray remain unverified/out of scope.

Final validation passed sequentially with the configured persistent caches and `GOMAXPROCS=1`, `GOMEMLIMIT=384MiB`, `-p 1`:

```sh
GOMAXPROCS=1 GOMEMLIMIT=384MiB GOTMPDIR=/var/tmp/prnl-v0.5.16.1/gotmp go test -p 1 -count=1 ./...
GOMAXPROCS=1 GOMEMLIMIT=384MiB GOTMPDIR=/var/tmp/prnl-v0.5.16.1/gotmp go vet -p 1 ./...
GOMAXPROCS=1 GOMEMLIMIT=384MiB GOTMPDIR=/var/tmp/prnl-v0.5.16.1/gotmp go test -race -p 1 -count=1 ./internal/node -run '^(TestInitialNetworkBaselineWaitsForMonitorSignal|TestStartedNodeSignalsInitialNetworkBaseline|TestCancelledInviteDoesNotUseLocalDiagnosticFallback|TestInitialNetworkBaselineWaitCanBeCancelled|TestAdvancedInviteCollectorUsesFreshIdentifyEvidenceAndInvalidatesOldGeneration)$'
```

The full suite passed (`internal/node` 266.499 s), `go vet ./...` passed, and targeted Race Detector tests passed. After the full suite, only the test-only WAN error-classifier categories and their assertions changed; the focused Go classifier test, Python helper suite, and `go vet ./internal/node` were rerun and passed. The full suite was not repeated for this diagnostic-only test code change. A fresh Linux binary is `/var/tmp/prnl-v0.5.16.1/pornaul` (42,651,051 bytes, SHA-256 `c5704daacad88736ec004174172b140db6b366cae39dde6abe8ed7f5f6b019c2`). A Windows amd64 CGO-disabled cross-build is `/var/tmp/prnl-v0.5.16.1/pornaul-windows-amd64.exe` (42,928,640 bytes, SHA-256 `ee36d8d5180382c9cde36e6d616285eee9c1b7a4297c71e1d2a7b5591fac2692`). `file`/PE header inspection reports PE32+, AMD64, Windows Console subsystem; the imported DLL observed is `kernel32.dll`. These builds use Go `go1.27.3-X:nodwarf5` and contain the existing production Core version `0.5.15`. Cross-compilation is not native Windows validation.

## Current operational selection

Root AGENTS and the Laboratory-First workflow govern risk-based selection. Ordinary authorized WAN uses direct CLI/IPC and the existing Git-native workspace, not a new runner. Reuse SHA-keyed standard builds after revision, hash and clean-source verification. Use short task-owned XDG/profile paths, validate IPC before interpreting network outcomes, and verify the established detached local setsid/remote nohup process survives a separate shell. Preserve task PID, sanitized logs and exit recording; do not expose tokens or touch user processes.

The legacy `remote_git_build_script` in `scripts/research_harness.py` still rejects MemAvailable below 1 GiB. That code path is not the adaptive guard and must not be chosen as a mandatory gate for ordinary direct WAN work. It was not changed or tested during the documentation-only workflow optimization; reconcile it with adaptive memory/swap/PSI checks only when a future authorized bulk run needs that builder. Do not add a wrapper to hide its failure. Existing harness regression tests remain intact.
