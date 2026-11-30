# v0.5.11.5 WAN Integration Testing

## Scope and safety

This record covers a bounded manual run on 2026-11-30 using the existing v0.5.11.5 source at commit `8058a53b52652cfa2f381b8b70ddb1b90661fa36` on `feature/real-network-stabilization`. The three labels below are used to avoid publishing machine addresses, peer IDs, or profile details:

- **A** — Arch Linux participant behind a home gateway.
- **B** — Linux VM behind a home gateway in Russia.
- **C** — Ubuntu VPS with public IPv4 and IPv6 routes.

The user authorized finite UPnP/NAT-PMP mapping requests for active PRNL listeners on A and B. No firewall, router configuration, SSH configuration, route, or existing service was changed. No third-party system packages were installed. Passwords, local access files, peer IDs, and public endpoints are intentionally omitted.

One static Linux amd64 candidate binary was built from the exact source revision with the existing Go caches, transferred to B and C, and hash-checked. Its SHA-256 was `492d46c2a3f5e8b4eaa9a29d74765ddb9fed12f6e77a49bb4c5ea28b8b1e8533` (39,639,553 bytes). The build command was:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOMAXPROCS=1 GOMEMLIMIT=700MiB GOPROXY=off GOSUMDB=off \
  go build -p 1 -buildvcs=false -trimpath -o /tmp/prnl-v0.5.11.5-wan ./cmd/pornaul
