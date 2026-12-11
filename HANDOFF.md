# PRNL Connect Handoff

## Current task — NAT.6.1 Shared Socket Dispatcher

**Status:** NAT.6.1 implementation and validation are complete; this work is a local-only feature checkpoint, not pushed or merged. NAT.6.2 is not started.

**Branch/worktree/base:** `feature/nat-6-1-shared-socket-dispatcher`, `/home/sly/PRNL Connect-nat61`, based on `main` checkpoint `9231d01cc6dc3a618e4da1c13331bf1b72122e89`.

**Result:** `stunservice.Dispatcher` is sole reader for each supplied libp2p shared non-QUIC packet view; QUIC demultiplexing and underlying socket ownership stay in quic-go/libp2p. It routes PRNL responses by socket+transaction, ICE requests by socket+registered username/session/generation, and ICE responses by socket+registered transaction. Logical PacketConn endpoints preserve the same local endpoint and write through the shared socket. Queues, sessions, transactions, sockets and packet sizes are bounded. Generation changes invalidate work and close stale ICE sessions. PRNL pending-result lookup was also scoped by socket+transaction. No ICE engine, candidate checklist, nomination, new Host, reader, dependency, WAN or production policy change.

**Invariants:** one reader per shared non-QUIC queue; no packet theft between QUIC demux, PRNL STUN and registered ICE contexts; unsolicited/malformed/stale packets drop; transaction registration precedes sends; queue full drops; generation change invalidates; future ICE must validate its own credentials/MESSAGE-INTEGRITY and still use libp2p Peer ID authentication plus Invite proof.

**Validation:**

- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go test -p 1 ./internal/stunservice -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go test -race -p 1 ./internal/stunservice -run 'TestDispatcher|TestICESessionAndTransactionContextCancellation|TestProbeIsInvalidatedByNetworkGenerationChange|TestPRNLResponsePendingIsScopedToSharedSocket' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go test -p 1 ./internal/node -run '^TestSharedQUICAndPRNLSTUNDispatchConcurrentlyWithoutPacketTheft$' -count=1` — PASS on final source: eight concurrent STUN probes plus authenticated Invite v4 over QUIC, proof, Control/Ping.
- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go test -p 1 ./internal/node -run '^TestInteractiveInviteRoundTripConnectsTwoNodesWithoutCoordinator/quic$' -count=1` — PASS.
- `GOMAXPROCS=1 GOMEMLIMIT=1200MiB GOPROXY=off go vet -p 1 ./internal/stunservice ./internal/node` — PASS.
- Linux and Windows/amd64 standard builds — PASS. Metadata reports `vcs.revision=9231d01cc6dc3a618e4da1c13331bf1b72122e89`, `vcs.modified=true`; physical Windows runtime NOT RUN. SHA-256 values are in the NAT.6.1 report.
- Isolated v4 Relay lab A→B — authenticated target/proof and applications PASS; local STUN observer was NOT_NEEDED. Direct-only v4 lab — local STUN exchange PASS on both peers, then bounded TIMEOUT in the approximate NAT model; no claim of direct connectivity. Lab runs preceded the final PRNL pending-map socket scoping and socket cap adjustment; targeted tests cover these narrow changes.
- Broad `go test -p 1 ./internal/stunservice ./internal/node -count=1` attempt (before final PRNL socket-scoped pending-key hardening): stunservice passed; manually interrupted the long-running node package after five minutes without output. Not a reported test failure; focused node regressions passed on final source.
- `git diff --check` — PASS.

**Docs:** `docs/reports/nat-6-1-shared-socket-dispatcher.md`, roadmap, PROJECT_CONTEXT, and this handoff updated. Graphify scope check, build, and freshness passed: 346 inputs, 5,300 nodes, 14,325 edges, 255 communities; aggregated HTML has 255 community nodes and 1,024 cross-community edges. The report itself is excluded from Graphify by the configured builder.

**Scope boundary:** no WAN, full NAT benchmark, push, merge, NAT.6.2, NAT.7, or Data Plane work. The report records evidence and limits for NAT.6.2 planning.
