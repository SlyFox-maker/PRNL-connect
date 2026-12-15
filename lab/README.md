# PRNL Virtual NAT Research Laboratory

LAB.1–LAB.3.3 are isolated development tools. PRNL does not import `lab/`. The Linux backend creates a rootless user/network namespace, task-owned virtual IX links, endpoint namespaces, and optional nftables/conntrack NAPT routers. The controller has no default route or host-facing interface. Router default routes terminate at the isolated synthetic IX. It does not need host root and does not change the host namespace, routes, firewall, sysctls, user profiles, identities, or Go caches.

The controller reuses `scripts/research_harness.py` for Core startup and supported Automation CLI/profile IPC Invite operations. It does not implement an alternate semantic Invite validator or inject candidates. `lab/core_launcher.py` scopes harness-owned Core processes to their assigned namespaces. All profiles, identities, IPC endpoints, and results are task-owned temporary state. Core tests that need lab-only diagnostics require the separately built, ignored `lab/artifacts/pornaul-lab`; its `pornaul_lab` build tag exposes only a manually invoked local observer selected from the isolated IX. Standard `pornaul` can also be exercised without lab interfaces: when the protected namespace map assigns an isolated observer, the launcher injects only that address through the ordinary `-external-stun-provider` option and restricts requests to it with `-external-stun-only-provider`. Caller-supplied providers, overrides, and external routes remain rejected. External STUN is never enabled automatically by the harness.

## Permanent validation workflow

The lab is the primary experimental validation tool for approved Connectivity Core, NAT traversal, transport selection, Recovery, and Genesis changes. Run only the scenarios relevant to each small checkpoint and its regressions; reserve the expanded matrix for major NAT checkpoints. Compare stable checkpoints under matching conditions when applicable. Documentation-only and non-network-behavior changes do not require Core experiments. Field runs require separate approval and standard user binaries. See the [permanent validation workflow](../docs/laboratory-first-validation-workflow.md) and [`lab/AGENTS.md`](AGENTS.md) for the full policy, evidence requirements, compile-time separation, and resource gates.

## NAT.3 Invite v4 laboratory runner

`python3 -B -m lab.cli run --invite-protocol v4` exercises the actual Automation CLI/IPC `invite v4` and `connect <URL> --confirm-peer` flow with fresh task-owned identities. By default it runs independent A→B and B→A cold pairs; `--direction` selects one. On supported existing topologies it covers two-Core cold runs. On `nat-nat` or `public-public`, `--coordinator-relay` enables a third isolated public Core with explicit Coordination v2 opt-in and Relay service. NAT↔NAT defaults to the existing coordinator/Relay path scenario. Public↔public is the Direct-with-coordinator control for matrix case H. The optional `--coordinator-direct-control` is restricted to NAT↔NAT: both participant Cores keep Relay disabled and do not reserve Relay circuits, and the runner accepts only an authenticated Direct target path. The coordinator fixture's Relay service remains available internally, but it cannot carry the target session without participant reservations. Each direction receives separate fresh participant profiles; the coordinator profile is task-owned. The runner checks expected full identities internally, authenticated target session proof, Control, bidirectional Ping and acknowledged Chat, then cleans only its own profiles and processes. Results redact raw Peer IDs, candidates and URIs.

The three-Core fixture verifies participant connections to the explicitly opted-in coordinator, the advertised v4 coordinator entry, and (for NAT↔NAT Relay runs) participant Relay reservations. Public↔public case H verifies the coordinator link and v2 opt-in without requiring a participant Relay reservation; this is a Direct-path control. NAT↔NAT `--coordinator-direct-control` similarly authenticates the coordinator but requires a Direct target path and omits participant Relay reservations. The runner also records whether v4 authorization/grant events actually occurred. If ordinary Direct Genesis succeeds first, the coordinator grant is reported as `NOT_RUN`; the runner does not claim coordination was exercised. Block 6's NAT↔NAT three-Core case authenticated both v4 Invite directions through QUIC Relay with coordinator authorization, grant receipt, target proof, applications, and Relay reservation preservation. External STUN was correctly skipped before sending a packet because an internal candidate was available; it was not treated as reachability proof. Block 7 added per-target cancellation. The corrected post-fix H run passed the public↔public Direct-with-coordinator control in both Invite directions with proof, Control/Ping/Chat and cleanup, but direct Genesis won before grant authorization (`coordinator_grant_flow=NOT_RUN`). Thus the run does not demonstrate cancellation of a grant RPC already in flight; Node cancellation and Race regressions pass. The virtual NAT remains approximate and says nothing about physical networks. See the per-case A–L evidence in [`docs/nat-3-distributed-coordination-plan.md`](../docs/nat-3-distributed-coordination-plan.md).

To request the local coordinator/Relay fixture explicitly, use:

```sh
python3 -B -m lab.cli run \
  --topology nat-nat --coordinator-relay --invite-protocol v4 \
  --binary lab/artifacts/pornaul-lab \
  --commit <40-character-checkpoint-sha> \
  --results /var/tmp/prnl-lab-results/nat-nat-v4-coordinator.jsonl
```

