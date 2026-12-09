# PRNL Connect Handoff

## Current project state — 2026-12-09

The canonical Connectivity Core `main` now contains NAT.1, LAB.1–LAB.3.3, NAT.2.1–NAT.2.5, and the NAT.2 corrective changes. The source implementation checkpoint is `235e48ae091736a77d6748156c6f17803ef088c6`; the integrated history also contains the mixed-version evidence and current documentation. The corrective branch was integrated by fast-forward from `fix/nat-2-wan-connectivity-incident`. See [`PROJECT_CONTEXT.md`](PROJECT_CONTEXT.md) for the decision history, branch inventory, validation record, and roadmap.

NAT.2 is accepted as complete with a **3/4 mixed-version Direct-only matrix**, not a full compatibility pass. The unresolved NAT.2 Ubuntu inviter → Freeze R2 Arch responder path is transferred to mandatory NAT.8.2 Grand Challenge coverage. The legacy Freeze R2 responder-state overwrite after a late retry is also recorded for NAT.8.2. Freeze R2 source, binaries, and tags remain unchanged; do not access or manage the unrelated R2 process on Pornaul.

## Current policy and architecture

- Keep one shared Connectivity Core and libp2p Host; preserve the existing Recovery, Coordination, DHT, Relay, and DCUtR lifecycle owners.
- Connectivity evidence and candidates remain peer-specific, bounded, expiring, provenance-aware, and unverified until authenticated connection succeeds. Historical success is not current reachability proof.
- Internal PRNL STUN is Auto. External STUN Auto fallback is enabled by default but bounded, demand-triggered, and stoppable after sufficient internal candidates. Russian providers require explicit opt-in; users can disable External STUN. External observations reveal the source public IP/UDP endpoint and request timing to the provider; see the External STUN and privacy documentation.
- Lab interfaces remain compile-time isolated in `pornaul-lab`; standard `pornaul` has no activation route for lab-only controls.
- Preserve Backward Connectivity Compatibility at future major gates. The NAT.2 3/4 result is an explicit tracked exception, not evidence of universal compatibility.

## Validation record

On the exact unchanged production code checkpoint `235e48ae091736a77d6748156c6f17803ef088c6`, the final local validation passed:

```text
GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go test -p 1 ./... -count=1  PASS
GOMAXPROCS=1 GOMEMLIMIT=450MiB TMPDIR=/var/tmp go vet -p 1 ./...       PASS
```

The tests ran serially under the documented resource limits. The code checkpoint was not changed during integration; subsequent edits in this documentation checkpoint do not require another Go suite. No WAN, SSH, Relay validation, or NAT research was run for this finalization task. Physical Windows runtime remains `NOT RUN`. Historical laboratory and WAN evidence, with its sample-size and fixture limits, is linked from the reports; it must not be generalized beyond what was observed.

## Next work

NAT.3 implementation is active in the dedicated `feature/nat-3-distributed-coordination` worktree, from documentation checkpoint `54fe0e03677a87bd4e0280367e9b9a5de65b549c`. Approved UX: `invite v4` creates a real Unpinned v4 Invite; `connect <URL>` auto-detects Invite and Accept and uses the same consent/identity-review lifecycle in TUI and Automation CLI/IPC. Accept remains the only out-of-band exchange. Approved design: preserve v1/v2/v3 without downgrade; obtain invitee identity from signed Accept and inviter confirmation; issue single-use/volatile/monotonic C-signed grants only after that confirmation. Up to three sequential coordinator attempts may use existing Direct or Relay paths to reach coordinators; target Direct remains preferred, and target proof is required. Pinned Invite UI/CLI, NAT.4, Data Plane, new transports, WAN, merge, and push are out of scope. See [`docs/nat-3-distributed-coordination-plan.md`](docs/nat-3-distributed-coordination-plan.md) for the implementation blocks and evidence.

Current local source contains Coordination v2 service/opt-in, Node-level unpinned v4 Accept/connect/proof lifecycle, and `invite v4` plus universal `connect <URL>` in TUI and Automation CLI/IPC. The canonical UX remains `invite v4` and `connect <URL>`; no `invite interactive-v4` command or manual coordinator operation is required. New two-node loopback proof and CLI/IPC/TUI consent regressions pass. Block 6 lab results: public↔public v4 passed both Invite directions over Direct QUIC; NAT↔NAT with an explicitly opted-in third-Core coordinator/Relay passed both directions over QUIC Relay. The latter observed signed coordinator entries, accepted authorization and redeemed grants, authenticated target proof, Control, Ping, Chat, and Relay reservation preservation. A local STUN call was correctly `NOT_NEEDED` because Core reported an eligible internal candidate before sending a STUN packet; this is not reachability proof. Block 7 added per-target cancellation for coordinator operations and a three-Core public↔public direct-control fixture. Targeted Node/Race tests, the full Go suite, vet, and Linux/Windows cross-builds pass. The first case-H lab attempt exposed a harness-only false Relay-reservation requirement and stopped before Invite; the requirement is corrected. Post-fix case H remains `NOT_RUN` at the current below-1-GiB RAM sample. The virtual NAT remains approximate. NAT.3 cases A–L and major lab validation remain open; warm Recovery, static-forward and negative-control v4 fixtures are not implemented. No WAN/SSH activity has been authorized for this stage.

NAT.8.2 must include the transferred mixed-version failure and legacy Freeze R2 responder-state race, plus the accepted grand-challenge matrix. See [`docs/roadmap.md`](docs/roadmap.md) and [`docs/nat-2-wan-incident.md`](docs/nat-2-wan-incident.md).

## Data Plane preservation

The following checkpoints and refs remain separate from `main` and unchanged:

| Checkpoint | Preserved ref | Commit |
|---|---|---|
| v0.6.1 | `data-plane-v0.6.1-research` | `5b0a219971d4719c217e8dcc8800c9dac8b7a875` |
| v0.6.2 | `feature/v0.6.2-modular-dataplane-xray-poc` | `d0fc766a04cdf4eb2ba347dbc1d3d9dc06719d6a` |
| v0.6.3 | `feature/v0.6.3-symmetric-xray-runtime` | `79c2159ce614a531a67c606a310d3f7f9db41082` |

Do not merge, rebase, delete, or otherwise rewrite these refs as part of Connectivity Core work. The `research/advanced-adaptive-nat-traversal` ref also remains preserved at its existing research/Data Plane checkpoint.
