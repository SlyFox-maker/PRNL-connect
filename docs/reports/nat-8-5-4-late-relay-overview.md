# NAT.8.5.4 — Late Relay Reservation Recovery and Overview Readiness

**Status:** IMPLEMENTED / PARTIALLY VALIDATED WITH KNOWN LIMITATIONS
**Production source:** `d7252e85b69cf83af7b6c1b39779037fd14eca20`
**Branch:** `feature/cold-join-improvements`
**Base main:** `78137c7ba27e8db2fe048def5f0f3621432107df`

## Result

The Overview now reports client-side `Inbound via Relay` readiness independently from this node's Relay service counters. A confirmed client reservation is eligible for a new signed v7 snapshot only while the active Host still advertises a policy-accepted reservation address. The service's `active · unverified` and served-reservation counters retain their previous meaning.

Overview reports `Preparing` only if the Core can prove a reservation operation is in progress. The pinned AutoRelay API provides no reliable reservation-in-flight signal, so this implementation does not infer `Preparing` from Relay policy, helper connections, or candidate offers.

During active, pre-proof v7 Genesis, a genuine late client reservation can now be collected with its original monotonic expiry and signed into the initiator's ordinary transcript-bound CandidateRevision. Recovery pauses and resumes the same session attempt; it does not add a worker, reset the 120-second active deadline, or increase the shared attempt budget. The TUI identifies the new value as requiring out-of-band transfer when no authenticated contact path can carry it.

One final production-binary lab run confirmed the complete **local preparation** chain from reservation to a signed two-candidate revision. The isolated harness did not deliver that revision to the other participant, so the remote planner had no Relay candidate and the session timed out without a target attempt. Authenticated late Relay recovery is therefore not validated end to end.

## Confirmed defects and fixes

Three implementation defects were isolated with bounded, current-v7 lab runs:

1. **Peer ID encoding:** libp2p `peer.SplitAddr` returns a binary `peer.ID`, while the signed v7 snapshot stores its base-encoded string. Direct comparison rejected the correct Relay owner. The check now decodes the expected ID with `peer.Decode`.
2. **Paused worker eligibility:** the recovery path paused and joined the Genesis worker, then checked a predicate that required `checksRunning=true`. The post-pause predicate now checks the expected stopped-worker state, original live monotonic deadline, eligible phase, nonterminal session, and absence of proof activity.
3. **v6 freshness projection used by v7:** the shared collector exposed v3 candidate TTLs capped at 15 seconds even when its monotonic deadline map held a longer genuine reservation lifetime. The v7 recovery gate compared that projection to its 65-second residual-freshness floor. The v7 signing/gather path also lacked access to a just-collected candidate's deadline before session anchoring, and remote v7 candidates were unnecessarily capped to 15 seconds. v7 now derives freshness from the collector's monotonic expiry, caps signed freshness at v7's 30-minute snapshot maximum, subtracts processing time on receipt, and intersects the result with the parent-session deadline. Legacy v6 limits are unchanged.

The first two fixes alone did not produce a revision. Run `fc8be31c8ed4b00efd7a` still skipped with `relay-candidate-freshness-insufficient`; the final run after the freshness fix recorded a signed revision. Details are in [Regression Knowledge Base](../REGRESSION_KNOWLEDGE_BASE.md) entries `PRNL-REG-NAT854-LATE-RELAY-PAUSE-001`, `PRNL-REG-NAT854-RELAY-PEER-ID-ENCODING-001`, and `PRNL-REG-NAT854-V7-RELAY-FRESHNESS-001`.

## Reservation and session boundaries

| Situation | Current behavior | Evidence boundary |
| --- | --- | --- |
| Active reservation exists before Invite signing | Existing collector can include its eligible Relay addresses in the signed Invite; after signature the TUI reports the actual signed candidate count. | A previous NAT.8.5.3 isolated 3-Core run passed authenticated Relayed WSS, proof, Control, Ping/Chat and cleanup when the reservation existed before signing. This is historical evidence at source `76fd5c1`; it does not validate late revision delivery at `d7252e85`. |
| Reservation appears after Invite signing and before Accept | The initial signed Invite is not rewritten. At the next normal v7 candidate collection, a fresh local candidate may be placed in the ordinary signed revision/readiness permitted by that lifecycle. | No separate timing-specific test in this stage. |
| Reservation appears during active Genesis | An observed AutoRelay address/reservation state wakes the coalesced recovery worker. Only an eligible active session can pause and produce a signed initiator CandidateRevision. | Local preparation was observed at `d7252e85`; remote delivery and authenticated recovery were not. |
| Reservation appears after deadline, cancellation, completed worker, proof, or target connectivity | No planner restart. A responder with a late reservation and no applicable initiator revision needs a new signed Invite. An already working Direct or Relayed path is not replaced. | Existing lifecycle predicates and focused regression tests; no separate WAN run. |
| No active eligible reservation | The normal Invite is created with available candidates; `Ready` is not inferred from Relay Enabled, a connected peer's Relay role, or an AutoRelay `offered` event. No guessed wait is added because the pinned API exposes no reliable reservation-in-flight signal. | Source and negative-path tests; no reservation server error is inferred. |

