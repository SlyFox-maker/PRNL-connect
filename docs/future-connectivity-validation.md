# Future Connectivity Validation Plan — v0.5.13

**Status:** planned validation only. No network test, SSH session, gateway request, build, or stress test was run for this plan. Local simulations and real WAN results must remain separately reported.

## Test artifacts and safety boundary

For every run record: source commit, binary SHA-256 on each machine, app version, OS/kernel, profile name (never key contents), Peer ID suffix, UTC/client-local start/end, transport, IP family, exact network role, whether the connection is direct or relayed, tracer-confirmed DCUtR result, Ping RTT, and redacted diagnostics. Use the same binary hash on all participants in a given scenario. Do not run the same profile/identity concurrently.

Use only the authorized Arch host, Pornaul VM, VPS2, and any explicitly authorized physical Windows test device. Keep existing profiles and identities. Do not open ports, alter firewalls, router settings, SSH or routes, scan address ranges, create mappings during automated tests, or probe third-party peers. A user-authorized manual finite mapping check is a separate scenario and must identify the exact gateway before it begins.

Before a resource-heavy test, follow AGENTS.md disk/RAM/swap/tmpfs gates, reuse persistent Go caches, and limit parallelism. This document itself does not call for builds or test runs.

## Phase 0 — source and local regression gate

1. Record `git rev-parse HEAD` and the exact dependency versions from go.mod.
2. Run only the relevant unit/integration tests changed by the candidate; then the full suite once at the end of an implementation stage.
3. Use controlled clocks for freshness, retry, and mapping expiry. Use fake AutoNAT event providers and fake gateway implementations; assert tests never invoke production gateway discovery or send UDP packets to a LAN gateway.
4. For DCUtR, inspect the existing test setup and require a relayed connection and no prior direct connection; record tracer events. Keep current assertions and timeout until a measured reason supports a change.
5. For address ranking, permute insertion order and ensure deterministic retained candidates; include IPv4/IPv6, TCP/QUIC, active, confirmed, observed, relay and historical candidates.
6. Include cancellation and race tests only for changed shared state; run the long circuit recovery test when the lifecycle code changes, not on unrelated documentation work.

Local pass criteria validate state machines and resource bounds only. They do not validate WAN reachability.

## Phase 1 — identical three-machine baseline

1. Build one candidate binary per target OS from the same source commit, verify the checksum, and deploy it under a distinct filename while preserving the prior binary. Do not overwrite a running process or user data.
2. Start Arch, VM and VPS2 with their existing profiles. Record Peer ID, actual TCP/UDP listening ports, network generation, address provenance, profile identity reuse and startup time.
3. Confirm all connections by authenticated libp2p connection state, not saved registry lines. Check DHT/Discovery, Control revision and Ping.
4. Capture Overview and redacted status snapshots at a fixed cadence. Each node should report which peer it sees, the active connection type, transport/family and address source.
5. Stop only the tested PRNL process for the next planned lifecycle transition; do not touch unrelated services.

This baseline first answers whether all machines are running one version. It prevents mixing source differences with network behavior.

## Phase 2 — reachability and address observations

1. On the public VPS, record the separate AutoNAT v1 global event and AutoNAT v2 result per address/family. A successful outbound session to the VPS is not an inbound test.
2. On Arch and VM, record v1 global and v2 per-address results independently, including unknown/unreachable and evidence age/generation.
3. Leave processes running long enough to cross at least one reconciliation interval; for freshness behavior, observe beyond the 30-minute local TTL and capture whether a current result refreshes or becomes stale. Do not force reachability.
4. Record Identify observations separately from confirmed addresses. In a three-peer topology, note observed-address observer diversity and whether libp2p's four-observer activation threshold is met. Do not lower it.
5. Compare Control State advertised endpoints with each peer's local snapshot. Confirm loopback/private/Docker/LAN endpoints are not represented as confirmed public addresses.
6. Repeat IPv4 and IPv6 evidence separately. Global IPv6 outbound from Arch is a candidate fact; use an external authenticated dial to test ingress. Test Arch↔VPS2 even if VM has no usable IPv6.

