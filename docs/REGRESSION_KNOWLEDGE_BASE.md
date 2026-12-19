# PRNL Connect Regression Knowledge Base

This is durable engineering memory for confirmed PRNL regressions and recurring validation failures. Review it before changing Connectivity Core, NAT traversal, transport selection, Recovery, Genesis, or Data Plane code. When a previously working path fails after a code change, a regression in our execution path is the leading hypothesis. Separate source/test evidence from field evidence; do not promote a hypothesis or a setup failure to a root cause.

## Confirmed product defects and fixes

### PRNL-REG-NAT854-LATE-RELAY-PAUSE-001 — Paused Genesis worker was rejected before signing the late reservation revision

- **Symptoms:** the creator's v7 Invite was signed without a Relay candidate; a genuine client reservation and fresh eligible local Relay addresses appeared during the active Genesis window, but no later signed CandidateRevision was created and the planner timed out with no candidates.
- **Reproduction:** isolated current-v7 NAT-NAT/WSS Relay run, one direction, production binary. B authenticated to the helper; its Invite had zero Relay candidates and reservation count was zero before and immediately after signing. At about 15.6 seconds, the recorder observed the reservation, followed by two current-generation eligible Relay candidates; the active v7 worker later timed out without a new signed revision. Before the fix, `lateRelaySessionStillEligible` was evaluated after `pauseInteractiveV7Planner` had canceled and joined the worker.
- **Root cause:** the post-pause guard reused `interactiveV7LateRelaySessionActive`, which requires `checksRunning=true`. A successful pause correctly sets `checksRunning=false`, so the guard rejected the exact state required by `createInteractiveV7Revision`.
- **Fix:** validate the expected paused state separately: Invite initiator, worker stopped, original monotonic deadline still live, nonterminal session, no pending/sent proof, and the v7 phase still eligible for refresh. Then create the ordinary signed CandidateRevision and resume the same attempt. No new worker, deadline, or attempt budget is created.
- **Invariant:** late Relay candidates still require a current confirmed AutoRelay reservation, signed owner match, accepted endpoint policy, minimum residual freshness, and matching current network generation. Relay reservation addresses are Host-level routes, not observations bound to a UDP socket generation. The revision remains an out-of-band transfer when no authenticated contact path exists. Responder-side sessions cannot create standalone revisions.
- **Regression coverage:** `TestInteractiveV7LateRelayRefreshAcceptsExpectedPausedWorker`, plus existing active-worker, cancellation, proof-state, freshness/owner/generation, Direct fallback and Relay responder tests.
- **Validation:** the first reproduction and the follow-up that exposed the independent freshness blocker are documented in [`NAT.8.5.4`](reports/nat-8-5-4-late-relay-overview.md). The first guard fix passed focused Go/Race checks but did not by itself produce a signed revision. The lab uses kernel nftables/conntrack approximation; it is not WAN evidence.

### PRNL-REG-NAT854-V7-RELAY-FRESHNESS-001 — v7 late Relay candidate inherited v6's 15-second projection ceiling

- **Symptoms:** after the paused-worker guard was corrected, a production v7 WSS three-Core lab run recorded a real AutoRelay reservation and two current-generation eligible Relay candidates at about 15.6 seconds. Late recovery still skipped with `relay-candidate-freshness-insufficient`; no signed revision or planner candidate followed.
- **Root cause:** the shared v3 collector correctly retained each source candidate's monotonic expiry in its private deadline map, but its v3 display/snapshot field was capped at v6's 15 seconds. The v7 recovery gate compared that compatibility projection with the 65-second minimum. Even if that gate were bypassed, the v7 gather/sign path only consulted deadlines already anchored in the session, so a just-collected candidate could not be refreshed before signing. On receipt, v7 remote candidates were also truncated to the v6 15-second ceiling and processing time was restarted when installing their monotonic deadlines.
- **Fix:** v7 late recovery evaluates residual lifetime from the collector's original monotonic deadline, signs only the exact remaining lifetime (capped by v7's 30-minute snapshot maximum), and passes collected deadlines through v7 ICE gathering until the signed state anchors them. Remote v7 candidate deadlines now subtract processing elapsed from the signed remaining TTL and are capped by the parent-session deadline and v7 snapshot maximum. Legacy v6 candidate lifetime rules are unchanged.
- **Invariant:** no stale source observation is renewed. Existing owner identity, active reservation, endpoint policy, network generation, minimum residual lifetime, session deadline, shared attempt budget, proof state, cancellation and signature checks remain required. The signed revision still needs delivery through an existing authenticated contact path or user-approved out-of-band transfer; creating it is not successful recovery by itself.
- **Regression coverage:** `TestInteractiveV7LateRelayCandidateMergePreservesGenerationOwnerAndFreshness`, `TestInteractiveV7StateWithCurrentFreshnessUsesCollectedRelayDeadline`, `TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness`, and `TestInteractiveV7RemoteCandidateDeadlineHonorsParentAndSignedFreshness`; existing pause, cancellation, proof, Direct fallback and Relay responder tests remain in the focused gate.
- **Validation:** focused Go/Race, full Go suite, full vet, standard Linux/Windows builds and one final bounded post-fix lab run complete at the corrective source checkpoint. The run confirmed collection and signing of two fresh Relay candidates after reservation, but the harness did not transfer the revision; remote decode, planner dispatch and authenticated Relay remain unvalidated. See the exact run boundary in the stage report.

### PRNL-REG-NAT854-RELAY-PEER-ID-ENCODING-001 — Relay candidate owner check mixed binary and display Peer IDs

- **Symptoms:** a fresh same-generation Relay candidate from the active local reservation was rejected during v7 late-candidate merge; the reservation fingerprint remained empty and a signed pending update could not be revalidated against the current reservation.
- **Reproduction conditions:** build a structurally valid `/p2p/<helper>/p2p-circuit/p2p/<owner>` address, store the owner as the textual Peer ID from a signed v7 candidate snapshot, and compare the `peer.ID` returned by `peer.SplitAddr` directly to `peer.ID(snapshot.PeerID)`. RED returned zero merged candidates even though the endpoint, owner, freshness deadline, and network generation matched.
- **Root cause:** libp2p `peer.SplitAddr` returns the raw binary multihash `peer.ID`; v7 stores the human-readable encoded Peer ID. A type conversion does not decode Base58, so direct equality always failed.
- **Fix:** decode the signed snapshot Peer ID with `peer.Decode` before comparing it with the address owner. Apply the same helper to Relay candidate fingerprinting, late merge, and pending-update/current-reservation revalidation. Invalid or mismatched IDs remain rejected.
- **Invariant:** a candidate is used only for the exact signed participant identity, current host-advertised reservation, freshness deadline, and network generation. No address policy, consent, signature, lifetime, budget, or path proof is weakened.
- **Regression coverage:** `TestInteractiveV7LateRelayCandidateMergePreservesGenerationOwnerAndFreshness` covers correct owner encoding, wrong owner, stale monotonic deadline, and wrong generation; it also checks the signed Relay fingerprint and current active-address match. `TestRelayClientStatusUsesActiveReservationAndReachability` covers Unknown/Unavailable/Ready/Not-required state decisions.
- **Validation:** focused node/UI tests and targeted Race passed on the NAT.8.5.4 source checkpoint; component vet and standard Linux/Windows builds are recorded in the NAT.8.5.4 report.
- **Evidence boundary:** this was a defect in the new late-reservation implementation found by a RED regression before its checkpoint. It does not explain the earlier user archives or establish a real-world Relay reservation, WAN Relay, or private-to-private connectivity result.


### PRNL-REG-GENESIS-001 — Active v3 worker was invisible to Recovery exclusion

- **Symptoms:** a second connectivity path could schedule competing Recovery work while Interactive Invite v3 checks were active for that peer.
- **Reproduction conditions:** active v3 checks followed by a Recovery wake for the same peer.
- **Root cause:** Recovery inspected a legacy display-state string that did not represent v3's active worker, despite the mutex-protected `checksRunning` state being true.
- **Affected components:** `internal/node/recovery.go` and Interactive Invite v3 worker lifecycle.
- **Fix:** use the existing `checksRunning` state for v3 exclusion; preserve the single Recovery worker and normal completion wake-up.
- **Invariant:** one bounded connectivity owner per peer path; cancellation/completion returns control to the existing Recovery worker.
- **Regression tests:** asymmetric Genesis/Recovery coverage in `internal/node/asymmetric_genesis_test.go`.
- **Related revisions/reports:** `dd60308f0035a68c5185ffcb468b6b026e66a644`; [`asymmetric-genesis-validation.md`](asymmetric-genesis-validation.md).
- **Experimental status:** local regressions PASS; no claim that this caused a specific historical WAN failure.

### PRNL-REG-QUIC-001 — Lexical QUIC simultaneous-server role blocked outbound Genesis

- **Symptoms:** some asymmetric v3 Genesis cases failed to finish transport/proof under opposite identity/dialer role orderings.
- **Reproduction conditions:** pinned go-libp2p v0.50.0 QUIC, with direct role chosen from lexical Peer ID order and one permitted dialer assigned simultaneous-server mode.
- **Root cause:** every v3 direct call selected simultaneous mode from lexical roles. In the pinned QUIC transport, the simultaneous server waits for an incoming handshake instead of making an ordinary outbound dial.
- **Affected components:** v3 direct dial mode selection and retry scheduling.
- **Fix:** alternate ordinary outbound and simultaneous attempts within the existing six-call and 60-second bounds.
- **Invariant:** retain both dial modes; Peer ID ordering must not lock a side into server-only behavior. Do not expand budgets.
- **Regression tests:** `TestInteractiveV3AsymmetricGenesis` and its bounded asymmetric matrix.
- **Related revisions/reports:** `dd60308f0035a68c5185ffcb468b6b026e66a644`; [`asymmetric-genesis-validation.md`](asymmetric-genesis-validation.md), [`peer-assisted-genesis.md`](peer-assisted-genesis.md).
- **Experimental status:** local matrix PASS; this proves the software role-selection defect, not a user's NAT class.

### PRNL-REG-V3-001 — Late Accept could not finish proof after responder became terminal

- **Symptoms:** responder outbound checks ended before an out-of-band Accept arrived; a later authenticated reverse transport existed, but proof failed.
- **Reproduction conditions:** delayed Accept after the bounded responder dial budget, followed by authenticated reverse connection.
- **Root cause:** the responder had already entered terminal `unreachable`, so the valid transcript-bound proof handler rejected the session.
- **Affected components:** Interactive Invite v3 responder state and proof lifecycle.
- **Fix:** passively wait for the initiator connection within the original session/check deadline; do not start another worker or relax proof validation.
- **Invariant:** proof requires active consented transcript and authenticated target connection; no deadline extension or candidate-validation bypass.
- **Regression tests:** `TestInteractiveV3LateAcceptAfterResponderDialBudget`, v3 Direct/Relay proof and cancellation tests.
- **Related revisions/reports:** `dd60308f0035a68c5185ffcb468b6b026e66a644`; [`asymmetric-genesis-validation.md`](asymmetric-genesis-validation.md), [`interactive-invite-v3-core-v0.5.17.5.2.md`](interactive-invite-v3-core-v0.5.17.5.2.md).
- **Experimental status:** local Direct/Relay proof tests PASS; WAN evidence is path-specific.

### PRNL-REG-V3-002 — Symmetric proof requests raced terminal session state

- **Symptoms:** both peers initiating proof could reset or race a valid proof stream.
- **Reproduction conditions:** two simultaneous proof requests for one v3 transcript.
- **Root cause:** symmetric proof initiation made both endpoints race their terminal session transitions.
- **Affected components:** v3 proof initiator/responder roles.
- **Fix:** only the Invite initiator sends the signed proof request; the responder verifies it and returns one signed response.
- **Invariant:** proof remains asymmetric and transcript-bound; responder response-sent state does not claim initiator receipt.
- **Regression tests:** v3 proof, replay, cancellation, and responder-state tests in `internal/node/interactive_v3_test.go` and `internal/node/asymmetric_genesis_test.go`.
- **Related revisions/reports:** `0d19312`, `12e3f879e9ae2ce1a0784bea76ecc9f9a27b1d8f`; [`interactive-invite-v3-core-v0.5.17.5.2.md`](interactive-invite-v3-core-v0.5.17.5.2.md), [`nat-2-wan-incident.md`](nat-2-wan-incident.md).
- **Experimental status:** targeted local tests PASS. A separate late-retry status overwrite in unchanged Freeze R2 remains deferred to NAT.8.2.

### PRNL-REG-CANDIDATE-001 — Replayed signed observations must not renew freshness

- **Symptoms:** replayed candidate data could be mistaken for a fresh observation if receipt/envelope time replaced source-observation expiry.
- **Reproduction conditions:** replay the same signed observation after its monotonic candidate lifetime expires, including after wall-clock adjustment.
- **Root cause:** source identity, original expiry, and Invite-local retention are distinct facts. Historical reports establish a regression risk and protected invariant, not a separate NAT-attributed field defect.
- **Affected components:** candidate identity, v3 candidate anchoring, evidence and network/socket generations.
- **Fix / guard:** retain the source observation's original monotonic expiry; require enough residual lifetime for the bounded attempt window; invalidate stale network-generation candidates.
- **Invariant:** signatures and repeat delivery cannot renew source freshness. Observed candidates remain unverified and do not prove reachability.
- **Regression tests:** `TestInteractiveV3RepeatedCandidateUpdateCannotRenewExpiredObservation`, `TestInteractiveCandidateFreshnessRequiresResidualAttemptWindow`, `TestCandidateFreshnessUsesOriginalExpiryAndGeneration`, `TestInteractiveV3NetworkGenerationInvalidatesLocalCandidateSnapshot`.
- **Related revisions/reports:** `a16c796b0702d950b820d2b6db1206f9e31dbeff`, `c05db9e`, `9d7f1be46703322b9563c7574149f773e2dfe091`; [`nat-1-connectivity-evidence.md`](nat-1-connectivity-evidence.md), [`nat-2-4-adaptive-network-transport-selection.md`](nat-2-4-adaptive-network-transport-selection.md).
- **Experimental status:** recorded unit/component/Race checks PASS; candidate freshness is not evidence of reachability.

### PRNL-REG-WINDOWS-001 — Windows IPv4 route values arrived IPv4-mapped

- **Symptoms:** route/gateway checks could reject or misclassify valid IPv4 values on Windows.
- **Reproduction conditions:** Windows route provider returns `::ffff:a.b.c.d` while gateway and family checks expect native IPv4.
- **Root cause:** route source and gateway were consumed without unmapping the IPv4 value before family/scope comparisons.
- **Affected components:** `internal/portmapping/gateway.go` route normalization and gateway diagnostics.
- **Fix:** normalize route source/gateway values before validation and use native IPv4 for protocol clients.
- **Invariant:** preserve source scope and gateway matching after normalization; do not accept unrelated gateway locations.
- **Regression tests:** `TestNormalizeRouteAddressesAcceptsNativeAndMappedIPv4`, `TestNormalizeRouteAddressesPreservesSourceRestrictions`, `TestNormalizeRouteAddressesRequiresIPv4Gateway`.
- **Related revisions/reports:** `4b452c8`, `df64f58e8c53206c6f7d1fd54f1bccbfb190de4a`; [`connectivity-core-final-validation-freeze.md`](connectivity-core-final-validation-freeze.md), [`asymmetric-genesis-validation.md`](asymmetric-genesis-validation.md).
- **Experimental status:** normalization tests PASS; physical Windows runtime is a separate evidence class.

