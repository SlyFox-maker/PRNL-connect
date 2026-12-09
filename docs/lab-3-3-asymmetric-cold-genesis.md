# LAB.3.3 — Asymmetric Cold Genesis Research

## Result

The requested cold-genesis asymmetry was **not reproduced**. No topology in this bounded Linux/IPv4/QUIC experiment set produced a failed A→B Invite followed by an authenticated Direct B→A Invite under the same network profile. No ConnectionGater or peer-specific dial block was used.

The results do show two useful controls:

- Heterogeneous one-layer↔two-layer stateful NAPT, in both placements, timed out in both Invite directions.
- A static UDP/QUIC port forward on exactly one NAT side made both Invite directions complete authenticated Direct QUIC. The actual QUIC dialer was consistently the peer opposite the forwarded side.

This is evidence about the lab fixture only. It neither explains the field report nor establishes that virtual nftables behavior matches a home router, CGNAT, or operator network.

## Checkpoint and isolation

- Worktree: `../PRNL Connect-lab123`, branch `feature/lab-3-1-advanced-nat-lab`.
- LAB.3.2 base: `238c880bce3b58ba4b2a579754141090f7dea567`.
- Separate documentation checkpoint: `0235c72` (`docs: require asymmetric cold genesis research`).
- Core source used by the isolated lab binary: `64a758afffe5eced8e4b4f65592973d765289535`.
- Binary: ignored `lab/artifacts/pornaul-lab`; SHA-256 `09232db57803561db0f384cb42f75e6776537c4859096320d9d408ae907f8530`, checked before each run.
- No production Core code, production connectivity policy, dependency, Data Plane checkpoint, or user profile was changed. Every Core run used fresh task-owned profiles, identities, IPC endpoints, NAT namespaces, and conntrack state. Harness and namespace cleanup passed for every started Core run.
- All Core sockets and local STUN exchanges stayed inside the task-owned rootless network namespaces. Coordinator and Relay were disabled. No WAN, external STUN, SSH, gateway, or external probe ran. Host network namespace state remained unchanged.

## Method

The paired runner uses the existing `scripts/research_harness.py` Interactive Invite v3 CLI/IPC path. It does not parse or rewrite Invite values. Each direction is a separate cold run, with a new isolated fabric and temporary peer state. Invite direction and actual transport dialer are recorded separately. The runner alternates direction order and Core startup order and records the relative Peer ID ordering without retaining Peer IDs.

Packet capture is bounded to router interfaces, 2,048 packets per interface and a 256-byte snap length. Raw pcap files are deleted during task-owned cleanup. Results retain only packet counters and conntrack tuple counts, without addresses or ports. Static port-forward tests fix the selected side's QUIC listener to UDP/42000 and install a DNAT plus forward-allow rule through every NAT layer on that side only. Core automatic port mapping stays disabled.

The Core search was bounded to 16 runs: four heterogeneous NAT↔NAT topologies × two seeds × two Invite directions. It ran sequentially with at most two Core processes. A corrected follow-up repeated both one-sided static-forward topologies for two seeds (eight planned runs); six passed, and the remaining pair stopped at the per-run 1 GiB RAM gate before any namespace/Core startup.

Two harness defects were found and fixed during this work: direct script execution did not place the repository root on `sys.path` for the new lab model import, and one-direction v3 runs were incorrectly judged against the two-outcome count used by the legacy paired suite. Regression tests cover both. A further correction makes the pair classifier distinguish Invite creator from observed QUIC dialer.

## Confirmed experiments

| NAT fixture | Seeds / directions | Core result | Packet and session evidence |
|---|---:|---|---|
| A: 1 NAPT layer, B: 2 layers | `20261211`, `20261212`; A→B and B→A | 4/4 `TIMEOUT` | Six router-interface captures per run; local STUN mapping observations succeeded; no authenticated session, session proof, or actual dialer was recorded. No TCP packets were captured. Cleanup passed. |
| A: 2 NAPT layers, B: 1 layer | `20261211`, `20261212`; A→B and B→A | 4/4 `TIMEOUT` | Same evidence gates and cleanup as above. |
| A: 1 layer, B: 2 layers; static port forward on A only | `20261211`, `20261212`; A→B and B→A | 4/4 `PASS` | Authenticated Peer ID and session proof, Direct QUIC, bidirectional Control/Ping/Chat, cleanup. B was the actual QUIC dialer in all four runs. Observed time-to-connection values: 50, 39, 47, and 45 ms. |
| A: 1 layer, B: 2 layers; static port forward on B only | `20261211`; A→B and B→A | 2/2 `PASS` | Same authenticated Direct QUIC and application checks. A was the actual QUIC dialer in both runs. Observed time-to-connection values: 43 and 39 ms. |

These six timing observations are individual measurements, not a performance estimate. Peer ID rank matched across both directional runs in two of the three fully completed port-forward pairs; the other pair had different relative rank. Core start order and the first attempted Invite direction alternated by pair.