To compare Direct-only Genesis with an authenticated coordinator on the base NAT↔NAT topology, add `--coordinator-direct-control`. This keeps the two participant Relay policies disabled and requires an authenticated Direct target path; it does not change the default NAT↔NAT coordinator/Relay run. The switch is intentionally unavailable on heterogeneous-depth topologies until those coordinator fixtures are verified.

```sh
python3 -B -m lab.cli run \
  --topology nat-nat --coordinator-relay --coordinator-direct-control \
  --invite-protocol v4 --capture-packets --seed 20261213 \
  --binary lab/artifacts/pornaul-lab \
  --commit <40-character-checkpoint-sha> --source-state working-tree \
  --results /var/tmp/prnl-lab-results/nat-nat-v4-coordinator-direct.jsonl
```

This is still a rootless, isolated IX experiment. The runner uses the standard CLI/IPC flow; the local lab observer and coordinator are task-owned. A reported coordinator grant `PASS` requires the authenticated authorization and the responder's redeemed grant receipt events. Candidate entry presence alone is not counted as grant use.

## NAT.4 selective UDP guard and v4 TCP Relay diagnostics

`udp-unavailable` installs bounded nftables rules on the outer NATs that drop UDP only between the two target peers. Coordinator/Relay and local observer traffic use separate addresses and remain allowed. The topology check sends an explicit canary each way and verifies both drop counters and routes. Core runs require `--capture-packets`; capture summaries expose packet flags and pair-specific counts without retaining raw addresses or packet payloads. The NAT behavior is Linux conntrack NAPT **APPROXIMATED**, not an exact mapping/filtering model.

For the v4 TCP Relay scenario, the harness supplies the coordinator's task-local TCP listener as the entry address. This allows the existing authenticated endpoint-observation mechanism to expose a current TCP candidate in the signed Invite and Accept. The coordinator still has QUIC available for other lab cases; the selected v4 entry and participant-to-coordinator path are TCP. The run uses the production Automation CLI/IPC `invite v4` and `connect <URL>` flow.

Example, requiring the ignored `lab/artifacts/pornaul-lab` binary:

```sh
python3 -B -m lab.cli run \
  --topology udp-unavailable --coordinator-relay --capture-packets \
  --invite-protocol v4 --direction a-to-b \
  --binary lab/artifacts/pornaul-lab \
  --commit <40-character-checkpoint-sha> --seed 20261210 \
  --results /var/tmp/prnl-lab-results/udp-unavailable-v4.jsonl
```

The runner separately reports the v4 authenticated Relay/application result and whether TCP DCUtR is proven by both the tracer and packet evidence. Pure TCP SYN packets without a tracer-confirmed direct connection do not count as a hole punch. On 2026-12-10, both v4 Invite directions authenticated over TCP Relay and passed session proof, Control/Ping/Chat, coordinator grant, and Relay preservation; both DCUtR attempts failed. A targeted B→A capture with default libp2p TCP reuseport observed a TCP three-way handshake across both NAT interfaces followed by RST, while a controlled `LIBP2P_TCP_REUSEPORT=false` run produced no peer SYN-ACK. No authenticated Direct TCP path formed; the cause after TCP setup remains unresolved. The packet NAT model remains approximate.

The exact v4 TCP-only WAN flow was attempted in both Invite directions using standard binaries, but both sides had zero usable candidates and zero dial attempts because the TCP-only Core had no UDP socket for STUN observation. These are setup-inconclusive results, not TCP dial failures. Dual-transport WAN v4 succeeded over Direct QUIC and Recovery restored that path; see [`docs/reports/nat-4-tcp-hole-punching.md`](../docs/reports/nat-4-tcp-hole-punching.md) for the versioned evidence and limits.

## NAT.5 WSS coordinator / Relay underlay

`--wss-relay` adds a task-local three-Core fixture to NAT↔NAT Invite v4 runs. It is restricted to `--topology nat-nat --coordinator-relay --invite-protocol v4 --capture-packets`. The task-local coordinator uses the production automatic certificate bound to its PRNL Peer ID; the fixture creates no CA and injects no trust roots. The normal CLI/IPC Invite v4 flow, target authentication, session proof, Control, Ping, Chat, and Circuit Relay v2 remain in use. Packet summaries confirm WSS TCP handshakes at each NAT and the selective TCP/UDP peer-to-peer guard verifies those direct paths are blocked. Raw certificates, addresses, packet payloads, and peer IDs are not retained in the result.

Example, using the ignored lab binary and task-owned result path:

```sh
python3 -B -m lab.cli run \
  --topology nat-nat --coordinator-relay --wss-relay --capture-packets \
  --invite-protocol v4 --seed 20261210 --connect-timeout 45 \
  --binary lab/artifacts/pornaul-lab \
  --commit <source-checkpoint-sha> --source-state working-tree \
  --results /var/tmp/prnl-lab-results/nat-nat-v4-wss.jsonl
```

The Linux nftables/conntrack mapping/filtering remains **APPROXIMATED**. This proves the application can use an authenticated Peer-ID-bound WSS underlay to reach its existing Relay v2 coordinator in this isolated fixture; it does not establish Internet reachability, reachability through managed HTTPS proxies, broad NAT equivalence, or WAN performance. The WSS-enabled mode is intentionally unavailable on other topologies and protocols until a fixture can independently verify its network path.

