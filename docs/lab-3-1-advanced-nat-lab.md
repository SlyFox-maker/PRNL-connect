# LAB.3.1 — Advanced NAT Emulation & Cold Genesis Validation

**Status:** completed local research checkpoint; not merged or published
**Base:** LAB.1–LAB.3 checkpoint `a7f495c430cf66602fa6f1975564bfbe3d652532`
**Branch:** `feature/lab-3-1-advanced-nat-lab`
**Scope:** `lab/`, the existing research harness adapter, and research documentation only. No PRNL production package or dependency changed.

## Executive findings

The lab now has two separate evidence paths:

1. A standalone UDP datagram emulator verifies exact mapping and filtering tuple vectors, port allocation, mapping expiry, hairpin delivery/drop, concurrency limits, and worker cleanup. It is bounded and task-local; it is not a transparent OS NAT and is not imported by the Core.
2. Isolated Linux namespace/NAPT topologies use nftables masquerade and conntrack. A local STUN Binding observer sees the actual source tuple of UDP packets arriving at the synthetic IX. NAT↔Public in either placement, NAT↔NAT in both outbound directions, Double NAT and cascaded NAT passed this mapping-address observation. The kernel NAPT behavior itself remains **APPROXIMATED**.

The R2 and NAT.1 Core baselines passed on the same isolated Public↔Public topology. This is not a NAT baseline. Core experiments behind NAT remain **NOT_RUN** because the existing `stun external` operation has no local-only observer/provider selection path through the Automation CLI/IPC. A candidate cannot be injected or relabeled as a production observation. The scenario catalogue records this blocker and does not mutate Core policy.

The current lab supports fewer things than the request's complete topology matrix: shared CGNAT allocation, asymmetric packet policy, UDP-only blocking, kernel hairpin topologies, and 3+ Core orchestration remain unsupported. Their statuses stay explicit.

## NATlab and Patchbay study

