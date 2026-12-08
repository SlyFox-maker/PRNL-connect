# Peer-assisted Genesis — Arch Final Validation

Date: 2026-12-08

## Checkpoint and workspace

Validation ran in `/home/sly/PRNL Connect-validation-8587790` on Arch Linux
6.18.60 x86_64, Go `go1.27.3-X:nodwarf5 linux/amd64`. The local branch
`validation/peer-assisted-genesis` started at
`85877904a878b437c2fe49211125e32981b7c21d`, the fetched
`origin/feature/peer-assisted-genesis` checkpoint. Its direct parent is
`dd60308f0035a68c5185ffcb468b6b026e66a644`, the fetched
`origin/fix/asymmetric-genesis` checkpoint. The ancestry check passed.

At task start, the source worktree was clean and the stash list was empty. The
validation worktree and branch are separate from the preserved source worktree.
No branch, stash, user profile, identity, registry, persistent Go cache or
unrelated artifact was removed. The local Data Plane checkpoints remain:

| Local branch | Commit |
| --- | --- |
| `data-plane-v0.6.1-research` | `5b0a219971d4719c217e8dcc8800c9dac8b7a875` |
| `feature/v0.6.2-modular-dataplane-xray-poc` | `d0fc766a04cdf4eb2ba347dbc1d3d9dc06719d6a` |
| `feature/v0.6.3-symmetric-xray-runtime` | `79c2159ce614a531a67c606a310d3f7f9db41082` |

All refs and tags were refreshed with `git fetch --all --tags` (without prune).
No merge, push, tag or release was performed.

## Deferred integration scenario

`TestInteractiveV3DirectBudgetFallsBackToRelay` is a local two-node integration
regression using a test Relay. It creates a signed diagnostic Invite and signed
Accept through the v3 constructors, production import/accept APIs and proof
protocol. The test denies the loopback Direct route, verifies five worker Direct
attempt events, then verifies the sixth session-budget call establishes an
authenticated Relay-only connection. It imports the signed Accept after the
transport is established and verifies v3 session proof, Control, Ping and Chat.
Recovery is held by test-only session fixtures until the worker completes, so a
background recovery route cannot be mistaken for the v3 fallback.

The candidate validator correctly rejects private Relay circuit hints in signed
v3 state. To keep the test local and avoid publishing a private circuit route,
the actual loopback Relay hint is added only to the internal worker fixture after
the signed protocol data has been accepted. The Invite, Accept, transcript and
proof all use normal production validation. No production behavior or security
policy was changed.

## Validation results

All commands ran sequentially with `GOMAXPROCS=1`, `-p 1`, the persistent Go
cache at `/home/sly/.cache/go-build`, and module cache at `/home/sly/go/pkg/mod`.
Task-owned temporary Go build files were directed to
`/home/sly/.cache/prnl-validation-8587790/go-tmp`. Disk free space was checked
before resource-intensive commands; the root filesystem retained about 20 GiB.
Available RAM ranged from about 0.75 to 1.8 GiB during the gates. Go heap limits
were 500–600 MiB; swap usage peaked below 6.5 GiB of 9 GiB.

The node regression expression was
`'^(TestInteractiveV3.*|TestPeerAssistedGenesis.*|TestPeerAssistedObservation.*|TestPeerAssistedQUIC.*|TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure|TestCoordinatorRejectionRechecksAfterMaterialTargetHintChange|TestIdentifyQUICObservationBecomesUnverifiedCoordinationHint)$'`.

- Full v3, asymmetric Genesis, peer-assisted Genesis/observation, endpoint
  reuse, cancellation, freshness and coordination regressions — PASS, 38.904 s:
  `GOMAXPROCS=1 GOMEMLIMIT=600MiB GOTMPDIR=/home/sly/.cache/prnl-validation-8587790/go-tmp TMPDIR=/home/sly/.cache/prnl-validation-8587790/tmp go test -p 1 ./internal/node -run '^(TestInteractiveV3.*|TestPeerAssistedGenesis.*|TestPeerAssistedObservation.*|TestPeerAssistedQUIC.*|TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure|TestCoordinatorRejectionRechecksAfterMaterialTargetHintChange|TestIdentifyQUICObservationBecomesUnverifiedCoordinationHint)$' -count=1 -timeout 420s`
- Coordination package bounds, deadlines, cancellation, concurrency and request
  limits — PASS, 1.348 s:
  `GOMAXPROCS=1 GOMEMLIMIT=600MiB GOTMPDIR=/home/sly/.cache/prnl-validation-8587790/go-tmp TMPDIR=/home/sly/.cache/prnl-validation-8587790/tmp go test -p 1 ./internal/coordination -count=1 -timeout 180s`
