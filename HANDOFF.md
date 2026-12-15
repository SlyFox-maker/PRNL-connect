# HANDOFF

**Updated:** 2026-12-15 (America/Mexico_City)

## Stage status

NAT.8.1 — NAT Inspector & Connectivity Observability is complete as IMPLEMENTED / VALIDATED WITH KNOWN LIMITATIONS and integrated in `main` from feature checkpoint `65cde3e382f6d92cba254bd43297c97e06ea2acf`. The retained feature worktree is `/home/sly/PRNL Connect-nat81`; base checkpoint was `2fd155b194b8494c97d0e5d982d2f303c90eca3c`.

## Evidence checkpoints

- Production implementation source: `97fe91ae564b5b3e171380ade08d8f281f32bf82`.
- Clean standard binary/test tree: `5ceb31a0600388b546a6fc37ed11707beb8cbd8e`; production Go sources are unchanged from the implementation source.
- Test/harness-only compact-v7 correction: `940caed2d0a3620faf807548973beff6241fd208`.
- Full Go suite, vet, targeted Race, Python harness/analyzer tests, Linux amd64 build and Windows amd64 cross-build passed. Exact commands and checksums are in `docs/reports/nat-8-1-nat-inspector.md`. Physical Windows runtime is NOT RUN.
- Standard-binary isolated lab: v7 Public↔Public and NAT↔Public passed both orientations; separate v5 authenticated Relay-retention and v3 Recovery controls passed. These cohorts remain separate; the Linux NAT model is approximate and a v7 three-Core Relay fixture is unsupported.
- Authorized WAN: default v7 Arch→Ubuntu Direct QUIC passed using Interactive Fallback; a separate warm Fast Path reused the authenticated route; Control, Ping, Chat, proof and observed Recovery were recorded. Sanitized bundles analyzed offline with zero dropped events. Topology is NAT-to-public, not private-to-private; independent reverse cold v7 was NOT RUN.

## Limits and invariants

Mapping/filtering are UNKNOWN where fresh independent observations are insufficient. A one-path hairpin packet return does not prove reachability or general hairpin support. Some lower-level candidate rejection, ICE/model causality, and Recovery-to-Invite correlation remain UNKNOWN. A large generic Core status response hit the bounded IPC reply limit once; NAT-specific diagnostic operations remained usable. The planner skip-reason attribution defect was fixed and recorded as `PRNL-REG-NAT-INSPECTOR-SKIP-REASON-001`; it changed diagnostic explanation only, not connectivity decisions or budgets. Test-only synchronization and harness parsing corrections do not change production connectivity behavior.

All task-owned Core processes are stopped. The stage report and evidence ledger contain the detailed lab/WAN outcomes, process checks, artifact hashes, schema bounds and privacy limits. No release, Freeze/Data Plane ref change, or NAT.8.2 implementation is included. The merge does not authorize a later stage; wait for separate user direction.
