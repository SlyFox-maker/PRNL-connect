# PRNL Connect Handoff

## Current project state — 2026-12-10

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

The tests ran serially under the documented resource limits. At that NAT.2 integration checkpoint, production code was unchanged and no additional WAN, SSH, Relay validation, or NAT research was run. Physical Windows runtime remains `NOT RUN`. Subsequent NAT.3 validation is documented separately below.

## NAT.3 corrective validation — current feature checkpoint

Current NAT.3 corrective branch is `feature/nat-3-distributed-coordination` at `7fe1cf599dde251e7a7750be43190b9bd0415a0e`, pushed to the matching origin ref. It is not merged; `main`, Freeze R2, and Data Plane refs are unchanged. The canonical UX remains `invite v4` for a real unpinned Invite and `connect <URL>` for automatic Invite/Accept dispatch, with the same consent and identity confirmation in TUI and Automation CLI/IPC. V1/v2/v3 remain supported without automatic downgrade. Coordinator grants remain single-use, volatile, session-bound and monotonic; the three-attempt cap and target proof remain mandatory.

The new real-Core/Host regression passes the case-C unavailable-first/second-coordinator failover, bounded deadline and target proof; the all-unavailable case J also terminates and cleans up. The loopback test gater is deterministic fixture control, not NAT evidence. Existing A/B/H/K/L lab results remain scoped as recorded; D and alternate-coordinator Recovery remain open, and H's live cancellation of an in-flight grant remains inconclusive. The virtual NAT backend is approximate.

Current-code NAT.3 v4 Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair: Direct QUIC IPv4, expected authenticated Peer IDs, initiator proof, Control, bidirectional Ping and acknowledged Chat. These two runs had no independent coordinator/Relay endpoint, so they validate ordinary direct v4 Genesis, not distributed coordinator failover. The older 338 checkpoint's single reverse-direction timeout was not reproduced on current 7fe; no universal NAT conclusion is implied. Mixed-version tests were stopped per the user's explicit instruction and are not being extended.

A confirmed v3 responder diagnostic-state race was fixed: a late additional authenticated transport no longer rewinds the responder after it has sent the proof response. The targeted test and targeted Race Detector passed; full Go suite, full vet, and Windows cross-build also passed on 7fe. Freeze R2 remains unchanged and retains its legacy state behavior. Binary hashes, RTTs, sanitized results, and scope limits are in [`docs/reports/nat-3-final-integration-wan-validation.md`](docs/reports/nat-3-final-integration-wan-validation.md).

Targeted Node and Race tests, full Go suite, full vet, and Linux/Windows cross-builds passed on the corrected checkpoint. Physical Windows runtime is `NOT RUN`. The task-owned Cores were stopped; no user processes or profiles were changed. NAT.3 is not merged; `main`, Freeze R2, and Data Plane refs are unchanged. NAT.4 is not started.

NAT.8.2 must include the transferred NAT.2 mixed-version failure, legacy Freeze R2 responder-state race, unsuccessful NAT.3 mixed-version directions (without more runs unless separately authorized), an independent WAN coordinator for v4, alternate-coordinator Recovery, in-flight grant-cancellation evidence, approximate NAT caveats, and the one-off failed-v4 process-exit anomaly. See [`docs/roadmap.md`](docs/roadmap.md), [`docs/nat-2-wan-incident.md`](docs/nat-2-wan-incident.md), and the NAT.3 final validation report.

## Data Plane preservation

The following checkpoints and refs remain separate from `main` and unchanged:

| Checkpoint | Preserved ref | Commit |
|---|---|---|
| v0.6.1 | `data-plane-v0.6.1-research` | `5b0a219971d4719c217e8dcc8800c9dac8b7a875` |
| v0.6.2 | `feature/v0.6.2-modular-dataplane-xray-poc` | `d0fc766a04cdf4eb2ba347dbc1d3d9dc06719d6a` |
| v0.6.3 | `feature/v0.6.3-symmetric-xray-runtime` | `79c2159ce614a531a67c606a310d3f7f9db41082` |

Do not merge, rebase, delete, or otherwise rewrite these refs as part of Connectivity Core work. The `research/advanced-adaptive-nat-traversal` ref also remains preserved at its existing research/Data Plane checkpoint.