[NATlab](https://github.com/danderson/natlab) treats translation and filtering as packet questions and makes several dimensions independently configurable: mapping reuse, IP pooling, port assignment, mapping refresh direction and lifetime, filtering, and hairpin source behavior. Its README asks which external tuple a packet receives and where a returning packet is delivered. That is a useful model for evidence design; this project does not copy NATlab code or use it as a dependency.

[Patchbay's NAT guide](https://github.com/n0-computer/patchbay/blob/main/docs/guide/nat-and-firewalls.md) and [hole-punching reference](https://github.com/n0-computer/patchbay/blob/main/docs/reference/holepunching.md) use real Linux namespace and nftables paths. The documentation also names combinations their backend cannot express. That supports the distinction used here: kernel rules can be tested with packets, but rule presence alone does not prove the desired mapping/filtering matrix. PRNL LAB's current nftables fixture is only masquerade plus conntrack; it does not implement Patchbay's custom mapping modes.

[RFC 4787](https://datatracker.ietf.org/doc/html/rfc4787) describes UDP mapping, filtering, refresh and hairpin behavior as separate properties. The 120 ms emulator lifetime is intentionally a stress vector, not a standards-compliance claim; the RFC says a UDP mapping timer normally must not expire in less than two minutes, subject to the defined exception.

No NATlab/Patchbay implementation, runtime dependency, binary, or license file was added.

## Packet calibration

Command: `python3 -B -m lab.cli calibrate`
Result: **PASS, 9 packet-vector tests**, synthetic IPv4 UDP only, maximum 256 mappings, no transparent system NAT, no production runtime, no external route.

| Behavior | Packet assertion | Status / scope |
|---|---|---|
| Endpoint-independent mapping (EIM) | One internal UDP endpoint retained one mapped port across tested remote addresses and ports | **VERIFIED**, emulator |
| Address-dependent mapping (ADM) | Same remote IP with a changed remote port reused the port; another remote IP received a different port | **VERIFIED**, emulator |
| Address-and-port-dependent mapping (APDM) | Three distinct remote IP:port tuples received three mapped ports | **VERIFIED**, emulator |
| Endpoint-independent filtering (EIF) | Exact, same-IP/different-port, and other-IP inbound packets were delivered after mapping creation | **VERIFIED**, emulator |
| Address-dependent filtering (ADF) | Same-IP/different-port passed; another IP was filtered | **VERIFIED**, emulator |
| Address-and-port-dependent filtering (APDF) | Only the contacted remote tuple passed | **VERIFIED**, emulator |
| Port allocation | Port preserve, sequential allocation, seeded-random repeatability and unique ports were asserted | **VERIFIED**, emulator |
| Mapping lifetime | A 120 ms mapping expired; later traffic received another mapped port | **VERIFIED**, emulator |
| Hairpin | A second client reached a mapped endpoint when enabled; the packet was dropped when disabled | **VERIFIED**, emulator |
| Resource/lifecycle | Mapping and allowed-remote caps, concurrent updates, and all mapping/ingress workers on close | **VERIFIED**, emulator |

The emulator uses real UDP sockets and actual datagrams; its test frame carries an explicit synthetic destination. It does not implement IP forwarding, fragmentation, multiple subscribers sharing one public address, or a transparent QUIC/Core path. Hairpin tests assert delivery/drop, not RFC external-source tuple semantics. Results therefore certify only the stated vectors.

## Isolated topologies

`topology-check` results used seed `20261208`. Every reported topology has task-owned cleanup `PASS`, and the controller stayed in its isolated namespace. For NAT topologies, “local STUN observation” means a real Binding request crossed the Linux NAPT rule, and the IX observer's XOR-MAPPED-ADDRESS matched the expected synthetic egress address. It does not infer mapping reuse or inbound reachability.

| Topology | Namespace / packet result | Classification |
|---|---|---|
| Public↔Public | Virtual IX and ICMP request/reply pass | `topology_setup=VERIFIED`; NAT behavior N/A |
| NAT↔Public | NAT on endpoint A; one real UDP source-mapping observation and ICMP return path pass | Wiring/observation `VERIFIED`; kernel mapping/filtering `APPROXIMATED` |
| Public↔NAT | NAT on endpoint B; same checks pass | Wiring/observation `VERIFIED`; kernel mapping/filtering `APPROXIMATED` |
| NAT↔NAT | Both NAT-originated observer directions and IX-gateway return path pass | Wiring/observation `VERIFIED`; kernel mapping/filtering `APPROXIMATED` |
| Double NAT | Two chained nftables NAPT routers; egress source observation and IX-gateway return path pass | Wiring/observation `VERIFIED`; kernel mapping/filtering `APPROXIMATED` |
| Cascaded NAT | Same two-layer cascade behavior, kept separately named in the scenario model | Wiring/observation `VERIFIED`; not shared CGNAT |
| IPv6 unavailable | IPv6 disabled in both endpoint namespaces; zero global IPv6 addresses and zero default IPv6 routes | **VERIFIED** topology condition; Core run `NOT_RUN` |
| Port mapping disabled | Core startup snapshots on R2/NAT.1 show mapping `disabled` | **VERIFIED** in the Public↔Public Core runs; says nothing about router mapping support |
| Latency/loss | `tc netem` applied 50 ms delay and 2% configured loss with seed 20261208; qdisc/seed checked, ICMP smoke passed | Configuration `VERIFIED`; realized loss rate not measured; Core `NOT_RUN` |
| No route | Endpoint link removed; route lookup returned `NO_ROUTE` | Topology **VERIFIED**. R2 v3 Core attempt returned `v3_connectivity_timeout` / `TIMEOUT`, category `unknown`; Core did not emit typed `NO_ROUTE` |
| Asymmetric | No direction-specific policy fixture | **UNSUPPORTED** |
| UDP unavailable | No UDP-only filter/TCP fallback fixture | **UNSUPPORTED** |
| Hairpin enabled/disabled | Packet delivery/drop verified only in user-space emulator | Emulator **VERIFIED**; kernel topology **APPROXIMATED/UNSUPPORTED** |
| CGNAT | No shared external-address allocator, subscriber contention, or provider policy | **UNSUPPORTED** |

“Both directions” for NAT↔Public means both endpoint placements were independently instantiated and the NAT-originated packet mapping was observed in each. It does not mean that a public peer established an authenticated incoming PRNL session through the NAT.

## Local observers and Core blocker

The task-local observer implements only a bounded RFC 5389 Binding request/response and returns the packet source as XOR-MAPPED-ADDRESS. `local_stun_probe.py` binds a real UDP socket inside the endpoint namespace, validates the response source and transaction, and compares the mapped address with the expected synthetic IX egress address. It never feeds a candidate to PRNL.

Source review of `internal/node/external_stun.go` and the CLI confirms that `RequestExternalSTUN` builds a provider list from the configured catalog and custom servers. Automation CLI/IPC does not expose a request parameter that selects only a lab-owned observer. Candidate injection or relabeling an arbitrary response as a Core observation would violate the existing candidate/authentication boundary. The concrete missing interface is a consented, bounded local-only observer selection for a test-owned Core run, while preserving the same production validation and observation provenance. That would require a separately authorized Core/Automation CLI design; no production change is made here.

**Disclosure:** six exploratory R2 NAT harness attempts invoked the production `stun external` action before the provider-catalog behavior was recognized. Each Core was inside the task-owned isolated namespace; the only default route ended at the synthetic IX gateway, with no uplink or host-facing interface. The attempts failed with `stun_failed`; a later isolated result showed zero external-STUN requests and zero fresh observations. No packet had a path to an external provider, and no candidate was injected. This still contravened the requested “no external STUN” restriction as an action, even though the isolated network prevented external reachability. After tracing the catalog behavior, Core NAT attempts were stopped. No further External STUN, WAN, SSH, gateway or scan actions were taken.

## PRNL Core experiments and baselines

The production harness uses two clean temporary Core profiles, Interactive Invite v3 over the existing Automation CLI/profile IPC, and disables Relay, port mapping, Distributed/External STUN and DCUtR. It validates the authenticated expected Peer ID, proof, Direct path/transport, Control, bidirectional Ping, Chat acknowledgements and cleanup.

R2 `8780d59f8cd737da7152307c0e711894f0b6b827` and NAT.1 `c05db9ef01b61d85aad0687b2f5cc3bf8e66a279` used the same Public↔Public isolated IX and seed `20261208`:

| Check | R2 | NAT.1 |
|---|---:|---:|
| Source checkpoint | `8780d59f8cd737da7152307c0e711894f0b6b827` | `c05db9ef01b61d85aad0687b2f5cc3bf8e66a279` |
| Binary SHA-256 | `f1a73a53c71a80c0a42983b539b3314225db67eba1c92b17b58af6821265f537` | `00be7cfb09115ad117899f55b14d2d4824c5bff99a96e60643b246120fedb0fe` |
| Pinned v3 authenticated proof | PASS | PASS |
| Unpinned v3 identity confirmation + proof | PASS | PASS |
| Path / transport, both sessions | Direct / QUIC | Direct / QUIC |
| Time to connection, pinned / unpinned | 45 / 64 ms | 43 / 66 ms |
| Control, bidirectional Ping | PASS | PASS |
| Chat, bidirectional acknowledgement | PASS | PASS |
| Task profile/process cleanup | PASS | PASS |

This is one harness run per checkpoint and two session cases per run, not a sample suitable for statistical claims. The timing values differ by only 2 ms across paired cases; no efficiency conclusion is drawn. Core diagnostic attempt count is unavailable.

| Requested Core experiment | Status | Reason |
|---|---|---|
| Cold Genesis, no coordinator or Relay, Public↔Public | **VERIFIED** | The two-peer v3 flow passed on both checkpoints |
| Cold Genesis behind NAT, no coordinator/Relay | **NOT_RUN** | Local-only Core observer selection blocker above |
| Cold Genesis with coordinator | **UNSUPPORTED** | Harness has no bounded three-Core coordination lifecycle |
| Peer-assisted introduction | **UNSUPPORTED** | No supported three-cold-peer CLI/IPC experiment |
| Circuit Relay v2 | **UNSUPPORTED** | No third-Core reservation/dial fixture |
| DCUtR direct upgrade | **UNSUPPORTED** | Current v3 lab profile disables DCUtR and does not capture the tracer result |
| Relay retained after failed Direct | **UNSUPPORTED** | Requires the missing multi-Core Relay v2 fixture |
| Negative-control Core Invite | **INCONCLUSIVE** | Route lookup was `NO_ROUTE`; v3 CLI/IPC timed out without a typed route error |

The no-route Core run used the R2 binary, fresh profiles, port mapping/Relay/STUN/DCUtR disabled, and a 10-second connect deadline. It returned `TIMEOUT` and did not authenticate a peer. The independent route lookup is verified as `NO_ROUTE`; the Core diagnostic is not. No result from an unestablished direct connection is called a PRNL defect. A production diagnostic change is outside this task's authorization.

## Deterministic scenario catalogue

`python3 -B -m lab.cli scenarios` emits JSON with schema version, support legend, topology and behavior status, the exact Core NAT blocker, and five complexity levels. Each level has a fixed seed and concrete topology/condition descriptions:

- **Easy:** Public↔Public Direct baseline; NAT↔Public local mapping observation.
- **Medium:** NAT↔NAT mapping observations with bounded latency; APDM/APDF versus EIM/EIF packet fixture.
- **Hard:** endpoint-dependent pair, Double NAT, and a 120 ms emulator lease as separate cases.
- **Extreme:** cascaded NAPT with seeded netem loss; asymmetric and UDP-blocked cases remain unsupported.
- **Nightmare:** shared CGNAT (unsupported), both emulator hairpin settings, verified IPv6 absence, and the verified `NO_ROUTE` negative control.

The identifier is a SHA-256 prefix over schema, topology, seed and normalized conditions. Seeded netem loss and the emulator's seeded port allocator can be replayed. The scenario catalogue is a future LAB.4–LAB.7 input only: there is no automatic optimization, no generated policy recommendation, and no production-policy mutation.

## Validation and resource limits

- `python3 -B -m unittest lab.test_lab scripts.test_research_harness` — **PASS**, 37 tests, one expected platform-specific skip.
- `python3 -B -m lab.cli calibrate` — **PASS**, nine UDP packet vectors.
- `python3 -B -m lab.cli topology-check ...` — **PASS** for Public↔Public, NAT↔Public, Public↔NAT, NAT↔NAT, Double NAT, cascaded NAT, IPv6 unavailable, seeded 50 ms/2% netem setup, and `NO_ROUTE`.
- `python3 -B -m lab.cli run --topology no-route ... --connect-timeout 10` — connection did not form as expected, but Core reported `v3_connectivity_timeout` with unknown category, so the requested typed `NO_ROUTE` Core outcome is **NOT VERIFIED**; the command exits nonzero for this mismatch.
- `git diff --check` — required again after the report and docs are finalized.
- No Go production source changed; Go suite, Go vet and cross-build were not run for this lab-only change.
- Resource checks before the Python topology/calibration batch: `/` and `/var/tmp` each had 21 GiB free; available RAM was about 2.2 GiB; the checks ran sequentially with two-Core and ten-namespace limits.
- Native Windows lab runtime: **NOT RUN**; this backend is Linux-only.
- Graphify: Graphify-first was followed; final `--check`, `build`, freshness and HTML parser checks passed. Freshness is **CURRENT** across 282 eligible inputs.

All task-owned processes and namespaces were stopped. Temporary Core builds, result JSONL, the R2 worktree, diagnostic roots and Python bytecode created for this task are removed after final validation. Persistent Go caches, user profiles, identities, and unrelated artifacts are preserved.
