# v0.5.14.2.1 — Adaptive TUI & Network Topology (Linux)

## Scope

This Linux-focused research stage adapts the existing Bubble Tea and Lip Gloss terminal UI. It does not change the network core, Connectivity Protocol, invite formats, or dependencies. The Windows runtime adaptation is deferred to a separately authorized stage. This is not a production release.

The stage starts from checkpoint `51b7fa94616268382e03f0af66a26cacc65d8878` on `feature/adaptive-tui-linux`. No merge, push, tag, or release is part of this stage.

## Changes

- The Overview now keeps the main status concise: local mode and roles, connected and known participant counts, Control and Bootstrap status, global/IPv4/IPv6 reachability, Recovery candidates and retry, Relay reservations/circuits, and route-candidate count. Detailed diagnostics remain in the core Snapshot, other screens, and existing diagnostics. Overview scrolling is bounded to the content that is actually rendered.
- The Topology tab keeps round nodes at all sizes. At narrow sizes it uses an ASCII approximation and a compact circular path view instead of switching to a table. Page capacity adapts from one to eight participants based on terminal size; larger views use multiple concentric rings. If labels cannot fit, the page is reduced while retaining the selected peer and its complete endpoint.
- Layout checks use terminal cell dimensions. Node circles and endpoint labels are collision checked; IPv4/IPv6 endpoints wrap by cell width rather than being truncated. Number and complete displayed IP remain visible for each peer on the page. Additional transport/RTT detail is dropped when space is insufficient. Full addresses and Peer IDs remain available in peer details and the existing copy action.
- Selection uses a contrasting outline, marker, and selected path; it remains identifiable in monochrome. Peer selection is kept by Peer ID across snapshots and terminal resizes. Resize and snapshot changes snap to a deterministic collision-checked layout so nodes do not animate through labels or one another.
- Edges are drawn only from authenticated local connection facts. Direct links are solid; circuit links are dotted. A relay intermediate is displayed only when the Snapshot identifies the authenticated circuit's relay and the local node has a direct connection to that relay. If direct and relayed connections coexist, both facts remain visible while the selected path is shown separately. The relay label names the relay server endpoint, not the remote participant's endpoint. Route candidates and Recovery attempts remain visually distinct and are never shown as active data forwarding.

## Local runtime evidence

All runtime checks used task-owned profiles under `/var/tmp/prnl-adaptive-tui-v0.5.14.2.1`, with an isolated `XDG_CONFIG_HOME`. Port mapping, Distributed/External STUN, and automatic Relay were disabled for the direct scenario. No WAN, router, firewall, or system network settings were changed.

### Direct connections

One Bubble Tea TUI Core was started as a local Bootstrap Node. Four additional independent headless Core processes connected over loopback QUIC using the Automation CLI. The Bootstrap Snapshot showed four authenticated direct peers; each remote Snapshot showed its direct connection. Ping from the Bootstrap Core to all four peers succeeded. The participants used separate profiles and identities. The rendered 5-node topology and the synthetic 1/3/5/10/100-node renderer examples are in the snapshot directory below; counts 25 and 50 were also covered by synthetic layout tests.

### Circuit Relay v2

Three independent local Cores were used: A (client), B (Relay), and D (remote participant). B had a verified reservation and one active circuit. A and D each had a direct connection to B and an authenticated relayed connection to the other endpoint. A↔D Control synchronization and Ping succeeded in both directions. The participants used `-relay-only` and disabled Hole Punching so A↔D could not silently become direct. The Snapshot and rendered view showed the relay endpoint and dotted circuit path. This was a local Circuit Relay v2 test, not a DCUtR upgrade or WAN/NAT result.

In this diagnostic-only local setup, Discovery did not automatically give D the locally scoped circuit address for A; a circuit multiaddress hint was supplied to D. That behavior is recorded as a limitation of the test setup and was not addressed by changing the network core in this UI stage.

## Layout and renderer checks

