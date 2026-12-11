# PRNL Connect Handoff

## Current task — NAT.6.0 research integration (complete)

**Result:** accepted NAT.6.0 evidence and the approved NAT.6.1–NAT.6.6 plan are recorded in PROJECT_CONTEXT and both roadmaps. The documentation checkpoint is published on the feature branch and fast-forwarded to main; local and remote main match. NAT.6.1 implementation has not started.

**Feature ref:** `feature/nat-6-0-cold-genesis-investigation`; accepted research checkpoint `b6f5d7f3c4dc978f4bf4c8b584bd9fa2af425a3a` is preserved in its history. The integration is documentation-only and changes no production source or dependency.

**NAT.6 sequence:** .1 Shared Socket Dispatcher; .2 ICE Connectivity Engine; .3 ICE-assisted QUIC Genesis; .4 Adaptive Mapping & Candidate Discovery; .5 Independent WebRTC Transport, conditional on research evidence; .6 Integration, NAT↔NAT and WAN Validation.

**Invariants:** one controlled dispatcher owns shared UDP reads; PRNL STUN and ICE have no competing readers. Preserve libp2p authentication and Invite proof. Analyze stable and changing mappings separately; ICE is not a universal mapping-mismatch fix. TURN, Relay, VPS, and external centralized services are not mandatory. Do not weaken security.

**Validation:** documentation diff check and Graphify freshness only. No Go tests, builds, WAN or additional experiments were run. Freeze tags and Data Plane refs are unchanged. No force-push or release.

See [`docs/reports/nat-6-0-cold-genesis-root-cause.md`](docs/reports/nat-6-0-cold-genesis-root-cause.md), [`PROJECT_CONTEXT.md`](PROJECT_CONTEXT.md), and [`docs/roadmap.md`](docs/roadmap.md) for the evidence and roadmap.