## NAT.5 Direct connectivity baseline

The preliminary current↔current Invite v4 benchmark covers Public↔Public, NAT↔Public in both placements, one-layer NAT↔NAT, heterogeneous one-vs-two NAPT depth, and a bounded latency/loss condition. Direct QUIC passed both cold Invite directions through Level 1. The tested one-layer NAT↔NAT Direct Genesis timed out in both directions both with no coordinator and with authenticated coordinator links; the coordinator did not reach grant/proof and no target Relay reservation was used. Levels 3–4 exact Core mapping/filtering combinations, shared CGNAT, jitter, and coordinator fixtures for asymmetric NAT depth remain unsupported. Exact measurements and caveats are in [`docs/reports/nat-5-direct-connectivity-benchmark.md`](../docs/reports/nat-5-direct-connectivity-benchmark.md).

## NAT.2.5 integrated validation

The lab build emits a bounded per-Core JSONL trace only when the isolated harness supplies a private trace path. Records use peer and endpoint aliases; raw Peer IDs, multiaddrs, free-form errors, tokens, and user traffic are omitted. The trace distinguishes PRNL candidate evaluation and Host.Connect input requests from the authenticated endpoint actually observed. The pinned libp2p metrics hook provides completed address-dial failures and aggregate dial-worker completion, but no per-address start callback, no exact address execution order, and no Peer ID on a failed-address callback. Do not interpret the request's input list as actual dial order.

An explicit warm Recovery run can retain both Core processes and temporary identities after a Direct Interactive v3 session, verify the earlier authenticated Direct evidence, block UDP only in the participant's task namespace, and request a controlled disconnect. The harness records the subsequent Recovery Host.Connect and authenticated Direct/TCP restoration, plus Control, Ping, Chat, proof, elapsed time, and task-namespace drop counters. Optional `--warm-generation-change` adds a task-owned dummy interface before the trigger; it changes network generation but does not recreate sockets. This fixture is not a NAT mapping model and does not itself exercise Relay fallback.

Example, using a freshly built `pornaul-lab` and a private task-owned results path:

```sh
python3 -B -m lab.cli run \
  --topology public-public --direction a-to-b --warm-recovery \
  --binary lab/artifacts/pornaul-lab \
  --commit <source-checkpoint> --seed 20261208 \
  --results /var/tmp/prnl-nat25/public-warm.jsonl
```

The matched baseline/after warm run and the final matched three-Core Relay run are documented in [`docs/nat-2-5-integration-validation.md`](../docs/nat-2-5-integration-validation.md). A first final-tree warm replay was inconclusive because the harness selected only the first reported connection; a regression now verifies that all active paths are considered, and the corrected rerun passed. Historical attempts below the then-current 1 GiB RAM gate were refused before setup; this gate has since been replaced with a MemAvailable/swap/PSI-based safety guard. Kernel nftables/conntrack NAT remains **APPROXIMATED**. Exact per-address dial order, independent directional loss/latency, delayed reverse Core dialing, IPv6-only/dual-stack, shared CGNAT, and exact mapping/filtering profiles remain unsupported or not run.

## LAB.3.2 findings

Both standard and lab builds use the existing External STUN CLI action and shared QUIC UDP socket in the isolated fixture. A genuine local RFC 5389 Binding exchange returns the source endpoint observed at an IX observer. Core records its existing `observed-unverified` provenance, socket identity/generation, and network generation; the harness checks the mapped endpoint against its fixture without treating it as reachable proof. The lab-only build-tagged provider selector accepts only the injected isolated observer on `8.8.8.0/24:3478`. For standard builds, the ordinary custom-provider and provider-only options constrain probes to that same fixture endpoint. The harness rejects caller overrides, automatic STUN, and observer calls without a valid isolated profile map. No unrestricted IPC command or production provider-catalog edit was added.

The standard-build regression confirms that `-lab-local-stun-provider` is absent from help and rejected if passed. The lab build requires the explicit namespace marker and a distinct parent network-namespace inode. Existing namespace isolation remains a separate guard. The harness allowlist rejects external STUN operations before CLI execution; Python regression tests exercise both the accepted local observer case and rejected external/no-observer cases.

Real Core runs used commit `64a758afffe5eced8e4b4f65592973d765289535`, binary SHA-256 `82dd833385d0718db9ecf7274e14a5ab170c8a8388f10cf695f520f7ece3bd15`, and seed `20261208`. Public↔Public, NAT↔Public in both placements, Double NAT, and a two-router cascade completed pinned and unpinned Interactive v3 over Direct QUIC. Authenticated Peer ID checks, session proof, Control, bidirectional Ping, bidirectional acknowledged Chat, and cleanup passed. Each NAT endpoint had a fresh, actual shared-socket local STUN mapping observation. The nftables/conntrack mapping and filtering model is still **APPROXIMATED**; each topology has one bounded run and no statistical inference is made.

