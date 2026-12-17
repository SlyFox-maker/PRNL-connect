# NAT.8.5.3 — Assisted WAN and Cold Join Diagnostics

**Status:** IMPLEMENTED / PARTIALLY VALIDATED WITH KNOWN LIMITATIONS (bounded continuation complete; full suite and independent WAN remain unrun)
**Branch:** `feature/connectivity-lab`
**Base checkpoint:** `b16fb38548f4eedb8271d200f6bcfb35c848c980`
**Local implementation checkpoint:** `4b8a7ef70c015c5ec0795e099276f7f4f950403f`
**Previously validated production source:** `bbe38c335fd70a951fba6e882218f42f57cbd914`

## Scope and result

This continuation adds an optional consent-gated **A — Assisted WAN** action to the existing Connectivity Lab. It is available only after a selected peer has a live connection and an unexpired, locally authorized Invite v7 session with locally completed proof state. It uses the existing Chat, Control, Ping, session snapshot, and signed v7 lifecycle. There is no new wire protocol, Host, planner, transport, or background connection worker.

Before sending any Chat, the local operator confirms that the participant is on an independent network and has agreed to participate. The diagnostic sends one visible ordinary Chat request on the current authenticated connection. The remote participant must send the exact one-time response from the same authenticated Peer ID. Only then does the check run Control, one outbound Ping, and one acknowledged application Chat. All calls carry libp2p no-dial contexts. Disconnect, generation change, path-set change, cancellation, expired Invite, or ambiguous multiple active paths cannot be reported as an attributed PASS. A PASS means only that the consenting participants exchanged these checks over the same already active v7 path; it does not prove a new inbound dial, reverse dial, cold join, third-peer assistance, or independent reachability.

The normal **S — Full Connectivity Test** remains autonomous and does not wait for or require an external participant. If a peer is unavailable or there is no eligible v7 session, Assisted WAN is `NOT RUN` with a reason. After using **I** to complete the ordinary signed Invite review/connect lifecycle, the operator can start **A** without repeating completed local tests. While waiting, the stage is running with indeterminate progress and remains cancellable; the report retains partial results. `INCONCLUSIVE` is used for changed session/path/generation attribution, distinct from a failed network operation.

## Implementation changes

- Added `internal/connectivitylab/assisted.go`: prerequisites, session/path snapshotting, random one-time consent challenge bound to the local session, a wait capped to the session's current remaining lifetime then enforced with a monotonic context timeout, no-dial Control/Ping/Chat, path/generation recheck, and sanitized stage evidence.
- Added the TUI **A** action and local confirmation prompt. It updates or appends the `remote-wan` stage rather than replacing the local report. Fast Path/Interactive Fallback is not a typed field in the public session snapshot; the report includes the available signed revision and strategy trace and does not infer the lifecycle mode when absent.
- The existing selected-peer **T** Control/Ping diagnostic now uses no-dial contexts too.
- `Node.Ping` rejects a disconnected peer when the caller supplied a no-dial context. `chat.Service.Send` likewise avoids invoking its Core connector under no-dial, including a disconnect observed before stream creation; a request rejected before sending is not stored as a user Chat message.
- Cancellation during an Assisted Control/Ping/Chat operation is reported as `UNKNOWN`; parent-session expiry is `NOT RUN`. A true operation failure remains `FAIL`.
- No connectivity strategy ordering, endpoint/candidate policy, freshness, parent/session lifetime, shared budget, retry count, or user connection was changed.

## Existing observation and path-reuse audit

There is no general production `ConnectivityCache` or API that transfers temporary Connectivity Lab observations into the active Core. The existing mechanisms remain distinct:

