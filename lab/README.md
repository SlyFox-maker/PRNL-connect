# PRNL Virtual NAT Research Laboratory

LAB.1–LAB.3 create a separate, local-only research harness. PRNL does not import this package. The Linux backend creates an ephemeral rootless user/network namespace, a task-owned virtual IX bridge, device namespaces, and optional nftables stateful NAPT routers. It never attaches an interface to the host network. The controller/IX namespace has no default route; NAPT router namespaces route only to the synthetic IX gateway.

The controller uses Python's standard library. It reuses `scripts/research_harness.py` for real Core startup and the production Automation CLI/profile IPC Invite flow. A small launcher puts only harness-owned Core processes in their assigned device namespaces; CLI calls remain on the local profile IPC path. Every lab experiment uses fresh temporary profiles and identities, disables Relay, port mapping, distributed/external STUN, and hole punching, and removes profiles and logs after the run.

## Current fidelity

The repeatable `public-public` topology is supported for end-to-end Core experiments. PRNL requires public-classified candidates, so the isolated namespace assigns synthetic global-unicast literals to its virtual IX. Those addresses exist only in the task-owned network namespace, which has no default route or host-facing interface. They are never probed externally. The scenario seed determines private router subnets and the stable 20-character experiment ID. Identity keys remain fresh random task-local keys; Peer IDs are not stored in results.

`nat-public`, `nat-nat`, and `double-nat` can be provisioned with real Linux nftables masquerade and conntrack. `topology-check` verifies an outbound ICMP request/reply path and reports that UDP mapping/filtering was **NOT RUN**. This is a network wiring check, not a NAT behavior classification or PRNL connectivity result. Stateful Linux NAPT is explicitly **APPROXIMATED**.

Exact endpoint-independent/address-dependent/address-and-port-dependent mapping and filtering, asymmetric access, shared CGNAT allocation, UDP-only blocking, and hairpin behavior are currently **UNSUPPORTED**. A PRNL NAT experiment is not run when Core lacks an isolated, authenticated mapping-observer/candidate path; external STUN and gateway probes stay disabled. No ConnectionGater substitution is used. `scenarios` prints this support matrix before any experiment.

Latency and loss are bounded with `tc netem` on the virtual device links (`0..2000 ms`, `0..50%`). These conditions do not imply a particular Internet path or measured field performance.

## Requirements and commands

Linux with Python 3, `unshare`, `nsenter`, `ip`, `nft`, `tc`, and `ping`. Rootless user/network namespaces must be permitted. This host passed the unprivileged namespace, veth, nft, and tc preflight; no additional permission was needed. If another machine blocks user namespaces, the lab reports `UNSUPPORTED` and does not attempt privilege escalation or change sysctls.

From the repository root:

```sh
python3 -B -m lab.cli preflight
python3 -B -m lab.cli scenarios
python3 -B -m lab.cli topology-check --topology nat-public --seed 20261208
python3 -B -m lab.cli run \
  --topology public-public \
  --binary /var/tmp/prnl-lab-build/pornaul \
  --commit 8780d59f8cd737da7152307c0e711894f0b6b827 \
  --seed 20261208 \
  --results /var/tmp/prnl-lab-results/r2.jsonl
```

The `run` command executes pinned and unpinned Interactive Invite v3 scenarios, each from clean profiles, and requires authenticated Peer ID/session proof and a Direct path, Control synchronization, bidirectional Ping, bidirectional acknowledged Chat, and clean shutdown. It records path/transport classification. A local coordinator fixture and a three-Core Relay v2 fixture are not implemented, so coordinator-enabled and Relay-enabled cases are reported as NOT_RUN. Its JSON summary reports connection timing and the metrics available through current Core diagnostics; attempt count remains unavailable. Results are bounded to 8 MiB and one record to 64 KiB. Existing output paths are never overwritten.

The lab refuses to start if `/var/tmp` has less than 5 GiB free or available memory is below 1 GiB. It uses one controller, no more than two Core processes, and at most ten namespaces. Python `-B` avoids bytecode caches. No dependency manager is needed.

Generated profiles, binaries, result JSONL, PCAP, and temporary data are excluded by `lab/.gitignore` and the Graphify source allowlist. The currently implemented backend is Linux-only; portable scenario metadata is separate so a later Windows backend can be added without changing the PRNL Core.

## Research references

- [NATlab](https://github.com/danderson/natlab) intercepts packets and implements configurable NAT translation. Its upstream repository declares GPL-3.0; no code was copied or added as a dependency.
- [Patchbay](https://github.com/n0-computer/patchbay) uses per-node Linux namespaces, veth, nftables, and `tc netem`. Its current upstream declares dual MIT/Apache-2.0 licensing. It was studied but not added as a dependency or copied into this project.
