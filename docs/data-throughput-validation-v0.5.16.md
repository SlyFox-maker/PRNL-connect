# v0.5.16 — Data Throughput & Stress Validation

**Status:** development-only research checkpoint. The Connectivity Core version remains `0.5.15`; this stage adds test-only Linux harnesses and documentation. It does not change production networking behavior or dependencies.

## Scope and method

- Baseline source: `90423597f3ef2e54545ca05ffd6fe40d71f46cae` on `feature/data-throughput-validation`.
- Local measurements ran on Linux amd64 with Go `go1.27.3-X:nodwarf5`. Each test creates temporary Core identities and registries and reuses the normal libp2p host, stream, Ping, Control, and Chat APIs.
- The opt-in harness is Linux-only and exists only in `_test.go`. It streams deterministic 64 KiB chunks, uses bounded memory, and verifies the receiver byte count and SHA-256 acknowledgement. The transfer protocol is never registered in production binaries.
- Resource-sensitive commands used `GOMAXPROCS=1`, `GOMEMLIMIT=384MiB`, and `go test -p 1`. No Go cache was moved or cleared. No production default or libp2p resource limit was changed.
- The local direct and Relay measurements below are loopback results. They are not WAN throughput, VPN/Data Plane performance, or estimates of Internet performance.
- The machine-readable, sanitized measurements are in [data-throughput-validation-v0.5.16.jsonl](data-throughput-validation-v0.5.16.jsonl). It omits Peer IDs, addresses, paths, credentials, identity material, and raw network errors.

## Baseline

One fresh-pair sample was taken before a 1 MiB sanity transfer for each transport. Process memory and goroutines are for the Go test process; connection and stream counts are aggregated across the two local hosts. Ping is a single sample, not a latency distribution.

| Transport | Ping RTT | RSS | Go heap allocated | Goroutines | FDs | Host connections / streams |
|---|---:|---:|---:|---:|---:|---:|
| TCP | 4.528 ms | 31.6 MiB | 2.63 MiB | 131 | 11 | 2 / 6 |
| QUIC v1 | 2.392 ms | 33.7 MiB | 3.22 MiB | 138 | 9 | 2 / 6 |

The process CPU counter was 0.042556 s for the TCP sample and 0.081391 s for QUIC at baseline. It is cumulative process CPU time, not a CPU utilization percentage.

## Direct loopback throughput

Every completed transfer matched the expected byte count and SHA-256 acknowledgement.

| Transport | Payload | Duration | Useful throughput | Result |
|---|---:|---:|---:|---|
| TCP | 1 MiB | 5 ms | 174.42 MiB/s | verified |
| TCP | 10 MiB | 40 ms | 246.31 MiB/s | verified |
| TCP | 50 MiB | 204 ms | 244.90 MiB/s | verified |
| TCP | 100 MiB | 407 ms | 245.41 MiB/s | verified |
| TCP | 500 MiB | 2,091 ms | 239.02 MiB/s | verified |
| TCP | 1 GiB | 4,222 ms | 242.49 MiB/s | verified |
| QUIC v1 | 1 MiB | 10 ms | 99.64 MiB/s | verified |
| QUIC v1 | 10 MiB | 77 ms | 128.79 MiB/s | verified |
| QUIC v1 | 50 MiB | 373 ms | 133.75 MiB/s | verified |
| QUIC v1 | 100 MiB | 703 ms | 142.24 MiB/s | verified |
| QUIC v1 | 500 MiB | 3,660 ms | 136.61 MiB/s | verified |
| QUIC v1 | 1 GiB | 7,540 ms | 135.80 MiB/s | verified |

The highest observed values were 246.31 MiB/s for TCP and 142.24 MiB/s for QUIC v1. Small-payload results are particularly sensitive to startup and timer granularity. The 1 GiB tests used streaming buffers rather than allocating the payload in memory.

## Concurrent streams

Each concurrency point used the same total payload of 10 MiB. Fairness is Jain's index over per-stream measured rates; it is not a network-wide scheduling guarantee.

