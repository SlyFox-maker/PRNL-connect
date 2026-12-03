# Known Issues and Validation Gaps

Status recorded for the v0.5.15 Connectivity Core Feature Freeze. This is an internal engineering register, not a claim that all listed cases are reproducible in every environment. “Public release blocker” refers to making broad reliability claims; it does not prevent bounded development-only measurements. “Data Plane blocker” identifies missing prerequisite design/implementation, not a defect in the current Core.

| ID | Category | Priority / gate | Impact | Evidence now available | Closure condition |
|---|---|---|---|---|---|
| KI-01 | Known limitation | P1 — public release blocker | DCUtR integration tests have shown intermittent setup/upgrade instability. This weakens confidence in the automatic direct-upgrade path. | Existing `docs/dcutr-test-stabilization.md`, `docs/connectivity-diagnostics-v0.5.13.1.md`, and historical stage reports; no new WAN run in v0.5.15. | Stabilize the integration fixture and demonstrate repeatable tracer-confirmed DCUtR results in a controlled WAN matrix without relaxing libp2p checks. |
| KI-02 | Unverified scenario | P1 — public release blocker for general NAT claims | Native WAN DCUtR and broad WAN Relay behavior are not validated across the supported range of NATs. | Local Relay/DCUtR tests and selected prior WAN paths exist; they are not a representative NAT matrix. | Record reproducible, versioned tests on multiple independently controlled NAT/CGNAT types, including direct-vs-relay outcome and authenticated Ping/Control. |
| KI-03 | Known limitation | P1 — WAN invite reliability | Candidate expiry may elapse during manual out-of-band transfer. Some Interactive Invite v2 attempts need one or more signed candidate updates; old candidates must remain expired. | `docs/connection-ux-v0.5.13.4.4.md` records nine handoffs in one direction and two in the reverse direction, with original TTL retained. | Provide a separately authorized authenticated refresh/signaling design, or reduce handoffs through measured candidate collection without artificial TTL extension. |
| KI-04 | Unverified scenario | P1 — reliability claims | Long simultaneous isolation of participants and recovery after all known rendezvous paths are absent are not proven. | Recovery has bounded tests and recorded restarts; the Core cannot guarantee a connection when every usable address/entry point is unavailable. | Define a bounded isolation/rejoin matrix and document the exact usable entry paths; do not promise recovery without any reachable path. |
| KI-05 | Unverified scenario | P1 — public compatibility claims | NAT and CGNAT mapping/filtering diversity remains insufficiently characterized. A successful dial to one public VM is not representative. | Scoped WAN records and NAT profiler output are explicitly low-confidence; AutoNAT can remain Unknown. | Complete a consented matrix of network types and both address families; separate direct, Relay and failed cases. |
| KI-06 | Unverified scenario | P2 — peer-assisted discovery confidence | The earlier `peer-assisted-response-rejected` validation failure has no established root cause. | Recorded in v0.5.13.4.4 and NAT Behavior Profiling reports; source/provenance has since been improved, but the old rejection is not reconstructable. | Reproduce with reason-coded diagnostics on controlled peers and document the exact rejected field/check, without weakening authentication or freshness. |
| KI-07 | Unverified scenario | P2 — PCP capability claim | Real PCP MAP/renewal behavior is not sufficiently validated on a PCP-capable consumer gateway. | Existing gateway checks did not confirm PCP MAP support; protocol tests use controlled responses. | Test finite MAP, renewal, network change, deletion and shutdown on an explicitly available PCP gateway; never infer success from ANNOUNCE alone. |
| KI-08 | Unverified scenario | P2 — Windows portability confidence | Latest Chat version has not been validated on physical Windows; Windows cross-builds and older TUI checks do not prove native runtime behavior. | Windows amd64 cross-build history and earlier console/clipboard checks; no latest-version physical runtime evidence. | Run the current binary on physical Windows 10/11 for startup, profile lock, Named Pipe IPC, Chat Unicode/input/ACK, stop and profile persistence. |
| KI-09 | Unverified scenario | P2 — optional Windows terminal kit | Bundled Windows Terminal has not been checked on a machine that lacks an installed Windows Terminal. | Portable kit documentation and cross-builds only. | Test the exact portable kit on a clean Windows VM with no existing Terminal, while preserving user settings and licenses. |
| KI-10 | Unverified scenario | P2 — terminal compatibility | Some Termius/SSH clipboard, OSC 52, and keyboard paths remain client/version-dependent. | Clipboard stage documents lack of terminal acknowledgement and requires a manual paste check; no universal client evidence. | Maintain a client/version matrix with copy and paste confirmation; keep file export/stdin as reliable non-clipboard paths. |
| KI-11 | Known limitation | P3 — interface polish | Minor visual imperfections may remain at unusual terminal sizes, font/glyph combinations or high peer counts. | Text snapshots and Linux renderer regression tests exist; pixel-perfect Windows output is not established. | Fix only reproducible layout defects using saved terminal-size fixtures and native screenshots where relevant. |
| KI-12 | Known limitation | P2 — current Chat scope | Chat has bounded in-memory history only; it has no persistence, offline queue, delivery after recipient restart, groups, attachments or read receipt. | Chat protocol and v0.5.14.3 stage report; current code deliberately discards bounded history on shutdown. | Any persistence or offline queue requires a separate privacy, storage, retry and user-consent design; do not treat as a freeze defect. |
| KI-13 | Known limitation | P2 — reachability semantics | An address observed through Identify/STUN/peer assistance or an accepted router mapping is not proof that an arbitrary remote peer can reach it. | Address provenance is retained in snapshots and candidate claims; AutoNAT remains the independent reachability source. | Keep source/status distinctions and validate reachability only with the corresponding mechanism; never promote an observation to “public” by inference. |
| KI-14 | Confirmed defect — fixed | Closed in freeze | The application version string and default Core version were still `0.5.14.3` while preparing the `0.5.15` stage. | Source review found both production defaults and the help expectation. Updated to `0.5.15` and covered the displayed help string. | Full tests and both builds pass with the new version; verify the built app help/version metadata. |
| KI-15 | Confirmed defect | None confirmed during review | No additional critical security, identity, protocol-integrity or Core lifecycle defect was established by this bounded source review. | Manual code inspection plus existing automated evidence; this is not an independent security audit or proof of absence. | Re-open only against a reproducible case, concrete source path and impact; do not claim formal security certification. |