| Evidence | Owner, scope and lifetime | Existing use and boundary |
|---|---|---|
| Active Core address candidates | Current host/reachability state, local network generation; QUIC STUN observations require the current socket ID/generation. Advanced Invite caps observed listener/Identify evidence at 2 minutes, Distributed STUN at its 10-minute observation TTL, and uses current confirmed AutoNAT evidence, active finite mappings, or a real confirmed Relay reservation under their own checks. | `CreateAdvancedInviteContext` collects and signs eligible candidates. It may query at most 3 already-connected peers, 1.2 s each / 4 s total when no internal candidate exists, then may use approved External STUN as the final fallback. External observations have a separate short candidate TTL and do not establish reachability. Candidate collection remains subject to address, owner, socket/network-generation, and freshness policy. |
| General local NAT behavior | Bounded in-memory profiler: at most 128 mapping samples, 10-minute sample TTL, current local socket and network-generation attribution. | NAT Inspector summarizes observations with confidence/UNKNOWN. It is diagnostic only and is not copied into Invite as an allocator classification or used to assert the target's mapping. |
| Peer-specific path evidence | Bounded in-memory history: at most 128 total / 8 per peer, 30-minute evidence TTL; bound to target Peer ID, transport/family, exact endpoint, socket and network generations, direction, authentication, and outcome. | Inspector reports it. Recovery ranking can prefer a fresh authenticated Direct path only when the exact current recovery candidate matches the observed endpoint/transport/family and generations. This is a preference among fresh eligible hints, not a cached live connection or reachability guarantee. Failed attempts do not permanently disable a strategy. |
| Authenticated successful peer addresses | Registry retains at most 8 successful addresses per peer, expiring after 24 hours; ordinary peer and route hints have separate freshness limits. | Recovery may use them as bounded dial hints, rechecking current address policy, backoff, generation and actual authentication. A saved success is not itself a current connection. |
| Temporary External Self-Test observations | Disposable identities, Cores, sockets, mappings and session state only for that test orientation. | Sanitized report/ZIP only. No candidate, credentials, route, peer history, identity, connection, or recovery state is imported into the main profile. A same-device connection may reflect hairpin or another host-local path. |

The standard Advanced Invite already covers much of the proposed preparation: it waits for the network baseline, gathers current eligible local/peer-assisted observations, applies existing provenance/freshness and generation checks, and signs its selected candidates. Current-Core fresh External STUN can be used only as the existing last resort. There is no new mode selector or planner learning from diagnostic results in this stage.

For Invite v7, current coordinator entries are collected and signed in the initial Invite snapshot; the authenticated Accept consents to the exact coordinator set. Candidate revisions/readiness can refresh candidate state within the current session and original active deadline/shared budget, but do not carry a new coordinator-entry list. A late responder Relay reservation does not autonomously trigger an update; the initiator can request fresh responder state through the existing signed revision/readiness lifecycle while eligible. Genesis does not restart after proof. A connected third peer is not automatically a coordinator or Relay: Coordination needs explicit opt-in, an eligible signed entry, authenticated coordinator connectivity and a session-bound signed grant; Relay needs a real eligible reservation/address and reachability from both participants under current policy. No new real third-party participant was available in this continuation, so live external assistance is not claimed.

## Evidence separation and current results

- **LOCAL:** existing Full Test loopback/transport controls use disposable identities. They do not prove external reachability.
- **EXTERNAL SELF:** two temporary Cores on one device can verify the signed public endpoint path, but host-local routing/hairpin may remain. This result cannot be upgraded to WAN evidence.
- **HAIRPIN OBSERVATION:** a reply to the Core's own observed mapping is separate evidence and does not establish general inbound reachability.
- **WAN:** requires an independent consenting participant and actual selected path/transport, both peers' expected identity/proof state, Control, and bidirectional application checks. Assisted `A` checks an existing path only.
- **NETWORK ASSISTANCE:** requires evidence that a third party was an eligible coordinator or had an active Relay reservation and that the target peers actually used it. The fact that a peer is connected to a third party is insufficient.

Operator-reported Arch evidence from NAT.8.5.2 remains historical and source-cohort-specific: one same-device External Self orientation matched signed public endpoints and passed Direct QUIC/application checks; the other did not provide the same attribution. Hairpin was observed separately. No independent WAN result follows from those observations. A later physical Windows → Android USB tether → Beeline summary is recorded below; it does not establish independent WAN reachability or a particular handset/carrier NAT behavior.

### Validation performed in this continuation

| Check | Result |
|---|---|
| `python3 -B -m lab.cli preflight` | **PASS** — rootless namespace/tools verified; external network unavailable inside the lab; host network namespace unchanged; OOM counter 0. This was environment preflight only, not a NAT experiment. |
| Targeted `internal/connectivitylab` Assisted tests | **PASS** — exact authenticated one-time reply, existing-path check, cancellation-before-probes, generation-change rejection, and operator cancellation classification. |
| Targeted `internal/chat` no-dial test | **PASS** — disconnected peer did not invoke the Core connector, establish a connection, or store an unsent message. |
| Targeted `internal/node` Ping no-dial test | **PASS** — disconnected Ping returned without starting a connection. |
| Targeted TUI Assisted/resume tests | **PASS** — no traffic before local consent, decline stays NOT RUN, existing local report resumes without rerunning its completed local stage. |
| Targeted Race | **PASS** — Connectivity Lab and TUI Assisted lifecycle plus selected-peer cancellation/join. |
| Full production Go suite, vet, builds, WAN and representative NAT Core scenarios | **PENDING** — not run yet in this working block; see the current HANDOFF for resource and access limits. |

