# Virtual NAT Research Laboratory Guide

## Scope

- `lab/` is development tooling. The application and production Core must not import it.
- Keep portable experiment descriptions in `models.py`; Linux namespace and router work belongs in `linux_backend.py`.
- Use only the existing PRNL `scripts/research_harness.py` Automation CLI/IPC paths for Core tests. The namespace launcher may wrap only harness-owned `daemon start` processes. Do not parse or rewrite Invite values.
- Do not add dependencies unless a later task authorizes and audits them. Current code uses the Python standard library and system `ip`, `unshare`, `nsenter`, `nft`, `tc`, and `ping` tools.

## Isolation and cleanup

- Run the controller inside a fresh rootless user/network namespace. Never call `sudo`, change host firewall/routes/interfaces/sysctls, or attach a host interface.
- The isolated fabric must have no default route. Router namespaces may route only into the task-owned virtual fabric.
- Keep all namespace holders and profile mappings task-owned and bounded. Stop exact harness-owned Core processes through the harness and terminate only namespace holders created by this run.
- Use fresh temporary PRNL profiles and identities. Do not save Peer IDs, private keys, raw invites, packet captures, or raw Core logs in Git or structured results.
- Results are bounded sanitized JSONL outside the source allowlist. Never remove a path that was not created by the current run.

## Evidence and model fidelity

- A successful IP/UDP/TCP exchange is not a PRNL success. Require the existing harness's expected Peer ID, authenticated Interactive Invite v3 session proof, path classification, Control, Ping, and Chat checks.
- Linux nftables masquerade plus conntrack is an approximation. Never label it a complete mapping/filtering model.
- Unsupported and approximated cases must remain explicit in the scenario matrix and experiment output. Do not infer mapping/filtering from a single successful packet.
- Do not add optimizer behavior or modify user profiles, identities, system settings, Core source, Data Plane checkpoints, or network policy.

## Validation

- Use `python3 -B`; run the bounded model tests and real `topology-check` / `run` experiments explicitly requested by the task.
- Check disk and available memory before builds. Keep two Core processes maximum and sequentialize builds.
- `lab/` Python source and these two Markdown contracts are in the narrow Graphify allowlist. Generated profiles, binaries, results, packet captures, caches, and temporary files are excluded.
