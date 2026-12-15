# HANDOFF

**Updated:** 2026-12-14 (America/Mexico_City)

## Completed stage

NAT.7.2 Final Acceptance & Main Integration is complete. Feature checkpoint `5be879953761d82b9f2b33cec9c3c05401872068` fast-forwarded `main` from `969dfa545d8aef62106cea6f7d561ed0eabaa5fb`. Corrective production source: `884e24b67badc49ef099bd4103503dcca696d1ab`. Documentation status closure is recorded in this mainline commit. NAT.8.1, release, and Freeze R3 were not started.

## Validation

- `GOMAXPROCS=1 GOMEMLIMIT=1300MiB go test -p 1 ./... -count=1`: PASS at code/test revision `e1b57694a188a940e3555decc8beac4d43e7f500`; `internal/node` 333.630 s.
- `GOMAXPROCS=1 GOMEMLIMIT=1300MiB go vet -p 1 ./...`: PASS at the same tree.
- Linux amd64 standard build: PASS; Go `go1.27.3-X:nodwarf5`; SHA-256 `e3ecf8c7c1fa444ea487eae5bea24fc6bd5a7fe94169ffcf51054d2c3beb0e93`.
- Windows amd64 cross-build: PASS; same Go version; SHA-256 `f8862a75575388b786a6f4c3b1d9e3f63403cd8cf0033b78d63058b0990c2c2b`. Both build metadata revisions are `e1b5769`, `vcs.modified=true` solely from documentation/HANDOFF changes; production Go sources are unchanged after `884e24b`. Physical Windows runtime is NOT RUN.
- Targeted lifecycle/Race and v3/v4 proof compatibility tests PASS on corrective source. Corrective-source WAN is NOT RUN.

## Confirmed delayed-session finding

In `n72c93`, both peers authenticated Direct QUIC and Control, bidirectional Ping and Chat worked. Ubuntu's initiator event proves it received and verified the signed proof response. A later valid revision at Arch restarted a second bounded worker and overwrote the completed responder state. This was a production lifecycle regression, not a UI or network failure. `884e24b` fixes proof terminal-state handling, late revision/readiness behavior, and cancellation; generic local response-write state correctly says peer receipt is unknown. No extra acknowledgement exchange was added.

## Preserved evidence limits

- WAN results are source `1424b4d`: `n72c90` Fast Path and Recovery PASS; `n72c93` delayed fallback reached authenticated Direct QUIC and application checks before the confirmed responder state regression. Explicit v6.1 controls passed both orientations. This Arch↔Ubuntu pair is NAT-to-public only.
- Keep `8f512e9`, `1424b4d`, and `884e24b` cohorts separate. Corrective-source WAN, private-to-private WAN, physical Windows runtime, and universal NAT traversal are NOT established. Individual predictor causal efficacy is not proven.
- NAT.8.1 retains the existing Self-Discovery work plus per-candidate eligibility/skip reasons, per-attempt/model attribution, actual dial initiator/transport direction, Invite session/revision correlation, Fast Path/Fallback distinction, Recovery correlation, and proof/authorization diagnostics.

## Repository state

The final docs include ROADMAP, PROJECT_CONTEXT, stage report, 70-record evidence ledger, Regression Knowledge Base and Graphify update. Local/remote main sync, feature ancestry, final cleanliness and Graphify freshness are checked in the closure report. Preserve the untracked user `.vscode/`, Freeze tags, Data Plane refs, existing worktrees, profiles and caches.
