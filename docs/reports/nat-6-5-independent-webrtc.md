# NAT.6.5 — Practical WebRTC Validation

## Disposition

**TEST-ONLY POC / PARTIALLY VALIDATED; production integration deferred.** A bounded Linux-only Pion ICE/DataChannel proof of concept established private-to-private DataChannels in one packet-validated EIM/EIM APDF/APDF virtual NAT profile in both offer orientations. It bound a test DataChannel to signed PRNL Invite v5 / Accept v5 participant identities and the existing v4 session proof. It did not create a libp2p Host connection, Noise-authenticated PRNL Direct, production Invite signaling, or Core application lifecycle. Matched Core v5 already achieved authenticated Direct on that EIM/EIM profile, so this is not additional connectivity. A selected one-sided APDM profile did not produce a DataChannel and the matched Core run timed out; this does not establish a general NAT failure or WebRTC regression.

No production transport, default, candidate policy, wire format, dependency, or standard binary behavior changed. There is no confirmed product defect. WebRTC production integration is not justified by this evidence. The zero-configuration two-private-peer target remains mandatory for NAT.7, NAT.7.2, and Grand Challenge.

## Architecture and constraints

Pinned dependencies are go-libp2p v0.50.0, Pion ICE v4.0.10, and Pion WebRTC v4.1.2. Native libp2p WebRTC Direct remains a reachable-listener transport: it uses an exclusive UDP listener, `/webrtc-direct` and `/certhash` address data, ICE-lite, then libp2p Noise Peer ID authentication. PRNL production candidate policy does not advertise or validate those candidates. The pinned Go transport has no private-to-private signaling lifecycle. The separate libp2p private-peer design uses authenticated Relay signaling, which is optional assistance and does not make the final path Direct by itself.

The lab PoC is compile-time isolated under `pornaul_lab && linux` and launched by the existing namespace command `ice-engine-run --engine webrtc-datachannel`. Each endpoint uses an independent Pion UDP socket. Signed Invite/Accept values and signed SDP descriptions are exchanged through task-owned files; only fixture-allowlisted server-reflexive candidates are admitted. This is test signaling, not signaling through the production Invite, coordinator, or Relay path. A PRNL identity signature and existing session proof are checked over the DataChannel, but no libp2p Noise authentication or Core Host connection exists. The POC therefore establishes a signed-identity-bound test DataChannel, not “authenticated PRNL Direct.”

No public listener, DNS, purchased certificate, VPS, manual port mapping, firewall exception, Relay, or TURN was used in the private-to-private POC. A local controlled STUN observer was used, so that cell is **STUN-assisted**, not observer-free. The selected lab NAT is a transparent, isolated UDP reference fixture; it is not a claim about physical NAT, ISP, or CGNAT behavior. Public↔Public and Public↔NAT outcomes are controls only. No public research VPS listener was used as evidence of private-to-private connectivity.

## Results

| Scenario | Result | Evidence and boundary |
|---|---|---|
| Public↔Public Pion DataChannel, A offers | PASS | Seed `20261215`; ICE nominated a non-relay fixture pair, DataChannel connected, signed participant/session proof checks passed, bounded bidirectional payload exchanged. Control only; no NAT claim. |
| NAT→Public Pion DataChannel, A offers | PASS | Seed `20261216`; isolated fixture pair matched expected endpoint addresses; signed v5/v4 transcript checks and bidirectional DataChannel payload passed. Control only. |
| Public→NAT Pion DataChannel, A offers | PASS | Seed `20261217`; isolated fixture pair matched expected endpoint addresses; signed v5/v4 transcript checks and bidirectional DataChannel payload passed. Control only. |
| NAT↔NAT EIM/EIM, APDF/APDF, Invite A→B | PASS | Seed `20261213`; fresh isolated state, synthetic observer, direct nominated candidate pair, signed Invite/Accept and session proof, bidirectional test payload, packet capture and cleanup passed. |
| NAT↔NAT EIM/EIM, APDF/APDF, Invite B→A | PASS | Seed `20261213`; reversed offer orientation and fresh NAT state; same checks passed. This is one profile, not a traversal rate. |
| Matched PRNL Core v5, EIM/EIM APDF/APDF, A→B | PASS | Seed `20261213`; existing isolated `lab.cli run`: authenticated Direct QUIC, Invite proof, Control/Ping, acknowledged Chat and cleanup. Core already succeeds in the Pion-positive profile; no incremental reachability shown. |
| NAT↔NAT one-sided APDM/EIM, APDF/APDF, Core v5, A→B | TIMEOUT | Seed `20261214`; candidate count 2, ICE candidate count 1, no nomination or authenticated path; cleanup passed. This is a bounded result for one model/seed, not proof of a universal limitation. |
| Same one-sided APDM/EIM profile, Pion offer B→A | FAIL | Seed `20261214`; signed Invite/Accept validation passed; DataChannel did not open and no nomination occurred. Packet capture and cleanup passed. |
| Same one-sided APDM/EIM profile, Pion offer A→B | INCONCLUSIVE | Seed `20261214`; test signed-signal/candidate-policy gate rejected the offer before network checks. No candidate pair was nominated; this is not a network failure. |
| WAN, either orientation | NOT RUN | The available remote endpoint is a public research server, not a second ordinary private user computer. A listener test there would not answer private-to-private traversal; the POC also lacks production signaling/Core integration. |
| Optional coordinator signaling, Relay-signaled Direct, Direct after mediator disconnect, final Relay fallback, Core Control/Ping/Chat and Recovery over WebRTC | NOT RUN | No production coordinator/Relay SDP signaling or Core transport lifecycle exists in this POC. |
| Native Windows WebRTC runtime | NOT RUN | Linux-only test build tag and runtime were used. |