Two NAT participants without coordinator, Relay, or DCUtR each produced a fresh mapped observation, but Direct-only Interactive v3 timed out without an authenticated session. A separate three-Core run connected both NAT participants to an isolated public coordinator/Relay, obtained two Relay v2 reservations, and completed authenticated Interactive v3 over QUIC Relay. Relay reservations remained after DCUtR failed with the tracer category `dcutr_failed`; no direct upgrade was confirmed. The signed Invite contained one `identify` and two `relay-reservation` candidates, and zero `peer-assisted` candidates. Peer-assisted-only exchange therefore remains **NOT_RUN**.

The negative-control route lookup verified `NO_ROUTE`; the Core session itself timed out and emitted no typed `NO_ROUTE` result. Exact EIM/ADM/APDM, EIF/ADF/APDF, port selection, lifetime, and hairpin vectors remain independently verified by the real-UDP emulator only. Those vectors are not transparent Core NAT experiments. Shared-address CGNAT, asymmetric policy, UDP-only blocking, and kernel hairpin remain unsupported.

The full evidence and the standard-runtime incident disclosure are in [`docs/lab-3-2-core-integration.md`](../docs/lab-3-2-core-integration.md). The older LAB.3.1 report preserves its historical findings and six external-provider invocation disclosure.

## LAB.3.3 asymmetric cold-genesis results

The LAB.3.3 research gate is complete, but the requested A→B failure / B→A authenticated Direct asymmetry was **not reproduced**. No peer-specific block was used. Four paired cold experiments across heterogeneous 1↔2 and 2↔1 NAPT depths produced TIMEOUT in both directions.

The lab backend was extended with a static UDP/QUIC port-forward fixture on one participant only. The task-local DNAT and firewall rule were verified on every layer. In three completed cold pairs (six Core runs, two seed pairs for mapping on A and one for mapping on B), both Invite directions completed authenticated Direct QUIC. The static mapping selected the opposite endpoint as actual QUIC dialer; it did not create Invite-direction asymmetry. A fourth pair stopped before namespace or Core startup under the historical 1 GiB gate.

The experiment altered neither production Core nor automatic port-mapping policy. Exact mapping/filtering profiles, independent mapping lifetimes, CGNAT, TCP-only fallback, IPv6, warm-state runs, and field-derived recovery scenarios remain unsupported or not run. Kernel mapping/filtering stays **APPROXIMATED**. See [`docs/lab-3-3-asymmetric-cold-genesis.md`](../docs/lab-3-3-asymmetric-cold-genesis.md) for per-seed evidence, packet summaries, harness fixes, resource-gate details, and backend requirements. LAB.3.3 did not authorize NAT.2 or LAB.4.

NAT.2.5 added the warm-state Recovery fixture and lab-only trace summaries. In the matched one-seed Public↔Public pair, both builds recovered over Direct TCP after task-namespace UDP drops. The NAT.2.5 trace showed a fresh authenticated path rank and the same selected TCP endpoint as baseline; the input candidate list alone does not show native address execution order. The 34 ms/29 ms one-run timing difference is not a measured improvement. The final-tree warm rerun was not started under the historical 1 GiB gate. See [`docs/nat-2-5-integration-validation.md`](../docs/nat-2-5-integration-validation.md) for the exact run IDs, caveats, and further validation gaps.

## LAB.3.1 packet calibration

`python3 -B -m lab.cli calibrate` runs nine independent IPv4 UDP packet-vector tests through a bounded lab-only user-space emulator. Verified vectors cover endpoint-independent, address-dependent and address-and-port-dependent mapping; the corresponding three filtering rules; preserved, sequential and seeded-random port selection; 120 ms mapping expiry/reallocation; hairpin delivery and drop; resource bounds; concurrent updates; and worker shutdown. This emulator is a UDP datagram fixture, not a transparent IP NAT, not a Core adapter, and not a production dependency.

The Linux topology backend separately uses nftables masquerade plus conntrack. `topology-check` confirms task-local wiring and uses a local RFC 5389 Binding observer to report the real UDP source address seen at the isolated IX. The observed endpoint matched the expected synthetic outer address in NAT↔Public (both placements), NAT↔NAT (both outbound observations), Double NAT, and cascaded NAT. This does **not** classify kernel mapping reuse or filtering: kernel NAPT remains **APPROXIMATED**.

At LAB.3.1 the Core-side local-only observer hook had not yet been added; that historical blocker was addressed by the compile-tagged LAB.3.2 test integration above. The six manual External STUN attempts from the older R2 lab investigation remain disclosed in the LAB.3.1 report and are not repeated here.

The strategy catalogue is machine-readable JSON from `python3 -B -m lab.cli scenarios`. It includes Easy, Medium, Hard, Extreme and Nightmare cases, fixed seeds, topology parameters, expected outcomes, and support statuses. Reusing the same topology, seed and conditions reproduces the experiment identifier. The catalogue has no optimizer and never changes PRNL policy.

## Status meanings

