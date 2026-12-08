# Asymmetric genesis validation (Windows, 2026-12-07)

## Baseline and preservation

The fix branch starts at official `origin/main` dd15c46. The tree at the
annotated `connectivity-core-freeze` tag (tag object 8f08c2f) is identical to
that baseline. The previous Windows checkout was e3c8040; the investigated
connectivity source did not change between it and this baseline. No v0.6
implementation is present in the fetched main tree. Existing branches were
preserved, the pre-existing documentation edit was saved in the named stash
`Preserve Windows documentation before asymmetric genesis investigation`, and
pre-existing untracked diagnostics were left untouched. No reset, merge,
push, release, WAN, SSH, external STUN or real gateway probe was performed.

## Confirmed defects and changes

1. Recovery checked a legacy display string and failed to recognize active
   v3 workers. The new exclusion regression failed before the fix. Recovery
   now reads the existing mutex-protected `checksRunning` flag for v3; legacy
   behavior remains unchanged. Completion wakes Recovery as before.
2. All direct v3 calls used lexical simultaneous-connect roles. The pinned
   libp2p v0.50.0 QUIC transport calls `holePunch` instead of ordinary outbound
   dialing for the simultaneous server. In the first asymmetric matrix three
   of eight cases failed to complete proof within the test observation window.
   v3 now alternates ordinary outbound and simultaneous attempts within the
   existing six-call and 60-second bounds. Legacy v1/v2 behavior is unchanged.
3. A responder could exhaust its outbound checks before the out-of-band
   Accept reached the initiator. The late-Accept regression reproduced a live
   reverse transport with failed proof because the responder was terminal
   `unreachable`. It now passively waits for an initiator connection after
   outbound exhaustion. The worker stops; no retry or deadline is extended.
   Proof still requires an authenticated connection, the original confirmed
   transcript, signature verification, and a non-expired, non-cancelled session.
4. The direct loop could consume all six calls and the entire check window
   before relay fallback. When usable relay candidates exist, direct dialing
   now reserves one call and one ordinary dial duration for fallback. Total
   resource limits are unchanged. Budget boundary tests and the existing real
   local relay proof test cover the policy and relay compatibility respectively;
   these are not a full NAT/direct-exhaustion-to-relay WAN experiment.

## Local integration coverage

The package-local ConnectionGater rejects only A-to-B address dials, allowing
B-to-A handshakes and bidirectional authenticated use afterward. The gater
is an additional restriction; it does not bypass the production address policy.
Each matrix case owns two local Cores, separate identities, and a temporary
user configuration root. External STUN, port mapping, Distributed STUN and
hole punching are disabled; loopback candidates require diagnostic mode.

Eight cases cover both initiators, pinned/unpinned identity, immediate/delayed
Accept transfer, and deterministic opposite lexical Peer ID roles. They check
session proof separately from transport, Control, bidirectional Ping, Chat
delivery ACK, and worker completion. Delay is a short controlled transfer delay,
not a simulation of the full 20-minute manual window. The separate late-Accept
test seeds prior failed call consumption, exhausts the last real outbound
attempt, then imports Accept and checks reverse transport plus proof. Active
worker cancellation tests check cleanup and rejection of late proof/check
restart for cancelled, expired and rejected states. Existing v3 tests cover
already-connected QUIC, TCP, relay, candidate updates, replay and generation.

## Gateway and field evidence limits

The only production gateway refactoring extracts the existing sequential UPnP
fallback loop for fixtures. Discovery policy is unchanged. Fixtures cover IGD
v2 absence followed by v1 success, cancellation preventing subsequent probes,
and literal native/mapped IPv4 LOCATION variants. Unrelated addresses and DNS
hostnames remain rejected; no router-model exception was added.

Pinned goupnp v1.3.0 `network.go` enumerates all UP, multicast-capable,
non-loopback IPv4 interfaces. It skips interfaces without FlagUp and does not
require IPv6 or an IPv6 default route. PRNL validates resulting devices against
the normalized OS-selected IPv4 gateway, but SSDP transmission is not restricted
to that single interface. A disconnected virtual adapter's actual OS flags
matter; its mere presence does not prove interference. No source defect or
specific SNR-CPE-MD2 parsing incompatibility has been established.

User field evidence establishes working local listeners, single IPv4 default
routes, and successful Russia-to-Mexico Direct QUIC. It does not establish NAT
type, CGNAT, firmware version, inbound reachability, or the v3 failure stage.
The local regressions establish software defects, not their causal role in the
unobserved field session. Real NAT behavior still needs separate acceptance.

## Validation and tooling

Use the existing persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=384MiB`,
and `-p 1`. Disk free exceeded 16 GB before tests; available RAM was checked
before compilation. Operations were sequential.

- Focused asymmetric/recovery/budget/late-Accept/proof/security regressions: PASS.
- `go test -p 1 ./internal/portmapping -count=1`: PASS.
- `go test -p 1 ./internal/portmapping -run '^TestUPnP' -count=1`: PASS
  after adding the extra LOCATION fixtures.
- `go vet -p 1 ./internal/node ./internal/portmapping`: PASS.
- Targeted `go test -race -p 1 ./internal/node ...`: BLOCKED because the
  Windows environment lacks gcc. The attempted build reported the missing
  C compiler and was stopped. No compiler was installed. Race acceptance
  remains outstanding on Arch Linux.
- Graphify scope check: PASS. Graphify used: NO; graph freshness UNAVAILABLE
  (no managed graph or installed tool). No installation or Windows graph
  rebuild was attempted. Refresh the graph on the supported Arch workspace
  before final integration.

This is a local review checkpoint, not a release or WAN acceptance gate.

## Arch follow-up

The deferred Race Detector, Graphify refresh and full Direct-budget-to-Relay
integration gates were completed on the descendant checkpoint
`85877904a878b437c2fe49211125e32981b7c21d`. See
[`peer-assisted-genesis-arch-validation.md`](peer-assisted-genesis-arch-validation.md)
for the combined Arch evidence. This follow-up does not add WAN or gateway
acceptance and does not change the historical Windows results above.
