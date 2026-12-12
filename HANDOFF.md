# PRNL Connect Handoff

## NAT.6.5 — Practical WebRTC Validation

**Objective:** Evaluate WebRTC against the zero-configuration product goal: private-to-private connectivity for two ordinary peers, with no mandatory public listener, DNS/CA, VPS, manual network changes, centralized signaling, or Relay/TURN. Optional STUN, automatic mapping, and a temporary third PRNL peer remain distinct assistance categories.

**Branch/worktree/base:** `feature/nat-6-5-independent-webrtc`, `/home/sly/PRNL Connect-nat65`, base `2a4c27cea5f8c63d9f5c1fdc8d07282463ffe86a`.

**Current disposition:** Test-only Linux Pion DataChannel POC / PARTIALLY VALIDATED; production WebRTC integration deferred. No production Core or candidate-policy change. No incremental authenticated Core reachability demonstrated over matched Invite v5.

**Completed:** Added a `pornaul_lab && linux` Pion DataChannel test mode to the existing isolated `ice-engine-run`. It validates signed Invite v5/Accept v5 identity and existing v4 session proof over a separate Pion UDP socket, with private test-file SDP exchange and fixture-allowlisted srflx candidates. Public↔Public and both public/NAT placements passed as controls. EIM/EIM APDF/APDF private NAT↔NAT passed in both offer orientations with a controlled STUN observer, direct nominated pair, bidirectional bounded payload, packet evidence, and cleanup. Matched Core v5 passed the same topology using Direct QUIC and authenticated PRNL lifecycle. On one selected one-sided APDM/EIM model, Core timed out without nomination and Pion had one network failure plus one pre-check INCONCLUSIVE; no general cause is inferred.

**Architecture boundary:** POC is not a libp2p Host connection, Noise-authenticated Core Direct, production Invite signaling, Core Control/Ping/Chat, Recovery, or Relay path. No coordinator/Relay signaling, third peer, Direct persistence after mediator disconnect, Relay fallback, observer-free Pion, WAN, or physical Windows runtime was tested. The public research host is not a second ordinary private endpoint; public listener tests do not prove the target scenario.

**Checks on this worktree:** focused identity/signaling/candidate-policy regression passed with `GOMAXPROCS=1 GOMEMLIMIT=850MiB go test -p 1 -tags pornaul_lab -run '^TestLabWebRTCSignalBindsExpectedIdentityAndCandidatePolicy$' -count=1 ./internal/node`. `gofmt` passed for changed Go test source; `lab/cli.py` Python AST syntax check passed. Production source is unchanged, so no full Go suite, Race, vet, or cross-build was run. No WAN or Windows runtime run. `git diff --check` passed. Graphify `--check`, `build`, and `--freshness` passed; final status CURRENT, 381 inputs.

**Task artifacts:** task-owned `lab/artifacts/pornaul-lab` SHA-256 `e24eba1f44710bedbe294e3c546d6fe47d543eb5440ac41213b2863377435017`; embedded revision is the base and `vcs.modified=true` by design for this test build. Test binary `/var/tmp/prnl-webrtc-lab/node.test` SHA-256 `96e63d6b8bf700c0b1a57f8897c76b654fd801caca4f8cbb88cd5208e023e474`. No task lab processes were present at the last process check. Remove only these task-owned temporary binaries/results after confirming no run is active; preserve Go caches.

**Next:** final diff/status review and one local checkpoint. Task-owned test binaries and JSONL runs were removed after verifying no lab processes remained; Go caches were preserved. Do not push, merge, or start NAT.6.6.
