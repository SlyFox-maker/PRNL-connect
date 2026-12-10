# NAT.4 — TCP Hole Punching validation

Status: **validation incomplete; not ready to merge**. Source base: `deceaa46045a0f56fbdb75b655870daf2cd36220`; branch: `feature/nat-4-tcp-hole-punching`. This report includes the follow-up v4 laboratory investigation. No production Go source or dependency changed.

## v4 laboratory integration

The Linux backend now has a bounded target-pair UDP guard on the two outer NATs. It drops only participant-to-participant UDP and preserves the local coordinator/Relay and STUN observer paths. Outbound and inbound guard rules, a two-way UDP canary, drop counters, and bounded TCP packet summaries are checked independently. The guard is enabled only in the task-owned namespaces. `--capture-packets` is mandatory for `udp-unavailable` Core runs. Kernel nftables/conntrack NAPT remains **APPROXIMATED**.

The first Invite v4 run used the coordinator's QUIC entry. Both Invite orientations timed out. The signed Invite and Accept each contained one QUIC Identify candidate and two Relay candidates, but no TCP endpoint. This was a lab setup limitation, not evidence that a TCP candidate was attempted or rejected by NAT.

For a targeted follow-up, participants entered the same public isolated coordinator over its TCP listener. That produced one signed TCP Identify candidate plus two Relay candidates in each v4 message, using the existing authenticated endpoint-observation and Invite pipeline. Invite v4 A→B then completed the target's authenticated TCP Relay connection, coordinator grant, session proof, Control, bidirectional Ping (0.63 ms / 0.55 ms in the local virtual network), bidirectional Chat, and cleanup. Both Relay reservations and the target Relay path remained available.

The DCUtR tracer reported `dcutr_failed`. Packet captures saw pure peer SYN packets at both NAT egresses (16 from A and 18 from B); no target SYN-ACK and no authenticated Direct TCP connection followed. The target UDP guard passed its canaries; this corrected run made no additional target UDP attempts. Therefore:

- v4 TCP Relay, authentication, proof, Control, Ping, Chat, coordinator grant, and Relay preservation: **PASS** for A→B.
- TCP simultaneous-open packet activity: observed, but handshake: **FAIL**.
- Tracer-confirmed TCP DCUtR upgrade and Direct TCP: **NOT CONFIRMED**.
- Invite v4 B→A with this corrected TCP-entry fixture: **NOT RUN**.
- NAT equivalence: **APPROXIMATED**; no physical-router behavior is inferred.

An earlier public↔NAT TCP-only Direct run used Invite v3 and is diagnostic only. It is not evidence for the v4 acceptance gate. The initial v4 QUIC-entry runs also remain setup diagnostics, not successful traversal results.

## Harness and regression checks

Changes are restricted to the existing Linux lab backend/CLI, the shared research harness, its tests, and this documentation. `core_launcher.py` now accepts the single TCP listener used in a TCP-only fixture as well as the normal two-listener form. The TCP-only launcher regression passes. The UDP-unavailable CLI rejects runs without packet capture. The v4 runner reports bounded candidate summaries for both signed messages and records safe timeout state/path diagnostics without emitting URIs, Peer IDs, or raw endpoints.

- `python3 -B -m unittest lab.test_lab -q` — **47 PASS** after the v4 diagnostics and fixture updates.
- `python3 -B -m lab.cli topology-check --topology udp-unavailable --seed 20261210` — **PASS**: target UDP canaries dropped in both directions, isolated routes retained, cleanup passed.
- Initial v4 QUIC-entry run — **TIMEOUT** in both Invite directions; authenticated target proof absent.
- Corrected v4 TCP-entry run, A→B — application/session workflow **PASS**, DCUtR **FAILED**, Direct TCP **NOT CONFIRMED**, Relay preserved.
- Resource checks showed no OOM-kill increase. Captures, logs and task-owned profiles were held only in temporary lab directories for diagnosis.

No Go source changed, so Go tests, `go vet`, production builds and full Go suite were not repeated. Previous focused Core/DCUtR tests at checkpoint `76f28ac` remain historical evidence for loopback code-path behavior only; they do not establish NAT traversal.

## WAN status and remaining gate

The approved SSH path was verified using the `prnl-research` account, explicit key, port 3648, `IdentitiesOnly=yes`, and `BatchMode=yes`. The persistent remote research repository exists, but its detached checkout is `7fe1cf599dde251e7a7750be43190b9bd0415a0e`; it does not contain checkpoint `deceaa46045a0f56fbdb75b655870daf2cd36220`. A SHA-keyed standard binary for `deceaa` is absent, and the feature branch is not advertised by `origin`. No build or WAN process was run with an unrelated checkpoint. No user process, profile, firewall, or route was changed.

WAN Invite v4 in both directions, TCP-only Genesis, and any independent-Relay DCUtR upgrade remain **NOT RUN**. The code checkpoint must first become fetchable from the approved Git remote for the documented Git-native build workflow. Publishing this feature branch was not authorized by the current task; request that permission before pushing. With only the two approved devices, do not claim an independent third-Relay topology unless the existing server can host a separate task-owned Relay process and path without changing server policy.

The local coordinator/Relay fixture proves authenticated v4 fallback over TCP and that Relay survives a failed DCUtR attempt. It does not prove TCP hole punching through real NAT. NAT.4 remains open; do not merge or begin NAT.5.