- Full Direct-budget-to-Relay v3 integration regression — PASS, 15.335 s:
  `GOMAXPROCS=1 GOMEMLIMIT=600MiB GOTMPDIR=/home/sly/.cache/prnl-validation-8587790/go-tmp TMPDIR=/home/sly/.cache/prnl-validation-8587790/tmp go test -p 1 ./internal/node -run '^TestInteractiveV3DirectBudgetFallsBackToRelay$' -count=1 -timeout 90s`
- Targeted Race Detector for the node regression set — PASS, 45.450 s:
  `GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-validation-8587790/go-tmp TMPDIR=/home/sly/.cache/prnl-validation-8587790/tmp go test -race -p 1 ./internal/node -run '^(TestInteractiveV3.*|TestPeerAssistedGenesis.*|TestPeerAssistedObservation.*|TestPeerAssistedQUIC.*|TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure|TestCoordinatorRejectionRechecksAfterMaterialTargetHintChange|TestIdentifyQUICObservationBecomesUnverifiedCoordinationHint)$' -count=1 -timeout 600s`
- Targeted coordination Race Detector — PASS, 2.698 s:
  `GOMAXPROCS=1 GOMEMLIMIT=500MiB GOTMPDIR=/home/sly/.cache/prnl-validation-8587790/go-tmp TMPDIR=/home/sly/.cache/prnl-validation-8587790/tmp go test -race -p 1 ./internal/coordination -count=1 -timeout 240s`
- Full test suite — PASS; `internal/node` 307.458 s, all packages passed:
  `GOMAXPROCS=1 GOMEMLIMIT=550MiB GOTMPDIR=/home/sly/.cache/prnl-validation-8587790/go-tmp TMPDIR=/var/tmp/pv8-iDEaMj go test -p 1 ./... -count=1 -timeout 900s`
- Full vet — PASS:
  `GOMAXPROCS=1 GOMEMLIMIT=550MiB GOTMPDIR=/home/sly/.cache/prnl-validation-8587790/go-tmp TMPDIR=/var/tmp/pv8-iDEaMj go vet -p 1 ./...`
- Linux amd64 cross-build — PASS:
  `GOMAXPROCS=1 GOMEMLIMIT=550MiB GOTMPDIR=/home/sly/.cache/prnl-validation-8587790/go-tmp TMPDIR=/var/tmp/pv8-iDEaMj GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -p 1 ./...`
- Windows amd64 cross-build — PASS:
  `GOMAXPROCS=1 GOMEMLIMIT=550MiB GOTMPDIR=/home/sly/.cache/prnl-validation-8587790/go-tmp TMPDIR=/var/tmp/pv8-iDEaMj GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -p 1 ./...`
- Physical Windows runtime — NOT RUN; cross-compilation is not native runtime evidence.

The first full-suite attempt used a long temp path and failed one CLI test because
the resulting Unix socket path was 104 bytes. The test's normal behavior is to
reject paths beyond the platform socket limit. The exact test passed with a
shorter disk-backed task temp directory, and the subsequent complete suite passed.
No production change was needed.

`PRNL_THROUGHPUT_WAN_AGENT` was not enabled. The opt-in WAN worker and research
throughput suites remained skipped. No WAN, SSH or external probe was run.

## Graphify

Graphify was restored in the validation worktree with the project-scoped builder
only. `python -B scripts/graphify_project.py --check`, `build`, and the final
`--freshness` passed. The scoped graph query was run with
`GRAPHIFY_QUERY_LOG_DISABLE=1`. The generated `graphify-out/graph.html` exists
and is a non-empty HTML document. Graphify remains a local development aid and
is not a runtime dependency.

The graph counts and exact output sizes were recorded after the final rebuild in
the task completion record; no Graphify-generated files are committed.

## Readiness

**Connectivity Core: READY FOR INTEGRATION REVIEW.** The asymmetric v3 fixes,
peer-assisted introduction/endpoint reuse, Direct-budget-to-Relay fallback,
targeted concurrency checks and full Arch/Linux suite are validated at the
published `8587790` checkpoint plus the local test-only regression in this
worktree. The original stage reports remain the source for their Windows-stage
scope and limits; this report closes the Arch validation gates they deferred.

This is local integration readiness, not WAN/NAT generalization, native Windows
runtime validation, merge approval or release approval. Do not continue Data
Plane v0.6 or Advanced Adaptive NAT Traversal Research until separately
authorized.
