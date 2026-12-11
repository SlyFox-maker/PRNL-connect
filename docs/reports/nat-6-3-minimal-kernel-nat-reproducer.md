# NAT.6.3 — Minimal Linux NAT/conntrack Reproducer

## Result

The counter/WAN discrepancy was reproduced with ordinary UDP packets, without PRNL, ICE payloads, QUIC, or Invite signaling. In the tested rootless Linux nftables/conntrack model, an inbound peer packet creates a conntrack reply tuple that collides exactly with the later outbound tuple demanded by the laboratory's single-port, source-port-preserving SNAT rule. The controlled sequence and the kernel's documented tuple-uniqueness handling make this collision the best-supported explanation for why a counter can advance while no new outbound conntrack mapping or WAN packet appears.

This establishes the tuple collision and its controlled association with prior inbound traffic in this forced one-port Linux lab profile; kernel source makes tuple-uniqueness handling the best-supported explanation for the missing mapping. The exact runtime internal hook that rejected or otherwise stopped the later skb was not observed. This does not classify real routers or prove that the collision is the complete cause of the earlier Invite v5 failures. No kernel bug or production Core defect is confirmed. NAT.6.3 remains open.

## Scope and setup

- Source checkpoint: `8cb4380d402bfa4733ace324b4e7174179c9ff38`, branch `feature/nat-6-3-ice-assisted-quic-genesis`.
- Linux `6.18.60-1-lts`, nftables `1.1.7`; `conntrack` CLI and readable tracefs events were unavailable. Conntrack was read from the isolated routers' `/proc/net/nf_conntrack`.
- Two ordinary IPv4 UDP sockets behind independent, fresh one-layer Linux nftables/conntrack NAT namespaces. Local ports were fixed at `41101` and `41102`.
- Each router had a stateful `policy drop` forward chain, established/related return traffic, ordinary LAN-to-WAN egress, and one exact egress-only SNAT mapping preserving the local source port. The forward/filter rules were compared before and after and unchanged. There was no DNAT, inbound exception, static mapping, Relay, STUN, external route, or user/Core process.
- Each A–D cell used a new namespace/NAT state with seed `20261223`. The ordinary UDP payload was the same bounded test token. Output retained symbolic tuples and counts only; packet captures and raw payloads were removed.
- The model is **APPROXIMATED Linux nftables/conntrack NAPT**, not a verified commercial NAT model.

## Ordinary UDP sequence matrix

`A_WAN` and `B_WAN` below are symbolic isolated-NAT addresses, not reported endpoints.

| Sequence | Observed order | Result |
|---|---|---|
| A. Simultaneous | Actual send-time skew about `0.043 ms` | B's outbound packet created its mapping and appeared on WAN. A's exact forward/pre-SNAT/SNAT counters advanced, but no A source mapping or corresponding WAN packet appeared. |
| B. A first, B at `+200 ms` | Actual skew about `200.006 ms`; B's WAN capture independently showed A's inbound packet before B's send | A's first packet mapped and appeared at B WAN. B then hit forward, pre-SNAT, and its exact SNAT rule, but its outbound packet was absent from B WAN and its candidate source mapping was absent from B conntrack. |
| C. B first, A at `+200 ms` | Actual skew about `199.913 ms` | B's first packet mapped and appeared on WAN. After A received B's packet, A's counters advanced but its corresponding WAN packet and source mapping were absent. |
| D. No previous inbound peer packet | B sent alone from fresh state | B's outbound packet appeared at B WAN, and its expected source mapping was present. |

Thus B showed the requested `PASS → FAIL → PASS`: B's first send passed when it had not received a peer packet (C), its send failed after receiving A's first packet (B), and the B-only no-inbound control passed (D). The reverse ordering showed the same failure pattern on A. In the simultaneous cell, one side egressed and the other did not; the two sides were not assumed to be perfectly simultaneous based on the label.

## Tuple-level explanation

In the A-first cell, B's inbound packet left A with the tuple:

```text
A_WAN:41101 -> B_WAN:41102
```

The resulting B conntrack entry was observed with:

```text
original: A_WAN:41101 -> B_WAN:41102
reply:    B_WAN:41102 -> A_WAN:41101
```