The existing upstream `TestTransportWebRTC_v2Dial` loopback smoke remains only library evidence. It is not part of the private-to-private result and does not establish NAT traversal.

## Comparative assessment

The Pion POC confirms that an independent full ICE lifecycle can form a DataChannel over the selected virtual EIM/APDF profile. However, the existing Core v5 path also passes that profile as authenticated Direct QUIC. In the selected one-sided APDM case both paths failed to demonstrate Direct; one Pion orientation was inconclusive before network checks. The evidence therefore shows neither additional reachability nor a better result than ICE-assisted QUIC.

The POC did not measure CPU, memory, latency distributions, signaling overhead, or sustained socket cost; those are **NOT MEASURED**. The separate UDP socket and extra peer-connection lifecycle are known complexity costs, and application security would still require libp2p/Core integration. No claim is made about better protocol-specific filtering behavior.

## Zero-configuration product invariant

For NAT.7, NAT.7.2, and Grand Challenge, the primary goal is two ordinary users behind NAT/CGNAT without a required public IP/listener, domain, paid certificate, VPS, manual router/firewall changes, centralized signaling, or TURN/Relay. Signed Invite/Accept, approved on-demand STUN, and temporary automatic port mapping may be used. A third PRNL peer may be an optional temporary coordinator. Measure separately:

- peer-only Cold Direct;
- optional coordinator-assisted signaling and subsequent Direct;
- whether Direct survives coordinator disconnection;
- Relay-assisted signaling versus final Relayed data path.

A public listener or research VPS result is a control, never evidence of private-to-private traversal. Do not weaken authentication, consent, candidate provenance, resource budgets, encryption, or endpoint policy to improve a result. WebRTC is an additive option only if it fits this architecture and demonstrates incremental authenticated Core reachability.

## Validation and artifacts

- Focused regression: `GOMAXPROCS=1 GOMEMLIMIT=850MiB go test -p 1 -tags pornaul_lab -run '^TestLabWebRTCSignalBindsExpectedIdentityAndCandidatePolicy$' -count=1 ./internal/node` — PASS. Covers signer/expected-identity mismatch, signed description tampering, and candidate outside the fixture allowlist.
- The lab worker and bounded isolated scenarios were built/run with the existing task-owned rootless namespace launcher. Both NAT directions passed on the EIM/EIM APDF/APDF profile; packet capture and cleanup passed.
- `lab/cli.py` syntax validation passed with Python AST parsing (`python3 -B`); changed Go test source was formatted with `gofmt`.
- Test-only lab binary: `lab/artifacts/pornaul-lab`, SHA-256 `e24eba1f44710bedbe294e3c546d6fe47d543eb5440ac41213b2863377435017`; embedded revision `2a4c27cea5f8c63d9f5c1fdc8d07282463ffe86a`, `vcs.modified=true` because this is an experimental test build.
- Test binary: `/var/tmp/prnl-webrtc-lab/node.test`, SHA-256 `96e63d6b8bf700c0b1a57f8897c76b654fd801caca4f8cbb88cd5208e023e474`.
- No production Go source changed. Full Go suite, Race, vet, Linux/Windows standard builds, WAN, and physical Windows runtime were not run; they are not presented as passes.
- No dependency or `THIRD_PARTY_NOTICES.md` change.

## Recommendation and remaining limits

Keep the current result as a test-only POC and defer production integration. Reopen only for a bounded, matched experiment that carries SDP/candidate signaling through the approved Invite/optional-coordinator lifecycle and demonstrates additional authenticated Core Direct on a private-to-private profile where the existing Core path does not succeed. Any coordinator path must remain optional, and Direct must be tested after coordinator disconnect. If no such gain is demonstrated, WebRTC remains a specialized optional transport, not a general Genesis solution.

See [NAT.7, NAT.7.2 and Grand Challenge](../roadmap.md), [NAT-PROB-018](../NAT_PROBLEM_KNOWLEDGE_BASE.md#nat-prob-018--webrtc-direct-needs-a-reachable-listener-private-peer-pion-poc-is-not-core-connectivity), and [`lab/README.md`](../../lab/README.md).