For the no-forward 1↔2 captures, conntrack showed UDP entries with no `ASSURED` entries in the sampled state. The outer WAN interfaces saw inbound UDP while substantially fewer packets appeared on the router LAN interfaces; for example, the first 1↔2 capture showed 23 inbound UDP packets at B's outer WAN and one on each B LAN capture. This is consistent with return traffic not traversing the stateful translation path, but the sanitized summaries do not retain tuples and cannot identify the exact drop or classify the router as a particular RFC mapping/filtering model.

Static-forward `topology-check` passed independently for both sides. The nftables DNAT and firewall allow rule was verified on A's one layer and B's two layers, respectively. The endpoint obtained actual local STUN observations through its shared QUIC socket. The mapping/filtering classification remains **APPROXIMATED**: a fixed lab DNAT rule is not UPnP/PCP and does not make the Linux conntrack fixture an exact EIM/EIF model.

## What the result says about asymmetry

In the no-forward heterogeneous fixtures, changing which peer has the extra NAT layer did not change the observed outcome: both Invite directions timed out. A different NAT depth alone was insufficient to reproduce the reported asymmetry.

With a static mapping on one side, both Invite directions connected Direct. The invite creator did not determine the transport dialer: when A was mapped, B dialed A; when B was mapped, A dialed B. This demonstrates that a mapped inbound path can select a working Direct dial direction, but it does not reproduce `A→B fail / B→A success` when A→B and B→A refer to Invite creation. The field report may describe transport-dial direction instead; that remains unproven.

No result establishes the mapping lifetime, port-allocation policy, filtering class, or behavior of actual participant equipment. The captures were IPv4/UDP and the successful transport was QUIC. The Core also had a TCP listener, but TCP traversal was not exercised and zero TCP packets appeared in the recorded captures.

## Unsupported or not run

- Exact EIM/ADM/APDM × EIF/ADF/APDF controls through real Core sockets. The existing UDP emulator remains standalone and is not transparent to Core traffic.
- Distinct conntrack mapping lifetimes, invite-delay sweeps, dynamic port allocation, static port mapping through UPnP/PCP, shared-address CGNAT, and independently selectable filtering policies.
- UDP-blocked/TCP-only fallback, IPv6 path experiments, latency/loss combinations, hairpinning, and a stateful-firewall matrix beyond the default conntrack policy and the one-side static UDP forward.
- Warm-state pairs, repeat Invite after a prior connection, Recovery after restart, introduction via a third peer without Relay, delayed Direct path, network/endpoint change, and cold Genesis with no coordinator/Relay as a separate control beyond the no-Relay runs above.
- LAB.3.3 comparisons against R2 or NAT.1. Those checkpoints do not contain the LAB.3.2 compile-isolated local-observer integration; comparing them here would require a backport or candidate injection and would not be a like-for-like Core experiment.
- Completion of the final second-seed port-forward-B pair. The per-run memory gate rejected the attempt below 1 GiB, before namespace creation; no Core was launched for that attempt.

LAB.3.2's earlier three-Core run remains the only completed Relay/DCUtR control: both NAT peers connected to the isolated coordinator/Relay, authenticated over QUIC Relay, and retained Relay after DCUtR failure. It is historical evidence, not a LAB.3.3 repeat.

## Backend requirements for further isolation

Before another asymmetric search, add independent per-side packet-verified controls for mapping reuse, filtering, conntrack lifetime, UDP/TCP availability, and dynamic/static port allocation. Add a bounded invite-idle-delay control so a test can separate stale NAT state from stale PRNL candidates. Add deterministic task-owned Peer ID fixtures only through an existing lab-safe identity interface; do not weaken identity checks. Retain direction labels for both Invite creator and actual transport dialer. Keep every new scenario `UNSUPPORTED` until packet assertions verify its constructed path.

## Validation

- `python3 -B -m unittest lab.test_lab lab.test_asymmetric_search scripts.test_research_harness` — 60 tests passed, one expected platform skip.
- `python3 -B -m lab.cli topology-check` — passed for `nat-nat-single-double`, `nat-nat-double-single`, `nat-nat-single-double-portmap-a`, and `nat-nat-single-double-portmap-b`; local STUN mapping, isolated IX return route, cleanup, and applicable static-forward rules passed.
- `python3 -B -m lab.asymmetric_search` — 8/8 heterogeneous-depth runs completed as paired symmetric timeouts; static-forward follow-up: six authenticated Direct runs passed and the final pair was not run after resource gating.
- `git diff --check` — passed.
- Go tests, Go race tests, vet, and builds were not run: no Go or production Core source changed.
- Graphify: `--check`, `build`, and `--freshness` passed; **CURRENT**, 300 inputs, 4,445 nodes, 11,913 edges, 209 communities. `graphify-out/graph.html` parsed successfully (5,007,656 bytes). Generated graph data remains ignored.

LAB.3.3 ends here with the asymmetry unreproduced. No NAT.2, LAB.4, production connectivity work, merge, push, or release is started.