B's later outbound packet, after the laboratory's exact one-port SNAT rule, would require:

```text
original: B_WAN:41102 -> A_WAN:41101
```

That is identical to the already occupied reply tuple. The Linux v6.18.60 `nf_nat_used_tuple()` source comment documents this same class of ambiguity: a prior SNATed connection and a later locally originating connection can demand an identical reply tuple, making incoming packets indistinguishable. Its `get_unique_tuple()` comment further states that a unique tuple might not be possible and that a final duplicate can be rejected during conntrack confirmation. With this test rule's range fixed to exactly one public port, there was no alternate port inside the configured range.

The reverse B-first cell produced the symmetric tuple relation on A. The plain UDP controls therefore isolate the factor to the *prior inbound tuple state combined with the forced single-port mapping*, rather than any ICE/STUN payload or PRNL state machine.

## Hook, counter, route, and packet evidence

- The failed packet was visible on the endpoint/router LAN side and incremented the exact forward and pre-SNAT observers. The exact SNAT-rule counter also advanced.
- Scoped `nft monitor trace` showed the packet traversing the expected forward accept and the test-owned postrouting SNAT rule. No nftables `drop` verdict was observed for that traced flow.
- The exact candidate packet was not present in the router WAN packet capture. Router WAN TX-drop deltas were zero. Route lookups selected the expected endpoint and router egress devices; neighbor state was present, though it varied between observations.
- The post-run conntrack snapshot contained the inbound original/reply tuple but no new outbound source-mapping entry for the failed flow.
- This evidence places the disappearance after the measured forward/pre-SNAT points and before captured WAN egress. It does not directly observe `nf_conntrack_confirm()` or an skb drop reason. `nft monitor trace` reports nftables hook/rule traversal; it is not an internal trace of every conntrack/NAT confirmation decision. An accept in one base chain also does not prove all later base chains accepted the packet, and NAT chains process the first packet to establish conntrack NAT state.

## Kernel interpretation and limits

The machine's exact stable-kernel source has an unusually direct match to the observed tuple algebra: [`nf_nat_core.c` at Linux v6.18.60](https://github.com/gregkh/linux/blob/v6.18.60/net/netfilter/nf_nat_core.c) checks whether a proposed NAT tuple is already used in either direction and documents the duplicate-reply-tuple case. The same source explains that when NAT cannot find a unique tuple, the conntrack confirmation path may drop a duplicate. This makes tuple collision under the lab's exact one-port range the best-supported explanation for these results; it is expected uniqueness protection, not evidence of a kernel defect.

The exact internal confirmation/drop event was **not directly observed**: tracefs was not readable, and the available nft trace did not expose a terminal conntrack-confirmation reason. The experiment does not prove that every such flow is rejected at the same internal function. It does prove the observed conntrack tuple conflict, the absence of the expected second mapping, and the controlled dependence on prior inbound traffic in this approximation.

