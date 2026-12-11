# NAT.6.3 — Stable EIM Reference Model and ICE-assisted Genesis

**Status:** The stable EIM reference-model closure gate passed on the NAT.6.3 feature worktree. NAT.6.3 remains unmerged and only partially validated outside this controlled model. NAT.6.4 has not started.

## Scope and source identity

- Base source checkpoint: `32cc559feec980a78d25571c6e87c943e4d24d25` on `feature/nat-6-3-ice-assisted-quic-genesis`.
- No production Go source or connectivity policy changed. The current worktree changes are confined to laboratory tooling, laboratory tests, and documentation.
- Lab Core binary: `lab/artifacts/pornaul-lab-nat63-eim`, SHA-256 `7dc4cf6beb4907909d7a703e231ff1892815f8e245e5349b965127c981db8d81`; build tag `pornaul_lab`, embedded revision `32cc559feec980a78d25571c6e87c943e4d24d25`. Go reports `vcs.modified=true` because the worktree contained the authorized lab-only changes. The isolated lab-binary verifier passed.
- The lab-only node test binary was built from the same revision and tags; SHA-256 `976b40a6e3aa12b7ff66560267bcf8ef9a88b8e9093720211ec41d4cb50148e1`.
- No WAN, external probe, push, or merge was performed.

## Why a separate model was needed

The earlier Linux conntrack reproducer, NAT-PROB-009, deliberately constrained source-port-preserving SNAT to one public tuple. When a prior inbound flow occupied the reciprocal tuple, a later outbound flow could not obtain that same tuple. The observed collision remains a valid result for that constrained profile, but it is not a stable EIM reference model. Its reproducer and evidence were retained unchanged.

