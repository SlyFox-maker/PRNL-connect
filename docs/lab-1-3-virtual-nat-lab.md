# LAB.1–LAB.3 — Virtual NAT Research Laboratory

Date: 2026-12-08
Branch: `feature/lab-1-3-virtual-nat-lab`
Base: NAT.1 `c05db9ef01b61d85aad0687b2f5cc3bf8e66a279`

## Scope and implementation

This stage adds an isolated research laboratory under `lab/`. It is not imported by the application. The implementation uses the Python standard library and local Linux tools (`unshare`, `nsenter`, `ip`, `nft`, `tc`, and `ping`); it adds no Python or Go dependency and copies no third-party implementation.

The controller enters a fresh rootless user/network namespace. It builds a task-owned virtual IX bridge and per-device/per-router network namespaces, with veth links and optional nftables masquerade/conntrack. The controller/IX namespace is checked for unexpected interfaces and a default route. NAPT routers have a default route only to the synthetic IX gateway inside that isolated namespace. Router forwarding and firewall rules are installed only inside task-owned namespaces. The isolated controller maps only its harness-owned PRNL Core start process into a device namespace. The existing research harness still starts fresh profiles and uses the production Automation CLI/profile IPC Invite v3 flow.

The harness bounds runs to two Core processes and ten namespaces, limits run time, results to 8 MiB, each result record to 64 KiB, checks 5 GiB free disk and 1 GiB available RAM, and uses conservative Go limits. It refuses to overwrite result files. Interruption signals the harness-owned process and the outer `finally` path removes the exact lab namespaces, temporary profiles, and launcher map created by that run. Generated profiles, results, binaries, PCAPs, and temporary files are ignored and excluded from Graphify inputs.

There are no PRNL production-code changes, wire protocol changes, dependency updates, or Data Plane changes. No optimizer or automatic setting/code modification was added.

## Topology and model fidelity

| Model | Fixture setup | PRNL experiment | Mapping/filtering evidence |
|---|---|---|---|
| Public↔Public | SUPPORTED | SUPPORTED | Not applicable |
| NAT↔Public | SUPPORTED, one Linux stateful NAPT | UNSUPPORTED for Core attribution | ICMP return path tested; UDP mapping/filtering NOT RUN |
| NAT↔NAT | SUPPORTED, two independent Linux stateful NAPT routers | UNSUPPORTED for Core attribution | ICMP return path tested; UDP mapping/filtering NOT RUN |
| Double NAT | SUPPORTED, two Linux NAPT layers on one side | UNSUPPORTED for Core attribution | ICMP return path tested; UDP mapping/filtering NOT RUN |
| CGNAT | UNSUPPORTED | NOT RUN | Shared subscriber public address, port contention, and provider policy are absent |
| Asymmetric path | UNSUPPORTED | NOT RUN | No independently controlled directional packet-policy vector |
| Endpoint-independent/address-dependent/address-and-port-dependent mapping | UNSUPPORTED as exact models | NOT RUN | No configurable allocator or verified destination-tuple mapping matrix |
| Endpoint-independent/address-dependent/address-and-port-dependent filtering | UNSUPPORTED as exact models | NOT RUN | No full controlled unsolicited-source tuple matrix |
| UDP unavailable | UNSUPPORTED | NOT RUN | No verified UDP-only forwarding block fixture |
| Hairpin enabled/disabled | UNSUPPORTED | NOT RUN | No verified same-NAT two-subscriber packet fixture |
| Delay/loss | `tc netem` SUPPORTED for bounded link conditions | Public↔Public Core command accepts the condition | A single 10 ms delay topology smoke passed; no loss/performance distribution claim |

Linux masquerade plus conntrack is **APPROXIMATED**, not a configurable RFC NAT behavior emulator. Topology smoke checks send ICMP and verify the return path; they explicitly report UDP mapping/filtering as **NOT_RUN**. A successful ICMP exchange does not establish a NAT mapping or filtering classification. The lab does not substitute ConnectionGater behavior for packet-level NAT.

For the PRNL Core run, the isolated virtual IX uses synthetic public-classified `8.8.8.x` literals because the existing Core filters out special-use candidate ranges. Those addresses exist only in task-owned namespaces. The controller/IX namespace has no default route or host-facing interface, and NAPT-router defaults terminate at its synthetic IX gateway; no external probe is sent. This is test addressing, not a claim that those public endpoints are owned or reachable on the Internet.

## LAB.3 experiment path

Each run creates fresh temporary profiles and random identities with no prior Registry history. Relay, port mapping, distributed/external STUN, and hole punching are disabled. Pinned and unpinned Interactive Invite v3 cold-genesis cases exchange complete Invite values through supported CLI file operations. The existing Core verifies the expected Peer ID and authenticated session proof. The harness confirms that the resulting path is **Direct**, checks Control in both directions, Ping in both directions, acknowledged Chat in both directions, and Core shutdown/profile cleanup. The result reports `attempt_count` as unavailable because current Core diagnostics do not expose a reliable count. The no-coordinator/no-Relay baseline is implemented. Coordinator-enabled and Relay-enabled cases remain **NOT_RUN**: this stage does not include a three-Core Relay v2 fixture or a CLI/IPC coordinator orchestration path. The NAT topologies also lack the packet-observed candidate exchange needed to exercise coordination honestly.

### Connectivity Core R2 baseline

