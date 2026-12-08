# PRNL Virtual NAT Research Laboratory

LAB.1–LAB.3.1 are isolated development tools. PRNL does not import `lab/`. The Linux backend creates a rootless user/network namespace, a task-owned virtual IX, endpoint namespaces, and optional nftables/conntrack NAPT routers. The outer controller namespace has no default route or host-facing interface. Router default routes terminate at the isolated synthetic IX gateway. The controller does not need host root and does not change the host network namespace, routes, firewall, sysctls, profiles, identities, or Go caches.

The controller uses Python's standard library and reuses `scripts/research_harness.py` for Core process startup and production Automation CLI/profile IPC Invite operations. It never implements an alternate Invite parser or injects candidates. A small launcher scopes only harness-owned Core processes to their assigned network namespace. Public↔Public Core runs and packet/topology checks disable external STUN; temporary profiles and results are task-owned and bounded. The exploratory manual STUN invocation described in the report is an exception and is disclosed there.

## LAB.3.1 findings

`python3 -B -m lab.cli calibrate` runs nine independent IPv4 UDP packet-vector tests through a bounded lab-only user-space emulator. Verified vectors cover endpoint-independent, address-dependent and address-and-port-dependent mapping; the corresponding three filtering rules; preserved, sequential and seeded-random port selection; 120 ms mapping expiry/reallocation; hairpin delivery and drop; resource bounds; concurrent updates; and worker shutdown. This emulator is a UDP datagram fixture, not a transparent IP NAT, not a Core adapter, and not a production dependency.

The Linux topology backend separately uses nftables masquerade plus conntrack. `topology-check` confirms task-local wiring and uses a local RFC 5389 Binding observer to report the real UDP source address seen at the isolated IX. The observed endpoint matched the expected synthetic outer address in NAT↔Public (both placements), NAT↔NAT (both outbound observations), Double NAT, and cascaded NAT. This does **not** classify kernel mapping reuse or filtering: kernel NAPT remains **APPROXIMATED**.

PRNL Core experiments behind NAT are **NOT_RUN**. The existing `stun external` command walks the configured external provider catalog and has no local-only observer allowlist through Automation CLI/IPC. Passing an isolated observer candidate directly to Core would bypass the supported authenticated candidate path, so the lab does not do it. A Core NAT run first failed with `stun_failed`; one follow-up confirmed zero accepted observations. No NAT Core result is claimed. The public↔Public pinned and unpinned Interactive Invite v3 baseline passed on R2 and NAT.1, but it is not a NAT baseline.

The strategy catalogue is machine-readable JSON from `python3 -B -m lab.cli scenarios`. It includes Easy, Medium, Hard, Extreme and Nightmare cases, fixed seeds, topology parameters, expected outcomes, and support statuses. Reusing the same topology, seed and conditions reproduces the experiment identifier. The catalogue has no optimizer and never changes PRNL policy.

## Status meanings

- `VERIFIED`: the stated local assertion passed within its named scope. It does not imply a physical-router or WAN result.
- `APPROXIMATED`: the lab has a useful fixture, but it does not establish the requested behavior exactly.
- `UNSUPPORTED`: the lab cannot currently construct or exercise that model.
- `NOT_RUN`: a scenario is possible in principle but was not executed, usually because a prerequisite or safe interface is missing.

A topology may be `VERIFIED` for namespace wiring while its NAT behavior remains `APPROXIMATED` and its Core experiment is `NOT_RUN`.

## Topology and behavior scope

| Scenario | Topology / packet status | PRNL Core status |
|---|---|---|
| Public↔Public | `VERIFIED` isolated IX | `VERIFIED` for pinned/unpinned v3 Direct QUIC only |
| NAT↔Public, both NAT placements | `VERIFIED` wiring and local STUN source observation; kernel behavior `APPROXIMATED` | `NOT_RUN` (local-only provider selection missing) |
| NAT↔NAT | `VERIFIED` wiring and both NAT-originated observations; kernel behavior `APPROXIMATED` | `NOT_RUN` |
| Double / cascaded NAT | `VERIFIED` wiring and outer mapping observation; not CGNAT | `NOT_RUN` |
| EIM/ADM/APDM, EIF/ADF/APDF, port allocation, lifetime, hairpin | `VERIFIED` in UDP emulator packet vectors only | `UNSUPPORTED` as transparent Core topology |
| Asymmetric, UDP unavailable, shared CGNAT | `UNSUPPORTED` | `UNSUPPORTED` |
| Latency/loss | `VERIFIED` qdisc installation with bounded parameters and seed; loss rate is not independently estimated | `NOT_RUN` |
| IPv6 unavailable | `VERIFIED` endpoints have IPv6 disabled and no global IPv6 address/default route | `NOT_RUN` |
| Port mapping disabled | Core startup snapshot was `disabled` in paired baselines | `VERIFIED` startup policy; router mapping capability not tested |
| Negative control | `VERIFIED` route lookup reports `NO_ROUTE` | R2 v3 attempt returned `TIMEOUT` with unknown failure category; Core did not emit typed `NO_ROUTE` |

