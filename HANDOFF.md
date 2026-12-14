# PRNL Connect Handoff

## NAT.7 — closure complete

**Status:** IMPLEMENTED / PARTIALLY VALIDATED WITH KNOWN LIMITATIONS. The accepted feature checkpoint `34f338b4ce50887fee0f1802361fd9b5c8ff39bf` was fast-forward merged into `main`; production source checkpoint `56984d9b4d5e29c2434bc84f7f87bd3b570d87b7`. The feature branch was pushed and fast-forward merged; final docs and Graphify were refreshed before main publication. Do not start LAB.6 or create a release.

The unchanged production source passed full `go test -p 1 ./... -count=1`, `go vet -p 1 ./...`, targeted Race, Linux production build and Windows amd64 cross-build. Exact commands and build metadata are in [`docs/reports/nat-7-unified-connectivity-cascade.md`](docs/reports/nat-7-unified-connectivity-cascade.md). Physical Windows runtime remains NOT RUN. Do not repeat these gates without a relevant production-source change.

### Accepted outcomes and limits

- Native WebRTC Direct WAN: PASS Arch→Pornaul in one orientation; reverse orientation, WAN Recovery and automatic fallback remain untested. Private-to-private traversal is not established.
- Active hairpin: one bounded probe returned 0/2 nonce replies; result is UNKNOWN, not a negative NAT classification.
- Predictive cascade: N+1→EVM fallthrough and ICE nomination PASS on a shared socket. Full authenticated Core attribution is NOT RUN because existing standard fixtures cannot seed deterministic policy-valid observations.
- Ordinary v6.1 QUIC WAN passed both directions historically, but ICE credentials expired and bounded v4 fallback ran; predictors did not activate. This is not predictive NAT↔NAT evidence.
- Approximate kernel NAPT TIMEOUT remains unattributed evidence.

### Open work in existing stages

LAB.6 measures individual, conditional, marginal and cumulative predictor utility, strategy ordering and resource cost under matched fixed conditions. LAB.7 preserves authenticated-attribution and cascade/lifecycle regression coverage where a safe fixture permits it, and the kernel NAPT evidence. NAT.7.1 carries justified strategy improvements and applicable WRTC reverse-WAN, Recovery, fallback, private-to-private and suitable-topology hairpin validation. NAT.7.2 must handle freshness across delayed Invite/Accept, including signed candidate refresh/revision/readiness for short-lived WebRTC candidates. These are existing roadmap items; no new stage is added.

Freeze tags, Data Plane refs, user `.vscode/`, profiles, identities and unrelated worktrees remain preserved. Detailed evidence is in the NAT.7 report, [`docs/reports/research-to-production-inventory.md`](docs/reports/research-to-production-inventory.md), and [`docs/reports/connectivity-evidence.json`](docs/reports/connectivity-evidence.json).