- `PASS`: the bounded assertion or complete Core workflow passed for the stated topology and build.
- `FAIL`: an instrumented operation returned a verified failure; it is topology-specific evidence, not a general NAT conclusion.
- `TIMEOUT`: the bounded deadline expired without an authenticated result.
- `INCONCLUSIVE`: required evidence was incomplete or ambiguous.
- `NO_ROUTE`: the isolated route lookup verified that no route exists; the Core may separately report `TIMEOUT`.
- `VERIFIED`: the stated local assertion passed within its named scope. It does not imply a physical-router or WAN result.
- `APPROXIMATED`: the lab has a useful fixture, but it does not establish the requested behavior exactly.
- `UNSUPPORTED`: the lab cannot currently construct or exercise that model.
- `NOT_RUN`: a scenario is possible in principle but was not executed, usually because a prerequisite or safe interface is missing.

A topology may be `VERIFIED` for namespace wiring while its NAT behavior remains `APPROXIMATED` and an individual Core scenario is `TIMEOUT` or `NOT_RUN`.

## Topology and behavior scope

| Scenario | Topology / packet status | PRNL Core status |
|---|---|---|
| Public↔Public | `VERIFIED` isolated IX | `PASS`, pinned/unpinned v3 Direct QUIC |
| Public↔Public with coordinator (case H) | `VERIFIED` isolated IX; three-Core coordinator control fixture | `PASS` Direct QUIC in both v4 Invite directions, proof, Control/Ping/Chat and cleanup; coordinator grant `NOT_RUN` because direct Genesis won first, so in-lab pending-grant cancellation is `INCONCLUSIVE` |
| NAT↔Public, either placement | `VERIFIED` wiring and local STUN source observation; kernel behavior `APPROXIMATED` | `PASS`, pinned/unpinned v3 Direct QUIC; one run per placement |
| NAT↔NAT, no coordinator or Relay | Kernel NAPT remains `APPROXIMATED`; transparent per-side mapping profiles are packet-validated | Kernel-NAPT `TIMEOUT` remains historical. The expanded Invite v5 reference matrix confirmed authenticated Direct QUIC for selected EIM↔ADM and ADM↔ADM profiles in both Invite directions, with no third PRNL peer; APDM-containing profiles timed out under tested filtering. See [NAT.6.4 v5 matrix](../docs/reports/nat-6-4-adaptive-mapping.md). |
| Heterogeneous NAT↔NAT, 1↔2 and 2↔1 layers | `VERIFIED` wiring and mapped observations; firewall/NAPT behavior `APPROXIMATED` | 8/8 cold directional runs `TIMEOUT`; no asymmetry reproduced |
| Heterogeneous NAT↔NAT with one-side static UDP forward | Task-local DNAT/allow rules verified on selected side's 1 or 2 NAT layers | 6/6 completed cold runs across 3 pairs `PASS` Direct QUIC; one final pair was stopped by the RAM gate; both Invite directions succeeded |
| NAT↔NAT with third-Core coordinator/Relay | `VERIFIED` isolated three-Core wiring; NAT behavior approximated by nftables/conntrack | LAB.3.2 v3: `PASS` over QUIC Relay; DCUtR `dcutr_failed`, Relay retained. NAT.3 v4: `PASS` both Invite directions over QUIC Relay; coordinator authorization/grant receipt, proof, Control, Ping, Chat and Relay preservation passed |
| Peer-assisted candidate exchange | No isolated peer-assist-only topology run | `NOT_RUN`; combined Relay Invite had zero `peer-assisted` candidates |
| Double / cascaded NAT | `VERIFIED` wiring and outer mapping observation; not CGNAT | `PASS` Direct QUIC, one run per topology |
| EIM/ADM/APDM × EIF/ADF/APDF, port allocation, lifetime, hairpin | Emulator packet vectors and per-side transparent UDP mapping/filtering profiles are supported; Core run evidence is recorded per scenario | The v5 factorial ICE screen covered all 45 mapping/filter profiles and both controlling roles; full Core v5 covered selected profiles and both Invite orientations. APDM-containing pairs did not authenticate in the tested direct-only cells; this is not a claim about all NATs. See [NAT.6.4 v5 matrix](../docs/reports/nat-6-4-adaptive-mapping.md). |
| Directional mapping/filtering, UDP unavailable, shared CGNAT | Exact packet policies and shared allocator remain `UNSUPPORTED`; one-sided static UDP DNAT is a separate verified fixture | Target A→B-fail / B→A-Direct asymmetry `NOT_REPRODUCED`; TCP-only and CGNAT Core tests `NOT_RUN` |
| Latency/loss | `VERIFIED` qdisc installation with bounded parameters and seed; loss rate is not independently estimated | `NOT_RUN` for the Core matrix |
| IPv6 unavailable | `VERIFIED` endpoints have IPv6 disabled and no global IPv6 address/default route | `NOT_RUN` for Core connectivity |
| Automatic port mapping disabled | Core startup snapshot was `disabled` in the paired runs | Startup policy `VERIFIED`; static lab DNAT cases are reported separately and do not simulate UPnP/PCP |
| Negative control / NAT.3 case L | Route lookup `NO_ROUTE`, seed `20261219` | v4 Core timed out in both directions without authentication/proof; cleanup `PASS`; overall lab classification `NO_ROUTE`, no typed Core `NO_ROUTE` result |