| Transport | Streams | Aggregate throughput | Jain fairness | Result |
|---|---:|---:|---:|---|
| TCP | 1 | 227.95 MiB/s | 1.000 | complete, verified |
| TCP | 5 | 223.12 MiB/s | 1.000 | complete, verified |
| TCP | 10 | 210.39 MiB/s | 0.999 | complete, verified |
| TCP | 25 | 201.73 MiB/s | 0.997 | complete, verified |
| TCP | 50 | 193.39 MiB/s | 0.987 | complete, verified |
| TCP | 100 | 152.18 MiB/s | 0.993 | complete, verified |
| QUIC v1 | 1 | 135.00 MiB/s | 1.000 | complete, verified |
| QUIC v1 | 5 | 98.26 MiB/s | 0.908 | complete, verified |
| QUIC v1 | 10 | 113.01 MiB/s | 0.972 | complete, verified |
| QUIC v1 | 25 | 106.04 MiB/s | 0.987 | complete, verified |
| QUIC v1 | 50 | 94.20 MiB/s | 0.994 | complete, verified |
| QUIC v1 | 100 | 92.10 MiB/s | 0.646 | resource limit; incomplete |

At 100 QUIC streams, 7,025,479 bytes were written before libp2p returned stream resource-limit code `0x1002`; the 10 MiB aggregate was not completed and the transfer was not verified. The test traced this code to libp2p's normal stream/resource-manager admission path. This is an observed default capacity limit, not evidence of data corruption or a Pornaul defect. No limits were relaxed.

## Bidirectional, multi-peer, and Control Plane under load

| Scenario | TCP | QUIC v1 | Outcome |
|---|---:|---:|---|
| Bidirectional, 10 MiB each way | 237.38 MiB/s aggregate | 131.62 MiB/s aggregate | Both directions verified |
| One 100 MiB transfer with Ping, Control and Chat | 243.64 MiB/s; Ping 10.897 ms | 133.60 MiB/s; Ping 3.797 ms | Ping, Control state and acknowledged Chat succeeded during transfer |
| Two simultaneous senders, 10 MiB each, one receiver | 185.98 MiB/s aggregate | — | Both sender byte counts verified |

These are small local multi-Core scenarios, not a claim about fairness or capacity under many Internet peers.

## Circuit Relay v2

The local A → B (Relay) → C test confirmed a relayed connection with Direct A–C denied. Ping and Control succeeded. It used the installed defaults: 131,072 circuit bytes and 120 seconds. The tests transferred 32 KiB and 64 KiB with valid acknowledgements. At a 128 KiB payload, framing overhead reached the configured byte cap and the circuit closed before a verified acknowledgement; this was recorded as a limit, not success.

Immediately after the limit case, the aggregate test-process snapshot changed from 6 to 5 host connections and from 15 to 12 streams; FDs remained 14 and goroutines changed from 209 to 205. The circuit connection was released. The remaining connections and streams belong to the three local Core hosts and their control/background activity; the snapshot does not claim every host resource became zero.

## Recovery under load

| Failure | Repeated recovery observations | Outcome |
|---|---:|---|
| Test child process killed during 50 MiB transfer | 7.262 s and 6.511 s | Interrupted stream failed without a success acknowledgement; same Peer ID returned; Ping, Control and a new verified 1 MiB transfer succeeded |
| Graceful Core shutdown during 50 MiB transfer | 250 ms | Interrupted stream failed; same identity recovered; Ping, Control and a new verified 1 MiB transfer succeeded |

These are loopback Recovery measurements. No automatic continuation of an interrupted stream was implemented or tested.

## Sustained load and resource release

A 10-minute TCP run used a 10 ms delay per 64 KiB receiver chunk. This intentionally bounded the test to about 6 MiB/s; it is a stability run, not a maximum-throughput run.

- Duration: 601.373 s.
- Verified payload: 3,743,416,320 bytes (3,570 MiB; about 3.49 GiB).
- Average: 5.94 MiB/s.
- Ping, Control, and acknowledged Chat checks succeeded once per minute.
- Peak snapshot: RSS 37.3 MiB, allocated Go heap 5.33 MiB, 128 goroutines, 11 FDs, 2 host connections and 7 streams.
- After Core shutdown and `runtime.GC`: 2 goroutines, 7 FDs, 0 host connections, 0 streams, and 2.26 MiB allocated heap. RSS remained 37.3 MiB, consistent with Go/runtime memory retention; this single run does not by itself prove a leak or prove the absence of one.

