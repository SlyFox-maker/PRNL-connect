# PRNL Connect Handoff

## NAT.6.5 — Independent WebRTC Traversal

**Objective:** Determine whether pinned libp2p WebRTC or Pion WebRTC adds a secure, practical authenticated Direct path under isolated NAT conditions where existing QUIC/TCP/WSS/ICE-assisted paths fail. Integrate only if matched evidence shows useful reachability gain within the existing Core and resource/security policies.

**Expected result:** Evidence-based `IMPLEMENTED` or `RESEARCHED / DEFERRED` disposition, stage report, affected roadmap/context/knowledge entries, current Graphify, and one local checkpoint.

**Branch/base:** `feature/nat-6-5-independent-webrtc`, worktree `/home/sly/PRNL Connect-nat65`, base/checkpoint `4de1ba036aa5a7a0968a7cf29141e796f3888fb8`.

**Affected areas:** `internal/node` Host/transport setup; shared UDP dispatcher and NAT.6 ICE; pinned go-libp2p WebRTC Direct v0.50.0; Pion WebRTC v4.1.2 and ICE v4.0.10; isolated lab/harness only if a narrowly justified test seam is needed.

**Invariants:** One shared Core and authenticated persistent Peer ID; no competing UDP readers; preserve QUIC/TCP/WSS/Relay/ICE paths, Invite proof, consent, provenance, deadlines, cancellation, resource bounds and cross-platform design. No production activation of NAT.6.4.1 predictors. No mandatory public signaling, TURN, VPS, DNS, WebPKI or manual transport/port selection. No WAN/public/third-party probes.

**Minimum validation:** Confirm exact pinned APIs and socket ownership; establish a matched current-Core baseline; test only scenarios with a concrete WebRTC reachability hypothesis; separately record ICE/DTLS/SCTP, expected Peer ID, authenticated PRNL Direct, Invite proof, Control/Ping/Chat, path type and cleanup. Test-only integration must remain compile-time isolated. If production transport lifecycle changes, run targeted regressions, Race, vet, Linux/Windows builds and relevant lab scenarios per `AGENTS.md`.

**Exclusions:** NAT.6.6, NAT.7/NAT.7.2, active predictive production strategy, WAN, public probes, unrelated transport refactors, push, merge, Freeze tags, Data Plane refs, and changes to the root worktree's user-owned `.vscode/`.

**Disposition:** RESEARCHED / DEFERRED. The pinned go-libp2p v0.50.0 default transport set contains WebRTC Direct, but PRNL defaults and signed candidate policy do not advertise or accept `/webrtc-direct`. That transport requires a publicly reachable ICE-lite listener, its own exclusive UDP socket and a certificate-hash candidate; it is not private-to-private signaling. The pinned Go package lacks libp2p's private-to-private `/webrtc-signaling` flow, which uses an authenticated Relay stream. No distinct PRNL authenticated path was demonstrated, so no production integration is justified at this checkpoint.

**Completed:** Source/API and protocol research; recorded scope and deferral in `docs/reports/nat-6-5-independent-webrtc.md`, `docs/NAT_PROBLEM_KNOWLEDGE_BASE.md` (NAT-PROB-018), ROADMAP, and PROJECT_CONTEXT. Pinned library smoke passed: `GOMAXPROCS=2 GOMEMLIMIT=1100MiB go test -p 1 github.com/libp2p/go-libp2p/p2p/transport/webrtc -run '^TestTransportWebRTC_v2Dial$' -count=1` (`ok`, loopback-only, not PRNL NAT evidence). No production Go, dependency, config default, lab code, or Invite protocol changed. No PRNL lab/Core matrix, full suite, Race, vet, builds, WAN, or physical Windows runtime ran.

**Graphify:** Initial feature-worktree freshness was UNAVAILABLE because its managed graph output was absent. Scoped source review was performed against the exact pinned modules and current code; the prior main graph was CURRENT at the identical base SHA. Regenerate the branch documentation graph once after the final doc set and record freshness. If the managed output is absent, follow `scripts/graphify_project.py --check`, then build once.

**Next action:** Verify the staged documentation-only diff and create one local checkpoint. No push, merge, NAT.6.6, or changes to the root `.vscode/`.