No independent WAN attempt, External STUN provider request, physical replay of the supplied Windows run, or three-human-peer attempt was performed in this continuation. The task-owned lab preflight is not a scenario PASS. Any later test result must identify the exact standard binary/source SHA and remain separate from previous source cohorts.

## NAT.8.5.4 preparation — not implemented here

Minimum safe next-stage design: expose a source-linked, bounded diagnostic evidence projection (observation provenance, scope, expiry, socket/network generation, exact peer/endpoint binding and measured outcome) to the existing Advanced Invite preparation path. Reuse only currently eligible active-Core observations; never transfer temporary-test socket/mapping/identity/ICE/proof data. Keep general NAT behavior separate from peer-specific authenticated path history, label learned successes as dial hints rather than reachability, retain failed-strategy backoff/rotation, and re-run current eligibility/security checks before planner use. Add no separate cache or planner override; do not infer unseen mappings or extend freshness. This is a design recommendation only, not NAT.8.5.4 implementation.

## Physical Windows / Android USB tether operator evidence

The operator supplied a summary for production source `bbe38c3` (not the raw sanitized report or packet captures). It reports a 12-second Full Test with 20/20 stages, zero active port mappings and `gateway=unavailable`, one fresh External STUN observation on the main Core, four fresh observations across temporary test Cores, and hairpin `unknown` after an initial `checking` state. Both Invite orientations established authenticated Direct QUIC with local proof, Control, and bidirectional Ping/Chat. Both path attributions were reported as signed `listener` candidates; no `external-stun` path attribution was reported. Each peer reported four IPv4 and zero IPv6 candidates accepted by the then-current public-candidate classifier. ICE gathered four candidates and was scheduled on the recipient, but did not nominate; pair counters were unavailable. Predictors were not used. The summary reports 24 provider-probe attempts plus four ICE-gather reservations. Independent WAN reachability was not run.

These are operator-reported application diagnostics, not independently reprocessed evidence. The supplied material does not include exact candidate tuples, active interface addresses, per-Core counter breakdowns, packet captures, or peer-side time-correlated events. It cannot establish whether a self-test packet used a local route, hairpin NAT, another route, or crossed Android/carrier translation. `Direct QUIC` between two temporary Cores on one machine is not independent WAN proof. A listener-source match means only that the active path's remote tuple matched a signed candidate originating from the temporary Core's local listener set; it does not prove packet egress or public reachability. A STUN-source match would establish that the tuple matched a fresh signed STUN-derived observation, but by itself would still not prove that a packet traversed a NAT. A confirmed hairpin result is the separate same-socket nonce-return observation; independent WAN requires a peer on another network and a path tied to that peer.

The prior UI wording “globally routable” was too strong. It now says **public-address-policy-eligible**: this is candidate filtering, not a routing or reachability measurement. `listener` candidates are sourced from local Host listener addresses and remain unverified. The operator summary does not provide their IP values, so the four IPv4 candidates cannot be retrospectively checked against the updated classifier or attributed to a particular interface. No conclusion that Android USB tethering or Beeline caused the self-test result is supported.

### IPv4 candidate-classification correction

