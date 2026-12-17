# Connectivity Lab

The TUI **Connectivity Lab** tab runs a bounded Full Connectivity Test through the existing Core, NAT Inspector, diagnostic recorder, Invite v7 lifecycle, transport planner, Relay, DCUtR, and Recovery components. It does not create a second network core for ordinary connectivity or modify the running profile identity.

## Start and controls

Open the tab with the left/right tab keys and press **S** to start Full Connectivity Test. The test may take several minutes because individual v7 connection and recovery operations retain their production deadlines. The screen shows completed stages, the current stage and its elapsed time, known per-stage steps, and an estimated remaining time only after enough completed-stage samples exist. Otherwise the estimate is `indeterminate`. Progress advances from observed stage/step completion; it does not animate toward an arbitrary percentage.

- **C** or **Esc** requests cancellation. Owned workers are canceled and joined; the report keeps completed and partial results. Full Test stops or waits for its own NAT Inspector run, but it does not cancel a diagnostic run that was already active before the test.
- **Enter** or **D** opens technical details for the selected stage. Up/down selects a stage.
- **P** selects a currently connected known peer; **T** checks its existing authenticated path using Control and outbound Ping. The test does not disconnect or replace the connection. It does not send inbound Ping or Chat without separate remote consent.
- **I** opens the ordinary `connect <URL>` input. Signed Invite v7 verification, full Peer ID review, consent, and the existing connectivity lifecycle remain in force.
- **Y** copies the sanitized text report. **X** prompts for a new ZIP path; existing files are never overwritten.

## Full Test stages

The report uses stable machine-readable stage IDs and statuses: `PENDING`, `RUNNING`, `PASS`, `FAIL`, `SKIPPED`, `UNKNOWN`, and `NOT RUN`.

| Stage group | Evidence collected |
|---|---|
| Local Core | Identity presence without exporting its ID, network generation/state, protocol readiness, listener families/transports/counts, port-mapping and Relay snapshots, coordination count, Recovery state, and current v7-session count. This is a read-only snapshot. |
| NAT discovery | Quick NAT Inspector snapshot followed by the profile's existing bounded full-check policy. Mapping, filtering, stability, hairpin, candidate freshness, port-mapping and STUN findings retain their recorded confidence/limitations. A STUN response is not an inbound-reachability result. |
| Local Direct | Separate temporary v7 sessions for available IPv6 loopback, IPv4 TCP, QUIC, WSS, and WebRTC Direct. Each applicable session uses random listeners and temporary Ed25519 identities; it verifies the signed Invite/Accept, expected Peer IDs, local proof states, actual transport/path, Control, bidirectional Ping and diagnostic Chat. It never adds a candidate outside the ordinary signed candidate policy. |
| Relay | A separate isolated Core-level fallback control uses real temporary Relay reservations, verifies the actual authenticated Relayed target paths on both participants, checks Control/Ping/Chat both ways, and records reservation/circuit counts. This proves only local Relay operation. |
| v7 Relay eligibility | Inspects the actual signed v7 endpoint set before any dial. Diagnostic `ForceRelay` reservations are excluded by production policy; if no eligible signed candidate exists, the stage reports `NOT RUN` instead of manufacturing one. A real reservation alone does not prove that v7 used it. |
| DCUtR | A separate isolated three-Core control requires a tracer-confirmed DCUtR upgrade, stops the temporary Relay service, checks that Direct remains on both peers, and repeats Control/Ping/Chat. It is Host-level evidence, not an Invite proof or WAN test. |
| Recovery | The TCP v7 local test controls a disconnect on a temporary participant, waits within the production active window for ordinary Recovery, verifies the local proof states, and checks Control/Ping/Chat in both directions. Recovery is `NOT RUN` with a prerequisite reason if the Direct setup did not complete. |
| Revision/readiness, Coordination, remote/WAN | Fresh local candidates are not artificially expired to force a revision. Coordination requires an explicitly consenting third participant. Remote/WAN requires an actual selected participant and the ordinary Invite flow. Missing prerequisites are shown explicitly. |
| Mapping lifetime and generation change | Target-specific mapping lifetime needs a second controlled observer and time-separated target flow; a local snapshot cannot establish it. The TUI does not change a real interface or system network generation. Unsupported checks remain `UNKNOWN` or `NOT RUN`. |

Every local self-test is labeled `LOCAL`. Its loopback transport, Relay, or DCUtR outcome does not establish external reachability, a particular NAT type, or private-to-private connectivity. The isolated test hosts disable external STUN and router mapping; NAT discovery on the user's already-running profile follows the profile's existing STUN and port-mapping policy.

## Export and privacy

The text report and `connectivity-report.json` are sanitized before display/export. They omit Peer IDs, IPs, multiaddresses, Invite values, and credentials. The ZIP contains the report and, when available, the Core's already-sanitized bounded NAT Inspector recorder archive. If no archive can be exported, the ZIP includes `nat-inspector-status.txt` with the reason category. Report JSON is limited to 1 MiB, the nested recorder archive to 5 MiB, and the complete ZIP to 6 MiB. The new file is created with private permissions and exclusive-create semantics.

Full Test may request an approved External STUN observation only when the running profile's existing policy permits it. The UI warns that an External STUN operator sees the request source address and timing. No provider is added and no setting is changed by Connectivity Lab.

## Validation boundaries

An existing-peer health check is different from a new Invite session. A normal Invite import uses the standard user-review and consent path. A local v7 pass confirms the tested ephemeral setup only; it does not claim that WSS, Relay candidate exchange, Coordination, remote recovery, candidate revisions, mapping lifetime, or network-generation changes were exercised unless the corresponding stage says so.