- Source checkpoint: `8780d59f8cd737da7152307c0e711894f0b6b827`
- Binary SHA-256: `1e48d46eea493516f5e0c4c0ac850c6dfd541d4adba9817898816ab487173eee`
- Stable experiment ID: `18a81b0c089886a0f4fe`; topology Public↔Public, seed `20261208`, delay/loss `0/0`.
- Outcome: pinned and unpinned v3 cases passed authenticated Peer ID/session proof, Direct QUIC/TLS 1.3, bidirectional Control and Ping, bidirectional acknowledged Chat, and cleanup.
- Time from Accept import/confirmation through authenticated session proof: run 1 was `53 ms` pinned and `76 ms` unpinned; run 2 was `40 ms` and `59 ms`; run 3 was `40 ms` and `59 ms`. Observed range across three local runs: `40–53 ms` pinned, `59–76 ms` unpinned.

### NAT.1 baseline

- Source checkpoint: `c05db9ef01b61d85aad0687b2f5cc3bf8e66a279`
- Binary SHA-256: `d0360d824cc0d3674a6261dbae45dcf2e717357ff0a89b8ae125d82c99cabb9c`
- Stable experiment ID: the same `18a81b0c089886a0f4fe`, with the exact same topology, seed, and link conditions.
- Outcome: pinned and unpinned v3 cases passed the same authenticated Direct QUIC, session proof, Control, Ping, Chat and cleanup checks.
- Time from Accept import/confirmation through authenticated session proof: run 1 was `48 ms` pinned and `56 ms` unpinned; run 2 was `39 ms` and `58 ms`; run 3 was `38 ms` and `55 ms`. Observed range across three local runs: `38–48 ms` pinned, `55–58 ms` unpinned.

There were three runs per source checkpoint with two Invite scenarios in each run. The second verified the separated structured Control/Ping and Chat result fields; the third verified the bounded stdout/stderr lifecycle path. They establish a local Public↔Public baseline only. The small sample is not a statistical comparison, does not show a measured NAT improvement, and does not show WAN behavior. The no-coordinator/no-Relay scenarios passed; coordinator-enabled and Relay-enabled cases are **NOT_RUN**. Attempt counts are **UNAVAILABLE_FROM_CURRENT_CORE_DIAGNOSTICS**. The stable experiment ID groups equivalent topology/seed/condition sets; it is not a unique trial number.

## Local validation

- `python3 -B -m unittest lab.test_lab scripts.test_research_harness` — PASS, 34 tests, 1 existing skipped test. Added checks cover deterministic IDs, support-matrix honesty, launcher isolation, cancellation signaling, namespace-holder cleanup, and distinct Control/Ping/Chat summary fields.
- `python3 -B -m lab.cli preflight` — PASS on this host: rootless user/network namespace, veth, nftables, and `tc netem` available; no additional permission required.
- `python3 -B -m lab.cli topology-check --topology public-public --seed 20261208` — PASS, ICMP return path and cleanup.
- Equivalent topology checks for `nat-public`, `nat-nat`, and `double-nat` — PASS, ICMP return path and cleanup; UDP mapping/filtering reported NOT_RUN.
- `nat-public` with 10 ms `tc netem` delay — PASS for the ICMP return-path smoke; not a throughput or Core NAT measurement.
- Public↔Public `run` — PASS for both v3 scenarios on R2 and NAT.1 as recorded above.
- Python runs use `-B`; no bytecode cache was left. The persistent Go caches were reused and not deleted. No new Go build was required after source checkpoint binaries were created.
- Linux-only virtual-network backend; Windows native backend/runtime is **NOT_RUN**.

The host preflight reported approximately 21 GiB free on `/var/tmp` and at least 1.1 GiB available RAM at the experiment stage. Experiments ran sequentially with at most two Cores and conservative Go runtime limits. Task-created temporary binaries, sanitized JSONL, Go temporary build files, and profiles were removed after recording the evidence. Persistent module/build caches remain untouched.

## Safety and limitations

- No WAN, SSH, STUN, gateway, port scan, or external network probe ran. No host firewall, route, interface, sysctl, user profile, identity, or system setting was modified.
- The lab’s synthetic public-classified addresses are confined to a no-default-route isolated namespace. Rootless namespace isolation passed preflight and each topology teardown passed.
- No raw Invite, Peer ID, private key, external-address candidate, Core log, or PCAP is committed. Experiment JSONL stayed in task-owned temporary storage and was deleted.
- The NAT topology fixtures are useful for wiring, routing, and link-condition work; exact UDP mapping/filtering claims need packet-level vectors before NAT behavior experiments are meaningful.
- Current NAT.1 supplies no isolated authenticated public mapping-observer/candidate path. Therefore PRNL Core results behind the NAT fixtures are correctly withheld as UNSUPPORTED rather than inferred from a local ICMP route check.
- LAB.4–LAB.8, NAT.2, Windows backend work, Relay/coordinator fixtures, and strategy optimization remain future work and require separate authorization.

## Commands

```sh
python3 -B -m lab.cli preflight
python3 -B -m lab.cli scenarios
python3 -B -m lab.cli topology-check --topology nat-public --seed 20261208
python3 -B -m lab.cli run \
  --topology public-public \
  --binary /path/to/pornaul \
  --commit <40-hex-source-sha> \
  --seed 20261208 \
  --results /var/tmp/prnl-lab-results/run.jsonl
```

`lab/README.md` and `lab/AGENTS.md` describe the backend and its development boundaries. The roadmap records NAT.1–NAT.8 and LAB.1–LAB.8. The LAB.1–LAB.3 foundation is checkpointed with the stated topology, coordinator, and Relay gaps; LAB.4–LAB.8 remain unauthorized.