All v7 candidate signatures, transcript/session binding, expected-peer confirmation, consent, endpoint policy, candidate freshness, network generation, cancellation and proof rules remain in force. Relay addresses are Host-level reservation routes; they are not treated as socket-bound external UDP mappings. The late-refresh path checks the current network generation and current reservation address set.

## Final isolated lab run

Run `1096d15f050175eba773` used the standard Linux binary built from the exact clean source SHA above, in the existing task-owned `nat-nat`, three-Core WSS coordinator/Relay fixture. External network access and External STUN were disabled. Peer-to-peer Direct was restricted by the lab's isolated nftables/conntrack gate; the host namespace and host firewall/routes were not changed.

The recorder sequence on Invite creator B was:

| Elapsed | Recorded boundary |
| ---: | --- |
| 0.065 s | v7 Invite signed with 0 Relay candidates; reservation count 0. |
| 15.598 s | AutoRelay candidate offered to libp2p. This was not treated as a reservation. |
| 15.600 s | Reservation-established event observed; helper recorded a served reservation. |
| 15.602 s | Existing collector exposed 2 eligible current-generation Relay candidates. |
| 15.623 s | Core signed a CandidateRevision containing 2 Relay candidates. |
| 15.624 s | Recovery recorded `out-of-band-transfer-required`. |

The sanitized B archive contains 197 events, the recipient A archive 57, and helper C 60; all have zero dropped events. A had only the prior zero-candidate revision (sequence 2); no sequence-4 revision receipt was recorded. The session timed out at the unchanged 120-second active bound with zero authenticated target attempts, no expected-peer connection, no proof, and no Control/Ping/Chat. Cleanup passed. This is evidence that late candidates are collected and signed, not evidence that a candidate reached the remote planner or that Relay worked for this late session. Direct/Relay endpoint attempts, path success, and failure causality are not claimed.

The earlier valid but pre-fix runs are retained separately:

- `timing-01`: setup failure `stun_failed` before a connectivity result; excluded from traversal evidence.
- `timing-02` (`6789d4e8841c2720c477`): genuine reservation and candidates appeared after signing, but the paused-worker guard prevented a revision.
- `timing-03` (`490693d4bf07d8624195`) and `timing-04` (`fc8be31c8ed4b00efd7a`): after the pause fix, the collector's v6-capped TTL still caused the candidate freshness skip.
- `timing-05` (`1096d15f050175eba773`): after the v7 freshness fix, the two-candidate revision was signed; no OOB delivery occurred and the session timed out as described above.

Sanitized stage ledgers are retained at `/var/tmp/prnl-nat854-late-relay-timing-01.jsonl` through `...-05.jsonl`; run artifacts and sanitized NAT Inspector exports for the final run are under task-owned `/var/tmp/prnl-lab-ebf4nfid/`. This is a Linux namespace model, not a WAN or Android/Beeline reproduction.

## Validation

Focused node tests passed at production source `d7252e85b69cf83af7b6c1b39779037fd14eca20`:

