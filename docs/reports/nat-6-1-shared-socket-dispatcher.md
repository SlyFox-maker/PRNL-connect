# NAT.6.1 — Shared Socket Dispatcher

**Status:** Implemented; targeted and component validation passed. This checkpoint provides a bounded packet-routing adapter for future ICE work. It does not implement ICE connectivity checks or ICE-assisted Genesis.

**Base:** `9231d01cc6dc3a618e4da1c13331bf1b72122e89`
**Branch:** `feature/nat-6-1-shared-socket-dispatcher`

## Architecture

Pinned quic-go/libp2p retains ownership of the UDP socket and QUIC demultiplexing. PRNL obtains the existing `SharedNonQUICPacketConn` view; `stunservice.Dispatcher` becomes its only reader. It does not read the raw QUIC socket and cannot consume QUIC packets.

The dispatcher exposes bounded logical `net.PacketConn` endpoints over that same socket:

- The existing PRNL STUN service receives Binding requests on its per-socket endpoint and registered Binding success/error responses by socket plus transaction ID. The service continues to check response source, transaction ID, mapped address, and observation policy.
- A future ICE engine can open a session bound to one socket, ICE username, and current network generation. Binding requests with that exact username are delivered to the session; responses are delivered only for an explicitly registered transaction on that session's socket. Duplicate usernames on a socket, unknown sessions, unregistered responses, malformed messages, stale generations, and full queues are rejected or dropped.
- Writes use the original shared socket, preserving the local endpoint and mapping. The adapter accepts only bounded, strictly parsed STUN Binding messages to valid unicast UDP endpoints.

The dispatcher does not validate ICE credentials, MESSAGE-INTEGRITY, nomination, peer identity, consent, or Invite proof. The ICE engine must validate STUN integrity and its own checklist/credentials. Successful ICE checks will not authenticate a PRNL peer; existing libp2p authentication and Invite proof remain required.

## Bounds and lifecycle

The implementation caps shared socket views at 64, concurrent ICE sessions at 16, registered transactions at 64, each PRNL queue at 64 packets, each ICE queue at 32 packets, and datagrams at 1200 bytes. Queue overflow drops and increments a bounded counter. The dispatcher owns and closes the supplied non-QUIC views; the underlying QUIC socket manager remains the transport owner.

Session and transaction registrations are cancellable. A network-generation change invalidates all old registrations and ICE sessions, wakes pending PRNL probes with `ErrNetworkGenerationChanged`, and drops queued datagrams tagged with the old generation. Shutdown closes logical endpoints and the shared views, then waits for receive readers. No additional Host, Recovery worker, listener, raw UDP reader, or dependency was added.

## Validation

All commands were run sequentially with constrained Go parallelism. The Linux and Windows binaries were built from this working tree at revision `9231d01cc6dc3a618e4da1c13331bf1b72122e89`; both report `vcs.modified=true`, as expected before checkpoint commit. SHA-256: Linux `d0e3fa084a646b3996f7bcd58e84d2e743848f70526d8688f39c9e72b16bec18`; Windows `65cd058b1ecbee6709270aca0f363afdc8de2374178b0ae5f186d587666de6e3`.

- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go test -p 1 ./internal/stunservice -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go test -p 1 ./internal/node -run '^TestSharedQUICAndPRNLSTUNDispatchConcurrentlyWithoutPacketTheft$' -count=1` — PASS on final source. The test runs concurrent local STUN probes and Invite v4 over real libp2p QUIC Hosts, verifies target authentication/proof, Control/Ping, and that all STUN transactions complete.
- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go test -p 1 ./internal/node -run '^TestInteractiveInviteRoundTripConnectsTwoNodesWithoutCoordinator/quic$' -count=1` — PASS on final source.
- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go test -p 1 ./internal/stunservice ./internal/node -count=1` — `internal/stunservice` passed; the broad `internal/node` package run (before the final PRNL socket-scoped pending-key hardening) was manually stopped after five minutes without output. This is incomplete, not a test failure. The focused Core and QUIC regressions passed on final source.
- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go test -race -p 1 ./internal/stunservice -run 'TestDispatcher|TestICESessionAndTransactionContextCancellation|TestProbeIsInvalidatedByNetworkGenerationChange|TestPRNLResponsePendingIsScopedToSharedSocket' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOPROXY=off go vet -p 1 ./internal/stunservice ./internal/node` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOPROXY=off go build -p 1 -o /var/tmp/prnl-nat61-build/pornaul-linux ./cmd/pornaul` and `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOPROXY=off go build -p 1 -o /var/tmp/prnl-nat61-build/pornaul-windows.exe ./cmd/pornaul` — PASS. Physical Windows runtime: NOT RUN.
- Isolated NAT↔NAT v4 Relay lab run — authenticated target, proof, Control, bidirectional Ping/Chat, grant flow and Relay preservation PASS. The local observer was `NOT_NEEDED` because an internal candidate was already available; this run does not count as a STUN dispatcher exercise.
- Isolated Direct-only NAT↔NAT v4 lab run — both Core local STUN observer exchanges PASS (one request per peer), followed by the expected bounded direct-connect `TIMEOUT` in this approximate topology; no authentication/proof or Relay path. This records shared-socket STUN operation, not a connectivity success or a dispatcher failure. Both lab runs were isolated, used no external network, and cleaned their namespaces. They preceded the final socket-scoped PRNL pending-key hardening and the raise of the socket-count cap from 8 to 64; these changes do not affect the tested one-socket lab path, and the changed pending-key behavior has a dedicated targeted/race regression.
- `git diff --check` — PASS.
- Graphify `--check`, `build`, and `--freshness` — PASS; CURRENT across 346 eligible inputs. Graph: 5,300 nodes, 14,325 edges, 255 communities; aggregated HTML: 255 community nodes and 1,024 cross-community edges. The NAT.6.1 report is excluded by the builder's configured scope.

## Limits and next stage

The isolated Core test and lab show that the dispatcher preserves the existing PRNL STUN path alongside QUIC and exposes a future session-scoped adapter. There is no Pion ICE engine attached, no nominated pair, and no ICE-assisted QUIC Genesis evidence. The approximate Direct-only NAT timeout is not a regression finding and is not reinterpreted as one. No WAN test or full NAT benchmark was run.

NAT.6.2 may build an ICE connectivity engine on `OpenICESession` and `RegisterTransaction`, but it must add integrity/credential checks, checklist semantics, consent, deadlines, and target authentication/proof integration. No separate reader may be introduced. NAT.6.3 and subsequent stages remain separate approvals.