## Phase 3 — Distributed STUN and Relay lifecycle

1. Capture initial policy reason and current eligible address set on each participant before any activation event.
2. Observe the public VPS under normal Auto policy. Record AutoNAT confirmation, STUN provider readiness and Relay policy gate independently. Do not toggle Enabled as evidence for Auto policy.
3. Once a candidate legitimately becomes eligible, verify STUN request and response over the existing shared UDP socket, provider identity, socket generation, endpoint and RTT. Keep observed endpoints unverified unless AutoNAT confirms the exact address.
4. For Relay, record role policy, service-ready state, resource limits, reservation count, advertised public relay path, actual circuit count and events. A role label alone is not an active reservation.
5. Verify AutoRelay client reservation independently of local Relay service role. Test a peer denied a local reservation making an outgoing circuit through another participant.
6. Let one finite reservation expire under controlled policy; observe renewal and cleanup. Check existing circuits and resource counters before/after. Do not raise limits to make the test pass.
7. If Auto refuses service, record the exact gate reason; do not force the node public or edit the policy during this test.

## Phase 4 — Coordination and DCUtR

### Coordination

1. Start A and B connected to C. Confirm C is simultaneously connected to both at the exact request time.
2. Capture each candidate's source, family, transport, age, socket/generation, validation outcome and sanitized rejection reason. Never copy raw local IPs into a public report.
3. Run one coordination request. Capture requester, selected coordinator, coordinator-target precondition, selected candidates, session outcome, and whether a direct authenticated connection formed.
4. Stop the selected coordinator while retaining an alternate eligible coordinator, then repeat and observe bounded failover. Do not assert failover when no connected peer can reach the target.
5. Confirm a request rejected before session creation increments the rejection counter separately from an established session failure.

### DCUtR

1. Ensure A↔B start without a direct connection and have a valid relayed A↔B path. Record reservation and circuit readiness on both endpoints.
2. Capture Identify candidate exchange, DCUtR start, tracer attempt, direct dial result and final connection inventory. A Direct connection without tracer success is ordinary direct dial, not confirmed DCUtR.
3. Run direct fast-path separately to verify it does not falsely increment hole-punch success when the peer was already connected.
4. On failure, classify setup-not-started, CONNECT-stream reset, stale/missing candidate, native dial backoff, black-hole detection, direct attempt failure or success. Keep the relay fallback active.
5. Repeat serially and inspect resources after teardown. Keep the known intermittent integration test issue as a release blocker until its trigger is repeatably understood.

## Phase 5 — restart and autonomous recovery

Run each case separately using existing profiles and preserve exact timestamps:

1. Restart Arch while VM and VPS2 remain online.
2. Restart VM while Arch and VPS2 remain online.
3. Stop VPS2 while Arch and VM remain connected; record whether existing A↔B direct/relay sessions persist.
4. Briefly stop both ordinary peers while VPS2 remains online, then start both.
5. In a separate window, stop VPS2 while both ordinary peers are offline, then start only one peer, followed by the second.
6. Allow enough real time for mappings to expire; do not claim mapping expiry unless observed/controlled. Compare reconnect with a currently available relay/entry point.
7. Cause an ordinary user-controlled Wi-Fi/network change only with user present; do not alter route/firewall settings. Record local generation, old address stale event, fresh AutoNAT/STUN, mapping refresh and authenticated path.
8. Observe a network switch without manual `connect`, `ping` or `coordinate` command. Attribute the successful path to direct Recovery, DHT FindPeer, Coordination, AutoRelay, Relay circuit or DCUtR tracer event.
9. Record app-level retry timer and typed libp2p error. Never reset native dial backoff to force a result.

If all known participants and relays are offline, old endpoints are stale, and no external signal contains a current address, “waiting for a reachable entry point or fresh address” is the correct result.

## Phase 6 — NAT behavior and PCP

### PCP capability