```text
GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./internal/node -run '^(TestInteractiveV7LateRelayCandidateMergePreservesGenerationOwnerAndFreshness|TestInteractiveV7StateWithCurrentFreshnessUsesCollectedRelayDeadline|TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness|TestInteractiveV7RemoteCandidateDeadlineHonorsParentAndSignedFreshness|TestInteractiveV7LateRelayRefreshAcceptsExpectedPausedWorker|TestInteractiveV7LateRelaySessionRequiresActiveAuthorizedWorker|TestInteractiveV7ExpectedPlannerPauseDoesNotTerminalizeSession|TestInteractiveV7ColdJoinResponderUsesInviterRelayFallback|TestInteractiveV7FastPathFailureFallsBackToFreshRevisionWithinSameBudget|TestInteractiveV7LateRevisionAfterProofDoesNotRestartGenesis|TestNATInspectorLateRelayRecoveryIsOptInAndSanitized)$' -count=1
GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -race -p 1 ./internal/node -run '^(TestInteractiveV7LateRelayCandidateMergePreservesGenerationOwnerAndFreshness|TestInteractiveV7StateWithCurrentFreshnessUsesCollectedRelayDeadline|TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness|TestInteractiveV7RemoteCandidateDeadlineHonorsParentAndSignedFreshness|TestInteractiveV7LateRelayRefreshAcceptsExpectedPausedWorker|TestInteractiveV7LateRelaySessionRequiresActiveAuthorizedWorker|TestInteractiveV7ExpectedPlannerPauseDoesNotTerminalizeSession|TestInteractiveV7ColdJoinResponderUsesInviterRelayFallback|TestInteractiveV7FastPathFailureFallsBackToFreshRevisionWithinSameBudget|TestInteractiveV7LateRevisionAfterProofDoesNotRestartGenesis|TestNATInspectorLateRelayRecoveryIsOptInAndSanitized)$' -count=1
GOMAXPROCS=1 GOMEMLIMIT=1200MiB go vet -p 1 ./internal/node ./internal/tui
GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./... -count=1 -timeout=30m
GOMAXPROCS=1 GOMEMLIMIT=1200MiB go vet -p 1 ./...
git diff --check
```

The earlier Overview test `TestOverviewSeparatesLocalRelayServiceFromInboundClientReservation` passed on the unchanged TUI source with `GOMAXPROCS=1 GOMEMLIMIT=1200MiB go test -p 1 ./internal/tui -run '^TestOverviewSeparatesLocalRelayServiceFromInboundClientReservation$' -count=1`. The full Go suite and full vet also passed at this exact production source SHA; the suite took 359.474 seconds in `internal/node`. Standard Linux amd64 and Windows amd64 production builds were made from a clean detached worktree at this exact source SHA; metadata and checksums are listed below. The Windows binary is a cross-build; physical Windows runtime was not run. WAN validation, private-to-private traversal, and a delivered late CandidateRevision were not run or claimed.

### Operator binaries

Both binaries have `vcs.revision=d7252e85b69cf83af7b6c1b39779037fd14eca20` and `vcs.modified=false`, built with Go `go1.27.3-X:nodwarf5`, `CGO_ENABLED=0`, `GOARCH=amd64`.

| Platform | Path | SHA-256 |
| --- | --- | --- |
| Linux amd64 | `/home/sly/Pornaul-connectivity-lab-operator-binaries/d7252e85b69cf83af7b6c1b39779037fd14eca20/linux-amd64/pornaul` | `5f4c11caea880fee329a7b76ee5d82e4c21dd48ff23bfe6930c06332bd7205e8` |
| Windows amd64 cross-build | `/home/sly/Pornaul-connectivity-lab-operator-binaries/d7252e85b69cf83af7b6c1b39779037fd14eca20/windows-amd64/pornaul.exe` | `a88ee208e24409e0dcfce2acf6ed0fa939eab2a5cf80544cb07679c88030eb1f` |

## Remaining limitations

- No authenticated connection over the late signed Relay revision was established because the harness did not transfer the v7 update to A. Current v7 has no automatic responder-owned update and no standalone revision transport; when there is no authenticated contact route, the existing UI lifecycle requires out-of-band transfer.
- The 120-second active deadline and shared attempt budget were not enlarged. After expiration or proof, a new attempt requires a new signed Invite.
- No WAN Relay, private-to-private, physical Windows runtime, or Android USB tether/mobile-carrier result was run.
- Existing authenticated Relay fallback and ordinary Direct/Fast Path regressions passed locally, but their PASS does not convert this late-reservation TIMEOUT into a Relay PASS.
- Full Go suite and full vet passed at the exact production source SHA. WAN Relay, private-to-private traversal, physical Windows runtime, and recipient delivery of the late signed CandidateRevision remain NOT RUN / unvalidated.

No main, origin refs, Freeze tags, Data Plane refs, user profiles, user `.vscode/`, or persistent operator binaries were modified or removed. No push or merge was performed.

Graphify 0.9.53 was checked, rebuilt and verified `CURRENT` across all 439 eligible inputs, including this stage documentation. `git diff --check` passes on the documentation closure delta.