Hairpin, short-lifetime, mapping/filtering and port-allocation verification here does not assert RFC 4787 conformance. In particular, the 120 ms lifetime is a deliberately short test fixture. See [RFC 4787](https://datatracker.ietf.org/doc/html/rfc4787) for UDP NAT behavioral requirements.

## Commands

Use only isolated laboratory commands for packet/topology checks:

```sh
python3 -B -m lab.cli preflight
python3 -B -m lab.cli scenarios
python3 -B -m lab.cli calibrate
python3 -B -m lab.cli topology-check --topology nat-public --seed 20261208
python3 -B -m lab.cli topology-check --topology public-nat --seed 20261208
python3 -B -m lab.cli topology-check --topology nat-nat --seed 20261208
python3 -B -m lab.cli topology-check --topology cascaded-nat --seed 20261208
python3 -B -m lab.cli topology-check --topology ipv6-unavailable --seed 20261208
python3 -B -m lab.cli topology-check --topology latency-loss --delay-ms 50 --loss-percent 2 --seed 20261208
python3 -B -m lab.cli topology-check --topology no-route --seed 20261208
```

A real-Core run is currently supported only for the isolated public↔Public fixture:

```sh
python3 -B -m lab.cli run \
  --topology public-public \
  --binary /var/tmp/prnl-lab-build/pornaul \
  --commit 8780d59f8cd737da7152307c0e711894f0b6b827 \
  --seed 20261208 \
  --results /var/tmp/prnl-lab-results/r2.jsonl
```

This checks two clean temporary profiles, authenticated expected Peer IDs and session proof, Direct path and transport, Control, bidirectional Ping, Chat acknowledgements, and cleanup. It does not exercise a coordinator, a third cold peer, Relay v2, DCUtR, or Relay-preserving fallback. The current harness reports those as unsupported/not run rather than inferring behavior.

The backend requires Linux, Python 3, `unshare`, `nsenter`, `ip`, `nft`, `tc`, and `ping`. Rootless user/network namespaces must be permitted. It refuses intensive work below 5 GiB free task temporary space or 1 GiB available RAM; concurrency limits are two Core processes and ten namespaces. It never escalates privilege or changes system settings.

## NATlab and Patchbay references

[NATlab](https://github.com/danderson/natlab) exposes packet-level NAT dimensions including mapping reuse, IP pooling, port assignment, mapping refresh/timers, filtering, and hairpin source behavior. Its approach motivates keeping mapping and filtering independent and testing packets instead of trusting a router preset. This project does not copy its implementation or add it as a dependency.

[Patchbay's NAT guide](https://github.com/n0-computer/patchbay/blob/main/docs/guide/nat-and-firewalls.md) and [hole-punching reference](https://github.com/n0-computer/patchbay/blob/main/docs/reference/holepunching.md) use network namespaces and nftables to test kernel packet paths and describe which custom combinations the backend can express. PRNL LAB's current masquerade+conntrack fixture is much narrower; it does not claim Patchbay's configurable behavior. No Patchbay code or dependency was added.

## Boundaries

No WAN, SSH, gateway probe, scan, or host-facing network path is part of this lab. Six exploratory R2 NAT harness attempts invoked manual External STUN before its provider-catalog behavior was recognized; the isolated topology had no uplink, the runs failed, and the attempts stopped after tracing that behavior. This crossed the task's External STUN restriction as an action, although the namespace could not reach an external provider. See the disclosure in [the LAB.3.1 evidence report](../docs/lab-3-1-advanced-nat-lab.md). No Data Plane work or NAT.2 starts here. Production Core, dependencies, transport policy and candidate schemas are unchanged. LAB.4–LAB.7 remain future stages, even though the scenario catalogue describes them.