```

No Go tests or Race Detector run was performed during this WAN experiment. No source code was changed. All PRNL test processes were stopped after an isolation issue was found; unrelated discovered participants were not contacted manually.

## Critical isolation finding

All instances use the fixed DHT `NetworkID` `pornaul-main`; the current config validation rejects a different value. The CLI has no supported DHT-disable or test-network override. During the run, C discovered peer IDs beyond A/B/C, and logs showed background discovery/connection/coordination/Ping activity involving peers outside the experiment. This means the overlay was not isolated. The test processes were stopped at that point.

This is a safety boundary: results below are limited to the directly observed A/B/C events before the halt. Do not resume multi-node WAN experiments on this shared DHT until a safe, explicit isolation mechanism or an appropriately isolated test network is authorized. No source change to add such a mechanism is included in this research record.

## Environment observations

| Node | Network and listeners | Port mapping and reachability |
| --- | --- | --- |
| A | Arch Linux; private IPv4 interface; no IPv6 default route. | Port mapping reported `gateway-unavailable` / no supported gateway. Global AutoNAT was `private` from `autonat-v1`; IPv4 and IPv6 per-address results remained `unknown`. Candidate external ports appeared in failed Recovery dials, but mapping/filtering behavior was not classified. |
| B | Linux VM; private IPv4 interface; no IPv6 default route. | NAT-PMP created mappings for active PRNL TCP and UDP/QUIC listeners. The TCP external port changed after a restart while the UDP external port remained stable in this run. The app requested a finite two-hour lease. Router-side lease renewal and deletion were not independently inspected. |
| C | Ubuntu VPS with public IPv4 and IPv6 routes; bootstrap listener on its configured default port. | The app reported no supported gateway, as expected for this public host. After peers connected, global reachability became `public` from `autonat-v1`; per-address IPv4/IPv6 results remained `unknown`. This is not per-address proof for either family. |

## Experiments

Status terms: **PASS** means the stated observation occurred; **PARTIAL** means only part of the scenario was observed; **NOT CONFIRMED** means the available evidence does not establish the result; **STOPPED** means the experiment was halted for isolation/safety.

| Experiment | Hypothesis and conditions | Observation | Result and evidence boundary |
| --- | --- | --- | --- |
| B gateway mapping | Automatic mapping should map only active PRNL listener ports, without router/firewall edits. | B obtained NAT-PMP mappings for its active TCP and UDP/QUIC listeners. TCP external port changed after restarting B; UDP external port stayed the same in this sample. | **PASS, partial.** Application events support mapping creation. Router table, renewal, and deletion were unavailable for independent verification. Mapping does not prove public reachability. |
| A gateway discovery | A should discover a supported gateway and map active listeners if the gateway supports an implemented protocol. | A reported no supported gateway. No mapping was created. No mapping client utility was installed or used to probe the router independently. | **NOT CONFIRMED.** It is established that the application did not find a usable gateway; the router protocol capability and exact discovery failure were not independently classified. |
| A → B TCP via mapped endpoint | A should be able to dial B through the NAT-PMP TCP endpoint. | A authenticated to B; Control State was exchanged and Ping succeeded at about 267 ms. The connection later disconnected. B's reverse Recovery attempts toward A's observed candidates timed out or were rejected by address policy. | **PASS for initial dial and Ping; PARTIAL for durability.** The initiating cause of disconnect was not established. This does not prove hole punching. |
| A → B QUIC via mapped endpoint | With A using only an IPv4 UDP/QUIC listener and B's mapped UDP endpoint as the explicit entry point, QUIC should establish. | B logged an authenticated A connection and Ping success at about 280 ms. The path remained present for roughly four to five minutes while background network activity continued. | **PASS for QUIC dial and Ping; PARTIAL for stability.** This is an outbound QUIC dial through B's mapped endpoint, not a confirmed hole punch, DCUtR upgrade, or idle-only test. |
| B profile restart | The same profile should preserve identity and the UDP listener port and allow automatic recovery. | B restarted with the same profile and retained its Peer ID and UDP port; TCP received a new OS-assigned port. A reconnected automatically after B returned; elapsed recovery time was not captured. | **PASS for observed identity/UDP persistence and reconnection.** No claim is made about stable public NAT mappings in general. |
| A/B/C entry-point connectivity | C should be an available entry point for both home-network participants. | B connected to C over TCP; C authenticated B and Ping succeeded at about 113 ms. C later logged A's identity and a Ping around 189 ms, but headless output did not identify the A/C path type. | **PASS for B/C TCP; PARTIAL for A/C.** The A/C log is insufficient to classify Direct versus Relayed. |
| AutoNAT and service activation | C should receive reachability evidence; genuinely reachable nodes may qualify for optional STUN/Relay policy. | C global status changed to `public` from AutoNAT v1. Per-family IPv4/IPv6 remained `unknown`. A remained `private` globally with per-family `unknown`. No confirmed Distributed STUN observation, Relay reservation, or circuit was recorded. | **PARTIAL.** C had a global v1 result, not per-address confirmation. Automatic STUN/Relay service behavior was not demonstrated. |
| Recovery/coordination | Discovered peers should coordinate and recover without a manual connect. | Logs included `coordinator is not connected to target`; observed candidate ports changed and loopback, Docker, and private candidates were rejected. | **PARTIAL / failure for those attempts.** The error identifies a precondition failure for the selected coordinator. Logs do not establish a successful A↔B coordinated direct connection in this run. |
| Relay, DCUtR, and IPv6 | Relay fallback and DCUtR should provide an alternate path; IPv6 may be usable where available. | No confirmed reservation, circuit, tracer-confirmed DCUtR success, WAN relay-to-direct transition, or IPv6 peer connection was observed. A and B had no IPv6 default route. | **NOT CONFIRMED.** No inference about all NAT/CGNAT types is supported. |

## Conclusions

- B's NAT-PMP gateway accepted finite mappings for active PRNL listeners. The UDP port persisted across the observed B restart, while the TCP port changed. This is one gateway and one short run, not a general mapping guarantee.
- A's application could not find a supported gateway; the precise router capability or discovery cause remains unknown.
- A successfully established outbound QUIC to B's mapped UDP endpoint, authenticated, exchanged Control State, and pinged. That proves this particular dial path, not symmetric NAT traversal or DCUtR.
- C received a global AutoNAT v1 `public` result after peers connected, but neither family had a per-address confirmation. No automatic STUN provider or Relay reservation was confirmed.
- `coordinator is not connected to target` was observed and is a direct explanation for those coordination rejections. It does not explain every failed Recovery dial.
- The shared DHT caused discovery of participants outside the intended experiment. That invalidates treating the session as a fully isolated three-node test and is the reason further activity was halted.
- A successful outbound connection to C or B is not evidence that A or B accepts unsolicited inbound connections, that their NATs are generally traversable, or that other networks will behave similarly.

## Cleanup and checks

- A, B, and C PRNL test processes were stopped gracefully. Follow-up checks found no PRNL test process on B or C and no remaining test listener on the ports used by this run.
- The exact test binaries and temporary logs created for this run were removed from A, B, and C. Existing profile identity/configuration/registry data was retained; it was not deleted. Because those profiles participated in the shared DHT, their registry hints may include peers outside A/B/C.
- B's app attempted its owned mapping cleanup on shutdown, but no router table was available and shutdown did not emit an independently verifiable mapping-removal event. Actual router-side deletion is therefore **not confirmed**; the mapping had a finite lease.
- No firewall, router setting, SSH setting, system service, or unrelated process was changed. No package was installed.
- No repeated build, Go test, Race Detector, cross-compile, or source edit was performed. One constrained Linux candidate build was used for the run. Temporary local build artifacts were subsequently removed; the pre-existing project binary was not modified.

## Follow-up boundary

Before another multi-node WAN experiment, use a genuinely isolated test network identifier or another explicitly isolated discovery arrangement, while preserving production DHT behavior. The current fixed NetworkID and lack of a supported override prevent that isolation from being configured with the existing CLI. This report does not authorize implementing that change. Do not reuse the retained test profiles on the shared DHT without first resolving the isolation boundary.
