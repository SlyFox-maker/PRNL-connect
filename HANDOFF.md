# PRNL Connect Handoff

## Current task — NAT.6.3 ICE-assisted QUIC Genesis

**Objective and result:** Add signed Invite v5 ICE signaling over unchanged v4 messages; use NAT.6.2 through the NAT.6.1 shared UDP dispatcher to nominate a path and make authenticated Direct QUIC; preserve consent, peer confirmation, v4 proof, deadlines and Direct/Coordination/Relay fallback. Implementation is **IMPLEMENTED / PARTIALLY VALIDATED**. Public↔Public and both one-sided-NAT placements passed bounded v5 Direct QUIC runs in both Invite orientations. Cold NAT↔NAT Direct did not pass on the approximate default kernel NAPT fixture. A three-Core v5 coordinator/Relay fallback passed over Relayed TCP. No confirmed production defect.

**Branch / worktree / base:** `feature/nat-6-3-ice-assisted-quic-genesis`, `/home/sly/PRNL Connect-nat63`, based on integrated `main` / `origin/main` `9f9111ea81e95b0db2a2bb664dee18d511c8957b`. No merge, push, WAN, or NAT.6.4.

**Invariants:** signed v3/v4 messages unchanged; no downgrade; explicit consent and exact Peer ID confirmation; outer v5 signature binds exact v4 transcript, ICE parameters, identities, and session; short volatile TTL and network/socket generation checks; candidate policy retained; no credentials or raw endpoints in diagnostics; ICE nomination is not authentication; QUIC uses nominated remote endpoint and existing shared socket; require libp2p Peer ID plus v4 proof; preserve bounded v4 Direct/Coordination/Relay worker.

**Evidence:** Reused ICE-engine/test-controller matrix and qualitative standalone Pion comparison from exact NAT.6.2 SHA `9f9111ea81e95b0db2a2bb664dee18d511c8957b`; do not rerun. v4 Genesis baseline and v5 records are under `/var/tmp/prnl-nat63/`. Detailed scope, sanitized facts, setup failures and limits: [`docs/reports/nat-6-3-ice-assisted-quic-genesis.md`](docs/reports/nat-6-3-ice-assisted-quic-genesis.md). Current NAT↔NAT capture saw ICE traffic but no nominated pair. v4 fallback attempted Direct and timed out. Conntrack did not map peer-candidate tuples, so exact cause remains unproven. Existing full-Core lab runner cannot apply the fixed source-port-preserving mapping fixture to dynamic Core sockets.

**Validation at current worktree:** `go test -race -p 1` targeted v5 Invite/Node/TUI/CLI PASS; full `go test -p 1 ./... -count=1` PASS (Node package 312.542 s); `go vet -p 1 ./...` PASS; Python lab suite 64 PASS; Linux standard build SHA-256 `bd9604971423125e493a9aed76e292d8c05899e2af88c31d93c8c986cb3b9433`; Windows amd64 cross-build SHA-256 `5392c0b35b0aadba718ef92aa0e7830bee76ae1e0b876b2e5cda2f2c5acc83b0`. Both embed base revision and `vcs.modified=true` for the uncommitted feature source; neither uses the lab build tag. Physical Windows runtime and WAN: NOT RUN. Full graph update/check and local checkpoint remain next.

**Task-owned processes / resources:** all lab Core runs reported cleanup PASS; no lab Core currently running. Builds/tests were sequential; final OOM counter remained 0. Outputs/captures remain outside Git under `/var/tmp/prnl-nat63`; ignored `lab/artifacts/pornaul-lab` is not tracked.

**Next action:** the local NAT.6.3 checkpoint is created and the worktree is clean. Stop here; do not start NAT.6.4 or run WAN, push, or merge without a separate authorization.