No unbounded resource growth was observed in this one controlled run.

## Final WAN verification: Arch ↔ Pornaul VM

This bounded follow-up used only Arch and Pornaul VM with fresh task-owned profiles, Relay/mapping/Hole Punching disabled, Russian External STUN denied, and a test-local Cloudflare-only catalog. VPS2, existing Core processes, and standard profiles were not used. Production source and provider policy were not changed.

### Cause of the prior no-candidate / zero-request result

The earlier WAN harness did not reproduce the successful v0.5.14.3 workflow. It called Advanced Invite generation immediately after Core startup on both agents with short contexts, instead of creating an Interactive Invite v2 on one side, accepting it on the other, and importing the signed Accept. The initial reachability poll can report the first network generation and calls `externalSTUN.invalidateNetwork()`, which cancels an external fallback already in flight. The External STUN request counter increments only after provider DNS resolution and socket selection, immediately before `Probe`; cancellation earlier in that lifecycle therefore legitimately leaves the counter at zero. A bounded immediate-start reproduction produced `context-canceled` and the `external-stun-cancelled` event. This accounts for the zero count as a harness/startup race, rather than evidence that Cloudflare timed out or that Russian-network UDP was blocked.

The test-only harness now waits until the network monitor is active, a generation is established, and that generation remains stable for 500 ms. With that baseline, Cloudflare-only fallback completed and produced one `external-stun` IPv4/QUIC v1 invitation candidate on each of two clean Arch profiles. The result remained `observed-unverified`; global, IPv4, and IPv6 reachability remained Unknown. This is not proof of inbound reachability. A responder started before the invite can still hit the same startup race if its `AcceptInteractiveInviteV2` candidate collection begins before its own initial network baseline; the fixed test harness waits for that baseline on both roles.

### Comparison with the successful v0.5.14.3 WAN run

The accepted [v0.5.14.3 report](p2p-chat-v0.5.14.3.md) records Arch creating an Interactive Invite v2, Pornaul VM accepting it, and Arch importing the Accept. That run established a Direct IPv4 QUIC connection after about 47 seconds; Control validation, Ping, and acknowledged application messages worked in both directions. It used two invitation-file exchanges. The exact candidate selected for the successful dial was not captured in that earlier run.

The v0.5.16 follow-up used the same one-initiator/one-responder Interactive Invite v2 shape and delivered a 1,516-byte invite file whose SHA-256 matched on the VM. The VM's parser reported only the sanitized class `other`; the harness did not retain the parser's exact validation error. No Accept was returned. Because the byte-identical invite self-parsed on the issuer, but the exact remote rejection was not captured, the reason for this specific rejection is **INCONCLUSIVE**. No further WAN retry was made. This is the remaining harness evidence gap; it is not grounds to infer a production invite defect.

### WAN outcome and traffic budget

- Recorded external STUN probes: 3 total across the bounded attempts, all to Cloudflare; one was canceled during startup invalidation and two returned observations. No Russian or optional provider was queried. After authenticated P2P connection: not applicable, because no connection was established.
- Candidate offered in the final invite: one Cloudflare-derived, observed-unverified IPv4/QUIC v1 hint. The remote parser rejected the invite before the candidate could be used; no candidate dial was observed.
- Direct/Relay, Control, Ping, and file-transfer outcomes: no authenticated connection; therefore no Direct or Relay path, no Control sync/Ping result, and no transfer in either direction.
- Requested 1, 10, 50, and 100 MiB transfer sizes were not attempted. P2P payload was 0 bytes, SHA-256 transfer checks and WAN throughput/RTT/resource measurements are unavailable. No 100 MiB transfer was started.
- One test-only worker binary (41,385,005 bytes) was copied over SSH for setup. Setup/control traffic is not P2P throughput. No VPS2, firewall, route, or router changes were made.

The WAN result is **INCONCLUSIVE**, not a throughput pass. The 500 MiB P2P budget was not approached; the observed P2P payload was zero. The test-only harness writes machine-readable status before exiting, so the Go test process's exit code is not evidence that a WAN connection succeeded.

## QUIC 100-stream resource-limit diagnosis

