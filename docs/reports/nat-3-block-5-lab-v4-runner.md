# NAT.3 implementation block 5 — Isolated Invite v4 lab runner

## Scope

Extend the existing PRNL Virtual NAT Lab to exercise the approved v4 command flow through Automation CLI/IPC. Keep the production Invite parser and Core as the only semantic validators. Do not add a separate Invite serializer, signature checker, or coordinator harness.

## Implemented behavior

- `lab.cli run --invite-protocol v4` launches the existing `scripts/research_harness.py` with a new bounded `local-v4` mode. The default is still v3; existing v3 scenarios and summary fields remain available.
- Each v4 direction uses new temporary profiles and a fresh identity pair. The runner creates a true `invite v4`, feeds the full URI to `connect <URL> --confirm-peer <expected-full-peer-id>`, carries the signed Accept through the same command, then connects the inviter with that Accept using the same command.
- Both A→B and B→A run as separate cold pairs by default. A selected direction and Core start order are bounded CLI options.
- The runner waits for the inviter's authenticated v4 session proof and both authenticated Core paths, verifies Control, Ping and acknowledged Chat in both directions, classifies transport/path, and records monotonic elapsed time.
- Structured results include only bounded candidate provenance counts, token size/hash, path/transport, state categories and protocol outcomes. Raw Peer IDs, endpoints, Invite/Accept URIs and candidate values are not emitted.
- The existing rootless namespace map is reused and remains below its six-profile limit. The v4 runner refuses unsupported coordinator/Relay, warm-Recovery and static-forward combinations instead of mislabeling them.

## Validation

- `python3 -B -m unittest lab.test_lab scripts.test_research_harness` — PASS, 79 tests, 1 pre-existing skip.
- `python3 -B -m lab.cli run --help` — PASS; v4 is an explicit optional protocol selection and existing v3 remains the default.
- `python3 -B -m lab.cli preflight` — namespace/tool/isolation checks `VERIFIED`; available RAM was 792,096,768 bytes, below the laboratory minimum of 1 GiB.
- Filesystem check — 18 GiB free on the repository and `/var/tmp` filesystem.
- `lab/artifacts/pornaul-lab` was absent. The lab binary was not built and no Core topology was started because available RAM was below the resource gate.

## Evidence and limits

The new isolated v4 A→B and B→A Core experiments are `NOT_RUN`; no A–L v4 laboratory result is claimed. The existing two-Core Go integration proves a test-owned local authenticated Direct QUIC/proof flow, not NAT traversal. The v4 lab runner presently covers only two-Core cold runs on existing supported topologies. Coordinator authorization, three-Core Relay-assisted Genesis, multi-coordinator failover, delayed/warm Recovery, fixed port forwarding, and v4 NO_ROUTE outcome still need their own fixtures and ordered validation. Linux nftables/conntrack remains an approximate NAT model.

No WAN, SSH, external STUN, gateway probe, merge, push, or release was performed.

## Graphify

The final Graphify check/build/freshness result for this checkpoint is recorded in the task completion summary after all indexed documentation and harness inputs are finalized.