Source review found that the pinned libp2p/multiaddr classifier's IPv4 exclusions did not cover all IANA special-purpose ranges. A focused test reproduced acceptance of special-use values such as NAT64/DNS64 discovery, AS112, and AMT addresses as ordinary peer endpoint candidates. `internal/netpolicy` now adds an explicit conservative IPv4 host-candidate policy for RFC1918, shared `100.64.0.0/10`, loopback, link-local, documentation, benchmarking, multicast/reserved, and the audited special-purpose/anycast blocks. Ordinary public host addresses remain eligible. This is a confirmed address-classification defect and its regression fix; it does not assert that the operator's omitted listener addresses were among the rejected ranges, and it does not test reachability. The audit references the [IANA IPv4 Special-Purpose Address Registry](https://www.iana.org/assignments/iana-ipv4-special-registry) and [IANA IPv6 Special-Purpose Address Registry](https://www.iana.org/assignments/iana-ipv6-special-registry).

### Self-path attribution and STUN-only test feasibility

`matchedSignedDirectPath` now collects every signed provenance that matches the actual Direct remote tuple and candidate lifetime. If the same tuple is present as both `listener` and `external-stun`, it reports explicit sorted source ambiguity rather than depending on candidate order. If multiple Direct paths match, it clears transport/direction attribution and reports ambiguity instead of exposing whichever path happened to be first. This does not change candidate selection or planner policy. The result presentation distinguishes listener-source match, STUN-source match, ambiguous/no match, same-socket hairpin observation, and independent-peer WAN evidence.

At the time of the original report, the External Self Test used the standard v7 candidate collector and had not yet run a true “STUN-derived candidates only” scenario. The final closure continuation below adds a diagnostic-only source allowlist to disposable Cores before Invite/Accept signing, retains standard validation/signatures, and leaves the planner untouched.

### STUN counters, mapping, gateway and hairpin interpretation

The report counters are bounded operation counts. `ProviderProbeAttempts` increments when the Core invokes a provider probe; `ICEGatherReservations` counts policy reservations for Pion gathering. Neither value is a UDP packet/datagram count, and their sum is not a packet total. The supplied `24 + 4` summary has no per-Core breakdown, so it cannot identify which Core made each provider call or how many datagrams/retransmissions were sent. Four temporary observations likewise do not show four distinct public mappings or peer-reachable endpoints.

`gateway=unavailable` and zero active mappings mean that the test did not confirm an active automatic port-mapping gateway/reservation. The summary does not identify whether this reflects gateway discovery, protocol support, platform/interface conditions, configuration, or another cause. Hairpin `unknown` is not `unsupported`: the Core's bounded self-nonce probe requires a reply at the same socket and generation, and no reply does not distinguish filtering, packet loss, route behavior, or NAT policy. It is not evidence that Beeline blocks UDP or that the Android device lacks a capability. AOSP documents IPv4 NAT and IPv6 SLAAC as tethering implementation capabilities, not facts about this handset, USB interface, carrier session, or available route; see the [AOSP tethering overview](https://source.android.com/docs/core/ota/modular-system/tethering).

### Full Test hairpin completion and validation

When Full Test starts its own new full NAT Inspector run and that run creates a new same-socket/generation hairpin observation, `runNATStage` now waits up to 2.1 seconds for the existing bounded check (whose probe window is 1.8 seconds). `NATInspectorTest` reports an in-process-only `StartedByCaller` marker for the call that created the run; the marker is omitted from JSON/IPC. This avoids attributing a concurrent or pre-existing Inspector run to Full Test. Progress remains visible. It recognizes a result that completed before the first post-run snapshot, does not wait on an already-existing hairpin check or another Inspector run, and reports `UNKNOWN` with partial evidence if the owned check is still pending at the bound or the user cancels. A network-generation change invalidates attribution rather than extending the probe. This only waits for work already initiated by the existing policy; it does not add probes or change mapping behavior.

Targeted tests after this correction: `env GOMAXPROCS=1 GOMEMLIMIT=500MiB go test -p 1 ./internal/netpolicy -count=1` — PASS; `env GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/connectivitylab -run '^(TestExternalPathAttributionRejectsLocalPrivateOrMismatchedPath|TestFullTestWaitsForItsOwnBoundedHairpinCheck|TestFullTestDoesNotWaitForPreexistingHairpinCheck|TestFullTestHairpinWaitIsBounded|TestFullTestRecognizesHairpinCheckCompletedBeforeSnapshot|TestFullTestDoesNotWaitForAnotherInspectorsHairpinCheck|TestFullTestHairpinWaitHonorsCancellation)$' -count=1` — PASS. Broader Go suite and WAN are not claimed by this targeted block.

The follow-up ownership marker added two more checks. `env GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/node -run '^TestNATInspectorFullModeRespectsDisabledPolicyAndCanCancel$' -count=1` — PASS; this confirms creator-vs-joiner ownership and that the internal marker is absent from JSON. The final focused connectivity-lab run, including `TestFullTestHairpinWaitHonorsCancellation`, also PASS. `env GOMAXPROCS=1 GOMEMLIMIT=500MiB go test -p 1 ./internal/netpolicy -count=1` — PASS with the expanded IPv4 table. `env GOMAXPROCS=1 GOMEMLIMIT=700MiB go vet -p 1 ./internal/node ./internal/connectivitylab ./internal/netpolicy` — PASS.

Standard production builds of the final modified working tree PASS sequentially with `CGO_ENABLED=0`, `-trimpath`, `-p 1`, and the persistent Go caches: Linux amd64 SHA-256 `655d3209f0492cb19a48010c21d4cfbae1797f98fa85421933a49d8e68307397`; Windows amd64 cross-build SHA-256 `93b335136e087cb5830b90ae18ec42fb4d450541aca5623b3cff2ba6b68e7174`. Both record `vcs.revision=b16fb38548f4eedb8271d200f6bcfb35c848c980` and `vcs.modified=true`, so they represent the reviewed working-tree delta atop that base rather than a clean commit. Outputs were task-owned scratch binaries and were removed after architecture/hash verification. Physical Windows runtime is NOT RUN. The full `go test ./...`, full `go vet ./...`, broad Core/NAT matrix, and WAN were not rerun; previous evidence is tied to its recorded source cohort and is not represented as a current full-suite PASS.

Graphify 0.9.53 check/build/freshness PASS on the completed document/source set: 433 inputs, 7,394 nodes, 308 aggregated community nodes, and CURRENT input hashes. The build used the project-managed ignored `graphify-out/`; no Graphify artifact is committed.

After the final multiple-path attribution assertion, `env GOMAXPROCS=1 GOMEMLIMIT=650MiB go test -p 1 ./internal/connectivitylab -run '^TestExternalPathAttributionRejectsLocalPrivateOrMismatchedPath$' -count=1` and `env GOMAXPROCS=1 GOMEMLIMIT=700MiB go vet -p 1 ./internal/connectivitylab` — PASS. Linux and Windows builds were then repeated on that source delta; see the hashes above.

## Final closure continuation — STUN-derived-only self-test and path reuse

The External Self stage now runs two explicitly separate disposable-Core modes, each in both Invite orientations:

1. **Public-endpoint baseline** uses the ordinary candidate collector and production v7 planner.
2. **STUN-derived endpoint-only** sets a diagnostic-only option on both disposable Cores. Before signing, their Advanced Invite candidate snapshots retain only fresh `external-stun` QUIC candidates; Pion ICE host candidates are excluded and only public server-reflexive ICE candidates may be signed. Predictive, WebRTC-direct, listener, private/loopback, coordinator, and Relay candidates are excluded. The option is accepted only with the exact disposable Connectivity Lab Core version. No production planner or transport policy changes.

Both Invite roles use the ordinary signed Invite v7 API, signature/transcript validation, freshness and generation checks, expected-peer authentication, session proof, and normal Direct planner. A post-signature invariant check rejects a contaminated snapshot before any connection attempt. The diagnostic does not fall back to listener candidates if External STUN produces no fresh candidate; that orientation is `UNKNOWN`/`NOT RUN`, with cleanup still required.

### Bounded local test result

Command: `env GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -tags=connectivity_lab_external ./internal/connectivitylab -run '^TestExternalSelfPublicAndSTUNOnlyModesBothInviteOrientations$' -count=1 -v` — **PASS**, 7.24 s; all four temporary Core pairs cleaned up. The command uses the reviewed automatic External STUN catalog with Russian providers denied. This is same-device evidence only.

| Mode | Invite orientation | Authenticated path and proof | Application checks | Evidence status |
|---|---|---|---|---|
| Public-endpoint baseline | Creator → recipient | Direct QUIC both sides; local Invite proof complete | Control, bidirectional Ping/Chat PASS | Local self-connection observed; WAN `UNKNOWN` |
| Public-endpoint baseline | Recipient → creator | Direct QUIC both sides; local Invite proof complete | Control, bidirectional Ping/Chat PASS | Local self-connection observed; WAN `UNKNOWN` |
| STUN-derived endpoint-only | Creator → recipient | Direct QUIC both sides; local Invite proof complete; signed source allowlist verified | Control, bidirectional Ping/Chat PASS | STUN-derived same-device self-connection observed; WAN `UNKNOWN` |
| STUN-derived endpoint-only | Recipient → creator | Direct QUIC both sides; local Invite proof complete; signed source allowlist verified | Control, bidirectional Ping/Chat PASS | STUN-derived same-device self-connection observed; WAN `UNKNOWN` |

For all four runs, the matched signed provenance was `ambiguous:external-stun+ice`: the same remote tuple was present in the fresh External STUN endpoint and ICE server-reflexive set. Both sources are STUN-derived; the report does not claim which STUN observation alone carried the successful path. ICE nomination did not occur: the creator reported `no-ice-candidate-matches-signed-endpoint` and v4 fallback, the recipient had ICE scheduled then v4 fallback, checks were unavailable, and nomination was false. This is not a failure of the Direct QUIC self-connection. The temporary session's STUN↔ICE mapping comparison was 0/0; this means no eligible comparison pair was captured, not a mapping mismatch.

Across the four runs, External STUN instrumentation recorded 36 bounded operations: 28 provider-probe attempts plus 8 ICE-gather reservations. These are operation counters, not UDP datagram totals. The public-endpoint baseline used 14 operations per orientation; STUN-only used 4 per orientation. The latter signed only the permitted candidate sources. Same-device endpoint self-connection does not prove packets crossed the host's NAT, does not confirm hairpinning, and does not establish independent WAN reachability. Hairpin remains a separate result from the active Core's NAT Inspector stage; this isolated experiment did not measure it. Independent WAN reachability is `NOT RUN`.

### Assisted WAN and third-peer capability audit

The existing **A — Assisted WAN** action is a consent-gated check on an already authenticated, locally authorized v7 session. It sends no-dial Control/Ping/Chat checks on the existing path. It does not create a cold session, perform an inbound/reverse dial, or establish a third-party signaling path. Full Test's Coordination stage remains `NOT RUN` unless an operator selects a participant and explicit consent/eligibility evidence exists. Relay requires an actual eligible reservation and a path available to both target participants; a peer's unrelated connection to a third peer is not such evidence.

No authorized live third participant or confirmed reservation was available for this closure. The requested Arch↔Ubuntu WAN run is `NOT RUN`: the exact current feature checkpoint is local-only (`git ls-remote origin` advertises `main` but no `feature/connectivity-lab` ref), while this task forbids push and compiled-binary transfer. The approved remote workflow requires a Git-native build of the exact source SHA; deploying an older published SHA would not be same-source validation. No SSH deployment or WAN attempt was made. This is a publication constraint, not a network result.

### Path reuse audit and minimal NAT.8.5.4 plan

The existing path is verified in source and the earlier audit above remains current:

- There is no general production `ConnectivityCache` that imports temporary diagnostics into Cold Join. Temporary self-test identities, sockets, observations, path evidence and reservations are destroyed after each run.
- Active-Core candidate evidence is the safe Cold Join input: `CreateAdvancedInviteContext` waits for the current network baseline, filters by existing provenance/freshness/address/socket-generation rules, uses bounded peer assistance where eligible, and signs current candidates. Approved External STUN remains the existing last resort when the eligible set is insufficient.
- Fast Path consumes fresh signed v7 state. Expired/insufficient candidates can use the existing signed revision/readiness Interactive Fallback within the existing parent lifetime, active window and shared budget. This diagnostic does not feed results into Fast Path or extend candidate freshness.
- Peer-specific authenticated path history is bounded and can rank Recovery candidates only when the same peer, exact endpoint, transport/family, and socket/network generations match. Registry successes remain dial hints, not current reachability.
- Recovery already refreshes stale route candidates and retries Direct within bounded worker/backoff rules while retaining Relay fallback. A result from a temporary test socket cannot satisfy these ownership/generation checks.

Minimal plan for the already planned NAT.8.5.4: use one pre-Invite readiness projection from the active Core's existing observations; when its signed initial candidate set is insufficient, invoke only the existing bounded refresh paths, then sign the resulting current-generation candidate snapshot. For a previously seen peer, optionally rank only an exact fresh peer-specific path match ahead of equal eligible candidates without removing other strategies or changing budgets. Never import temporary-Core endpoints or infer target mapping from a local NAT profile. Measure cold join with matched before/after runs using unchanged conditions, reporting candidate source, freshness, attempt order, path, proof and application results separately. Do not create another cache or planner override unless evidence in that stage demonstrates a specific gap.

### Remaining validation and artifact gates

The full Go suite, full vet, targeted Race, clean-source operator builds and final Graphify refresh are still pending this addendum. Their exact results and source SHA will be recorded after the corresponding gates; no earlier validation result is promoted to a new run.
