# v0.5.15 — Connectivity Core Feature Freeze

Status: local freeze candidate on `feature/connectivity-core-freeze`. This stage records and validates the existing architecture; it does not add network features or imply production readiness.

## Accepted v0.5.14.3 manual WAN evidence

The user reports a successful manual Arch Linux (Mexico) ↔ Pornaul VM (Russia) test through Termius. Confirmed only: no-argument launch; a direct remote peer connection; two-way text messaging; Cyrillic display; application delivery acknowledgement; and Chat TUI operation on both machines. The accepted stage record separately reports Direct QUIC over IPv4, Control and bidirectional Ping for its own prior run. No additional claim is made here about which invitation candidate won, initiation in both directions, recovery, DCUtR, Relay, broad NAT/CGNAT behavior, or physical Windows.

No WAN experiment, SSH connection or VPS2 process was used for this freeze.

## Architecture audit

The implementation map, ownership boundaries, subsystem constraints, validation level, protocol identifiers and Data Plane recommendations are recorded in [Connectivity Core Architecture](architecture/connectivity-core.md). Existing Connectivity Core protocols and namespaces were not changed. `internal/node` continues to own one libp2p Host and lifecycle; `internal/control`, `internal/coordination`, `internal/invite` and `internal/chat` remain distinct components; TUI and profile-local IPC consume the Core rather than implementing network policy.

The specific contracts frozen for this stage are:

- Network ID `pornaul-main`, schema 1; DHT prefix `/pornaul`; discovery namespace `pornaul-v0.2`.
- `/pornaul/control/1.0.0`; `/pornaul/connection-coordination/1.0.0`; `/pornaul/chat/1.0.0`.
- Advanced Invite v2 URI/schema and Interactive Invite v1/v2 remain as implemented. Candidate updates are additive signed messages; Invite v1 remains supported.
- Local IPC remains protocol version 1 and local-only. No new listener or public API was introduced.

Protocol framing, limits, authentication, freshness, replay boundaries and compatibility rules are in the architecture record and linked protocol documents. No identifier or signed payload changed.

## Internal security and privacy review

This is a bounded source-and-test review, not a formal independent security audit.

- libp2p secure connections bind a remote Peer ID to the active stream. Control, Chat and coordination handlers validate declared identities against that connection or against signed invitation keys as appropriate.
- Control and coordination messages have fixed size/time limits and bounded request/session state. Chat frames, payload, concurrent handlers, rates, deduplication and process-local history are bounded. Local IPC uses per-profile OS endpoints, bounded JSON, deadlines, concurrency and rate limits.
- Invitation signatures use the existing libp2p key API and bind the public key to Peer ID. Candidate signatures attest to the issuer's statement only; they do not prove reachability. Candidate addresses retain provenance, scope and expiry.
- User Chat content remains out of generic snapshots, Control State, DHT, Registry and routine event diagnostics. It is returned only through an explicit local history request or to the intended remote Chat handler. Invite token contents are kept out of ordinary diagnostics; explicit viewing/export remains an intentional user action.
- Identity keys, profiles, credentials and research access files are not part of the tracked tree. A committed-path and content-pattern check is part of the final validation. The project has no selected top-level LICENSE; no license is assigned by this stage.
- External STUN is subordinate to internal candidates, policy-controlled and bounded; Russian providers require separate permission. No periodic public-provider heartbeat or unnecessary PRNL metadata is intended. NAT profiles and peer-assisted observations remain local/unverified.
- No confirmed critical security or data-integrity defect was found in the reviewed paths. This statement is limited to the reviewed code and existing tests and is not a vulnerability-free claim.

Detailed open findings are in the [Known Issues register](known-issues.md).

## Lifecycle and resource review

The Host owns the cancellable Recovery worker and associated state. Services register on that Host and have bounded worker lifecycles. Chat removes its handler, cancels operations and waits for in-flight handlers/sends before Host shutdown. Coordination cancels sessions and joins its sweep worker. Port Mapping has one manager worker, finite leases, renewal/deletion, network-generation invalidation and shutdown cleanup. Local IPC closes the listener on cancellation and joins bounded handlers. Registry, event, session, candidate, deduplication and Chat histories have caps/expiry.

Existing tests include the 50-cycle circuit recovery regression and component lifecycle/cancellation checks. No new large stress or WAN test was run for this documentation-and-version freeze. Full suite and targeted race validation below are the freeze gate.

## Dependencies and licensing

`go.mod` declares Go 1.26.0 and pins go-libp2p v0.50.0, kad-dht v0.43.0, Bubble Tea v2.2.0, Lip Gloss v2.0.6, and the current direct transport/mapping dependencies. The resolved module graph contains 268 modules in this environment. No dependency was added or upgraded. `THIRD_PARTY_NOTICES.md` and `LICENSES/` are retained; their records cover the existing runtime and the optional Windows Terminal package/notice. The project's own license remains unselected. `go mod verify` is a required stage check.

No `govulncheck`, `osv-scanner` or `go-licenses` executable is installed. No additional scanner was installed and no automated vulnerability-database result is claimed. The absence of a local scanner is a limitation of this review, not evidence that dependencies have no published vulnerabilities.

## Confirmed issues and known limits

One stage metadata defect was confirmed and fixed: the displayed application version, default Core version, and help test expected v0.5.14.3. They now identify v0.5.15. No other critical defect was confirmed. The full register separates fixed defect, known limitation, unverified scenario and future improvement in [known-issues.md](known-issues.md).

Public-release blockers remain DCUtR integration instability, incomplete representative NAT/CGNAT validation, candidate-refresh usability/freshness limitations, and unverified latest-version physical Windows runtime. Data Plane blockers are missing future per-hop transport/session authorization, Transit/Exit services, resource-based egress selection, end-to-end service policy and VPN integration. None are implemented in this freeze.

## Data Plane readiness recommendation

The current one-to-one Chat stream is a bounded application proof, not a generic tunnel or multi-hop forwarding system. Keep it separate from future user-traffic transport. Before v0.6 code, define a narrow per-next-hop transport-session API and adapter lifecycle; retain Control Protocol for capability/authorization coordination only; use explicit per-hop consent, admission, deadlines, revocation and resource bounds; never put credentials or user traffic in DHT, peer gossip or generic diagnostics; preserve end-to-end protection across a relay; and let future resource routing consult separate Resource Reachability and Quality state. Details are recorded in [Connectivity Core Architecture](architecture/connectivity-core.md). No Data Plane code was added.

## Validation results

To be completed in this report after the single final validation cycle. Required commands use the existing persistent Go caches and the sequential resource limits in `AGENTS.md`: full tests, focused Race Detector, vet, module verification, Linux amd64 build, Windows amd64 cross-build, binary format/hash inspection, secret/path audit and `git diff --check`.

## Stage decision

v0.5.15 can serve as a documentation and engineering checkpoint after the listed local checks. It is not a public production release and does not close the known WAN, DCUtR or Windows runtime blockers. v0.5.16 is explicitly development-only throughput/stress research; it requires a separate user task and is not started by this checkpoint.