### PRNL-REG-CLI-CONNECT-INPUT-001 — File-based connect tokens were classified as peer dials

- **Symptoms:** `connect --input FILE --confirm-peer <Peer-ID>` exited with code 2 before IPC, while the equivalent positional-token command followed the Invite lifecycle.
- **Reproduction conditions:** use the documented Automation CLI file input for a signed v3 Invite or Accept and explicitly confirm its participant identity. The authorized remote run reproduced the argument error without importing the token or attempting a dial; the local regression test failed on the same path before the fix.
- **Root cause:** `runAutomationCLI` mapped `connect` before reading `--input`. With no positional URL, `mapAutomationCommand` selected the ordinary peer-connect command, so invitation input and identity-confirmation options were rejected before token reading.
- **Affected components:** `cmd/pornaul/local_control.go` Automation CLI command resolution and token framing.
- **Fix:** classify `connect --input FILE|-` as the existing `invite.connect` lifecycle; preserve token file/stdin handling and the same signed Peer ID confirmation checks.
- **Invariant:** file/stdin input must avoid placing signed Invite/Accept values in process arguments or logs; no token is imported and no dial occurs before exact identity confirmation.
- **Regression tests:** `TestInteractiveInviteV3AutomationCLIAndIPCWorkflow` and `TestInteractiveInviteV4AutomationCLIAndIPCUsesConnectURL` exercise file-based identity prompts, confirmation, token output, and proof.
- **Related revisions/reports:** reproduced on parent checkpoint `f22e0bc6d94dd6b9614a7cf3d768870f1827c8ae`; the fixing checkpoint and NAT.3 corrective WAN report record the follow-up revision.
- **Experimental status:** local v3/v4 CLI and IPC regressions PASS after the fix; the authorized WAN path must be repeated with the rebuilt checkpoint.

### PRNL-REG-NAT2-001 — Early cancellation interrupted Identify and Relay setup

- **Symptoms:** Relay Chat, v3 over Relay, alternate Relay Recovery, and forced-Relay checks failed after low-level connection notification.
- **Reproduction conditions:** NAT.2.2 canceled shared `Host.Connect` on `ConnectedF` before BasicHost finished Identify and post-connection Relay setup.
- **Root cause:** transport-connected was mistaken for completion of the libp2p connection lifecycle.
- **Affected components:** NAT.2.2 connection cancellation, Identify, Relay setup, Recovery, Coordination.
- **Fix:** let native `Host.Connect` finish Identify for Recovery, Coordination, Relay, and non-direct Invite paths; keep early cancellation scoped to the bounded direct Interactive Invite case.
- **Invariant:** `ConnectedF` is not Identify/setup completion; keep Relay and Recovery available and budgets unchanged.
- **Regression tests:** `TestInteractiveCheckCancelsRecoveryDialForSamePeer`, Relay package tests, `TestInteractiveV3ProofOverRelayCircuit`, and bounded NAT.2.5 Relay integration.
- **Related revisions/reports:** NAT.2.5 checkpoint `af998a3ae746a52455383b0145fa5f21176b4b2f`; [`nat-2-5-integration-validation.md`](nat-2-5-integration-validation.md).
- **Experimental status:** targeted tests and final available isolated Relay integration PASS; fixture repeatability remains limited.

### PRNL-REG-RELAY-001 — Direct retries consumed the Relay fallback attempt

- **Symptoms:** a session with usable Relay candidates could finish its Direct retry budget without starting the required Relay fallback.
- **Reproduction conditions:** Direct attempts fail until the shared connectivity budget is nearly exhausted while an approved Relay candidate remains available.
- **Root cause:** Direct retry scheduling used the whole bounded attempt allowance without reserving an attempt for the already-supported Relay path.
- **Affected components:** Interactive Invite v3 dial scheduling and Direct-to-Relay fallback.
- **Fix:** reserve the bounded final attempt for Relay whenever a usable Relay candidate is present; preserve the existing session deadline and global attempt cap.
- **Invariant:** adding or prioritizing Direct candidates must not starve an available Relay fallback or increase the session budget.
- **Regression tests:** `TestInteractiveV3DirectBudgetFallsBackToRelay` and its bounded candidate/fallback checks.
- **Related revisions/reports:** NAT.2.5 checkpoint `af998a3ae746a52455383b0145fa5f21176b4b2f`; [`nat-2-5-integration-validation.md`](nat-2-5-integration-validation.md).
- **Experimental status:** targeted test PASS; isolated coordinator/Relay fixture repeatability is limited and is reported separately.

### PRNL-REG-RECOVERY-001 — Recovery reused stale interface classification after network change

- **Symptoms:** just after network generation changed, address filtering could briefly use interface prefixes from the previous network.
- **Reproduction conditions:** Recovery policy runs during the 30-second interface-prefix cache lifetime after a monitored route/interface change.
- **Root cause:** the local prefix cache outlived the network generation that created it.
- **Affected components:** Recovery address policy and network-change ordering.
- **Fix:** invalidate the synchronized interface cache on the new snapshot/change before generation update and Recovery wake-up.
- **Invariant:** prior-network classification cannot govern the new generation; preserve libp2p transport ranking and the single Recovery worker.
- **Regression tests:** `TestRecoveryAddressPolicyRefreshesInterfaceCacheAfterInvalidation`, `TestRecoveryAddressPolicyInterfaceRefreshAndInvalidationAreConcurrentSafe`, `TestNetworkGenerationMakesPreviousReachabilityAndIdentifyObservationsStale`.
- **Related revisions/reports:** `9d7f1be46703322b9563c7574149f773e2dfe091`; [`nat-2-4-adaptive-network-transport-selection.md`](nat-2-4-adaptive-network-transport-selection.md).
- **Experimental status:** targeted tests and Race checks PASS; real interface churn remains a separate field condition.

### PRNL-REG-V7-COORD-FRESHNESS-001 — Coordination v2 lost v7 candidate freshness

- **Symptoms:** a v7 Invite advertised coordination as available, but the signed candidate snapshot could not pass v7 freshness validation, preventing the target session from reaching coordinator assistance.
- **Reproduction conditions:** request a signed coordination-v2 entry through the existing RPC; the unchanged v4 entry wire shape carries no per-candidate freshness, while v7 requires fresh provenance before advertising or using that candidate.
- **Root cause:** the coordination response transported the v4-signed entry but discarded `FreshnessTTLMillis` (`json:"-"`); v7 then had no coordinator-signed statement binding fresh candidate lifetimes to the exact entry, session, Peer IDs and network generation.
- **Affected components:** `internal/coordination/service_v2.go`, v7 coordinator snapshot/profile construction and compact Invite encoding/decoding.
- **Fix:** add an optional coordinator-signed v7 freshness supplement over the exact v4 entry digest and candidate observation IDs. Keep the v4 entry/wire semantics unchanged; v7 capability advertisement, encoding, receipt, and dialing now require positive bounded freshness and age it locally without renewal. Old coordinators remain usable by v4, but do not create a v7 coordinator capability without signed freshness.
- **Invariant:** third-party candidates remain signed, generation-bound and expiring; no candidate is fabricated or made fresh by re-signing. Coordinator connectivity and target connectivity remain distinct. Lack of optional coordinator evidence must not authorize a dial.
- **Regression tests:** `TestCoordinationV2V7FreshnessSupplementPreservesLegacyEntryWire`, `TestInteractiveV7CoordinatorFreshnessIsCoordinatorSignedAndAgesConservatively`, `TestInteractiveV7CoordinatorFreshnessAndFailoverCoreIntegration`.
- **Related revisions/reports:** NAT.8.2 L6/L7 pre-Invite gate; NAT.8.3 P0 coordinator freshness correction.
- **Experimental status:** targeted tests and Race test PASS. Matched standard-binary lab and WAN evidence is pending on a clean checkpoint; do not infer a NAT traversal result from the code tests.

### PRNL-REG-WARM-V7-PROOF-RATE-001 — Peer-wide proof interval blocked immediate warm sessions

- **Symptoms:** after one authenticated session, a second independently consented v7 Fast Path session to the same peer failed immediately in both directions; an otherwise matched run after 1100 ms passed.
- **Reproduction conditions:** send valid signed proof for a fresh v7 session over an already authenticated connection inside the one-second peer-wide v3 proof interval.
- **Root cause:** the legacy v3 one-proof-per-peer-per-second limiter was also applied to v4/v7 proof responses, although those sessions already have separate bounded session admission and transcript/replay checks.
- **Affected components:** `internal/node/interactive_v4_node.go` proof response admission and warm Fast Path.
- **Fix:** use a separate bounded v4/v7 per-peer token bucket, with a burst capped at the existing per-peer session limit and the previous interval as refill; preserve the v3 limiter unchanged. Only valid requests consume tokens; cached identical retries remain rate-limited.
- **Invariant:** do not bypass transcript authorization, signature validation, replay protection, session limits, cancellation, or global peer bounds. A sent proof response does not establish remote receipt.
- **Regression tests:** `TestInteractiveV4ProofRateBucketAllowsBoundedBurstAndRefills`, `TestInteractiveV4ProofRateBucketSerializesConcurrentValidSessions`, `TestInteractiveV4UnpinnedConsentConnectAndProof`, `TestInteractiveV7ImmediateWarmFastPathConsecutiveSessions`.
- **Related revisions/reports:** NAT.8.2 rows `RUN-L0-PP-WARM-FASTPATH-A-820010` and `RUN-L0-PP-WARM-FASTPATH-B-820010`; matched delayed control `EXP-L0-PP-WARM-FASTPATH-COOLDOWN-A-820010-1100MS`.
- **Experimental status:** focused tests and targeted Race test PASS. The original immediate standard-binary lab rows must be repeated on the clean corrected checkpoint before claiming the behavioral fix in the lab.

## Confirmed validation/setup incidents (not product connectivity defects)

### PRNL-OPS-LAB-RESULT-001 — Final lab result projection referenced undefined disk warnings

- **Symptoms:** an isolated standard-Core run reached the result projection after the runner's cleanup, then terminated with `NameError: disk_warning is not defined`; no structured result was written.
- **Reproduction conditions:** invoke `lab.cli run` with an exact clean standard binary; the final JSON projection referenced `disk_warning` and `disk_warning_after`, neither initialized in the run path.
- **Root cause:** warning fields were added to the output projection without computing them from the selected resource policy and before/after resource snapshots.
- **Affected components:** `lab/cli.py` result serialization.
- **Fix:** compute warnings only when the selected policy has an integer warning threshold and measured free space is below it. The standard 5 GiB stop policy is unchanged.
- **Invariant:** a post-run harness reporting error does not turn an experiment into a network failure; preserve namespace/Core cleanup and do not infer an outcome when the structured record is absent.
- **Regression tests:** `test_disk_warning_is_bounded_by_optional_policy_threshold`; rerun the affected standard-binary scenario after the fix.
- **Related reports:** NAT.8.3 targeted runner correction; failed invocation had no result record and is excluded from connectivity counts.
- **Experimental status:** the failure occurred after teardown; the runner correction is targeted-test validated, and the matched connectivity row remains to be rerun.

### PRNL-OPS-STUN-001 — Startup generation invalidated an in-flight External STUN fallback

- **Symptoms:** a test reported zero External STUN requests or canceled candidate collection immediately after Core startup.
- **Reproduction conditions:** harness requested Invite before the Network Monitor established and stabilized its initial generation.
- **Root cause:** the initial reachability poll intentionally invalidated in-flight observations; the reproduced request was canceled before DNS/socket selection and before the probe counter increment. This was a readiness race, not evidence of provider timeout or blocked UDP.
- **Affected components:** experiment sequencing, Network Monitor readiness, External STUN cancellation.
- **Fix:** wait for the existing monitor and generation to stabilize before Invite/Accept collection; keep generation-change cancellation and bounded fallback.
- **Invariant:** External STUN remains on-demand, bounded, and cancelable; sufficient internal observations stop subsequent external probes; observations never prove reachability.
- **Regression tests:** `TestExternalSTUNStopsAfterFreshInternalCandidateAppears` and fake-provider fallback/cancellation tests in `internal/node/external_stun_test.go`.
- **Related reports:** [`data-throughput-validation-v0.5.16.md`](data-throughput-validation-v0.5.16.md), [`external-stun-providers-v0.5.13.4.2.md`](external-stun-providers-v0.5.13.4.2.md).
- **Experimental status:** bounded reproduction and local fake-provider tests PASS after readiness correction; public provider responses are time-specific observations.

### PRNL-OPS-IPC-001 — Long profile path prevented Unix IPC readiness

- **Symptoms:** a headless process could exist while CLI/IPC reported `daemon_unavailable` because the local socket could not be created or reached.
- **Reproduction conditions:** long XDG root, profile hierarchy, and `control.sock` path on Linux.
- **Root cause:** Unix local API rejects socket paths at or above 104 bytes. This is a process/IPC setup failure, not a network failure.
- **Affected components:** task-owned profile layout and Unix local IPC endpoint creation.
- **Fix / guard:** use short task-owned `XDG_CONFIG_HOME` and profile names; validate the final socket path before startup; verify task-owned PID and IPC readiness before/after important actions. Classify IPC setup failures separately from dial outcomes.
- **Invariant:** never redirect or alter a user profile to fit a test; retain bounded IPC deadlines and private endpoints.
- **Regression tests:** `internal/localapi/pipe_unix_test.go` and short-path fixtures such as `TestLocalAPIRequestResponseAndProfileIsolation`.
- **Related reports:** [`connectivity-core-final-validation-freeze.md`](connectivity-core-final-validation-freeze.md); permanent rules in root and `lab/AGENTS.md`.
- **Experimental status:** setup failure reproduced and avoided with short task-owned paths; the wait timeout response limitation is not classified as connectivity failure.

### PRNL-OPS-IPC-002 — Wait timeout response was lost at the IPC deadline

- **Symptoms:** `wait peer-connected` expired with `daemon_unavailable` and `read local API frame: EOF` instead of returning its structured `wait_timeout` result; the Core and subsequent IPC requests remained healthy.
- **Reproduction conditions:** a bounded local API handler waits until its request context expires, then returns a timeout response; client and server connection deadlines were set to the same instant as the handler deadline.
- **Root cause:** both IPC endpoints closed the connection at the request deadline, leaving no time to encode/read the handler's final bounded response.
- **Affected components:** `internal/localapi` request/response deadlines and Automation CLI wait diagnostics.
- **Fix:** retain the handler's original bounded context deadline but give the local IPC connection a one-second response-write grace, allowing the final structured timeout to cross the socket.
- **Invariant:** response grace does not extend handler execution, session deadlines, network attempt budgets, or local API maximum timeout; an IPC error is never a connectivity result.
- **Regression tests:** `TestLocalAPIRequestTimeoutReturnsStructuredResponse`.
- **Related revisions/reports:** this NAT.3 corrective report and its associated code checkpoint; the first WAN occurrence is recorded there as an IPC/command failure.
- **Experimental status:** observed in an authorized WAN run; targeted local API regression PASS after the fix. The WAN invite outcome is reported independently.