NAT.3 cases A/B/K have passing Core evidence for their stated public/approximate NAT scopes. Case I's v3 warm-Recovery control passed after generation change and task-namespace UDP block; v4 alternate-coordinator Recovery remains unsupported. Cases C/F/G/J need more than the fixture's single coordinator, and D has no stale-target v4 lab fixture. Case E has targeted identity, signature, binding and replay regressions. See the case matrix in [`docs/nat-3-distributed-coordination-plan.md`](../docs/nat-3-distributed-coordination-plan.md).

Hairpin, short-lifetime, mapping/filtering and port-allocation verification here does not assert RFC 4787 conformance. In particular, the 120 ms lifetime is a deliberately short test fixture. See [RFC 4787](https://datatracker.ietf.org/doc/html/rfc4787) for UDP NAT behavioral requirements.

### NAT.6.4.1 predictive allocation research

`python3 -B -m lab.predictive_nat_models --trials 20000 --seed 641401` runs bounded offline probability and sensitivity models for N+1, the source EVM/PSM equations, variable increments, adaptive rates, mapping churn, bounded candidate unions, and birthday/set-intersection guesses. It opens no sockets and makes no network requests. Assumptions and the original EVM/PSM source-equation transcription are documented in the report; these simulations are not a PRNL success rate.

`python3 -B -m unittest lab.test_predictive_nat_models -v` checks calculations, reproducibility, and work bounds. `python3 -B -m lab.cli calibrate` runs the packet calibration suite in the supported isolated launcher, including 20 fixed-seed packet pairs per method on an asymmetric APDM/APDF↔EIM/EIF profile. The synthetic UDP marker delivery was N+1 2/20, EVM 1/20, and PSM 8/20. These small fixed-seed results are not statistics or authenticated NAT traversal: the suite does not run Invite v5, ICE nomination, Peer ID authentication, or Core application traffic, and the emulator is not evidence about physical NAT allocators. No candidate spray is performed. See the [NAT.6.4.1 report](../docs/reports/nat-6-4-1-predictive-probabilistic.md) and [NAT-PROB-016](../docs/NAT_PROBLEM_KNOWLEDGE_BASE.md#nat-prob-016--psm-packet-matches-in-one-synthetic-asymmetric-allocator-profile).

## Commands

Use only isolated laboratory commands for packet/topology checks:

```sh
python3 -B -m lab.cli preflight
python3 -B -m lab.cli scenarios
python3 -B -m lab.cli calibrate
python3 -B -m lab.cli topology-check --topology nat-public --seed 20261208
python3 -B -m lab.cli topology-check --topology public-nat --seed 20261208
python3 -B -m lab.cli topology-check --topology nat-nat --seed 20261208
python3 -B -m lab.cli topology-check --topology nat-nat-single-double --seed 20261211
python3 -B -m lab.cli topology-check --topology nat-nat-double-single --seed 20261212
python3 -B -m lab.cli topology-check --topology nat-nat-double-double --seed 20261213
python3 -B -m lab.cli topology-check --topology nat-nat-single-double-portmap-a --seed 20261211
python3 -B -m lab.cli topology-check --topology nat-nat-single-double-portmap-b --seed 20261212
python3 -B -m lab.cli topology-check --topology cascaded-nat --seed 20261208
python3 -B -m lab.cli topology-check --topology ipv6-unavailable --seed 20261208
python3 -B -m lab.cli topology-check --topology latency-loss --delay-ms 50 --loss-percent 2 --seed 20261208
python3 -B -m lab.cli topology-check --topology no-route --seed 20261208
```

The LAB.3.3 paired runner defaults to the heterogeneous depth and one-side static-forward NAT↔NAT fixtures. Use a new private task-owned output directory for each run:

```sh
python3 -B -m lab.asymmetric_search \
  --binary lab/artifacts/pornaul-lab \
  --commit 64a758afffe5eced8e4b4f65592973d765289535 \
  --output-root /var/tmp/prnl-lab33/heterogeneous-search \
  --seeds 20261211,20261212 \
  --max-runs 16
```

A real-Core run requires the ignored lab binary. NAT↔NAT with a third isolated coordinator/Relay is also available:

```sh
python3 -B -m lab.cli run \
  --topology nat-nat --coordinator-relay \
  --binary lab/artifacts/pornaul-lab \
  --commit 64a758afffe5eced8e4b4f65592973d765289535 \
  --seed 20261208 \
  --results /var/tmp/prnl-lab-results/nat-nat-relay.jsonl
```

The command checks three clean temporary profiles, the coordinator's Relay service, both authenticated bootstrap connections, both Relay reservations, and the supported signed Invite/Accept flow. It records candidate source counts only; the summary is non-authoritative and never changes candidates or connection decisions. The fixture runs DCUtR, then checks Relay retention and the ordinary application protocols. It requires `nat-nat`; other topologies are rejected.

The backend requires Linux, Python 3, `unshare`, `nsenter`, `ip`, `nft`, `tc`, and `ping`. Rootless user/network namespaces must be permitted. It records MemAvailable, free swap, memory PSI, and the OOM-kill counter. It blocks below 256 MiB available RAM, below 512 MiB when free swap is under 1 GiB, when full memory PSI avg10 is at least 5%, or below 5 GiB free task temporary space. The previous fixed 1 GiB RAM threshold is not used. Runs remain sequential, GOMAXPROCS=1/GOMEMLIMIT=384MiB, at most three live Core processes and ten namespaces; stop only task-owned lab processes if pressure becomes critical. It never escalates privilege or changes system settings.

## NAT.6.2 shared-socket ICE engine checks

`ice-engine-run` is a narrowly scoped test-only integration for the NAT.6.2 ICE path engine. It compiles/uses the `internal/node` test binary and runs only `TestLabICEPeer` inside two task-owned endpoint namespaces. Each peer starts a real `Node` Host, verifies that the NAT.6.1 dispatcher endpoint and libp2p QUIC socket share the expected local endpoint, and runs pinned Pion ICE over a dispatcher-managed logical queue. A private 0600 file in a 0700 run directory carries ephemeral ICE parameters between peers; this is not production Invite/Accept signaling and it cannot prove libp2p authentication, PRNL session proof, or application connectivity. The lab allowlists only the other task namespace's synthetic public address. The command never enables Relay or TURN.

Examples (run serially with a task-owned test binary):

```sh
python3 -B -m lab.cli ice-engine-run \
  --test-binary /var/tmp/prnl-nat62-iceengine/node-v2.test \
  --topology public-nat --seed 20261223 --controlling-side a
python3 -B -m lab.cli ice-engine-run \
  --test-binary /var/tmp/prnl-nat62-iceengine/node-v2.test \
  --topology nat-public --seed 20261223 --controlling-side b
python3 -B -m lab.cli ice-engine-run \
  --test-binary /var/tmp/prnl-nat62-iceengine/node-v2.test \
  --topology nat-nat --mapping-profile stable-port-preserving \
  --seed 20261223 --controlling-side a
python3 -B -m lab.cli ice-engine-run \
  --test-binary /var/tmp/prnl-nat62-iceengine/node-v2.test \
  --topology nat-nat --mapping-profile destination-port-mismatch \
  --seed 20261221 --controlling-side a
```

The stable fixture checks that each source socket's advertised observer port matches the peer-destination conntrack mapping. The mismatch fixture independently checks that those ports differ on both routers. Both are bounded Linux nftables/conntrack approximations, not full NAT conformance profiles. The default kernel NAPT case is also approximate. A passing nomination is an ICE path-check PASS only; do not call it Direct PRNL connectivity. A failed nominated pair under a verified mapping mismatch is not automatically a production defect. The NAT.6.2 report contains the tested matrix, standalone Pion comparison, and evidence limitations.

### NAT.6.3 transparent stable EIM/APDF reference

`stable-eim-apdf-reference` is separate from both `stable-port-preserving` and the Linux conntrack NAPT profiles. It uses a test-only transparent IPv4/UDP TUN worker with one external UDP socket per internal endpoint, a seeded non-port-preserving external port pool, EIM across destinations, and APDF exact-remote-tuple filtering. It adds no DNAT, static mapping, port-forward, inbound firewall exception, or Relay. Local fixed listener ports are only a test variable; they do not force the external mapping to preserve those ports. Do not describe this profile as a full RFC-conformance or physical-router model.

The calibrated controller checks it with ordinary UDP before Core runs:

```sh
python3 -B -m lab.cli calibrate
python3 -B -m lab.cli stable-eim-udp-check --seed 20261223
```

The validation covers simultaneous, A-first, B-first, and no-prior-peer-inbound sequences in fresh NAT state, captures both LAN/WAN sides, compares observer and peer mappings, and verifies exact APDF behavior. The NAT.6.3 run passed all four sequences. `ice-engine-run --mapping-profile stable-eim-apdf-reference` then passed with each controlling role; full `run --invite-protocol v5 --mapping-profile stable-eim-apdf-reference` passed fixed and dynamic local listeners in both Invite directions. The detailed results and seeds are in [`../docs/reports/nat-6-3-stable-eim-reference.md`](../docs/reports/nat-6-3-stable-eim-reference.md).

The older forced-one-port Linux SNAT reproducer remains available through `udp-nat-repro`; it tests a distinct constrained conntrack collision case and is not an EIM control. Do not use either model's outcome as a classification of user NAT behavior.

For full Core Invite v4/v5 NAT↔NAT runs, the older `--mapping-profile stable-port-preserving` installs outbound-only UDP SNAT rules accommodating dynamically selected Core listener ports. Use it only with `--topology nat-nat --capture-packets`; Relay, port mapping, static forwarding, and DCUtR remain off in this two-Core fixture. The backend independently checks that filtering stays stateful and no DNAT/inbound exception exists. The local STUN observation is compared with the dynamic shared QUIC listener, and conntrack correlates that candidate port with peer-destination flows. This remains an approximate Linux conntrack profile, not the EIM reference or an exact router emulator. The historical first v4 run timed out with one-sided candidate-flow evidence; later fixed/dynamic v5 results on the separate EIM/APDF reference are recorded in the NAT.6.3 closure report.

Example bounded Core scenario:

```sh
python3 -B -m lab.cli run \
  --topology nat-nat --mapping-profile stable-port-preserving \
  --binary lab/artifacts/pornaul-lab --commit 1233f889ba8ba87503e49d34b3839d424532dbb2 \
  --seed 20261223 --results /var/tmp/prnl-run.jsonl \
  --invite-protocol v5 --direction a-to-b --capture-packets
```

Run each Invite direction as a separate process invocation so each gets fresh namespaces, NAT state, profiles, and identities. A timeout, setup refusal, or inconclusive mapping result is not a valid stable-mapping pass.

### NAT.6.4 v5 observer, lifetime, and PCP controls

The v5 `run` command can place the local STUN observer at the opposite peer's public IP (`--stun-observer-placement peer-ip`, the default), at a separate task IX IP (`independent-ip`), or disable it (`none`). Independent placement tests whether the observation is useful for a different target destination; `none` tests candidate discovery without STUN. A no-candidate run is a discovery outcome and must not be reported as a failed dial.

For `--mapping-profile transparent-udp-reference`, `--mapping-lifetime-ms` bounds idle UDP mappings (50–3,600,000 ms) and `--invite-accept-delay-ms` injects a bounded delay (0–10,000 ms) after Invite creation before Accept. These controls are lab-only; they do not change production candidate TTLs, deadlines, retries, or keepalive policy.

The optional `--pcp-gateway-mode supported|unsupported` starts one PCPv2 test worker inside each task-owned single-layer NAT namespace. Supported mode accepts only the assigned Core endpoint, creates a maximum of eight exact lease-bound mappings, caps each grant at 120 seconds, and removes the corresponding DNAT/filter rules on Core DELETE, lease expiry, or worker shutdown. Unsupported mode advertises PCP unavailable and installs no mapping. The option is limited to Invite v5 NAT↔NAT with `kernel-napt-approx`, no STUN observer, and packet capture. It enables Core port mapping only for that explicit run. This fixture demonstrates only the lab gateway's response; it is not a model of an unmanaged upstream NAT or CGNAT.

Final NAT.6.4 results, including an authenticated Core Direct PCP-assisted run, the incomplete WAN-side capture caveat, the unsupported control, and no-observer/short-lifetime outcomes, are in [`../docs/reports/nat-6-4-adaptive-mapping.md`](../docs/reports/nat-6-4-adaptive-mapping.md#final-targeted-validation). The PCP fixture does not change production defaults or network policy.

## NATlab and Patchbay references

[NATlab](https://github.com/danderson/natlab) exposes packet-level NAT dimensions including mapping reuse, IP pooling, port assignment, mapping refresh/timers, filtering, and hairpin source behavior. Its approach motivates keeping mapping and filtering independent and testing packets instead of trusting a router preset. This project does not copy its implementation or add it as a dependency.

[Patchbay's NAT guide](https://github.com/n0-computer/patchbay/blob/main/docs/guide/nat-and-firewalls.md) and [hole-punching reference](https://github.com/n0-computer/patchbay/blob/main/docs/reference/holepunching.md) use network namespaces and nftables to test kernel packet paths and describe which custom combinations the backend can express. PRNL LAB's current masquerade+conntrack fixture is much narrower; it does not claim Patchbay's configurable behavior. No Patchbay code or dependency was added.

The `udp-unavailable` guard can preserve a Relay path while blocking UDP between target peers, but the current Core experiment did not complete TCP DCUtR. This remains a real NAT-traversal failure/limitation in the approximate kernel fixture, not evidence that the public Internet or all NATs behave the same way. Preserve the tracer failure, SYN-only packet evidence, and Relay fallback for later diagnosis; do not label it a successful TCP hole punch.

## Boundaries

### NAT.6.5 test-only Pion WebRTC DataChannel PoC

`ice-engine-run --engine webrtc-datachannel` reuses the isolated two-endpoint namespace launcher but runs Pion WebRTC ICE/DataChannel on a separate UDP socket. It exchanges a signed v5 Invite and Accept transcript plus signed SDP through task-owned files; only fixture-allowlisted server-reflexive candidates are used. The PoC checks PRNL participant identity and the existing session proof over the DataChannel, then exchanges bounded test payloads. This is not production Invite signaling, a libp2p Host connection, Noise-authenticated PRNL Direct, or Core Control/Ping/Chat/Recovery. Do not report it as proving Core transport integration. Public↔Public and Public↔NAT outcomes are controls; private-to-private success applies only to the packet-validated virtual NAT profile. See [`../docs/reports/nat-6-5-independent-webrtc.md`](../docs/reports/nat-6-5-independent-webrtc.md).

LAB.1–LAB.3 experiments used no WAN, SSH, external STUN, gateway probe, scan, or host-facing path. The six exploratory R2 External STUN attempts from LAB.3.1 remain disclosed in [that report](../docs/lab-3-1-advanced-nat-lab.md). During LAB.3.2, a regression command accidentally launched the standard binary briefly outside the isolated namespace. It did not issue `stun external`; it was stopped, but generic Core network activity cannot be ruled out. That invocation created repository-local default identity/lock/registry files, which were preserved and not read or removed. Full details are in the [LAB.3.2 report](../docs/lab-3-2-core-integration.md). NAT.2.5 added only bounded lab tracing and an Interactive direct-dial cancellation correction; lab interfaces remain compile-tagged. NAT.4's separately authorized WAN status is documented in its report.
