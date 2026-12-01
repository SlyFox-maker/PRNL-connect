# v0.5.13.4.2 — External STUN Provider Diversity

Status: research candidate; not a production release. This work changes only the last-resort external STUN provider selection. It does not change Genesis Connectivity, Recovery, invite validation, or reachability policy. The known DCUtR instability remains a public-release blocker.

## Policy and implementation

External STUN remains disabled for new and legacy profiles. It is used only when explicitly configured as `auto` or `manual` and PRNL's local, Identify, peer-assisted, Distributed STUN, and other eligible sources did not provide sufficient candidates. A STUN response is a local, short-lived `observed-unverified` endpoint; it is not evidence that another participant can dial it.

The built-in international fallback order is:

1. `stun.cloudflare.com:3478`
2. `stun.l.google.com:19302`
3. `stunserver2025.stunprotocol.org:3478`

Only these three are built in. Nextcloud, Sipgate, Framasoft, and the Russian service endpoints remain optional/custom candidates because available documentation is service-specific or does not establish a general third-party UDP STUN service. A custom provider is not independently vetted by PRNL.

Known Russian endpoints are classified as Russian even if a custom setting omits the `ru@` marker. They are excluded by default, require the existing `Allow Russian` setting, always follow all eligible international candidates, and remain subject to the hard `Deny Russian` setting. No Russian provider was probed in this work.

Known aliases are deduplicated by operator (`stun1.l.google.com` and `stun.l.google.com` count as one). A provider that succeeded recently can move ahead of untried providers inside the same international/Russian group. This preference expires after 15 minutes, is cleared on a network-generation change, and is removed for a provider that later fails or returns a rejected endpoint. It never moves a Russian provider ahead of an international provider.

The request path remains sequential and bounded: at most eight STUN probes across all providers and address families in one pass, at most eight seconds overall, a 900 ms per-provider DNS/probe timeout, a 45 second automatic retry cooldown, a two minute failure cooldown per provider, and a two minute observation lifetime. It reuses the existing shared QUIC UDP socket, sends only a minimal standard Binding Request, validates the response transaction and source through the existing Pion implementation, and stops after each compatible socket family has a fresh usable mapped endpoint. No worker, socket, dependency, telemetry, TURN, or external signaling service was added.

## Provider documentation assessment

