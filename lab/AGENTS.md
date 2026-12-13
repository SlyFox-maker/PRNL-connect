# Virtual NAT Research Laboratory Guide

## Scope

- `lab/` is development tooling. The application and production Core must not import it.
- Keep portable experiment descriptions in `models.py`; Linux namespace and router work belongs in `linux_backend.py`.
- Use the existing PRNL `scripts/research_harness.py` Automation CLI/IPC paths for application/Core Invite tests. The namespace launcher may wrap only harness-owned `daemon start` processes. Do not parse or rewrite Invite values. The scoped `ice-engine-run` command is test-binary-only and has two explicitly separate modes: `shared-socket-ice` runs `TestLabICEPeer` on two real `Node` Hosts over their existing dispatcher sockets for NAT.6.2 path checks; `webrtc-datachannel` runs the Linux-only NAT.6.5 Pion DataChannel PoC on separate UDP sockets with signed test-file signaling and does not create a Core connection. Neither mode is production signaling. Keep both confined to the existing isolated namespace backend and bounded candidate allowlist.
- Do not add dependencies unless a later task authorizes and audits them. Current code uses the Python standard library and system `ip`, `unshare`, `nsenter`, `nft`, `tc`, and `ping` tools. The isolated WSS Relay fixture uses the production Peer-ID-bound ephemeral certificate path and does not create or inject a CA.

## Isolation and cleanup

- Run the controller inside a fresh rootless user/network namespace. Never call `sudo`, change host firewall/routes/interfaces/sysctls, or attach a host interface.
- The isolated fabric must have no default route. Router namespaces may route only into the task-owned virtual fabric.
- Keep all namespace holders and profile mappings task-owned and bounded. Stop exact harness-owned Core processes through the harness and terminate only namespace holders created by this run.
- For WAN/Core automation, set `XDG_CONFIG_HOME` and each named profile beneath a short task-owned directory, and verify the final Unix IPC socket path is within the platform limit before daemon startup. This prevents recurrence of the NAT.2 long-socket-path setup failure. Check IPC readiness immediately before and after significant CLI actions. A `daemon_unavailable` result is a process/IPC setup failure until the task-owned PID, exit status, logs, and readiness checks establish otherwise; it is not a connectivity failure.
- Keep headless Core lifetime independent of transient shell/SSH clients using the already validated launch method for that device. Record task-owned PID, exit status, sanitized process logs, panic/fatal status, and available OOM counters; never stop unrelated processes. Confirm process and IPC readiness from a separate shell/SSH call before interpreting network outcomes.
- Use fresh temporary PRNL profiles and identities. Do not save Peer IDs, private keys, raw invites, packet captures, or raw Core logs in Git or structured results.
- Results are bounded sanitized JSONL outside the source allowlist. Never remove a path that was not created by the current run.

## Evidence and model fidelity

- A successful IP/UDP/TCP exchange is not a PRNL success. Require the existing harness's expected Peer ID, authenticated Interactive Invite v3 session proof, path classification, Control, Ping, and Chat checks.
- Linux nftables masquerade plus conntrack is an approximation. Never label it a complete mapping/filtering model.
- Unsupported and approximated cases must remain explicit in the scenario matrix and experiment output. Do not infer mapping/filtering from a single successful packet.
- Do not add optimizer behavior or modify user profiles, identities, system settings, Core source, Data Plane checkpoints, or network policy.
- `ice-engine-run --engine webrtc-datachannel` is a test-only Pion ICE/DataChannel PoC using a separate UDP socket and signed test-file SDP exchange. It checks signed Invite/Accept identity and session proof but does not create a PRNL libp2p Host connection, Noise-authenticated Core Direct, production Invite signaling, or Core application lifecycle. Never report it as a production WebRTC transport or authenticated PRNL connection.

## Permanent validation workflow

- The isolated PRNL Lab is the primary experimental validation tool for Connectivity Core, NAT traversal, transport selection, Recovery, and Genesis implementation checkpoints. Follow [`docs/laboratory-first-validation-workflow.md`](../docs/laboratory-first-validation-workflow.md).
- For each small network-behavior checkpoint, analyze the changed component, run targeted unit/integration tests, the relevant lab scenarios and connected regressions, and use a comparable prior checkpoint only for a concrete regression or design question. Do not run the full lab matrix for every small change. Documentation-only and non-network-behavior changes do not require Core experiments.
- For major NAT.2, NAT.3, and later checkpoints, run the expanded relevant lab regression matrix, question-driven baseline comparisons, full Go test suite, `go vet`, required Race Detector checks, and Linux/Windows builds. Verify compile-time isolation of lab interfaces and report connection success, timing, Direct/Relay paths, and failure categories. Scale or stop validation according to the resource gates in root `AGENTS.md`.
- Follow root behavior-preservation policy: current-version tests by default; matched old-checkpoint baselines for concrete questions; mixed-version WAN only when specifically required. Keep regression tests and frozen binaries unchanged.
- `pornaul-lab` is for isolated lab runs. Standard `pornaul` and `pornaul.exe` are used for production and separately approved field validation. A standard binary may be run in the isolated lab for integration scenarios; when a mapped observer is required, the launcher injects only the exact observer in the protected namespace map through the ordinary custom-provider option and restricts probes to it with the provider-only option. It rejects caller-supplied provider overrides and outside-subnet observers, and the namespace has no external route. Lab-only Core interfaces remain compile-time isolated. Never share lab profiles, identities, IPC endpoints, or artifacts with user runtime state.
- Field validation is allowed only at separately approved major checkpoints. WAN, SSH, real servers, and user devices require explicit approval for the specific run. When approval and restricted access instructions are present, Codex may run the approved harness matrix autonomously after verifying the exact target and account. Use only the named devices and temporary task-owned profiles; do not use sudo, other servers, external probes, or modify user processes and network settings. A lab PASS does not establish real-Internet behavior.
- For an authorized persistent Linux research VM, use the harness Git-native builder: fetch a permitted branch/tag, verify the requested full SHA is contained in that ref, checkout that exact commit in the task-owned remote repository, and build the standard binary natively. Store builds by commit SHA; reuse only after validating SHA-256, embedded revision, and `vcs.modified=false`. Reuse the restricted user's persistent Go caches, reject tmpfs cache/build paths, and keep per-run profiles separate. Never transfer binaries over SSH or clean the persistent repository, builds, or Go caches.
- Report what ran and what did not, with reasons and limitations. Distinguish observations from hypotheses. Never replace unsupported scenarios with synthetic results or classify a lab setup/resource failure as a network failure; use the existing status model and record the setup blocker.

## Validation

- Use `python3 -B`; run the bounded model tests and real `topology-check` / `run` experiments explicitly requested by the task.
- Check disk and available memory before builds. Keep two Core processes maximum and sequentialize builds.
- `lab/` Python source and these two Markdown contracts are in the narrow Graphify allowlist. Generated profiles, binaries, results, packet captures, caches, and temporary files are excluded.