1. First test only a fake gateway in automated tests, with no production gateway discovery callable.
2. For any real check, obtain explicit permission for the exact gateway/network and show the requested ports, protocol, finite lease and cleanup plan before sending a request.
3. Query only the known gateway using the PCP discovery behavior defined by the protocol. Do not scan the LAN or WAN. Record exact PCP server response/error, requested and granted lifetime, external address/port, internal listener and lease expiry.
4. Verify the existing UPnP/NAT-PMP mappings are not duplicated or overwritten. Test independent inbound reachability from an authorized peer; mapping acceptance alone is not proof.
5. If PCP is absent at the upstream provider layer, stop and document `unsupported/unknown` rather than repeatedly retrying or inferring CGNAT behavior.
6. Verify lease cleanup or natural expiry and network-change refresh. Do not change router/firewall settings.

### NAT behavior profile

Use only controlled observers under one test operator with multiple public addresses/ports. Exercise a small, predeclared destination tuple matrix and bounded packet rate, separately for TCP and UDP/QUIC. Record mapping and filtering evidence independently. Do not label a user network “symmetric NAT” based on a single STUN address or peer. If controlled infrastructure is unavailable, record the relevant behavior as `unknown`.

## Phase 7 — Interactive Invite

Only after a separate format/security approval:

1. Compare current v1 connect link with a prototype signed v2 Invite/Answer in an authorized Megacable↔Sibseti scenario.
2. Record candidate count, link length, candidate age at generation/import, rejected scope reasons, import latency and external channel delay.
3. Confirm the recipient explicitly accepts before any dial; authenticate the final peer ID; verify signature does not alter the trust label of an address.
4. Test successful direct, unsuccessful direct with active relay fallback, expired link, replay, wrong Peer ID, malformed/oversized link, private candidate rejection and network change during the session.
5. Compare against the existing v1 invite plus a reachable entry peer. If v2 only duplicates known information or yields no WAN benefit, do not implement it.

## Phase 8 — Windows and long-run operational checks

1. Use a physical Windows 10/11 device and the same tested build hash/source; record architecture, OS build, firewall default state without changing it, console behavior and profile preservation.
2. Test startup, invite import, identity lock, actual TCP/UDP ports, clipboard, network-change recovery, clean shutdown and restart. A cross-compile is not runtime validation.
3. Run long-term reachability observations across at least one address refresh and one TTL boundary. Capture no more detail than needed and redact endpoints.
4. Repeat the circuit lifecycle test only after code changes to that lifecycle; retain a resource baseline after warm-up, periodic checkpoints, and full shutdown for goroutines, streams, circuits and sockets.

## Result format

For each experiment use:

| Field | Required content |
|---|---|
| Hypothesis | One falsifiable statement. |
| Build and setup | Commit/hash, versions, OS, profiles (redacted), topology and transport. |
| Preconditions | Current peers, confirmed addresses, Relay reservation/circuit state, candidate age and network generation. |
| Actions | Exact bounded steps and timing; no unrelated service changes. |
| Observation | Timestamped event sequence, counters, typed errors and authenticated connection type. |
| Result | Supported, rejected or inconclusive for this run only. |
| Confirmed cause | Only if the evidence isolates one; otherwise state unknown and list competing explanations. |
| Scope | Exact machines/networks; do not generalize to provider/NAT class. |

## Release-quality gates

- All three Linux nodes have one binary hash for a given run; Windows runtime tested separately.
- AutoNAT v1/v2 evidence and freshness are observable without forced status.
- Relay reservation, circuit, fallback and resource release are separately proven.
- DCUtR is confirmed by tracer and its intermittent test instability has a root cause and stable repeated validation.
- Coordination records target reachability and candidate filtering/failover.
- Recovery and cold join distinguish no fresh information from a dial failure.
- IPv6 and IPv4 fallback are separate results.
- No secrets, raw research credentials, identity keys or private user profile files enter Git or reports.
- Real NAT/CGNAT limitations remain scoped to tested routes; a successful VPS connection is never called NAT traversal by itself.