| Candidate | Evidence and decision |
| --- | --- |
| Cloudflare `stun.cloudflare.com:3478/udp` | Cloudflare documents this endpoint and describes its STUN offering as free/unlimited. Included first, with PRNL's own request caps. [Cloudflare Realtime STUN/TURN](https://developers.cloudflare.com/realtime/turn/), [FAQ](https://developers.cloudflare.com/realtime/turn/faq/). |
| Google `stun.l.google.com:19302/udp` | Google's WebRTC guide uses this hostname and port as an ICE example. It does not establish a general-purpose SLA. Included as a bounded fallback candidate, not a guaranteed service. The `stun1` alias is not counted separately. [WebRTC peer connections](https://webrtc.org/getting-started/peer-connections). |
| STUNProtocol `stunserver2025.stunprotocol.org:3478/udp` | The operator's site identifies this public server and invites standard Binding requests. Included after Cloudflare and Google. [STUNProtocol public server](https://www.stunprotocol.org/). |
| Nextcloud `stun.nextcloud.com:443` | Nextcloud Talk documents it as an example setting for its own deployment. The available page does not establish a general third-party service commitment or the endpoint's behavior for this product's UDP request path. Custom only. [Nextcloud Talk configuration](https://nextcloud-talk.readthedocs.io/en/stable/occ/). |
| Sipgate `stun.sipgate.net:3478` | Available Sipgate help material concerns configuring Sipgate clients. It does not establish a general-purpose third-party service contract. Custom only. [Sipgate FAQ](https://secure.live.sipgate.de/faq/setup/index/id/63). |
| Framasoft `stun.framasoft.org:3478` | No authoritative Framasoft documentation confirming this endpoint and third-party UDP use was found. Excluded from defaults; users may supply a custom endpoint at their discretion. |
| SIPNET `stun.sipnet.net:3478`, `stun.sipnet.ru:3478` | SIPNET documentation describes STUN as part of its softphone/equipment configuration, not a general third-party service. Russian opt-in/custom only; not probed. [SIPNET equipment settings](https://www.sipnet.ru/en/faq/nastrojki-oborudovanija/tipovye-nastrojki), [Cisco ATA setup](https://wikijs.sipnet.ru/ru/home/VOIP-equipment/Cisco/Cisco_ATA_186). |
| Mango `mangosip.ru:3478` | The published requirement is for Mango Office Contact Center operation. It does not establish general third-party use. Russian opt-in/custom only; not probed. [Mango Office network requirements](https://2fhr-opera.mango-office.ru/support/7_podderzhka/4_kontakt-tsentr/6_tekhnicheskie_tребования_tsov/1_требования_к_сетевым_настройкам/). |
| Yandex `stun.rtc.yandex.net:3478` | Yandex's network settings page lists the hostname in an HTTPS/443 context, not as UDP/3478. A prior single UDP/3478 attempt timed out. Russian opt-in/custom only; not probed in this stage. [Yandex 360 network settings](https://yandex.ru/support/yandex-360/business/admin/en/network-settings). |

The endpoint list is evidence-based rather than exhaustive. A service appearing in a product configuration example does not imply that its operator promises availability or authorizes arbitrary high-volume use. PRNL uses only a low-volume, sequential, minimal Binding request and makes no availability guarantee.

## Limited provider probes

Each probe used one standard 20-byte Binding Request per provider and address family, with a one-second receive timeout. The diagnostic did not print mapped IP addresses. No attributes carried a Peer ID, PRNL metadata, credentials, or user data. There were no retries, parallel requests, or Russian-provider requests.

| Machine | Provider | IPv4 | IPv6 | RTT when valid |
| --- | --- | --- | --- | --- |
| Arch Linux | Cloudflare | Valid Binding success and mapped endpoint | Valid Binding success and mapped endpoint | 41.5 ms / 41.5 ms |
| Arch Linux | Google | Valid Binding success and mapped endpoint | Valid Binding success and mapped endpoint | 10.6 ms / 10.1 ms |
| Arch Linux | STUNProtocol | Valid Binding success and mapped endpoint | Valid Binding success and mapped endpoint | 62.1 ms / 63.4 ms |
| Pornaul VM | Cloudflare | Timeout | Local socket `OSError` | No successful RTT |
| Pornaul VM | Google | Timeout | Local socket `OSError` | No successful RTT |
| Pornaul VM | STUNProtocol | Timeout | Local socket `OSError` | No successful RTT |

The VM diagnostic captured the IPv6 error type but not its errno, so it does not identify a specific route or policy cause. The single IPv4 timeout per provider does not prove filtering or provider unavailability. The Arch probe used standalone diagnostic UDP sockets; it establishes provider response from that host at that time, not that a PRNL shared socket or remote participant can use the mapped endpoint. The earlier limited Genesis WAN observations remain in the [v0.5.13.4.1 report](genesis-connectivity-v0.5.13.4.1.md) and are not generalized to NAT/CGNAT.

## Verification

Automated tests cover provider order, alias deduplication, Russian classification/opt-in/hard deny, recent-success ordering, fallback after a rejected provider, stopping after a sufficient result, the eight-probe budget, provider-specific cooldown, suppression of external STUN when internal observations are sufficient, and compatibility of profiles without the external-STUN fields. Test providers are local fake STUN responders; automated tests do not contact public services.

Completed checks on the v0.5.13.4.2 source:

- Targeted STUN, candidate-source, and profile compatibility tests: **PASS**.
- `GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 ./...`: **PASS**; `internal/node` completed in 252.170 seconds, including its existing 50-cycle circuit recovery stress test.
- Targeted `go test -race -p 1 ./internal/node` for External STUN and internal-candidate suppression: **PASS** (1.405 seconds).
- `GOMAXPROCS=1 GOMEMLIMIT=600MiB go vet -p 1 ./...`: **PASS**.
- Linux amd64, `CGO_ENABLED=0` build: **PASS**; the temporary 40,890,256-byte executable had SHA-256 `b4f8080102d38f2434dc86b2d0a7f6e548c0b9b8483227007e596fb884f445c1` and was removed after verification.
- Windows amd64 portable build is a separate Connectivity Checkpoint artifact built from the final pushed `main`; its PE metadata and checksum are reported with the artifact.

No upstream dependency was added or changed, so `THIRD_PARTY_NOTICES.md` and `LICENSES/` do not require changes.
