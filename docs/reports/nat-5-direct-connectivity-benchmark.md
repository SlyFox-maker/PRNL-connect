# NAT.5 — Direct Connectivity Benchmark

**Status:** preliminary laboratory baseline; this is not a Grand Challenge or a public-network result. Run on 2026-12-10 from `feature/nat-5-https-wss-relay` at Core checkpoint `36760b4b40fd6814bb4d0b00532c936c1be0b048`. No production Core source changed.

## Method

The benchmark used the isolated Linux namespace lab and its ordinary PRNL Automation CLI/IPC `invite v4` / `connect <URL>` flow. Each direction used fresh task-owned profiles and identities. The harness independently checked the expected authenticated target, completed v4 session proof, path classification, Control, Ping in both directions, acknowledged Chat in both directions, and cleanup. No prior target connection, port mapping, static forwarding, third-party service, or external network access was used. The lab-only local STUN observer was enabled for NAT topologies.

For the matched coordinator comparison, both participant Cores had Relay disabled and were not required to reserve Relay circuits. The fixture's third coordinator Core runs its Relay service, as required by the existing three-Core fixture, but the target test requires authenticated Direct on both participants and cannot pass over a target Relay path. The coordinator's authenticated links were checked separately. This measures a coordinator-present Direct-only condition; a coordinator grant is counted only if its authorization and receipt events occur.

The first benchmark runs enabled this existing direct-control mode through the lab CLI's internal allowlist. A follow-up CLI refinement made the NAT↔NAT mode explicit as `--coordinator-relay --coordinator-direct-control` and restored the default NAT↔NAT coordinator run to its prior Relay behavior. This preserves WSS/Relay scenarios; the explicit flag is the reproducible form for future Direct-only comparisons.

Each row is one bounded topology run. A run covers both independent Invite orientations with fresh participant profiles per orientation. A/B rows share the same topology and seed. Results are descriptive only; no statistical inference is made. The default connection budget was 20 seconds. The timeout `attempts` value is the bounded PRNL session-attempt counter, not a count or order of native per-address libp2p dials. Successful-path exact per-address dial counts are not exposed by current Core diagnostics.

The `pornaul-lab` binary was built with `pornaul_lab` from the checkpoint above. SHA-256: `b8fa9ed7c42bd1425c400ae62c29381a98ff39169e2ac75f8468dd72247cee9e`. `go version -m` reported the requested `vcs.revision`; `vcs.modified=true` reflects the task-local Python lab CLI change present at build time. Later test-only assertions are not embedded in the binary. No Go production source was modified. Fresh profiles and disabled port mapping were verified in every run; participant Relay was disabled in Direct-only scenarios.

## Results