## NAT.3 corrective findings

### PRNL-REG-NAT3-V4-001 — v4 Direct Genesis did not reuse the proven v3 dial strategy

- **Symptoms:** NAT.3 v4 failed target proof in both Invite directions on the authorized Arch↔Ubuntu pair while matched v3 runs succeeded on the same pair.
- **Reproduction conditions:** fresh task-owned profiles, same standard-binary policy, non-Russian External STUN Auto, port mapping disabled, no independent coordinator/Relay point; old v4 binary had signed candidates but no authenticated target connection.
- **Root cause:** old v4 made one Direct attempt per side and selected simultaneous QUIC mode for every Direct attempt. Unlike the already-fixed v3 path, it did not alternate ordinary outbound and simultaneous modes or retry inside the existing bounded window. The WAN failure alone does not prove a NAT limitation; source and a local old-code regression test reproduce the strategy defect.
- **Affected components:** `internal/node/interactive_v4_node.go` Direct Genesis scheduling and attempt accounting.
- **Corrective change:** make Direct Genesis run before responder coordinator waits; alternate bounded ordinary/simultaneous dialing; retry only inside the existing session deadline and shared attempt budget, reserving proof and any usable Relay attempt.
- **Invariant:** no-coordinator Invite v4 retains ordinary Direct Genesis. Do not relax identity confirmation, authentication, signed proof, candidate validation, consent, deadlines, resource limits, or Relay fallback.
- **Regression tests:** `TestInteractiveV4RetriesDirectGenesisAfterTransientDialDenial`, `TestInteractiveV4ConnectivityAttemptsReserveProofAndRelay`, and v4 no-coordinator proof/cancellation tests.
- **Related revisions/reports:** original lifecycle `b36acc8009795cbb48b540d573813e450124599f`; [`nat-3-distributed-coordination-plan.md`](nat-3-distributed-coordination-plan.md), [`reports/nat-3-final-integration-wan-validation.md`](reports/nat-3-final-integration-wan-validation.md), current corrective diff.
- **Experimental status:** the source-level strategy regression was fixed before current checkpoint `7fe1cf599dde251e7a7750be43190b9bd0415a0e`. On that checkpoint, fresh v4 Direct Genesis passed both Invite directions on the authorized Arch↔Ubuntu pair with expected Peer ID, target proof, Direct QUIC IPv4, Control, bidirectional Ping, and acknowledged Chat. A previous single reverse-direction timeout on checkpoint `3387078` was not reproduced. This is a two-run observation, not a general NAT success rate. No independent WAN coordinator/Relay endpoint was available, so distributed failover over WAN remains `NOT RUN`.

### PRNL-REG-NAT3-V3-002 — Late authenticated connection rewound responder proof state

- **Symptoms:** after the responder had sent the signed session-proof response, a later authenticated transport connection could change its displayed v3 state back to “authenticated transport · awaiting initiator proof,” despite the proof response already being sent.
- **Reproduction conditions:** complete an accepted v3 session through responder proof response, then call `setV3TransportAuthenticated` for an additional late authenticated connection to the same peer/session.
- **Root cause:** the transport-authenticated state update unconditionally wrote a pre-proof state instead of preserving the already-advanced responder proof lifecycle state.
- **Affected components:** Interactive Invite v3 responder lifecycle state in `internal/node`.
- **Fix:** do not overwrite a responder state after the proof response has been sent; also preserve the initiator's terminal `session authenticated` state. Authentication, proof verification, and wire behavior are unchanged.
- **Invariant:** adding another authenticated transport cannot rewind session proof lifecycle; responder “response sent” must not be represented as peer receipt or initiator completion.
- **Regression tests:** extended `TestInteractiveV3ImportConsentConnectionAndOnlineProof` to apply the late authenticated-transport transition and assert that state does not rewind.
- **Related revisions/reports:** corrective code checkpoint `7fe1cf599dde251e7a7750be43190b9bd0415a0e`; [`reports/nat-3-final-integration-wan-validation.md`](reports/nat-3-final-integration-wan-validation.md).
- **Experimental status:** targeted test and targeted Race Detector PASS; full Go suite, full `go vet`, and Linux/Windows cross-build PASS on the checkpoint. Current v4 WAN checks also pass both Invite directions. Freeze R2 was not changed and retains its legacy state behavior; that historical behavior remains NAT.8.2 evidence.

## NAT.5 corrective findings

### PRNL-REG-NAT5-WSS-COORD-001 — Invite v4 coordinator entries excluded WSS underlays

- **Symptoms:** a WSS-only coordinator authenticated over the WebSocket transport, but Invite v4 contained no usable coordinator entry and the target session could not start through that coordinator.
- **Reproduction conditions:** isolated three-Core NAT↔NAT v4 run with an explicitly opted-in Relay coordinator listening only on WSS, while peer-to-peer UDP and TCP were selectively blocked and the coordinator path remained allowed. The first run returned `v4_coordinator_entry_missing`; no target attempt was implied by this setup result.
- **Root cause:** local v4 coordinator candidate collection and `connectV4Coordinator` accepted only QUIC and Relay candidates, while signed coordinator-entry verification reused v3 target-candidate validation, which intentionally does not allow WSS. The new transport listener itself and Circuit Relay v2 were functioning.
- **Affected components:** `internal/node/coordination.go`, `internal/invite/interactive_v4.go`.
- **Fix:** admit bounded public, current-generation, Peer-ID-bound WSS only for signed v4 coordinator underlays. Keep v3 and v4 target candidate validators unchanged; target connections through WSS continue to be classified as Relay v2.
- **Invariant:** a WSS coordinator underlay does not authenticate or prove the target session. Require strict TLS endpoint verification (Peer-ID-bound certificate or WebPKI), libp2p Peer ID authentication, consent, signed coordinator authorization, target authentication, and session proof. Never label a WSS Relay path as Direct or direct TCP.
- **Regression tests:** `TestInteractiveV4CoordinatorEntrySupportsWSSRelayUnderlayOnly`, `TestWSSHostRetainsTCPQUICAndAuthenticatesPeer`, `TestRelayCandidateSourceUsesAuthenticatedRoles`.
- **Related revisions/reports:** NAT.5 work is based on `3cec88b816ea2c46872331691fb4a6d5dada7128`; see [`reports/nat-5-https-wss-relay.md`](reports/nat-5-https-wss-relay.md). The corrective commit is the final local `feature/nat-5-https-wss-relay` checkpoint.
- **Experimental status:** targeted tests PASS. Isolated NAT↔NAT Invite v4 passed both directions after the correction with WSS packet evidence, target session proof and applications; no-WSS Relay fallback also passed. Public WAN WSS is NOT RUN.

### PRNL-REG-NAT5-WSS-LISTENER-001 — Shared TCP port did not expose the WSS listener

- **Symptoms:** a Core started with plaintext TCP and secure WebSocket on the same fixed TCP port, but its active listener-address set contained TCP only; peers could not discover or dial the expected WSS endpoint.
- **Reproduction conditions:** start the production `StartWithOptions` path with `/ip4/127.0.0.1/tcp/<port>` and `/ip4/127.0.0.1/tcp/<port>/wss`; inspect `Network().ListenAddresses()`. Before the fix, the WSS address was absent. The configured defaults use the same TCP port for TCP and WSS.
- **Root cause:** the custom transport registration replaced libp2p's defaults but did not enable its `ShareTCPListener` option. The pinned WebSocket and TCP transports therefore did not use the shared TCP protocol demultiplexer required to expose both protocols on one socket.
- **Affected components:** `internal/node/wss.go` transport setup and default TCP/WSS listener integration.
- **Fix:** enable the pinned libp2p `ShareTCPListener()` option when a WebSocket listener is configured; leave non-WebSocket listener behavior unchanged.
- **Invariant:** when TCP and WSS are configured on one port, both authenticated listener addresses must remain available; adding WSS cannot silently hide the existing TCP listener or fail closed without an explicit startup error.
- **Regression tests:** `TestAutomaticWSSSharesTCPListenerPort` checks the actual production Host listener-address set contains both transports on the requested same port. `TestWSSHostRetainsTCPQUICAndAuthenticatesPeer` checks TCP/QUIC remain usable with WSS configured.
- **Related revisions/reports:** pre-fix NAT.5.1 base `e1fee42713d4734ac133eb9a4a774ada748e205e`; corrective checkpoint and evidence are in [`reports/nat-5-https-wss-relay.md`](reports/nat-5-https-wss-relay.md).
- **Experimental status:** reproduced locally before the fix; targeted production-path regression passes with `ShareTCPListener`. Final full suite and isolated NAT↔NAT WSS validation pass after the correction. Public WAN validation of this current checkpoint is pending authorized publication for Git-native remote build.

## NAT.6.4.1 laboratory diagnostic findings

### PRNL-REG-V6-PREDICTIVE-001 — v6 responder skipped adaptive observation gathering

- **Symptoms:** in the standard-binary cold NAT↔NAT v6 flow, the signed Invite carried a selected N+1/EVM hint, but the signed Accept had no local ICE candidates. No authenticated Genesis path could be nominated from that one-sided candidate exchange.
- **Reproduction conditions:** packet-captured isolated NAT-NAT with an independent task-owned STUN observer and the standard, non-lab Core. Before the fix, the inviter automatically retained a predicted candidate; the responder went directly into the v5 Accept lifecycle. In the bounded fixture the Accept contained zero candidates, ICE did not nominate, and the session timed out. Matched v5 on the same A→B profile also timed out.
- **Root cause:** only `CreateInteractiveInviteV6` invoked bounded predictive evidence preparation. After validating the v6 envelope and explicit inviter Peer ID, `AcceptInteractiveInviteV6` immediately called the v5 Accept path, which snapshotted local candidate state before the v6 observer series could run.
- **Affected components:** `internal/node/interactive_v6_node.go` responder candidate preparation; ordinary v5 candidate collection reused by v6.
- **Fix:** after signature/session/identity/replay checks and before v5 Accept candidate collection, run the same bounded v6 evidence preparation. It remains optional: non-cancellation errors preserve the ordinary v5 fallback, while cancellation returns immediately. The candidate still comes only from actual permitted STUN responses and remains signed, low-priority, unverified, fresh, and generation/socket bound.
- **Invariant:** do not gather before explicit consent/identity confirmation; no synthetic allocator metadata, unbounded probes, extended Invite lifetime, or authentication/proof relaxation; both v6 orientations use the same bounded evidence preparation.
- **Regression tests:** `TestInteractiveV6AcceptCollectsBoundedLocalSTUNBeforeCandidateSnapshot` uses real local STUN responders and checks the signed Accept's candidate state; `TestInteractiveV6LifecycleKeepsAuthenticatedV5Fallback`; targeted `TestInteractiveV6|TestPredictivePortfolio|TestExternalSTUN` and Invite v6 protocol tests.
- **Related revisions/reports:** production portfolio base `198d50b08cfcee4083b3e4816531a71dc5c2f01b`; correction `b2beedfdc8bd2f73ee7a24bf705938a5f62ff2f7`; detailed comparison will be in the Integration Gate report.
- **Experimental status:** root cause reproduced in the standard-binary lab lifecycle; focused production regression and post-fix authenticated standard-binary N+1/EVM lab runs pass in both Invite orientations on the selected one-sided APDM/EIM topology. Matched v5 controls timed out without nomination. Evidence and limitations are in [`reports/research-to-production-integration.md`](reports/research-to-production-integration.md); sanitized JSONL is task-owned under `/var/tmp/prnl-intgate-b2d2369`.

## NAT.6.4.1 laboratory diagnostic finding

### PRNL-REG-LAB-PREDICT-001 — Lab candidate correlation dropped model names containing underscore

- **Symptoms:** sanitized experiment summaries attributed a signed predicted candidate to the observer model or omitted its prediction provenance, even though the signed Invite/Accept contained the model name.
- **Reproduction conditions:** run the isolated test-only Invite v6 predictor flow with the model label `predicted_n_plus_1`, then consume its candidate-correlation sidecar. The sidecar source-name regular expression accepted lowercase letters, digits, and hyphens, but not underscore.
- **Root cause:** `lab/cli.py` used a narrower source-name character class than the bounded model identifiers used by the predictive test fixture. The lab evidence parser silently discarded the sidecar record, causing reporting attribution to be wrong. This did not change candidate construction, packet transmission, Core dialing, or production behavior.
- **Affected components:** test-only sidecar parsing in `lab/cli.py` and sanitized experiment stage summaries in `scripts/research_harness.py`.
- **Fix:** admit `_` in the bounded model-name grammar and derive the summary's prediction model/provenance from the signed Invite/Accept envelope rather than optional CLI response fields stripped by `--output FILE`.
- **Invariant:** lab correlation metadata may describe but never alter the candidate set or dial decision; malformed/unknown source names remain rejected. Machine-readable output remains sanitized and contains no raw tokens, Peer IDs, addresses, or ports.
- **Regression tests:** `ExperimentModelTests.test_lab_v6_candidate_sidecar_keeps_predictions_distinct_and_prefers_them_for_correlation`; targeted prediction-summary tests in `scripts/research_harness.py`; full `python3 -B -m unittest lab.test_lab -v`.
- **Related revisions/reports:** NAT.6.4.1 local branch from base `a38875a1350ddcaab0378e150fadad96c5ac1717`; [`reports/nat-6-4-1-predictive-probabilistic.md`](reports/nat-6-4-1-predictive-probabilistic.md), NAT-PROB-017.
- **Experimental status:** reproduced in sanitized result attribution, corrected and regression-tested. Re-reading retained signed envelopes and packet captures confirmed both predictions were present in the two-APDM run; the corrected packet tuple analysis still showed TIMEOUT/no ICE nomination. This was a lab diagnostic defect, not a product connectivity regression.

### PRNL-REG-LAB-PSM-001 — Test-only PSM predictor omitted the base step