The SNAT counter is not evidence that a mapping was confirmed or that the packet reached the WAN. The [nftables manual](https://netfilter.org/projects/nftables/manpage.html) specifies that NAT chains are traversed only by the first packet of a connection and that their statements set up conntrack NAT behavior. It also explains that an accept ends the current base-chain evaluation but permits processing in later base chains. The scoped [nftables tracing procedure](https://wiki.nftables.org/wiki-nftables/index.php/Ruleset_debug/tracing) supports tracing matched packets through rules; it does not replace conntrack/NAT internal instrumentation.

## Return to ICE and Invite v5

These runs were performed only after the ordinary-UDP collision was isolated. A new test-only Go binary was built from the exact clean checkpoint with `pornaul_lab`; SHA-256 `976b40a6e3aa12b7ff66560267bcf8ef9a88b8e9093720211ec41d4cb50148e1`. The previous test binary predated the current test source and was not counted as current evidence.

| Scenario | Result | Evidence and boundary |
|---|---|---|
| Shared-socket ICE, NAT↔NAT, fixed listeners `41101/41102`, exact egress-only SNAT installed before sockets, simultaneous check release | **PASS**, both agents nominated in about `603 ms` | Fresh seed `20261223`; both peer candidate conntrack mappings matched, both packet captures verified exact candidate traffic, no inbound exception, cleanup PASS. ICE path evidence only, not PRNL authentication or Invite proof. This reproduces the favorable NAT.6.2 integrated-engine result with explicit mapping evidence. |
| First ICE attempt using the previously existing test binary | **NOT VALID / INCONCLUSIVE** | The binary's timestamp predated the current Go test source; its run did not verify candidate-port preservation. It is excluded from network conclusions. |
| Deferred-mapping ICE attempt (`--mapping-after-gather`) | **INCONCLUSIVE setup** | One worker reported `peer_parameter_exchange_timeout` before the checks/mapping barrier; no ICE outcome is assigned. The rootless run cleaned up. |
| Invite v4 A→B, fixed local listener ports and preinstalled exact egress-only mapping | **TIMEOUT** | Five bounded attempts, two candidates; no authentication/session proof. Cleanup PASS. The run's candidate-specific conntrack evidence was one-sided, so the complete stable peer-flow gate is INCONCLUSIVE. |
| Invite v5 A→B, same fixed profile | **TIMEOUT** | One ICE candidate; no nomination or nominated QUIC path; the normal v4 fallback ran and timed out. Four reported attempts, no authentication/session proof, cleanup PASS. Peer-flow evidence was one-sided. |
| Invite v5 B→A, same fixed profile | **TIMEOUT** | Same pre-nomination failure/fallback shape. Peer-flow evidence was one-sided on the opposite NAT; cleanup PASS. |
| Invite v5 A→B, dynamic local listeners with observed-port egress rules installed after local STUN | **TIMEOUT** | Both local observations matched their shared QUIC sockets and both egress-only rules were installed. No ICE nomination; only one side's peer candidate mapping was verified. Complete stable peer-flow evidence is INCONCLUSIVE. Cleanup PASS. |
| Invite v5 B→A, same dynamic-listener profile | **TIMEOUT** | Same outcome; one-sided peer-flow mapping evidence; cleanup PASS. |

The v4 and v5 Core timeouts are real outcomes of the tested setup, but the stable-mapping validation for these Core cells is incomplete because the peer-specific tuple was not verified on both sides. They do not establish a production regression or prove that the ordinary-UDP conflict is the whole v5 failure cause. The ICE controller can pass because it sends repeated integrity-protected ICE checks and nomination traffic; its PASS does not contradict the single-datagram UDP control.

## Validation and cleanup

- `python3 -B -m unittest lab.test_lab` — **PASS**, 92 tests.
- A no-packet `NamespaceLab` setup/teardown smoke in a rootless user/network namespace — `namespace_cleanup=true`, `outer_link_cleanup=true`.
- `python3 -B -m lab.cli preflight` — **VERIFIED** before the focused network runs; it reported rootless namespace support, available nft/tcpdump, zero OOM kills, and no host network namespace changes. Memory availability remained about 1.5 GiB with free swap; runs were sequential.
- `git diff --check` — PASS after final documentation edits. Scoped Graphify freshness/update results are reported with this checkpoint; its generated artifacts remain ignored.
- No production Go source, connectivity policy, filtering rule, authentication, or retry/deadline limit was changed. No Go suite, WAN, external probe, push, or merge was run.
- The existing ignored `lab/artifacts/pornaul-lab` was temporarily replaced only to satisfy the current harness's path guard with a clean checkpoint binary (SHA-256 `cb71d9db0978cc58f4d4d3f73c9bdcdc59d88e1977d0a7aae2d135d5c4daa066`, `vcs.revision=8cb4380d402bfa4733ace324b4e7174179c9ff38`, `vcs.modified=false`), then restored and hash-verified to its original SHA-256 `3fdd6483e5ae15030ddbdccdf4763988c360312500dfae1ca646f0a8a9d6fd3d`.
- Temporary build binaries and the task-owned clean build worktree were removed. No user process, profile, identity, cache, or host network setting was touched.

## Disposition

Record the tuple conflict as **reproduced lab behavior** in NAT Problem Knowledge Base, not as a production regression. Keep the exact runtime kernel-drop hook and the relationship to full-Core v5 as open. Do not transfer this gate to NAT.6.4. NAT.6.3 remains open; no NAT.6.4 implementation, WAN, push, or merge is authorized by this diagnostic block.