| Level | Topology / condition | Mode | Invite orientations | Invite candidate evidence | Attempts | Authenticated Direct | Time to Direct | Applications / proof |
|---|---|---|---|---|---:|---|---|---|
| 0 | Public ↔ Public | A: no coordinator, no Relay | A→B, B→A | 2 listener candidates per Invite | Not exposed on success | **PASS 2/2**, QUIC | 96 ms / 94 ms | Proof, Control, bidirectional Ping/Chat **PASS** |
| 1 | NAT ↔ Public, NAT on A; seed `20261211` | A | A→B, B→A | NAT-created Invite: 1 local-STUN candidate; public-created Invite: 2 listener candidates | Not exposed on success | **PASS 2/2**, QUIC | 93 ms / 74 ms | Proof, Control, bidirectional Ping/Chat **PASS** |
| 1 | Public ↔ NAT, NAT on B; seed `20261212` | A | A→B, B→A | Public-created Invite: 2 listener candidates; NAT-created Invite: 1 local-STUN candidate | Not exposed on success | **PASS 2/2**, QUIC | 74 ms / 91 ms | Proof, Control, bidirectional Ping/Chat **PASS** |
| 2 | NAT ↔ NAT, one Linux NAPT layer each; seed `20261213` | A: no coordinator, no Relay | A→B, B→A | 1 local-STUN candidate per Invite; 2 total candidates in each failed session | 3 per direction | **TIMEOUT 0/2** | No authenticated Direct within the budget | Proof, Control/Ping/Chat **NOT RUN** |
| 2 | Same topology and seed | B: authenticated coordinator present; no participant Relay reservation/path | A→B, B→A | Coordinator links **PASS**; 1 Identify-sourced Invite candidate; 2 total candidates in each failed session | 5 per direction | **TIMEOUT 0/2** | No authenticated Direct within the budget | Original run did not observe grant events; see targeted follow-up below |
| 3 | Exact restrictive filtering profiles (for example APDF) | A/B | — | **UNSUPPORTED for Core**; packet model exists only in the standalone UDP emulator | — | **UNSUPPORTED** | — | No Core outcome claimed |
| 4 | Different mapping/filtering policies at each NAT | A/B | — | **UNSUPPORTED for Core**; Linux conntrack cannot independently select these policies | — | **UNSUPPORTED** | — | No Core outcome claimed |
| 5 | NAT ↔ NAT, depth `[1,2]`; seed `20261215` | A; coordinator fixture unavailable for this topology | A→B, B→A | 1 local-STUN candidate per Invite; 2 total candidates in each failed session | 3 per direction | **TIMEOUT 0/2** | No authenticated Direct within the budget | Proof and applications **NOT RUN** |
| 6 | Nested NAT ↔ NAT, depth `[2,1]`; seed `20261216` | A; coordinator fixture unavailable for this topology | A→B, B→A | 1 local-STUN candidate per Invite; 2 total candidates in each failed session | 3 per direction | **TIMEOUT 0/2** | No authenticated Direct within the budget | Proof and applications **NOT RUN** |
| 6 | Shared-address CGNAT allocator / subscriber contention | A/B | — | **UNSUPPORTED**; no shared CGNAT allocator is modeled | — | **UNSUPPORTED** | — | No Core outcome claimed |
| 7 | NAT ↔ NAT, 40 ms configured delay + 1% loss; seed `20261217` | A: no coordinator, no Relay | A→B, B→A | 1 local-STUN candidate per Invite; packet-loss condition prevents independent mapping probe | 3 per direction | **TIMEOUT 0/2** | No authenticated Direct within the budget | Proof and applications **NOT RUN** |
| 7 | Same topology, seed, delay, and loss | B: authenticated coordinator present; no participant Relay reservation/path | A→B, B→A | Coordinator links **PASS**; 1 Identify-sourced Invite candidate; packet-loss condition prevents independent mapping probe | 5 per direction | **TIMEOUT 0/2** | No authenticated Direct within the budget | Grant events were not collected in the original run; activation remains **UNOBSERVED** |

## Coordinator grant follow-up

A single targeted Level 2 v4 rerun was made from Core checkpoint `1c98c9f178898a561524bf951ee34f34564d89cf`, seed `20261213`, with the same one-layer-per-side Linux NAPT topology, 20-second session budget, authenticated local coordinator, and direct-only target policy (participant Relay disabled). Both Invite orientations were run once in the same laboratory invocation. The Core candidate and application outcome remained TIMEOUT in both directions; there was no authenticated target, session proof, Control, Ping, or Chat.

The existing `events` CLI exposed sanitized event kinds before task-owned participants were stopped. In both orientations, coordinator links and the signed v4 coordinator entry were present, the responder accepted the Invite with explicit identity confirmation, a Direct attempt had failed, and the events showed `interactive-v4-coordinator-grant-authorized` **and** `interactive-v4-coordinator-grant-received`. Thus Coordination v2 grant authorization and delivery did run in Level 2. It did not establish target Direct connectivity.

The grant is a bounded, transcript-bound authorization/readiness signal; it does not carry additional target endpoints. The Invite and Accept each contained one Identify-sourced TCP/IPv4 candidate. No candidate with `source=peer-assisted` appeared in the Invite/Accept. Therefore:

- If “peer-assisted Genesis” means the NAT.3 v4 coordinator-grant path, it was activated and delivered in both Level 2 orientations.
- If it means peer-assisted endpoint observation/candidate exchange, that separate mechanism was not observed in this run.
- Authenticated coordinator links, a signed current Invite entry, confirmed Accept, failed initial Direct attempt, and the resulting grant events demonstrate that the v4 grant prerequisites were met. The grant cannot guarantee a viable Direct route, particularly with Relay excluded from the target path.
- The prior report's assertion that a grant was not triggered merely because the target did not reach proof was unsupported. The old harness queried event kinds only after successful connectivity; its `NOT_RUN` meant no grant record had been captured. The lab summary now reports failure-path grant events separately and distinguishes `UNOBSERVED` from `NOT_RUN`.