The terminology matters. RFC 4787 defines endpoint-independent mapping by reuse of the same external mapping for an internal address/port regardless of the remote destination. Port preservation is a separate port-assignment behavior; EIM does not require the external port to equal the local listener port. Filtering is a separate property: this fixture uses address-and-port-dependent filtering (APDF), admitting return traffic only from an exact remote IP and port after the internal endpoint has sent to that tuple. RFC 7857 updates selected NAT behavior recommendations, including port randomization/port-preservation guidance; it does not make port preservation part of the definition of EIM. See [RFC 4787](https://www.rfc-editor.org/rfc/rfc4787) and [RFC 7857](https://www.rfc-editor.org/rfc/rfc7857).

## Reference fixture

The new fixture is an isolated, test-only transparent IPv4/UDP TUN reference, not Linux kernel NAT and not a production backend. For each internal UDP endpoint it owns one external UDP socket allocated from a seeded non-port-preserving pool. The same external socket is reused across destinations. A bounded exact-remote-tuple allowlist enforces APDF; unsolicited inbound packets are dropped. Reverse packets are reconstructed and injected through the TUN with their original remote source tuple, so the application sees the expected peer tuple. The namespace adds only the verified LAN-to-TUN UDP path.

The profile does not use port preservation, forced one-port SNAT, DNAT, static inbound mappings, Relay, or an inbound firewall exception. Local listener ports can remain fixed for the fixed-listener cases while the external mapping is independently allocated. The model is intentionally narrow: it validates the requested EIM/APDF reference behavior and is not a claim of full RFC conformance or equivalence to any physical router.

### Independent ordinary-UDP validation

`python3 -B -m lab.cli calibrate` passed all 11 packet-level calibration vectors. The independent EIM command, `python3 -B -m lab.cli stable-eim-udp-check --seed 20261223`, passed four fresh NAT-state sequences:

| Sequence | Seed | Result |
|---|---:|---|
| Simultaneous send | 20261223 | PASS; phase-one delivery reflected the actual concurrent ordering; bidirectional delivery passed after both sides opened state. |
| A first, B at +200 ms | 20261224 | PASS; first outbound mapping remained stable and allowed subsequent exact-peer delivery. |
| B first, A at +200 ms | 20261225 | PASS; same result in the reverse order. |
| No prior peer packet | 20261226 | PASS negative control; unsolicited peer traffic was filtered and no peer delivery was claimed. |

For both sides and each sequence, the STUN observer and peer destination observed the same mapping for the same internal socket. The mapped external port differed from the local port, demonstrating that port preservation was not being assumed. Exact packet captures on both LAN and WAN interfaces confirmed the sequences and cleanup. Stateful filtering remained enabled; the model reported no forced single-port mapping or static inbound mapping. The simultaneous cell permits one phase-one datagram to lose the scheduling race, but the required later bidirectional exchange completed.

### Integrated NAT.6.2 ICE controller

The existing integrated ICE controller was run twice on fresh EIM/APDF NAT state, with controlling roles reversed:

| Seed | Controlling side | Outcome |
|---:|---|---|
| 20601 | A | PASS; both agents nominated host↔srflx pairs, used the shared QUIC UDP socket, and matched the candidate to the live reference mapping. |
| 20602 | B | PASS; same evidence with the opposite controlling role. |

The bounded packet captures contained the exact peer candidate traffic in both directions. No Relay or static inbound path was present. These runs prove ICE connectivity checks and nomination in this reference model; by themselves they do not prove PRNL authentication or Invite completion.

### Full Invite v5 Genesis

Four independent cold Core runs used current v5, fresh task-owned profiles and NAT state, no coordinator, no Relay, and the validated EIM/APDF reference. The fixed-listener cases used local ports only as a controlled variable; the reference selected separate external ports. The dynamic cases used dynamically allocated local listeners. Every run recorded ICE nomination and a QUIC path match to the nominated shared-socket endpoint before completing the authenticated Direct session.

| Listener mode | Invite direction | Seed | Result | Time to connection |
|---|---|---:|---|---:|
| Fixed local listeners | A→B | 20704 | PASS — nominated ICE path, matched shared-socket QUIC path, authenticated Direct QUIC, expected-peer authentication, Invite proof, Control, bidirectional Ping/Chat, cleanup | 2157 ms |
| Fixed local listeners | B→A | 20705 | PASS — same checks | 2161 ms |
| Dynamic local listeners | A→B | 20706 | PASS — same checks | 2165 ms |
| Dynamic local listeners | B→A | 20707 | PASS — same checks | 2166 ms |

Both signed Invite and Accept contained one ICE candidate each. At authentication, session state reported `ice_nominated=true` and `ice_quic_path_matched=true`; both peers reported Direct QUIC with TLS 1.3, and target session proof passed. Packet evidence confirmed the nominated mapped endpoints and bidirectional peer traffic. All task-owned Core processes and network namespaces cleaned up successfully.

This is a four-run reproducibility check, not a statistical success-rate estimate. It does not establish behavior for endpoint-dependent or changing mappings, stricter policies, real routers, WAN, or other operating systems.

## Laboratory corrections made

These were lab-tooling issues, not production connectivity defects:

- A first TUN reverse-delivery implementation used an external socket send that exposed the wrong source tuple to the app. A focused real-UDP test caught it; delivery now injects a correctly formed IPv4/UDP packet through TUN, and the regression test verifies source/destination tuple and payload.
- Calibration caught a missing inbound-injection counter; it is now counted and bounded.
- The simultaneous sequence initially required both phase-one datagrams to arrive, which incorrectly treated normal concurrent ordering as failure. Acceptance now requires the independently verified later bidirectional exchange while preserving drop checks for ordered and negative-control cases.
- The harness accepted only a binary literally named `pornaul-lab`, so a checkpoint-specific artifact failed before any network setup. The launcher and operation guard now accept only owned, non-symlink `pornaul-lab` or `pornaul-lab-*` artifacts in `lab/artifacts/`; production binaries and external-STUN operations without the isolated observer remain rejected. Targeted regression tests cover these boundaries.

The initial named-binary rejection was a setup failure, not a NAT outcome. The first Core attempt produced no listener or NAT mapping activity. No timeout or candidate budget was changed to obtain the passing results.

## Validation record

- `python3 -B -m lab.cli calibrate` — PASS, 11 packet-level vectors.
- `python3 -B -m lab.cli stable-eim-udp-check --seed 20261223` — PASS, four fresh-state sequences; no host network namespace modification or external network access; cleanup PASS.
- `python3 -B -m unittest lab.test_lab.ExperimentModelTests.test_namespace_launcher_allows_only_manual_local_stun_for_lab_binary lab.test_lab.ExperimentModelTests.test_lab_operation_guard_accepts_checkpoint_named_lab_binary_only_with_local_observer` — PASS, 2 tests.
- Integrated ICE controller — PASS in both controlling-role placements, seeds 20601 and 20602.
- Full Invite v5 — PASS in all four fixed/dynamic and A→B/B→A cells listed above.
- Python AST checks and `git diff --check` — PASS. Scoped Graphify freshness/update is recorded with the checkpoint.
- No full Go suite, vet, cross-build, WAN, or production-code test was needed: no Go production source changed. Existing Go lab test code was compiled into the isolated test binary used by the experiments.

## Disposition and limits

The agreed stable-reference completion gate is now reproducibly passed: ordinary UDP independently validates the EIM/APDF fixture; the integrated ICE controller nominates under both controlling roles; and full Invite v5 completes authenticated cold Direct QUIC on fixed and dynamic listeners in both Invite directions. NAT-PROB-009 remains separate and unchanged: it describes a collision induced by forced one-port source-preserving Linux SNAT, not the EIM reference or general NAT behavior.

NAT.6.3 remains an unmerged feature stage and is only partially validated beyond this gate. This result does not validate unstable/destination-dependent mappings, real-network behavior, WAN, physical Windows runtime, or all filtering models. Those questions remain on the roadmap; NAT.6.4 was not started. No production defect was confirmed and no production Core code changed.