`go test ./internal/tui` covers these terminal dimensions: 40×15, 60×20, 80×24, 100×30, 120×40, and 160×50. Synthetic peer counts 1, 3, 5, 10, 25, 50, and 100 exercise circular layout, paging, label and node collision checks, selected-peer retention, and viewport bounds. A 16-peer layout test checks concentric rings. Other tests cover direct/relay coexistence, an authenticated relay path, ASCII fallback, metadata compression, full endpoint wrapping, and concise Overview rendering.

The saved examples under [`docs/artifacts/adaptive-tui-v0.5.14.2.1/`](artifacts/adaptive-tui-v0.5.14.2.1/) are **terminal renderer text snapshots, not screenshots**. They include one peer at each required terminal size, selected peer details, an ASCII fallback, synthetic participant counts, and a local relay view rendered from a real local Core Snapshot with transient peer IDs anonymized.

The TUI was run in the Linux GNOME Terminal session. A real screenshot could not be obtained in this environment: the available `import` command saw only a 1×1 GNOME Shell/XWayland overlay, and GNOME's screenshot D-Bus method returned `AccessDenied: Screenshot is not allowed`. No screenshot restriction was bypassed, and no PNG is presented as a real capture. The text snapshots are supplied as the permitted fallback, but visual inspection of real screenshots remains open for joint review.

## Verification

The following checks passed using the existing persistent Go caches, `GOMAXPROCS=1`, `GOMEMLIMIT=450MiB`, and `-p 1`:

- `go test -p 1 ./internal/tui`
- `go test -p 1 ./...`
- `go vet -p 1 ./...`
- Linux amd64 build with `CGO_ENABLED=0`
- Windows amd64 cross-build with `CGO_ENABLED=0`; `file`/PE inspection confirmed PE32+, AMD64, and Windows console subsystem. This is not Windows runtime validation.
- `git diff --check`

The complete TUI test package includes the existing clipboard UX regressions. No separate clipboard integration test modified the desktop clipboard in this stage. Race Detector was not run: changes are confined to Bubble Tea's single-threaded model/rendering path and layout tests; no new shared mutable state or background worker was added.

No Go dependency changed, so `go.mod`, `go.sum`, `THIRD_PARTY_NOTICES.md`, and `LICENSES/` did not need updates.

## Limitations

- This stage validates Linux rendering and local loopback network scenarios only. It does not establish WAN, NAT/CGNAT, Windows CMD/PowerShell, or native Windows runtime behavior.
- The screenshots could not be captured under current desktop security policy; the committed artifacts are renderer snapshots only.
- Local relay tests needed a diagnostic circuit-address hint for D, as noted above. No core Discovery or Recovery changes were made.
- Multi-hop routes remain UI fixtures only. The visual model does not imply general multi-hop forwarding.
- Existing DCUtR, NAT/CGNAT, and production-release blockers remain unchanged.

## Manual visual review

Open these text snapshots side by side with the running Linux UI when reviewing layout:

- [40×15 narrow terminal](artifacts/adaptive-tui-v0.5.14.2.1/topology-40x15-one-peer.txt)
- [80×24 ASCII fallback](artifacts/adaptive-tui-v0.5.14.2.1/topology-ascii-fallback-80x24.txt)
- [160×50 selected peer](artifacts/adaptive-tui-v0.5.14.2.1/topology-selected-peer-details-160x50.txt)
- [Synthetic 3 peers](artifacts/adaptive-tui-v0.5.14.2.1/topology-160x50-3-peers.txt)
- [Synthetic 5 peers](artifacts/adaptive-tui-v0.5.14.2.1/topology-160x50-5-peers.txt)
- [Synthetic 10 peers](artifacts/adaptive-tui-v0.5.14.2.1/topology-160x50-10-peers.txt)
- [Synthetic 100 peers](artifacts/adaptive-tui-v0.5.14.2.1/topology-160x50-100-peers.txt)
- [Actual local Relay scenario](artifacts/adaptive-tui-v0.5.14.2.1/topology-local-runtime-relay-160x50.txt)