Level 7 was not rerun. Its original run likewise did not collect failure-path grant events, so whether its grant was authorized or delivered remains **UNOBSERVED**; do not infer “not triggered” from the old summary. This follow-up does not confirm a NAT.3 grant regression: the targeted Level 2 flow completed its authorization and delivery steps, while the direct-only target still timed out. The tested Linux NAPT behavior is approximate, and this evidence does not isolate the network cause of the target failure.

The diagnostic-only lab changes were `scripts/research_harness.py`, `lab/cli.py`, and `lab/test_lab.py`; no production Go source changed. The lab-only binary was built with `pornaul_lab` at the exact Core revision above (SHA-256 `730a873b050f748ab75a0d955fb36710e749235edfdbff5b924b75df1cc3d03c`; embedded revision exact; `vcs.modified=true` because the harness/test-only Python changes were present). Namespace cleanup passed; external network access and host network namespace changes were false; post-run OOM counter remained zero.

## Model checks and interpretation

- Independent local RFC 5389 mapping probes passed for both NAT↔Public placements, one-layer NAT↔NAT, and the `[1,2]` / `[2,1]` nested cases. In each probe direction, the IX observer's source matched the expected synthetic outer endpoint; the isolated return-path check also passed. Packet capture and bounded conntrack summaries completed for the Core runs. These results verify the configured topology and observed outbound mapping; they do **not** identify an exact mapping reuse or inbound filtering class.
- The Linux mapping and filtering behavior is **APPROXIMATED**: nftables masquerade plus conntrack. The lab's independent UDP emulator calibration separately passed all 9 packet vectors for endpoint-independent, address-dependent, and address-and-port-dependent mapping/filtering, lifetime, allocation, and hairpin behavior. That emulator is not transparent to PRNL Core and is not evidence for Levels 3–4 Core connectivity.
- The Level 7 `tc netem` condition was configured and verified at 40 ms / 1% loss. Independent mapping calibration is deliberately `NOT_RUN` when packet loss is active. Jitter control is not implemented.
- On the tested Linux NAPT topology, cold Direct Genesis worked through Level 1 but did not authenticate a target at Level 2. This is a topology-specific observation, not proof that one layer of every real NAT blocks PRNL. No exact filtering-policy cause was isolated.
- The authenticated coordinator did not change the target outcome in the original matched Level 2 or Level 7 pairs. The targeted Level 2 follow-up proves grant authorization and receipt despite the Direct timeout; Level 7 grant activation remains unobserved. More attempts in B do not establish better connectivity.
- All failed target workflows ended as `v4_connectivity_timeout` with no authenticated path. Control, Ping, Chat, and session proof were skipped. The lab did not report an exact per-address dial order for successful connections.
- No regression was confirmed and production policy was not changed. NAT.7 / Grand Challenge should add independent per-NAT mapping/filter policy controls, shared CGNAT modeling, jitter, directional impairment, and coordinator-direct fixtures for heterogeneous NAT depth before drawing broader conclusions.

## Validation and limits

- `python3 -B -m lab.cli preflight`: **PASS**; rootless namespaces/tools available, external network access false, host namespace unchanged. OOM counter remained zero; runs were sequential and task-owned namespaces reported cleanup PASS.
- `python3 -B -m lab.cli topology-check` for the NAT↔Public and NAT↔NAT depth topologies: **PASS**, including mapped source versus expected synthetic endpoint and cleanup.
- `python3 -B -m lab.cli calibrate`: **PASS**, 9 standalone UDP packet vectors; not a Core NAT experiment.
- `python3 -B -m unittest lab.test_lab`: **PASS**, 55 tests. Expected argparse diagnostics were emitted by negative CLI validation tests.
- The three targeted Python unit tests covering failure-path grant observation and summary semantics passed. No Go suite, `go vet`, cross-build, WAN, or WSS test was rerun: production Go source and the already-validated WSS path were unchanged.
- This is a small preliminary baseline, not a full NAT traversal characterization. No result here represents consumer router, ISP, CGNAT, IPv6, TCP, or public-WAN behavior.

## Graphify

Graphify was used first for lab scenario discovery and source confirmation. The final graph refresh status is recorded with the checkpoint after documentation updates.