- **Symptoms:** historical PSM packet and Core experiment reports used offsets that could omit the next allocator step; the old synthetic packet result was 8/20 and the old Core row was reported as a timeout.
- **Reproduction conditions:** evaluate the PSM equation with a zero estimated hidden-allocation rate (`s=1`) in `lab.predictive_nat_models` and the `pornaul_lab && linux` Invite v6 predictor.
- **Root cause:** both test-only implementations summed Poisson interval counts and delay adjustment but omitted the printed Eq. 4 baseline `+s` term.
- **Affected components:** offline predictor simulation, packet-vector expectation, and lab-only Invite v6 PSM helper. Standard production code did not contain or use PSM.
- **Fix:** restore the base step, add bounded-input/result coverage in `TestLaboratoryPSMUsesPublishedBaseStepAndCandidateBound`, update the Python equation test and packet expected result, and regenerate the fixed-seed report.
- **Invariant:** no production strategy may be activated from a mis-transcribed or synthetic allocator model; setup failure is not a network timeout.
- **Regression tests:** `python3 -B -m unittest lab.test_predictive_nat_models -v`; `python3 -B -m lab.cli calibrate`; `GOMAXPROCS=1 GOMEMLIMIT=850MiB go test -p 1 -tags=pornaul_lab ./internal/node -run '^TestLaboratoryPSMUsesPublishedBaseStepAndCandidateBound$' -count=1`.
- **Related revisions/reports:** Integration Gate local changes after `b2d2369eb990de3b415e71cb5b5bb20b9195ab4e`; [`NAT Problem Knowledge Base`](NAT_PROBLEM_KNOWLEDGE_BASE.md#nat-prob-016--psm-packet-result-corrected-after-formula-audit); [`nat-6-4-1-predictive-probabilistic.md`](reports/nat-6-4-1-predictive-probabilistic.md).
- **Experimental status:** corrected packet run passed 17 calibration vectors; corrected PSM was 1/20 versus N+1 2/20/EVM 1/20 in this model. The corrected Core attempt exited before IPC readiness with empty logs and no packets, so Core is `NOT RUN`; the historical PSM Core timeout is withdrawn.

## NAT.6.5 laboratory build finding

### PRNL-REG-LAB-WEBRTC-001 — Standard node tests referenced a Linux/lab-only Pion helper

- **Symptoms:** `go test -p 1 ./... -count=1` failed compiling `internal/node` with `undefined: runLabWebRTCPeer`.
- **Reproduction conditions:** on NAT.6.5 commit `b547edcebf3a3c5292387b5144a8d563b500486`, run the standard Go suite without `pornaul_lab` on Linux. `lab_ice_peer_test.go` is a shared test worker but the newly added helper existed only in `webrtc_lab_test.go` with `pornaul_lab && linux`.
- **Root cause:** the test-only worker dispatch referenced a helper excluded by the standard test build; no production runtime code was affected.
- **Affected components:** `internal/node/lab_ice_peer_test.go` and test-only build-tag boundary.
- **Fix:** provide a non-lab/non-Linux test stub that fails the test if the Pion lab mode is incorrectly invoked without its required build tag. The real helper remains Linux/lab-only.
- **Invariant:** standard tests and builds must not require test-only Pion symbols, and a lab-only mode must fail closed if invoked under an unsupported build.
- **Regression tests:** `GOMAXPROCS=1 GOMEMLIMIT=950MiB go test -p 1 ./... -count=1` after the stub; tagged Race test for the WebRTC signal/candidate-policy path verifies the real helper compiles and runs.
- **Related revisions/reports:** introduced by `b547edcebf3a3c5292387b5144a8d563b500486`; fix and suite result recorded in the NAT.6.5 closure checkpoint and [`reports/nat-6-5-independent-webrtc.md`](reports/nat-6-5-independent-webrtc.md).
- **Experimental status:** reproduced by the full-suite compile failure and corrected with an explicit build-tag stub. The full Go suite passes on the corrected tree; vet and required platform cross-builds also pass. This is a lab/test build regression, not a production connectivity defect.

### PRNL-REG-V6-ACCEPT-EXPIRY-001 — Expired ICE substate erased the parent Invite binding

- **Symptoms:** a valid signed v6 Accept was rejected as replay with `v6 Accept references another exact Invite` before any dial, after the invitation's local ICE credentials had expired. The signed Accept still referenced the exact Invite the user had exchanged.
- **Reproduction conditions:** create a v6 Invite, allow the bounded ICE substate to expire before importing the returned Accept, and then confirm the exact responder. The authorized WAN run on checkpoint `cf99c867a7a9618389123fb93a91c6a8f3ac50bc` observed this pre-dial failure; the focused local regression test invokes the same expiry transition before applying the valid Accept.
- **Root cause:** `expireInteractiveV5ICE` cleared `inviteV6Digest` together with short-lived ICE credentials/candidates. That digest binds the enclosing signed v6 Invite/Accept transcript and is needed by the authenticated v5 fallback for the parent session lifetime; it is not ICE material.
- **Affected components:** `internal/node/interactive_v5_node.go` ICE expiry and `internal/node/interactive_v6_node.go` exact Invite/Accept verification.
- **Fix:** expire ICE credentials, candidate state, timer and engine as before, but retain the exact v6 Invite digest until the existing parent session cleanup. Continue clearing the cached Accept URI; do not extend the session or candidate deadline.
- **Invariant:** expiry of an optional transport-attempt substate cannot erase the exact signed parent transcript binding or block the existing authenticated v5 fallback. ICE freshness, candidate freshness, Peer ID confirmation, libp2p authentication and session proof remain unchanged.
- **Regression tests:** `TestInteractiveV6AcceptAfterICEExpiryKeepsTranscriptBinding`, `TestInteractiveV6LifecycleKeepsAuthenticatedV5Fallback`, and targeted Race coverage for `TestInteractiveV6`.
- **Related revisions/reports:** reproduced on WAN build checkpoint `cf99c867a7a9618389123fb93a91c6a8f3ac50bc`; fix is included in and published with corrective checkpoint `e3cbc1d5d723318a967b40157a30b9564da086a4` on `feature/research-to-production-integration`. See [`reports/research-to-production-integration.md`](reports/research-to-production-integration.md).
- **Experimental status:** WAN failure stage and cause were local signed-transcript lifecycle validation before dialing, not a network/NAT failure. The local RED→GREEN production regression and targeted Race checks pass. On exact standard-binary checkpoint `e3cbc1d5d723318a967b40157a30b9564da086a4`, both Invite orientations passed; a valid signed Accept imported 201.7 seconds after transfer, after ICE credentials expired but within parent session lifetime, and authenticated without the false replay/transcript rejection. This WAN check proves recovery from the false rejection, not acceptance/rejection behavior for malicious replay; replay defenses themselves were not changed by this fix. The session had already acquired a same-session outbound QUIC path before delayed Accept import; do not claim that import initiated a new dial. WAN evidence was NAT↔Public and did not validate predictive NAT↔NAT.



### PRNL-REG-V61-FRESHNESS-001 — Receiving a delayed v6.1 message renewed its short-lived connectivity evidence

- **Symptoms:** the signed v6.1 envelope had no explicit user-facing parent Invite expiry distinct from short profile freshness; imported nested ICE credentials and timestamp-free v4 candidates could become eligible for a full local TTL at receipt even when the signed message was old.
- **Reproduction conditions:** create a signed v6.1 Invite and accept it after controlled delays of 30 seconds, 2 minutes, 5 minutes, 15 minutes, and 29 minutes 59 seconds. Before correction, `attachInteractiveV5Remote` and remote v4 candidate anchoring started freshness at receipt instead of preserving the sender-side age. This could both discard a stale profile while retaining some nested claims and overstate the age of imported evidence.
- **Root cause:** v6.1 session retention inherited the wrapped v4 lifecycle instead of one signed 30-minute parent lifetime, while imported nested ICE and timestamp-free v4 candidates were re-anchored at receiver time by the v5/v4 import helpers.
- **Affected components:** `internal/invite/interactive_v6.go`, `internal/node/interactive_v6_node.go`, `internal/node/interactive_v5_node.go` freshness anchoring, `internal/node/interactive_time.go`, and the shared v4 check lifecycle.
- **Fix:** derive the v6.1 parent expiry from its signed profile issue time plus 30 minutes; bound each v6.1 active check window to 120 seconds; preserve the original sender issue anchor when importing v4 candidates and ICE, dropping stale evidence. A newly accepted Invite gets a newly signed responder profile and current bounded local evidence. Legacy v4/v6.0 timing and signed transcript/consent checks remain unchanged.
- **Invariant:** parent Invite validity never makes an old endpoint, STUN observation, prediction, ICE credential, or WebRTC candidate fresh. Import must not restart a candidate TTL. Only a newly signed observation/update may refresh evidence; authentication, consent, transcript binding, replay protection, network/socket generations, and resource budgets remain mandatory.
- **Regression tests:** `TestInteractiveV61ParentLifetimeDoesNotRenewShortLivedEvidence`; `TestInteractiveV61ParentLifetimeAndActiveConnectWindow`; `TestInteractiveV61AcceptAtRequestedDelaysUsesParentExpiryAndFreshness`; `TestInteractiveV61RemoteCandidateAndICEFreshnessIsNotRebased`; `TestInteractiveV6AcceptAfterICEExpiryKeepsTranscriptBinding`; `TestInteractiveInviteV6TUIUsesSimpleConsentReviewedConnectFlow`.
- **Related revisions/reports:** corrective working tree based on LAB.6 checkpoint `722e8abc083a25c4863a0fcfc00fe7c13e8efb6a`; [`reports/lab-6-adaptive-connectivity-optimization.md`](reports/lab-6-adaptive-connectivity-optimization.md#invite-lifecycle-timeout-correction). The corrective tree is local and not yet committed or published.
- **Experimental status:** local delayed-Accept/lifetime tests passed at all five requested delays; the exact 30-minute boundary is rejected; targeted Invite/Node/TUI checks and a targeted Node Race check passed. These are not delayed authenticated-connectivity or WAN results. The v4 candidate state and nested v5 ICE parameters have no independent issue timestamps, so the signed outer profile issue time is only an envelope-age anchor, not proof of exact observation/gathering time. The current two-message exchange cannot refresh the inviter's candidates after signing; exact signed revisions/readiness and complete refresh remain the existing NAT.7.2 work.

### PRNL-REG-INVITE-UX-001 — TUI help hid explicit Interactive Invite v3

- **Symptoms:** existing `invite interactive-v3` still executed, but the primary TUI help stopped listing it after bare `invite` changed to create v6 by default.
- **Reproduction conditions:** run `go test -p 1 ./... -count=1`; `TestInteractiveInviteV3TUIUsesCoreOperationsAndRedactsTokens` failed because the rendered help omitted the explicit v3 command.
- **Root cause:** the new help description documented only the default and broad v4/v5/legacy wording, omitting the still-supported explicit `invite interactive-v3` command.
- **Affected components:** `internal/tui/model.go` help text and Invite UX regression coverage.
- **Fix:** list explicit `invite interactive-v3` (and v4/v5/v6 forms) while retaining v6 as the default.
- **Invariant:** changing the current default must not hide or remove explicit legacy protocol commands; CLI and TUI retain their documented compatibility routes.
- **Regression tests:** `TestInteractiveInviteV3TUIUsesCoreOperationsAndRedactsTokens`; `TestInteractiveInviteV6TUIUsesSimpleConsentReviewedConnectFlow`.
- **Related revisions/reports:** current corrective delta on `feature/research-to-production-integration`; [`reports/research-to-production-integration.md`](reports/research-to-production-integration.md).
- **Experimental status:** full-suite failure reproduced the documentation/help regression; targeted TUI test passes after the correction. Full-suite rerun is pending.

### PRNL-REG-V61-MODEL-ALLOWLIST-001 — v6.1 predictor expansion must not broaden v6.0

- **Symptoms:** when the production registry added PSM, variable-increment, adaptive-statistical and combined models, the shared v6 validator allowlist also accepted those names in v6.0 envelopes. An older v6.0 peer only understands N+1/EVM and would reject a newly generated legacy envelope containing another model.
- **Reproduction conditions:** validate a signed v6.0 Invite carrying `psm` (or another v6.1-only model) against a peer that implements the original v6.0 allowlist. The source-level regression test now exercises the same version boundary by requiring v6.0 rejection and v6.1 acceptance for all six production registry model names.
- **Root cause:** model expansion was applied to the common v6.0/v6.1 candidate validator instead of being scoped to the separately versioned v6.1 signed portfolio.
- **Affected components:** `internal/invite/interactive_v6.go` validation of signed prediction envelopes.
- **Fix:** keep v6.0 restricted to N+1/EVM and allow the six registered models only in v6.1. Candidate structure, signature verification, public-endpoint policy, session transcript binding, generations, freshness, size, and budget checks are shared and unchanged.
- **Invariant:** a new protocol version may add model semantics, but an older version must not emit claims that its existing peers cannot parse. Do not silently downgrade or mutate legacy signed payloads.
- **Regression tests:** `TestInteractiveV6PredictionIsLowPriorityPublicFreshAndSocketBound`, `TestInteractiveV61AllowsProductionPortfolioModelsAndKeepsV60Allowlist`, and v6.1 signed Invite/Accept round-trip tests in `internal/invite/interactive_v6_test.go`.
- **Related revisions/reports:** NAT.7 local corrective checkpoint; [`reports/nat-7-unified-connectivity-cascade.md`](reports/nat-7-unified-connectivity-cascade.md).
- **Experimental status:** focused Invite protocol tests PASS after the version-specific allowlists; WAN compatibility is NOT RUN and is not inferred from these local tests.

### PRNL-REG-V61-WEBRTC-ACCEPT-OWNER-001 — v6.1 Accept WebRTC candidates were checked against the Invite signer

- **Symptoms:** a valid v6.1 Accept containing a responder-owned WebRTC Direct listener was rejected during outer-envelope validation, so the planner could not use the responder's signed WebRTC candidate.
- **Reproduction conditions:** create a signed v6.1 Invite and Accept where both participants advertise a bounded WebRTC candidate; parse the Accept through `ParseInteractiveAcceptV6URI`. Before the fix, Invite parsing used the initiator owner correctly, while Accept parsing supplied the initiator Peer ID even though the Accept is signed by the responder.
- **Root cause:** the Accept parser called `validateV6EnvelopeExtension` with `v.Initiator` instead of `v.Responder` as the expected owner for responder-signed candidate extensions.
- **Affected components:** `internal/invite/interactive_v6.go` v6.1 Accept extension validation; standard WebRTC Genesis candidate availability.
- **Fix:** bind Accept WebRTC candidates to the exact responder signer. Candidate signature, Peer ID, endpoint policy, freshness, session/transcript, generation and size checks remain unchanged.
- **Invariant:** each signed v6.1 profile's WebRTC candidates must be owned by the participant who signed that exact Invite or Accept; no candidate may be reassigned to the other participant.
- **Regression tests:** `TestInteractiveV61SignsVersionedWebRTCCandidatesAndBindsPeer`; `TestInteractiveV61WebRTCDirectGenesisUsesHostAndProofLifecycle`; `TestInteractiveV61WebRTCDirectSurvivesTemporaryCoordinatorLoss`.
- **Related revisions/reports:** NAT.7 corrective delta on `feature/nat-7-unified-connectivity-cascade`; [`reports/nat-7-unified-connectivity-cascade.md`](reports/nat-7-unified-connectivity-cascade.md).
- **Experimental status:** reproduced as a protocol parser rejection before the WebRTC dial; corrected and verified by signed Invite/Accept round-trip plus standard-build authenticated WebRTC Direct, Invite proof, Control, bidirectional Ping/Chat, and temporary-coordinator-loss tests. The latter use explicit loopback diagnostics and do not validate physical NAT traversal.

### PRNL-REG-V7-FRESHNESS-001 — Out-of-band signed snapshot TTL restarted at receipt

- **Symptoms:** a signed v7 candidate/profile/ICE/WebRTC/predictor snapshot delivered after some of its short TTL had elapsed could be installed with a new full local TTL starting at receipt. A delayed update could therefore revive evidence that was no longer fresh at its signing time.
- **Reproduction conditions:** construct a valid signed v7 snapshot with a 15-second profile/item TTL; compare its signed issue time with a receiver clock 5 seconds later, then with a receiver clock 16 seconds later. Before the correction, the node installation path set monotonic expiry to `receipt + signed TTL` in both cases.
- **Root cause:** candidate, profile, WebRTC and predictor install paths treated a signed TTL as a duration beginning at message receipt instead of computing the remaining lifetime from the signed issue time first. This is especially unsafe for user-mediated exchanges because transport delay is not bounded by the protocol.
- **Affected components:** `internal/invite/interactive_v7_updates.go` snapshot lifetime validation; `internal/node/interactive_v7_node.go` remote candidate/profile/predictor and ICE deadline installation.
- **Fix:** conservatively compute remaining lifetime using the absolute difference between signed issue time and local receipt wall time; omit expired items; install only positive remaining durations as local monotonic deadlines. Local collected candidate refresh continues to use the local collector's explicit monotonic deadline. No remote age is represented as trusted UTC and no legacy signed transcript changed.
- **Invariant:** receiving, re-signing, copying, or acknowledging a snapshot must never renew source freshness. A stale or clock-uncertain endpoint hint is skipped; it must not be relabeled as fresh. The 90-minute v7 parent session does not extend the separately capped snapshot or individual candidate, ICE, WebRTC or prediction lifetime.
- **Regression tests:** `TestInteractiveV7SnapshotFreshnessDoesNotRestartAtReceipt`, `TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness`, `TestInteractiveV7CandidateAndProfileFreshnessUseLocalMonotonicTime`, and `TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline`.
- **Related revisions/reports:** local NAT.7.2 corrective source on `feature/nat-7-2-unified-compact-invite`; [`reports/nat-7-2-unified-compact-invite.md`](reports/nat-7-2-unified-compact-invite.md). No commit checkpoint exists yet at the time of this entry.
- **Experimental status:** targeted Invite/Node/TUI/Automation CLI tests pass. No WAN or physical Windows experiment was run; participant wall time is not a trusted time authority. A conservative mismatch can expire a short hint early, but does not renew it.

### PRNL-REG-V7-SNAPSHOT-ISSUETIME-001 — v7 Accept used a pre-collection snapshot issue time

- **Symptoms:** after delayed Invite acceptance, Accept signing failed with `v6.1 WebRTC candidate freshness or generation is invalid`, even though the responder had just collected a current connectivity profile.
- **Reproduction conditions:** create a v7 Invite, wait beyond the initial candidate TTL but within the signed parent lifetime, then explicitly confirm the responder and create its signed Accept. The lifecycle start timestamp predates candidate/profile collection; WebRTC-capable snapshots expose the mismatch during envelope validation.
- **Root cause:** v7 Invite/Accept/update/readiness issue time was captured at lifecycle entry and could precede the embedded connectivity profile's signed `IssuedAtUnixMillis`.
- **Affected components:** `internal/node/interactive_v7_node.go` message construction and `internal/invite/interactive_v7.go` snapshot validation.
- **Fix:** derive the v7 snapshot issue point from the exact collected profile timestamp for Invite, Accept, candidate revision, and readiness. No TTL is increased, and no snapshot lifetime is restarted.
- **Invariant:** an envelope's issue time must not predate the signed snapshot it carries; signing and receipt must never extend source-observation freshness.
- **Regression tests:** `TestInteractiveV7AcceptSigningUsesWebRTCSnapshotIssueTime`; `TestInteractiveV7SnapshotIssueTimeUsesCollectedProfileTimestamp`.
- **Related revisions/reports:** corrective feature checkpoint `8f512e9af84d3869c71ba39c450e94766f8ec8ce`; [`reports/nat-7-2-unified-compact-invite.md`](reports/nat-7-2-unified-compact-invite.md).
- **Experimental status:** targeted Invite/Node tests, Race, full Go suite, vet, and Linux/Windows builds PASS on the corrective source. Delayed WAN Accept/revision/readiness messages then succeeded, but both authorized WAN orientations timed out before a target connection; this fix is not evidence of WAN connectivity.

### PRNL-REG-V7-HELP-001 — Generic `connect <URL>` help hid the legacy URI spelling

- **Symptoms:** the existing v3 TUI help regression test failed because the general keyboard help showed only `connect <URL>` and no longer contained the documented `connect <URI>` spelling. The parser still accepted legacy messages; this was a compatibility-discoverability regression, not a connectivity failure.
- **Reproduction conditions:** run `TestInteractiveInviteV3TUIUsesCoreOperationsAndRedactsTokens` after changing the ordinary Invite default and help to v7. The first full-suite run reproduced the missing wording.
- **Root cause:** help described the new v7 URL lifecycle but omitted the existing URI wording used by legacy signed messages and asserted by the compatibility test.
- **Affected components:** `internal/tui/model.go` help text only; no Core parser or network behavior.
- **Fix:** state that v3 `connect <URI>` is the same input lifecycle as `connect <URL>`, while preserving one command and the new default.
- **Invariant:** a new Invite default must retain visible guidance for supported legacy formats without adding a separate command or changing their lifecycle.
- **Regression tests:** `TestInteractiveInviteV3TUIUsesCoreOperationsAndRedactsTokens`; targeted v3/v6/v7 TUI and Automation CLI/IPC regressions.
- **Related revisions/reports:** local NAT.7.2 feature branch; [`reports/nat-7-2-unified-compact-invite.md`](reports/nat-7-2-unified-compact-invite.md).
- **Experimental status:** reproduced in the first full-suite run, corrected, then passed the focused TUI test and subsequent full Go suite. This help issue has no WAN or connectivity evidence.

### PRNL-REG-V7-DIRECT-STARVATION-001 — v7 ICE-first ordering could starve ordinary Direct

- **Symptoms:** v7 with both ICE and ordinary signed Direct candidates could spend the first connectivity-check window on ICE before trying the ordinary Direct path. With short-lived mapping evidence, Direct eligibility could expire before its first libp2p dial.
- **Reproduction conditions:** v7 session has fresh ordinary Direct candidates and eligible ICE, with no previously authenticated Direct path. The published v7 planner selected ICE first; the shared worker runs ICE connectivity checks for up to 20 seconds before advancing to Direct, while some mapping evidence has a 15-second lease. v6.1 uses the older profile semantics and is retained as the matched control.
- **Root cause:** v7 reused the generic ICE-first planner despite adding signed per-item candidate freshness; no v7-specific ordering protected a still-fresh ordinary Direct candidate from the ICE check window. Historical WAN evidence also had later candidate snapshots already expired before the checks, so it does not prove a failed packet-level Direct attempt or an external network cause.
- **Affected components:** `internal/node/connectivity_planner.go`, the shared `internal/node/interactive_v4_node.go` strategy loop, and v7 candidate lifecycle.
- **Fix:** run an eligible v7 Direct candidate before ICE while keeping both strategies in the existing shared planner, attempt counter, deadline, cancellation and fallback lifecycle. ICE, WebRTC, coordination, Direct retry and Relay remain eligible after Direct failure where their signed/current evidence permits them.
- **Invariant:** short-lived Direct evidence receives an early bounded attempt; adding a higher-level strategy must not starve an existing working path or create a second budget. A timeout without dial or packet evidence is not attributed to NAT or transport failure.
- **Regression tests:** `TestInteractivePlannerPreservesShortLivedV7DirectCandidatesBeforeICE`; `TestInteractiveV7FastPathFailureFallsBackToFreshRevisionWithinSameBudget`.
- **Related revisions/reports:** corrective NAT.7.2 source in progress on `feature/nat-7-2-unified-compact-invite`; [`reports/nat-7-2-unified-compact-invite.md`](reports/nat-7-2-unified-compact-invite.md#corrective-integration).
- **Experimental status:** matched source comparison confirms the old planner ordering; targeted planner and real-Core fallback tests PASS. WAN validation against current v6.1/v7 is pending; no public-network success is claimed.

### PRNL-REG-V7-STABLE-LISTENER-001 — v7 capped an actively rechecked public listener to the short v6.1 lease

- **Symptoms:** a still-running public listener could be dropped from a delayed v7 Invite/Accept/revision because its embedded v4 candidate was capped to the 15-second v6.1 freshness limit, even though that exact address remained actively listened on the same network generation.
- **Reproduction conditions:** create a signed v7 snapshot with a public listener candidate, delay the OOB exchange beyond 15 seconds but within the parent Invite lifetime, and verify that the candidate's exact listener and network generation are still active at snapshot collection. A destination-mapped STUN observation under the same delay must remain expired.
- **Root cause:** the v7 message layer inherited the v6.1 15-second maximum for its profile and candidate-state lease and did not distinguish a currently rechecked listener from a leased external mapping.
- **Affected components:** `internal/invite/interactive_v7.go`, `internal/invite/interactive_v7_updates.go`, and `internal/node/interactive_v7_node.go` snapshot construction/installation.
- **Fix:** allow v7 snapshots up to their independent 30-minute snapshot bound, preserve each candidate's own remaining monotonic lifetime, and refresh only a public listener whose exact address remains in the Host listener set on the same network generation. The parent Invite may last 90 minutes, but STUN/mapped, ICE, WebRTC and predictor freshness retain their own signed bounded lifetimes; receipt and re-signing do not restart them.
- **Invariant:** parent session retention is separate from network evidence. Only an exact currently active listener may receive a newly collected listener lease; external mappings or stale observations are never extended by the parent TTL.
- **Regression tests:** `TestInteractiveV7RefreshesOnlyStillListeningStableCandidates`; `TestInteractiveV7SnapshotFreshnessDoesNotRestartAtReceipt`; `TestInteractiveV7RemoteSnapshotInstallsOnlyRemainingMonotonicFreshness`; controlled-clock delayed Accept tests.
- **Related revisions/reports:** production source `1424b4d2d4eeaa1a4f3011e65b775335ffce2840` on `feature/nat-7-2-unified-compact-invite`; [`reports/nat-7-2-unified-compact-invite.md`](reports/nat-7-2-unified-compact-invite.md#freshness-and-clock-handling) and its current-source WAN section.
- **Experimental status:** focused Invite/Node regressions PASS. The `1424b4d` delayed WAN run accepted a fresh signed revision after the original candidate snapshot expired and established Direct QUIC/application traffic; this Arch↔Ubuntu NAT-to-public run is not private-to-private evidence. The separate responder proof-state defect from that run is confirmed under `PRNL-REG-V7-PROOF-REVISION-001` and fixed at `884e24b`; it does not invalidate the candidate-freshness result. No expired observation was renewed.

### PRNL-REG-V7-PARENT-LIFETIME-001 — v7 parent Invite expired before the requested user session lifetime

- **Symptoms:** the signed default Invite v7 parent session was limited to 30 minutes, so an otherwise valid Invite could not be accepted during the requested 90-minute user-facing lifetime.
- **Reproduction conditions:** create a standard `invite` v7 message and attempt controlled-clock acceptance at 30 minutes, 60 minutes, 89:59, exactly 90 minutes, and just after 90 minutes. Original candidate/profile/ICE/WebRTC/predictor evidence has its own shorter signed TTL and may already be expired.
- **Root cause:** v7 parent lifetime and maximum signed snapshot TTL were coupled to one 30-minute constant. That made parent expiration policy inseparable from snapshot validation limits.
- **Affected components:** `internal/invite/interactive_v7.go`; Node session deadlines and delayed acceptance; TUI review expiry; CLI/IPC session expiry reporting.
- **Fix:** make the v7 signed parent lifetime 90 minutes and keep the maximum individual snapshot TTL at 30 minutes. Keep the active connection window at 120 seconds. Expired snapshots are omitted; after explicit identity/consent review, a fresh signed Accept/revision can update data through the existing lifecycle. If no fresh authenticated contact route exists, the existing Interactive fallback applies. Legacy protocol constants and lifetimes are unchanged.
- **Invariant:** parent-session validity, active connectivity deadline, and each network observation's freshness are independent. Never extend a stale observation to fill the longer parent lifetime. Reject at and after the exact signed 90-minute expiry; convert accepted elapsed time to local monotonic deadlines.
- **Regression tests:** `TestInteractiveV7ParentRemainingHonorsSignedExpiryAndClockResilience`; `TestInteractiveV7AcceptAtRequestedDelaysKeepsSignedParentDeadline`; `TestInteractiveV7AcceptRejectsInviteAfterParentLifetime`; `TestInteractiveInviteV7IsDefaultAndUsesOneConnectLifecycle`; `TestInteractiveInviteV7AutomationCLIAndIPCUsesDefaultInviteAndSingleConnectLifecycle`; existing v6.1 lifetime tests.
- **Related revisions/reports:** production source `1424b4d2d4eeaa1a4f3011e65b775335ffce2840` on `feature/nat-7-2-unified-compact-invite`; [`reports/nat-7-2-unified-compact-invite.md`](reports/nat-7-2-unified-compact-invite.md), [`reports/connectivity-evidence.json`](reports/connectivity-evidence.json).
- **Experimental status:** targeted Invite, Node, TUI, and CLI/IPC checks PASS. Controlled-clock 30m/60m/89:59 accepts and exact 90m/90m+1s rejects are confirmed; legacy v6.1 30-minute lifetime is unchanged. Full Go suite, vet, targeted Race, Linux production build and Windows amd64 cross-build PASS on source `1424b4d`. Current-source WAN Fast Path and delayed-refresh evidence is recorded separately from historical `8f512e9` timeouts. WAN is NAT-to-public. The delayed responder convergence defect was confirmed and fixed separately by `PRNL-REG-V7-PROOF-REVISION-001`; corrective-source WAN and physical Windows runtime remain NOT RUN.

### PRNL-REG-V7-PROOF-REVISION-001 — Late signed revision restarted Genesis after v7 proof completion

- **Symptoms:** in delayed WAN run `n72c93`, both sides had authenticated Direct QUIC and Control/Ping/Chat worked. Ubuntu's initiator reported `interactive-v4-session-authenticated`, while Arch's responder later returned to a waiting state and its worker timed out.
- **Reproduction conditions:** responder accepts a signed v7 Invite and starts its bounded worker; the other side connects in the opposite direction; responder validates and writes the signed session-proof response; after proof completion a valid delayed signed candidate revision reaches the responder. The old source accepted the revision and started another worker, replacing the completed session view and creating a new deadline.
- **Root cause:** the responder marked its proof response “sent” before the bounded stream write and did not preserve the write result as a terminal v7 planner phase. Consequently `proofResponseSent` remained false, so revision/readiness handling could overwrite state and restart Genesis after the initiator had already verified proof. The initiator likewise set the session state to authenticated without transitioning its v7 phase. This was a production lifecycle defect, not UI-only and not a network/NAT failure.
- **Affected components:** `internal/node/interactive_v4_node.go` proof request/response lifecycle; `internal/node/interactive_v7_node.go` signed revision/readiness and shared-worker lifecycle; local CLI/IPC/TUI session summaries.
- **Fix:** record a responder response as sent only after `writeV3Frame` succeeds, expose `response sent · peer receipt unknown` as the local fact, and mark the initiator authenticated only after verifying the signed response. A late valid revision is validated/consumed but cannot replace state or restart the planner once proof is locally complete. Pending writes are not reported as sent, and an in-flight successful write cannot resurrect a terminal cancellation state. No extra acknowledgement exchange, timeout, or attempt budget was added.
- **Invariant:** transport authentication, local Invite authorization, proof request validation, successful local response write, and remote proof verification are separate facts. Never claim remote receipt from a local write; never let a post-proof revision restart a completed planner or reset the shared active deadline. Cancellation/terminal state is monotonic.
- **Regression tests:** `TestInteractiveV7LateRevisionAfterProofDoesNotRestartGenesis` (two real Core hosts, asymmetric dial ordering, delayed signed revision, shared attempts/worker, Control, bidirectional Ping/Chat, response-write failure and cancellation); `TestInteractiveV7FastPathUsesAuthenticatedBootstrapAndExplicitPeerReview`; `TestSessionStatusShowsLocalAuthorizationAndProofBoundaries`; `TestInteractiveInviteV3AutomationCommandContract`; targeted v3/v4 proof-path tests; `TestInteractiveV7CandidateRevisionAndReadinessAreTranscriptBound`.
- **Related revisions/reports:** corrective production source `884e24b` on `feature/nat-7-2-unified-compact-invite`; [`reports/nat-7-2-unified-compact-invite.md#delayed-run-proof-and-worker-root-cause--corrective-source-884e24b`](reports/nat-7-2-unified-compact-invite.md#delayed-run-proof-and-worker-root-cause--corrective-source-884e24b); evidence record `nat72-n72c93-session-state-regression`.
- **Experimental status:** targeted Node/CLI/TUI and signed Invite update tests PASS; targeted Race PASS. The original WAN event confirms that the remote initiator received and verified the response. WAN was not repeated after the correction, so corrective-source WAN confirmation is NOT RUN; this entry makes no new WAN PASS claim. The historical result is a NAT-to-public control, not private-to-private evidence.

### PRNL-REG-NAT-INSPECTOR-SKIP-REASON-001 — planner diagnostics inferred missing candidates without evidence

- **Symptoms:** the opt-in NAT Inspector reported `missing-candidate` when coordination was omitted from the plan and when Direct Retry was omitted despite Direct candidates being present.
- **Reproduction conditions:** record a plan containing Direct and Relay with a positive Direct-candidate count and zero WebRTC candidates; inspect the stable skipped-stage events for ICE, WebRTC, Coordination, Direct Retry, and Relay.
- **Root cause:** the diagnostic recorder initialized every skipped strategy to `missing-candidate`, then overwrote the reason only for strategies with directly observed inputs. Coordination and the Direct Retry positive-candidate case therefore retained an unsupported default.
- **Affected components:** `internal/node/nat_inspector.go` planner-stage event recorder. Production planner decisions, budgets, and connectivity behavior were unchanged.
- **Fix:** default omitted-stage reasons to `unknown`; emit `missing-candidate` only when the corresponding observed candidate count is zero, and preserve the observed Relay/ICE reasons.
- **Invariant:** a skipped mechanism's reason must be derived from an explicit planner input or remain `unknown`; absence of a diagnostic event or candidate list is not proof that candidates were missing.
- **Regression tests:** `TestNATInspectorRecordsPlannerOrderAndConservativeSkipReasons` and focused NAT Inspector package tests.
- **Related revisions/reports:** NAT.8.1 implementation checkpoint `97fe91ae564b5b3e171380ade08d8f281f32bf82`; [`reports/nat-8-1-nat-inspector.md`](reports/nat-8-1-nat-inspector.md).
- **Experimental status:** reproduced by `TestNATInspectorRecordsPlannerOrderAndConservativeSkipReasons` and corrected; the targeted Go group and the full Go suite PASS. Stage validation also passed targeted Race, vet, Linux/Windows amd64 builds, representative standard-binary isolated Core controls, and bounded authorized Arch↔Ubuntu NAT-to-public diagnostics. This is a diagnostics attribution bug, not a connectivity-behavior regression. Physical Windows runtime and private-to-private WAN remain NOT RUN; see the [NAT.8.1 report](reports/nat-8-1-nat-inspector.md).

### PRNL-REG-NAT83-V7-SIGNED-COORD-001 — Expired coordinator freshness removed an entry from signed v7 core

- **Symptoms:** standard-binary v7 Invite creation with an authenticated WSS coordinator failed with `interactive v4 signature is invalid` before Accept or target dialing. The captured sanitized failure had a 35-byte message whose fingerprint matched this exact verifier error.
- **Reproduction conditions:** create and sign the v4 core with a current coordinator entry, then let that entry's candidate monotonic freshness expire before the enclosing v7 snapshot is built. The regression test uses a fresh signed WSS coordinator entry and forces only its local candidate deadline past expiry. Before the fix, `interactiveV7CoordinatorSnapshotAt` reused the filtered v4 coordinator view, removed the expired entry, and caused the nested signed v4 core to fail verification.
- **Root cause:** freshness/eligibility filtering changed membership of the already signed v4 transcript while constructing the v7 envelope. Freshness is an additive v7 overlay and cannot rewrite the signed legacy core.
- **Affected components:** `internal/node/interactive_v7_node.go` coordinator snapshot construction; Invite v7 coordinator availability and signed-core verification.
- **Fix:** clone the original signed coordinator entries without filtering them. Set candidate freshness to zero when the coordinator attestation, candidate monotonic deadline, or coordinator deadline is stale. V7 availability remains omitted when no candidate is currently fresh; the v4 signature and signed entry membership remain intact.
- **Invariant:** stale coordinator data is preserved only as signed historical transcript material and is ineligible for dialing. Never renew a TTL, claim optional coordination availability without a fresh signed candidate, or mutate an already signed v4 core.
- **Regression tests:** `TestInteractiveV7CoordinatorSnapshotKeepsExpiredSignedEntries` failed before the fix (`got 1 want 2`) and passes after; `TestInteractiveV7WSSCoordinatorFreshnessPreservesInviteSignature` covers a current WSS coordinator candidate through standard v7 Invite creation.
- **Related revisions/reports:** NAT.8.3 feature branch, corrective checkpoint pending. Initial sanitized lab artifact: `/var/tmp/nat83-wss-coordinator-v7.jsonl`.
- **Experimental status:** source-level RED→GREEN regression is confirmed. A post-fix standard-binary run with the same seed passed authenticated WSS coordinator underlay, target authenticated Relayed WSS, proof, Control/Ping/Chat and cleanup. No coordinator grant was observed; this does not prove WSS Direct or DCUtR.

### PRNL-REG-NAT83-IPC-STATUS-SIZE-001 — Full profile status exceeded the bounded local IPC response

- **Symptoms:** a current Ubuntu WAN profile's full `status` response returned `response_too_large` after its diagnostic snapshot grew; the Core and authenticated target connection remained alive. This is an observability/setup limitation, not a connectivity failure.
- **Reproduction conditions:** request the full `Core.Snapshot()` through the profile-local API after enough peers, candidates, and lifecycle records accumulate to exceed the existing response-size cap.
- **Root cause:** the status command serialized every snapshot collection through one bounded IPC response, with no compact projection available to the operator.
- **Fix:** add a small `status summary` projection without Peer IDs, endpoint lists, or session payloads; if full status alone reaches `response_too_large`, the CLI requests this bounded projection. `connections` reports whether each live peer has a validated remote Control state in the local cache. Request/response limits remain unchanged.
- **Invariant:** never remove response bounds or silently truncate data. The summary is explicitly partial; detailed peer/session views remain separate commands. `authenticated_control_state_cached` reflects a validated local Control-state cache entry, not transport authentication or application readiness by itself.
- **Regression tests:** `TestAutomationCommandParsingAndTimeoutBounds` and `TestConnectionsAutomationCommandShowsNegotiatedSecurityProtocol` exercise bounded summary output, identity/endpoint omission, cache presence, and the narrow automatic fallback predicate.
- **Related revisions/reports:** exact-source v7 Control-state WAN run at `927c68c71259dfa4da8f7baa0deb4e1c2e4a861b`; see the [Control-state reproduction](reports/nat-8-5-3-assisted-wan-cold-join.md#exact-source-arch--ubuntu-v7-control-state-reproduction).
- **Experimental status:** the standard Ubuntu binary's full `status` response exceeded the bounded IPC response and the CLI returned the compact summary; `connections` exposed the validated cache flag. The same WAN run recorded successful Fetch, Registry reflection and Sync on both peers; Revision 0 was not reproduced. This confirms the fallback and connection cache indicator without claiming the historical physical symptom is resolved. No production behavior defect was found.

### PRNL-REG-NAT83-V7-RESPONDER-PREDICTIVE-OBSERVATION-001 — default v7 Accept skipped bounded responder mapping discovery

- **Symptoms:** in the current H08 APDM/APDF cohort the Invite creator gathered eight fresh same-socket external-STUN observations, while the explicitly confirmed responder produced zero external-STUN requests and no local predictor observations before its signed Accept. The signed session therefore did not receive symmetric locally available mapping evidence.
- **Reproduction conditions:** create a default signed v7 Invite with no already authenticated target peer; accept it through the normal `connect <URL>` lifecycle on a responder with External STUN Auto and no eligible internal Invite candidate; compare responder observation/request counters before its signed Accept.
- **Root cause:** default v7 Invite creation called the existing `prepareInteractiveV6PredictiveEvidence` helper, but `acceptInteractiveInviteV7` proceeded directly to v4 candidate collection. The v6 responder path already performs this bounded preparation after explicit peer confirmation.
- **Affected components:** `internal/node/interactive_v7_node.go` v7 Accept construction, signed candidate/predictor profile, and subsequent Genesis eligibility.
- **Fix:** the current NAT.8.3 working tree invokes the same existing helper after validating the v7 parent lifetime and explicitly confirmed signer, before creating the signed Accept. It does not bypass External STUN Auto policy, candidate-sufficiency checks, provider privacy/cooldowns, freshness, socket/network-generation validation, cancellation, or shared budgets. A failed optional probe preserves normal candidate processing.
- **Invariant:** both Invite creator and responder may contribute their own currently eligible, signed connectivity evidence. Possession of an Invite does not itself authorize the probe; explicit identity confirmation remains required. A collected mapping is only an unverified observation and does not prove peer-specific reachability.
- **Regression test:** `TestInteractiveV7AcceptCollectsBoundedLocalSTUNBeforeCandidateSnapshot` in `internal/node/interactive_v7_node_test.go` — PASS on the current working source using `env GOMAXPROCS=1 GOMEMLIMIT=700MiB go test -p 1 ./internal/node -run '^TestInteractiveV7AcceptCollectsBoundedLocalSTUNBeforeCandidateSnapshot$' -count=1`. A wrong signer caused zero observer requests; exact signer confirmation allowed one bounded local observation to enter the signed Accept.
- **Related evidence:** [`nat-8-3-final-connectivity-improvements.md`](reports/nat-8-3-final-connectivity-improvements.md#v7-responder-observation-asymmetry--correction-pending-validation), pre-fix H08 artifacts SHA-256 `841f3effeb6ac36dac62d9b3ee1c1e3fc7d3f68fd304b94d9a5a16211a5ec25f` and `46f90a64133f3052224afc1a1f53ca9cd14cec384f2706490ada474885bdcbe6`.
- **Validation status:** source-level omission, pre-fix H07 asymmetry in both Invite orientations, and the focused regression are confirmed. Pre-fix v7 H07 timed out in both directions: the initiator collected observations, the responder collected none, one directional N+1 was evaluated, and target authentication was not reached. Peer-mapping cross-check remained INCONCLUSIVE, so no network cause is inferred. Standard binary source `3d60c9e` then passed post-fix H07 in both orientations: both participants collected eight current observations before signed Invite/Accept, and both established authenticated Direct QUIC with local proof, Control, bidirectional Ping/Chat and cleanup. The exact peer-mapping cross-check and causal model-to-success attribution remain UNKNOWN/INCONCLUSIVE. Post-fix H08 completed both directions with 8 observations per peer, N+1 candidates, 2 candidates/5 attempts per run, and full-window TIMEOUT without nomination/authentication; cleanup and packet capture passed. Candidate-to-peer tuple correlation remains INCONCLUSIVE, so no NAT/prod root cause is inferred from the timeout. An earlier H08 A→B resource-interrupted attempt and preflight rejection remain separately classified as RESOURCE_ABORT/SETUP BLOCK, not network results. Final gates are pending.

### PRNL-REG-NAT83-V7-PREDICTION-CLEARED-WITH-ICE-001 — ICE credential expiry erased still-fresh signed v7 Direct predictions

- **Symptoms:** in the retained H08 A→B run, the responder's planner scheduled `predicted-direct` with one candidate after its 20-second ICE stage, but the stage finished at `25.107 s` with no candidate submission or additional dial attempt. The peer candidate was not stale: the signed profile/prediction had about 119 seconds of freshness at transfer.
- **Reproduction conditions:** default v7 session with fresh signed peer prediction and profile whose monotonic deadlines outlive the local ICE credential TTL; execute ordinary Direct, then bounded ICE until the local ICE expiry callback runs before the planned predicted-Direct fallback. The retained H08 trace supplies the staged lifecycle sequence; the regression test exercises expiry without any networking.
- **Root cause:** `attachInteractiveV5Local` scheduled the ICE TTL callback to call `expireInteractiveV5ICE`. That helper cleared ICE engine/credentials and the independent v7 `remotePredictionOrder`, deadlines, and provenance together. On the responder, ICE ran before predicted Direct, so the timer removed a still-eligible candidate immediately before fallback. This is a lifecycle coupling defect; the trace does not establish why the NAT peer-flow did not deliver.
- **Fix:** the corrective source routes ICE TTL and expired-ICE-offer cleanup through a distinct ICE-only expiry helper. It closes the ICE engine and clears local/remote ICE parameters, while preserving only v7 predictions whose signed profile and individual monotonic candidate deadlines remain fresh. No deadline is restarted. Full session cleanup, snapshot replacement and generation invalidation retain full-clearing behavior.
- **Invariant:** candidate lifetime and parent session lifetime remain independent of ICE credentials. The retained candidate is still bounded by its original signed TTL, exact transcript/peer binding, current network-generation validation, endpoint policy and the shared connectivity budget.
- **Regression test:** `TestInteractiveV7SignedPredictionSurvivesICECredentialExpiry` passes on the corrective working source. It verifies ICE state is cleared, the signed candidate remains eligible with unchanged deadlines, and existing signer/transcript binding checks still hold.
- **Related evidence:** [`nat-8-3-final-connectivity-improvements.md`](reports/nat-8-3-final-connectivity-improvements.md) and sanitized H08 Inspector artifacts retained under task-owned `/var/tmp` paths. The exact corrective standard binary was built from `29fd554e572d5b67cdc99f245d91d3f497aa98b5`, SHA-256 `5d2ad50f8974b7be1f30b4715c677812f48c0564d61259410236c0d00aca7c98`, with `vcs.modified=false`.
- **Validation status:** code-level lifecycle regression PASS. One matched full-window H08 run per direction on the corrective binary both remained TIMEOUT. Each showed the initiator's predicted path reaching the dial API, but the responder's scheduled prediction stage still finished at 0 ms without candidate submission after ICE. Thus the identified code coupling was fixed, but the fix is **not established as the cause** of the persistent responder no-submit event. The exact early-return condition remains `UNKNOWN`; packet-to-live-mapping correlation remains INCONCLUSIVE. No NAT mapping/filtering root cause or additional production defect is inferred from these runs.
- **Preserved invariants:** ICE-only expiry closes/clears ICE credentials and engine state; only signed predictions whose original monotonic profile and candidate deadlines remain fresh survive. No deadline is reset. Full cleanup, snapshot replacement, and network-generation invalidation still clear predictions. Authentication, transcript/peer binding, endpoint policy, consent, and shared budget are unchanged.

### PRNL-REG-NAT83-V7-COORDINATOR-FRESHNESS-STARVED-BY-ICE-001 — v7 ICE window consumed signed coordinator candidate freshness

- **Symptoms:** `TestInteractiveV7CoordinatorFreshnessAndFailoverCoreIntegration` timed out before coordinator grant and target proof. Both v7 participants had a plan including Coordination, but the trace showed a 20-second ICE failure followed by zero coordinator attempts and zero fresh coordinator entries; the first direct gate was denied.
- **Reproduction conditions:** current v7 session with a signed coordinator candidate whose remaining freshness is shorter than the existing 20-second ICE check timeout. Let the planned ICE stage run before coordinator-assisted grant/failover.
- **Root cause:** the signed v7 coordinator candidate freshness is bounded to at most 15 seconds, while the ICE check window was independently allowed to consume up to 20 seconds. Thus the coordinator route could expire before the next already-planned fallback stage. This was a production lifecycle/budget-ordering defect; it was not a NAT filtering inference and was separate from H08, which had no coordinator.
- **Fix:** source checkpoint `5d0db43c31946643bee46121e4d9625994a8b989` limits the v7 ICE check window to the minimum of ICE credential remaining, the pre-existing 20-second maximum, and coordinator-candidate monotonic freshness minus the existing `operationTimeout`. When no interval remains for the coordinator attempt, ICE is deferred without consuming an attempt. The v7 local signed coordinator snapshot intersects local candidate deadlines with the exact signed TTL and can only shorten them.
- **Invariant:** no coordinator/candidate freshness is extended, no deadline or attempt budget is increased, and no stale observation is revived. Signed grants, exact participant/session/transcript binding, consent, monotonic deadlines, generation checks, cancellation, authentication, and the shared connectivity budget remain required.
- **Regression coverage:** `TestInteractiveV7ICEWindowPreservesFreshCoordinatorFallback` covers the bounded window, expired/no coordinator, short signed freshness, and shorter ICE credential cases. `TestInteractiveV7CoordinatorFreshnessAndFailoverCoreIntegration` verifies both peers reach bounded coordinator attempts after ICE, the signed grant is authorized and received, target connectivity becomes authenticated Direct, and Ping succeeds. Targeted tests and targeted Race passed at the fix checkpoint; the full Go suite, vet, and Linux/Windows builds also passed on that same production tree.
- **Evidence boundary:** this confirms the v7 coordinator path in the isolated Core integration fixture. It does not validate coordinator-assisted H08 or WAN coordinator signaling. H08 disables coordinator and remains a separate two-sided APDM/APDF TIMEOUT with unknown responder prediction-stage cause.

### PRNL-REG-NAT83-V7-ICE-CANDIDATE-SNAPSHOT-ORDER-001 — fresh local ICE endpoint was rejected before v7 snapshot signing

- **Symptoms:** ICE gathering on the existing shared QUIC UDP socket could produce a current host or server-reflexive candidate, but `gatherInteractiveV5ICE` accepted only endpoints already present in the candidate state. In v7, the nested v4 candidate core was prepared before ICE gathering, so a usable newly gathered endpoint could fail the equality check and yield `no-ice-candidate-matches-signed-endpoint` before the outer v7 snapshot was published.
- **Reproduction conditions:** collect a current local v7 candidate state with an eligible QUIC endpoint, make that endpoint stale/mismatched while preserving the network generation, then gather from the existing shared socket. The strict v5 API rejects all candidates outside its supplied signed endpoint set. The v7 pre-publication path can safely incorporate a policy-allowed fresh local result into the pending snapshot and re-sign it before publication.
- **Root cause:** the endpoint binding rule was correct for already-published remote credentials, but v7 reused that strict pre-signed-state rule for the local gather-before-publish interval. As a result, v7 did not have a way to sign an otherwise eligible new local ICE observation into the same snapshot that carried its ICE candidate.
- **Affected components:** `internal/node/interactive_v5_node.go` shared ICE gathering and `internal/node/interactive_v7_node.go` initial Invite, Accept, and candidate-revision snapshot construction.
- **Fix:** keep the v5 entry point strict. The v7-only gather path may add a new candidate only when the existing socket/network generation is unchanged, the endpoint passes the production candidate policy (or explicitly enabled diagnostic loopback policy), its source/claim and owner-bound observation ID are valid, and its lifetime is bounded by the existing ICE candidate TTL. It adds the candidate to the still-unpublished signed candidate state, then re-signs the nested v4 Invite/Accept or outer v7 revision before publication. The outer v7 signature binds the freshness fields. No already-published remote candidate is widened or accepted by endpoint mismatch.
- **Invariant:** candidate validation, exact peer binding, current socket/network generation, monotonic freshness, consent, authentication, existing candidate/session limits, and shared connectivity budgets remain enforced. v5 semantics are unchanged. A STUN-derived mapping remains an unverified observation and is not treated as proof of peer reachability.
- **Regression coverage:** `TestInteractiveV5ICERejectsGatheredCandidateOutsideCandidateStateEndpointSet` confirms strict v5 rejection. `TestInteractiveV7ICEAddsFreshSharedSocketCandidateBeforeSigning` confirms v7 addition from the current shared socket, exact generation binding, nested v4 Invite resigning, outer v7 Invite verification, the responder's nested v4 Accept resigning plus outer v7 Accept verification, and rejection when diagnostic loopback policy is absent. `TestInteractiveV7AcceptCollectsBoundedLocalSTUNBeforeCandidateSnapshot` continues to cover the normal responder preparation path.
- **Validation:** targeted node/natinspector tests passed on the uncommitted NAT.8.3 working tree; targeted Race coverage for the node lifecycle passed. No WAN, full Go suite, build, or NAT matrix was run for this continuation.
- **Evidence boundary:** this confirms a reproducible local v7 ordering/integration defect and its bounded local correction. It does **not** establish that this was the exact cause in `testWithEblan.zip` or `pornaul-eblan.zip`: both archives identify `build_revision=unknown` and omit raw gathered ICE candidates, executable hashes, and independently correlatable endpoint/socket-generation evidence. The incident-specific cause remains UNKNOWN; network mapping/filtering is not inferred.
- **Related evidence:** [`nat-8-3-final-connectivity-improvements.md`](reports/nat-8-3-final-connectivity-improvements.md#v7-ice-candidate-snapshot-order-correction).

### PRNL-REG-NAT83-V7-READINESS-REFRESH-WORKER-001 — v7 candidate refresh did not return current responder state safely

- **Symptoms:** after accepting a fresh signed v7 CandidateRevision, the responder could start checks without returning its current signed candidate snapshot. A valid Readiness arriving while checks were active could be misclassified as a stale local snapshot; trying to refresh while the prior worker was still running then failed. The ACK path could also be treated as a reason to start another worker.
- **Reproduction conditions:** current v7 session, failed bounded Fast Path attempt, then an initiator-signed CandidateRevision while the responder worker is active; additionally expire the initiator's local candidate deadline before processing responder Readiness. The focused regression blocks target dials so no accidental direct success hides lifecycle transitions.
- **Root cause:** the responder's CandidateRevision path did not produce the existing transcript-bound Readiness message, and local-snapshot freshness incorrectly depended on active-worker state instead of candidate deadlines plus socket/network generation. The resume guard also omitted the responder's legitimate `waiting for readiness acknowledgement` phase, while ACK handling could reach worker-start logic.
- **Affected components:** `internal/node/interactive_v7_node.go` CandidateRevision/Readiness processing, planner pause/resume, session phase validation, and worker ownership.
- **Fix:** after validating a fresh initiator revision, pause/wait for the existing planner, collect current responder state on its existing socket/generation, produce signed Readiness bound to the exact Invite/Accept/revision, install the peer snapshot, and resume inside the original monotonic deadline/shared budget. A stale local snapshot similarly refreshes through a new signed revision only after its existing worker is paused. ACK consumes the transcript-bound acknowledgement without starting another worker. No wire fields changed.
- **Invariant:** no deadline, candidate TTL, retry limit, or shared budget is extended; freshness remains monotonic and generation-bound; consent, authentication, transcript binding, replay protection, endpoint policy, cancellation, proof gating, and single-worker ownership remain enforced. After successful proof, updates do not restart Genesis.
- **Regression tests:** `TestInteractiveV7FastPathFailureFallsBackToFreshRevisionWithinSameBudget` verifies failed Direct, signed revision/Readiness/ACK processing, unchanged deadline, nondecreasing shared attempts, one worker resume per refresh, and no worker on ACK. `TestInteractiveV7LateRevisionAfterProofDoesNotRestartGenesis` preserves the proof gate.
- **Validation:** targeted node test and targeted Race set PASS on exact source checkpoint `95cc23fc9dee580c126bcfee31dd3fe6c0680181`. Standard-binary three-Core v7 Relay fallback with real participant reservations, verified Coordination v2 grant, failed Direct/DCUtR, and authenticated Relay passed A→B on `95cc23f`; B→A Relay passed on the immediately preceding source. Current-source network-generation Recovery after task-namespace UDP blocking restored Direct TCP, Control, bidirectional Ping/Chat, and cleanup. Exact commands and evidence boundaries are in [`nat-8-3-final-connectivity-improvements.md`](reports/nat-8-3-final-connectivity-improvements.md#current-source-relay-recovery-and-lifecycle-validation).
- **Evidence boundary:** the targeted lifecycle test does not create an actual late Relay reservation. Current v7 can carry a valid responder Relay candidate in Readiness when an initiator revision causes current candidate collection; there is no automatic reservation-event trigger or responder-owned CandidateRevision. CandidateRevision/Readiness cannot add coordinator entries to the initial signed Invite. A coordinator discovered after that snapshot requires a separately reviewed, versioned protocol path. No private-to-private WAN or physical Windows runtime result is implied.

### PRNL-REG-NETPOL-IPV4-SPECIAL-001 — IPv4 special-purpose ranges passed public peer-candidate filtering

- **Symptoms:** `netpolicy.IsPublicMultiaddr` accepted some IANA IPv4 special-purpose/anycast literals as public-looking peer candidates because the pinned multiaddr classifier did not exclude every registry range. A focused pre-fix check reproduced acceptance for selected NAT64/DNS64 discovery, AS112, and AMT addresses.
- **Root cause:** IPv4 classification delegated entirely to the dependency's static exclusion list. That list covered common private, shared, loopback, link-local, and documentation ranges but omitted some special-use subranges that are not ordinary peer host endpoints.
- **Fix:** `IsPublicMultiaddr` now applies an explicit `IsPublicIPv4` host-candidate policy after the dependency check. It rejects RFC1918, shared `100.64.0.0/10`, loopback, link-local, documentation, benchmarking, multicast/reserved, and the audited special-purpose/anycast ranges while retaining ordinary public literals. The IPv6 deny list is also documented as audited against the current IANA registry.
- **Invariant:** this is address eligibility only, not routing or reachability proof. A public-address-policy-eligible listener or STUN endpoint remains an unverified candidate until the existing signed, authenticated connectivity lifecycle validates a path. No NAT behavior, provider policy, endpoint matching, security rule, retry, or budget was relaxed.
- **Regression coverage:** `TestPublicMultiaddrRejectsIPv4SpecialPurposeAddresses` and `TestIPv4PeerEndpointClassificationSeparatesOrdinaryFromSpecialRanges` cover the reproduced omissions and representative RFC1918/shared/loopback/link-local/documentation/benchmarking/multicast/reserved ranges, with ordinary public controls.
- **Validation:** `env GOMAXPROCS=1 GOMEMLIMIT=500MiB go test -p 1 ./internal/netpolicy -count=1` — PASS after the fix.
- **Evidence boundary:** the operator's Windows summary supplied candidate counts and `listener` provenance but omitted literal endpoint values and interface addresses. It therefore cannot establish that this defect caused the reported four IPv4 candidates or either successful self-test orientation. Registry source: [IANA IPv4 Special-Purpose Address Registry](https://www.iana.org/assignments/iana-ipv4-special-registry).

### PRNL-REG-NAT853-FULLTEST-HAIRPIN-ASYNC-001 — Full Test could finish before its own hairpin result

- **Symptoms:** Full Connectivity Test could finish its NAT Inspector stage while the active-profile NAT snapshot still showed a bounded same-socket hairpin check as `checking`.
- **Reproduction conditions:** a newly completed External STUN observation starts `queueNATHairpinProbe` during this Full Test's newly started NAT Inspector run; the Inspector worker returns before the independent 1.8-second hairpin worker publishes a terminal fact.
- **Root cause:** the stage waited for the bounded External STUN worker but did not join the separately queued hairpin observation before finalizing its snapshot.
- **Fix:** `NATInspectorTest` marks the in-process call that actually created the full run; the ownership bit is omitted from JSON/IPC. After that owned run, compare pre-run/current snapshots for a new External STUN observation bound to the same socket/network generations and hairpin observation time. Wait no longer than 2.1 seconds for that check, expose progress, and retain `UNKNOWN` with partial evidence if pending or canceled. A result completed before the first post-run snapshot is recognized. A pre-existing check or another Inspector run is not waited on; generation changes invalidate attribution.
- **Invariant:** no new probe, retry, mapping, or network behavior is added; the wait only covers a check already started by the existing policy. `UNKNOWN` is not converted to `unsupported`, and no result is promoted to external reachability.
- **Regression tests:** `TestNATInspectorFullModeRespectsDisabledPolicyAndCanCancel` checks created-versus-joined run ownership and JSON omission; `TestFullTestWaitsForItsOwnBoundedHairpinCheck`, `TestFullTestDoesNotWaitForPreexistingHairpinCheck`, `TestFullTestHairpinWaitIsBounded`, `TestFullTestRecognizesHairpinCheckCompletedBeforeSnapshot`, `TestFullTestDoesNotWaitForAnotherInspectorsHairpinCheck`, and `TestFullTestHairpinWaitHonorsCancellation` cover stage behavior.
- **Validation:** targeted `internal/connectivitylab` tests PASS on the current working change set. No physical Windows replay or full Core lab was run.
- **Evidence boundary:** the operator's Windows result was `hairpin=unknown` after `checking`; the summary lacks packet evidence and cannot establish why no result was observed. This fix corrects stage completion attribution, not the underlying NAT/path outcome.

### PRNL-REG-NAT852-TUI-ELAPSED-AFTER-FINISH-001 — completed Connectivity Lab elapsed timer kept advancing

- **Symptoms:** the completed Full Connectivity Test showed a final duration (for example, `Finished in 7s`) while the headline elapsed value continued increasing as the TUI rendered.
- **Reproduction conditions:** render a report with `FinishedAt` set in the past and `StartedAt` exactly seven seconds earlier; the prior renderer calculated the headline from `time.Since(StartedAt)` even after completion.
- **Root cause:** the running and terminal screens shared the live elapsed expression; the terminal path ignored the immutable report finish timestamp.
- **Fix:** the renderer uses `FinishedAt` when present and the current clock only while the report is still active. Negative wall-clock deltas clamp to zero.
- **Regression test:** `TestConnectivityLabElapsedStopsAtFinishedAt` asserts that both the headline and `Finished in` remain seven seconds after a simulated one-minute delay.
- **Validation status:** focused local TUI test; no connectivity behavior changed.

### PRNL-REG-NAT852-ICE-CLEANUP-MISLABELED-EXPIRED-001 — ordinary Genesis cleanup reported ICE credential expiry

- **Symptoms:** `expired · v4 fallback` could appear in the final session snapshot even when ICE credentials had not reached their TTL; pair counters could also display default `0/0` without available-counter evidence.
- **Reproduction conditions:** complete or invalidate a Genesis worker before the 60-second ICE credential TTL, then execute its unconditional cleanup defer; separately inspect a session where Pion did not return successful nomination.
- **Root cause:** generic ICE cleanup and the actual ICE-credential timer shared the same terminal status, and the Connectivity Lab formatted zero-valued counters without checking `ICEPairCountersAvailable`. The ordinary strategy trace and planner skip reason were not included in the External Self details.
- **Fix:** generic cleanup reports `cleared · v4 fallback`; the TTL-expiry path still reports `expired`. Session snapshots now retain the planner's scheduled/skipped decision and bounded skip reason. External Self details display dispatched strategy trace and label counters unavailable unless the Core marks them available. External STUN operation totals are split into provider probe attempts and ICE gather reservations while preserving the aggregate field.
- **Regression coverage:** `TestInteractiveV5ExpiryClearsCredentialsAndClosesICEEngine`, `TestInteractiveV5NetworkGenerationChangeClearsICEState`, `TestInteractiveV7SignedPredictionSurvivesICECredentialExpiry`, `TestInteractiveICEPlanDiagnosticSeparatesSchedulingFromPrerequisiteSkips`, `TestInteractiveGenesisPlanPublishesExactICESkipReason`, and Connectivity Lab counter/session detail tests.
- **Evidence boundary:** this corrects lifecycle diagnostics and does not establish a transport/connectivity defect. The operator's 7-second run summary does not contain the initial planner decision or Pion stats; its exact orientation-specific ICE reason remains UNKNOWN.

### PRNL-REG-NAT853-ICE-GATHER-REASON-MISCLASSIFIED-001 — empty ICE gather was labeled endpoint mismatch without a comparison

- **Symptoms:** a gathering event could report `endpoint-mismatch-rejected` even when gathered candidates had all been removed by earlier candidate-type/source filtering and no signed-endpoint comparison had happened.
- **Reproduction conditions:** an empty post-filter candidate list; for example, gathered candidates are all rejected before address normalization/matching. The pre-fix empty-list branch assigned `endpoint-mismatch-rejected` unconditionally.
- **Root cause:** the diagnostic fallback treated “no ICE candidate remains” as synonymous with “an endpoint was compared and did not match.” Those are distinct facts.
- **Affected components:** ICE gather diagnostic reason selection, bounded NAT recorder attributes, and temporary-Core Connectivity Lab evidence rendering.
- **Fix:** select `endpoint-mismatch-rejected` only when at least one mismatch counter was actually incremented. Otherwise report a measured address-policy rejection, STUN-source filtering, or `no-eligible-ice-candidate`. Add bounded parse, transport, component, type, source and address rejection counts. No endpoint or connectivity policy changed.
- **Invariant:** a reason code must describe an observed decision boundary. Do not turn absent comparison evidence into a network diagnosis; continue to bind ICE to the signed endpoint set, current shared socket/network generation, freshness and existing budgets.
- **Regression coverage:** `TestInteractiveICEGatherDiagnosticReasonRequiresObservedEndpointMismatch`, `TestRecorderKeepsICEGatherMetricsOptInBoundedAndSanitized`, `TestTemporaryICEGatherDiagnosticsExposeOnlyBoundedCounts`, and the tagged `TestExternalSelfPublicAndSTUNOnlyModesBothInviteOrientations` check that the rendered reason agrees with the recorded mismatch count and that temporary-Core recorder output remains sanitized.
- **Validation:** focused node/recorder/connectivity-lab tests, recorder Race test and targeted `go vet` pass on the NAT.8.5.3 continuation working tree. The tagged same-device test completed public and STUN-derived-only modes in both Invite orientations; it is local evidence, not WAN evidence.
- **Evidence boundary:** this is a diagnostic defect only. It is not established as the cause of the physical Windows/Android/Beeline STUN-only timeout or the previous Ubuntu→Arch timeout; those reports omit exact build identity and sufficient correlated candidate/path evidence.

### PRNL-REG-NAT853-V7-RESPONDER-RELAY-FALLBACK-OMITTED-001 — v7 responder skipped inviter-owned Relay fallback

- **Symptoms:** a fresh inviter-owned Relay candidate could be present in the responder's v7 remote snapshot and the Genesis plan could include Relay, but a newcomer acting as Invite responder returned to its wait-for-inviter path without making a Relay dial.
- **Reproduction conditions:** three isolated Core roles A/B/C; A starts with no known peers and accepts B's v7 Invite; B has a real reservation at C; Direct to the target fails within the normal bounded worker. In the local fixture, the loopback-only reservation is injected into the already-consented responder worker state after the signed exchange because production correctly excludes that diagnostic route from signed candidate collection.
- **Root cause:** `runInteractiveV4Checks` dispatched the final Relay fallback only after the `!initiator` early return. The planner state and candidate existed, but the responder never executed that plan entry.
- **Affected components:** v7 Genesis role handling, Relay fallback dispatch, cold join.
- **Fix:** run the same `dialInteractiveV4State(..., remoteInvite=true, relayOnly=true)` path for the responder before waiting for the inviter. Candidate validation, plan gate, single worker, existing shared attempt counter/budget, deadline and cancellation are unchanged. No endpoint or Relay-policy exception was added.
- **Invariant:** Invite role does not imply dial direction. A responder may dial a fresh inviter-owned signed Relay route; target proof still requires the normal authenticated connection and transcript. Relay availability/reservation, signed candidate presence, freshness, planner eligibility, attempt, and actual Relayed path are distinct facts.
- **Regression test:** `TestInteractiveV7ColdJoinResponderUsesInviterRelayFallback` in `internal/node/interactive_v7_node_test.go`. It establishes actual local reservation/Relayed transport, v7 creator proof, Control and bidirectional Ping/Chat. The test-only loopback candidate injection means it does not validate signed public-route transfer or WAN Relay.
- **Validation:** focused regression, its targeted Race run, v7 Direct/Fast Path control, v3 authenticated proof-over-Relay control, Direct-failure Relay-retention, freshness, post-proof, unavailable-stage, budget-fallback and cancellation controls, component vet, `gofmt`, and `git diff --check` passed. Standard Linux/Windows rebuilds were blocked by the 5 GiB disk guard (only ~73 MiB headroom); no WAN Relay, independent third-site peer, full Go suite, or new operator binary is claimed. See [`nat-8-5-3-assisted-wan-cold-join.md`](reports/nat-8-5-3-assisted-wan-cold-join.md#cold-join-candidate-and-strategy-audit--local-continuation) for commands, evidence boundary, and the full mechanism audit.
- **Additional signed-lifecycle evidence (2026-12-18, source `0bf96e269fafa9560a0e40fac59677adff763bc6`):** an isolated standard-v7 NAT-NAT run with only the Invite creator connected to a task-owned WSS Relay helper recorded a real creator reservation, two reservation-derived candidates in the signer state, freshness-validated remote snapshot acceptance, responder `interactive-relay` start, one outbound attempt, actual authenticated `Relayed` WSS target path, creator-local proof PASS, Control/Ping/Chat PASS, and cleanup PASS. The responder's proof state remained `response sent · peer receipt unknown`. This closes the earlier unit-fixture gap for signed candidate delivery in the isolated lab only; it is not WAN, three independent networks, or evidence about the supplied friend archives. A preceding attempt that used a peer-IP STUN observer stopped at the harness `stun_failed` pre-Invite probe because the test-only direct gater blocked that observer; the corrected run disabled only that isolated observer. No new production defect or Regression KB entry was added.
- **Related limitation:** the current v7 candidate revisions/readiness can refresh candidate data but cannot append new coordinator entries after the initial signed Invite snapshot. A helper discovered later still requires a separately authorized protocol change; this defect fix does not change that wire boundary.

## Update procedure

Add a unique `PRNL-REG-*` entry in the same corrective change set for every newly confirmed defect. Include reproduction evidence, exact code revision, regression tests, and whether validation was local, isolated-lab, or field. Keep unresolved hypotheses separate and label them `HYPOTHESIS` or `UNRESOLVED`.

### PRNL-REG-NAT853-STUN-ADVERTISEMENT-WEBRTC-001 — public WebRTC listener poisoned the complete Control state

- **Trigger/symptom:** actual operator Arch→Ubuntu Direct QUIC connection with Ubuntu Control state absent on Arch (`source=connection`, revision 0), despite Ubuntu retaining Arch's state. Clean-profile TUI WAN controls did not reproduce this. Read-only inspection of the actual running profiles established empty Arch cache with no revision/capacity rejects. One isolated authenticated production `Control.Fetch` against the operator's already-connected Ubuntu endpoint returned `invalid STUN UDP candidate`.
- **Cause:** `localSTUNCandidates` stripped `/quic-v1` but allowed a public `/ip4/.../udp/.../webrtc-direct/certhash/...` address because `publicUDPAddress` checked UDP/public IP presence without requiring bare UDP syntax. The real response contained both an invalid IP/UDP/WebRTC/certificate candidate and a valid bare IP/UDP candidate. `control.validateState` correctly rejected the complete malformed declaration. The defect requires a public WebRTC address in the advertised set; loopback-only tests filtered it before the bad publication.
- **Fix/source:** `76fd5c1c72df41b8d5fff7510a50d40ab09c918d` requires exactly IP4-or-IP6 plus UDP in `publicUDPAddress`. QUIC candidates are still normalized to their shared UDP endpoint. WebRTC remains available in transport/candidate mechanisms; its distinct UDP socket is never relabeled as STUN. Apply the fix to the advertiser (Ubuntu), rather than relaxing receiver validation.
- **Invariant:** authenticated Control metadata, peer/revision admission, public endpoint policy, freshness, consent, budgets and bounded retry intervals remain unchanged. Do not admit a malformed remote state or silently assign roles. Bootstrap/Relay roles are not the cause; malformed STUN advertisement is.
- **Regression:** `TestSTUNAdvertisementExcludesWebRTCListenerAndPreservesControl` uses a fixture public QUIC/WebRTC advertised set, the production collector, and two real authenticated Control services. Before the fix it reproduces `invalid STUN UDP candidate`; after the fix validated Fetch succeeds with only the bare shared QUIC UDP candidate. These fixture endpoints are never dialed and are not WAN evidence.
- **Validation:** focused test and targeted Race PASS; selected STUN tests, v7 Direct/Fast Path, Interactive Fallback, Relay responder, freshness and post-proof controls PASS; Control validation and real-Core TUI consent/reverse-flow test PASS; component node/control vet PASS. Existing operator session was observed, not restarted or repaired in place. Further exact-source WAN/build results are recorded in the NAT.8.5.3 report.
- **Corrective WAN and actual-user rollout:** standard `76fd5c1` TUI/PTY WAN passed validated metadata on both peers (Ubuntu revision 5, Arch revision 3), Direct QUIC, creator-local proof and bidirectional Ping/Chat. With explicit operator approval Ubuntu profile 33 was restarted at the same identity; the still-running old Arch binary then acquired Ubuntu revision 5 with all Control metadata. Both live caches were populated. Thus the real publisher failure and old-receiver/new-advertiser compatibility are confirmed; actual-user fresh session proof, reservation, Windows runtime and private-to-private connectivity are separate claims. The clean-profile NOT REPRODUCED conclusion is superseded for this specific defect, not retroactively relabeled as a failure.

### PRNL-REG-NAT-COLDJOIN-SOCKET-GENERATION-INVITE-001 — stale TCP observation passed into a signed Invite snapshot

- **Symptoms:** a fresh-by-age Identify observation from an obsolete TCP listener socket could be copied into the signed v7 candidate snapshot while the network generation was unchanged. The observation was not from the current socket generation.
- **Reproduction conditions:** observe one valid TCP endpoint on the current listener and a second endpoint with the same network generation but a stale socket ID; create a normal production Invite v7 and verify the final signature and candidate set. Before the fix, the stale-socket candidate remained eligible beside the current candidate. Wrong-peer-target and expired observations were already rejected.
- **Root cause:** `createAdvancedInvite` and `hasFreshInternalAdvancedInviteCandidate` called the shared reachability snapshot without the active socket-generation map. The snapshot therefore could not invalidate a TCP observation whose old listener had been replaced. Existing UDP/QUIC checks did not cover this TCP Identify path.
- **Fix:** both entry points now pass `currentSocketGenerations()` into the existing snapshot and collector. No observation TTL is refreshed, no mapping is copied between sockets, and no network behavior is forced.
- **Invariant:** a signed local observation must be fresh and bound to the current network generation and currently active socket generation. For an Invite with no known recipient, do not attach hints learned for another Peer ID. Temporary Connectivity Lab Core observations are never imported into a user profile.
- **Regression coverage:** `TestInteractiveV7SnapshotRejectsStaleSocketAndOtherPeerObservations` constructs and verifies the production v7 Invite; only the fresh active-socket observation survives. Existing `TestAdvancedInviteCollectorUsesFreshIdentifyEvidenceAndInvalidatesOldGeneration` continues to cover fresh Identify reuse and rejection after network-generation change. Both focused tests passed on the task source.
- **Related report:** [`nat-8-5-3-assisted-wan-cold-join.md`](reports/nat-8-5-3-assisted-wan-cold-join.md#cold-join-relay-readiness-and-active-core-observation-reuse).
- **Validation status:** targeted node tests and Race passed. The bounded Relay lab confirmed that a pre-sign real reservation can be included and used; a distinct no-wait run showed that a reservation established after the signed Invite/planner snapshot is not automatically inserted into that already-signed snapshot. There is no production request-in-flight event on which a safe pre-sign wait could currently rely. No wire or planner change was made.