A focused rerun of only the previously failing 100-stream QUIC case recorded `0x1002` while using the installed libp2p v0.50.0 defaults. The effective inbound stream limit for one protocol/peer scope was 67; the sampled protocol scope reached 67, while peer and system scopes reached 102. The associated protocol/peer memory limit was 16,777,219 bytes; sampled protocol memory was 0 and sampled peer/system memory was 786,432 bytes. These samples are well below the memory limit, while the protocol stream count exactly reaches its effective cap.

In the pinned libp2p source, `core/network/mux.go` defines `0x1002` as `StreamResourceLimitExceeded`; `p2p/host/basic/basic_host.go` resets with this code when `SetProtocol` cannot allocate the protocol scope, and `p2p/net/swarm/swarm_conn.go` uses the same code when the inbound stream scope cannot be opened. `p2p/host/resource-manager/limit_defaults.go` sets the protocol/peer base inbound limit to 64 streams plus a memory-scaled increase. The evidence points to the per-protocol/per-peer inbound stream cap being exhausted, not memory pressure. The error code is generic and does not independently encode the failed resource; the scope counters and effective limit are the attribution evidence. No resource limits were changed.

## Validation commands and status

The opt-in harness requires `PRNL_THROUGHPUT_RESEARCH=1`; the 10-minute case additionally requires `PRNL_THROUGHPUT_SUSTAINED=1`. It is skipped by ordinary test runs unless explicitly enabled.

Commands executed for final focused checks:

```sh
GOMAXPROCS=1 GOMEMLIMIT=384MiB PRNL_THROUGHPUT_RESEARCH=1 \
  PRNL_THROUGHPUT_RESULTS=/tmp/prnl-relay-result.jsonl \
  go test -p 1 -count=1 ./internal/node -run '^TestDataThroughputRelayResearch$'

GOMAXPROCS=1 GOMEMLIMIT=384MiB PRNL_THROUGHPUT_RESEARCH=1 \
  PRNL_THROUGHPUT_MAX_MIB=1 PRNL_THROUGHPUT_ONLY_SIZE_MIB=1 \
  PRNL_THROUGHPUT_RESULTS=/tmp/prnl-baseline-result.jsonl \
  go test -p 1 -count=1 ./internal/node -run '^TestDataThroughputResearch$'
```

The complete direct/concurrency matrix, multi-peer, Recovery, and 10-minute sustained scenarios were run earlier in the same stage with the corresponding opt-in environment variables; their normalized results are in the JSONL artifact. The WAN setup was attempted with the test-only agent and did not reach data transfer.

Final checks passed:

```sh
GOMAXPROCS=1 GOMEMLIMIT=384MiB go test -p 1 -count=1 ./...
GOMAXPROCS=1 GOMEMLIMIT=384MiB go vet -p 1 ./...
git diff --cached --check
```

The full suite passed, including `internal/node` in 268.307 s; `go vet` and the staged diff check passed. No production binary or Windows cross-build was needed because runtime source and dependencies did not change. The research harness is Linux-only; Windows runtime and throughput are not established.

For this final WAN follow-up, the modified test-only harness was formatted, compiled once as a test binary with `go test -c -p 1`, and the focused `TestThroughputQUIC100StreamLimitDiagnostic` passed. The test binary ran only that diagnostic (0.18 s). Full suite, `go vet`, and cross-builds were not repeated because production runtime source/dependencies were unchanged and those stage checks had already passed. `git diff --check` is part of the final checkpoint gate below.

## Findings and limitations

- No confirmed production Connectivity Core defect was found by these measurements.
- The QUIC 100-stream result is the effective per-protocol/per-peer libp2p resource-manager stream cap; memory was far below the measured memory allowance. Relay 128 KiB is the configured circuit data cap including protocol framing.
- All reported throughput figures are local loopback. The WAN harness startup race is understood, but the final Interactive Invite was rejected remotely with an unretained exact parser reason. WAN connectivity and TCP/QUIC throughput therefore remain unmeasured.
- Results depend on one Arch machine, Go build, CPU, and current library version. They are not user-facing speed guarantees or Xray/Data Plane estimates.
- v0.6 readiness is limited to having a repeatable test-only stream baseline. Any Data Plane still needs its own transport/session, authorization, resource, recovery, and WAN validation design. v0.6/Xray was not started.