## Release gates

### Public-release blockers

- Resolve the DCUtR integration instability (KI-01).
- Complete a representative, explicitly bounded WAN/NAT/CGNAT validation before making general connectivity claims (KI-02, KI-05).
- Validate the final Chat/Core runtime on physical Windows before claiming cross-platform runtime support (KI-08); similarly qualify the optional bundled terminal kit (KI-09).
- Keep candidate freshness and the current out-of-band refresh limitation visible in user-facing guidance (KI-03).

These gates do not mean v0.5.15 is a production release. The Connectivity Core remains a research candidate.

### Data Plane blockers

No actual Data Plane is present. Before any Xray/VLESS, Transit, Exit, multi-hop, egress selection, aggregation, load balancing or system VPN work, separate tasks must define: per-hop transport session ownership; explicit opt-in and authorization; credential secrecy and expiry/revocation; end-to-end data protection; admission and resource ceilings; cancellation and cleanup; and how data paths are distinguished from control routes. See [Connectivity Core Architecture](architecture/connectivity-core.md). These are roadmap prerequisites, not current Connectivity Core failures.

## Future improvements (not defects to pull into the freeze)

- Authenticated shared signaling for signed candidate refresh, preserving original expiry.
- More repeatable WAN test fixtures and DCUtR tracing.
- Direct route and address provenance diagnostics with bounded history.
- Windows runtime and terminal matrix.
- Any durable Chat history only after a separate privacy and storage task.

Do not silently absorb these items into v0.5.15 or v0.5.16.
