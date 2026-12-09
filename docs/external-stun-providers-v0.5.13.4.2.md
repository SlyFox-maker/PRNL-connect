# v0.5.13.4.2 — External STUN Provider Diversity

Status: current Connectivity Core policy reference. The reviewed endpoint catalog is used by a bounded fallback. A STUN response is an observation from one server; it is not proof that an inbound P2P connection is possible and does not change candidate authentication or reachability policy.

## Policy

The standard CLI defaults to internal PRNL STUN `auto` and External STUN `auto`. Internal STUN Auto serves only when the existing reachability policy permits it. New profiles and profiles without a saved External STUN choice use Auto; a saved per-profile choice is preserved. Users can fully disable external requests with `-external-stun-mode disabled`.

PRNL's own listener, AutoNAT, port-mapping observations, Identify, peer-assisted discovery, Distributed STUN, Relay, and other eligible sources take priority. External STUN is considered only when the current eligible PRNL candidate set is insufficient. If a sufficient internal invite candidate appears while fallback is running, the current bounded operation may finish, but no subsequent provider probe starts. After an authenticated P2P connection, in-flight external requests are cancelled. External providers are not contacted periodically as heartbeats.

Automatic fallback is sequential and limited to the reviewed non-Russian `automatic` group. Endpoints whose operator terms are unclear or product-specific are available only on an explicit one-shot `stun external` request in Manual mode (or as user-supplied custom endpoints); they do not silently join Auto fallback. Russian endpoints are excluded by default and require `-external-stun-allow-russian`; they remain last, and `-external-stun-deny-russian` blocks them regardless of other settings. The hard-deny flag is not set by default so that a deliberate opt-in remains possible.

The transient `-external-stun-only-provider host:port` startup option filters eligible requests to one catalogued or configured endpoint for that process. It does not persist in profile settings and does not change catalog defaults. Russian hard-deny and allow rules still apply before the filter; an empty option preserves the existing provider-selection behavior.

The shared operation budget is at most eight actual STUN Binding probes, independent of catalog size. The operation has an eight-second overall timeout, a 900 ms per-provider resolution/probe timeout, and a 45-second automatic retry cooldown. Each provider endpoint has a two-minute failure cooldown; a recent success may reorder endpoints only inside its own policy group and only for 15 minutes. Requests are sequential, use the existing shared QUIC UDP socket and a minimal 20-byte Binding Request, and stop once each usable local socket family has a fresh valid observation. No Peer ID, PRNL metadata, credentials, or optional identifying attributes are sent. Observations remain local, short-lived, and `observed-unverified`.

### Privacy

An external STUN operator can observe the source public IP address, UDP port, and request timing. That can reveal the user's network provider and approximate location to that operator. The Binding request contains no Peer ID, PRNL metadata, credentials, or application traffic. PRNL keeps the mapped endpoint as a short-lived local `observed-unverified` candidate; if the user creates and shares an invitation, the ordinary signed Invite includes the selected candidate endpoint and provenance for the intended recipient. The STUN response itself does not prove reachability. Users who do not want these requests can select `-external-stun-mode disabled`.

## Complete reviewed catalog

The application catalog contains every endpoint requested after the limited availability check: 12 international endpoints and one Russian endpoint. XCALLY's three regional endpoints are one operator group, not three independent providers. The catalog's policy group reflects evidence for automated general-purpose use, not measured quality or guaranteed availability.

| Policy group | Operator | Endpoint | Evidence and handling |
| --- | --- | --- | --- |
| Automatic | Cloudflare | `stun.cloudflare.com:3478/udp` | Official Realtime documentation describes the endpoint and public STUN/TURN offering. Sequential automatic fallback. [Cloudflare Realtime STUN/TURN](https://developers.cloudflare.com/realtime/turn/) |
| Automatic | Google | `stun.l.google.com:19302/udp` | Used as a public ICE/STUN example in Google's WebRTC guide; no SLA is implied. Included as a low-volume fallback. [WebRTC peer connections](https://webrtc.org/getting-started/peer-connections) |
| Automatic | STUNProtocol | `stunserver2025.stunprotocol.org:3478/udp` | Operator documents a public STUN server for standard Binding requests. [STUNProtocol](https://www.stunprotocol.org/) |
| Automatic | XCALLY | `eu-stun.xcally.com:15349/udp` | Published as one of XCALLY's public STUN servers; grouped with its other regions. [XCALLY public STUN servers](https://xcally.atlassian.net/wiki/spaces/XM/pages/1849393153/How+to+use+XCALLY+Public+STUN+servers) |
| Automatic | XCALLY | `us-stun.xcally.com:15349/udp` | Same operator group as EU and SG; does not count as an independent provider. [XCALLY public STUN servers](https://xcally.atlassian.net/wiki/spaces/XM/pages/1849393153/How+to+use+XCALLY+Public+STUN+servers) |
| Automatic | XCALLY | `sg-stun.xcally.com:15349/udp` | Same operator group as EU and US; does not count as an independent provider. [XCALLY public STUN servers](https://xcally.atlassian.net/wiki/spaces/XM/pages/1849393153/How+to+use+XCALLY+Public+STUN+servers) |
| Optional/manual | Flashdance | `stun.flashdance.cx:3478/udp` | Responded in the supplied availability results. Found in community endpoint catalogs, but generic third-party use terms were not confirmed. [Community catalog](https://github.com/pradt2/always-online-stun/blob/master/valid_hosts.txt) |
| Optional/manual | Twilio | `global.stun.twilio.com:3478/udp` | Responded in the supplied results. Twilio documents connectivity for its Video product; unrestricted use by unrelated applications was not confirmed. [Twilio Video network requirements](https://www.twilio.com/docs/video/ip-addresses) |
| Optional/manual | Nextcloud | `stun.nextcloud.com:3478/udp` | Responded in the supplied results. Available documentation is deployment/product-oriented and does not establish a general service commitment. The separately checked `:443` endpoint timed out from the VM and is not in the catalog. [Nextcloud Talk configuration](https://nextcloud-talk.readthedocs.io/en/stable/occ/) |
| Optional/manual | Telnyx | `stun.telnyx.com:3478/udp` | Responded in the supplied results. Documentation is tied to Telnyx SIP/communications use; generic third-party terms were not confirmed. [Telnyx SIP documentation](https://sip.telnyx.com/) |
| Optional/manual | FreeSWITCH | `stun.freeswitch.org:3478/udp` | Responded in the supplied results and is used in FreeSWITCH guidance. General third-party service terms were not confirmed. [FreeSWITCH media handling](https://developer.signalwire.com/freeswitch/media-and-codecs/handling/) |
| Optional/manual | sip.us | `stun.sip.us:3478/udp` | Responded in the supplied results. Public catalogs list the endpoint, but operator terms for arbitrary third-party use were not confirmed. [Community catalog](https://github.com/ilsdevrep/stun-servers-list/blob/master/json_list.json) |
| Russian, separately permitted and last | SIPNET | `stun.sipnet.net:3478/udp` | Responded in the supplied results. SIPNET lists STUN in its telephony-device configuration, not as a general-purpose public service. Requires the separate Russian-provider permission and follows all eligible international endpoints. [SIPNET device settings](https://www.sipnet.net/faq/nastrojki-oborudovanija) |

Optional/manual means the user explicitly triggers a bounded probe; it is not a claim that the endpoint is endorsed or guaranteed. Custom endpoints are treated the same way. Russian classification is applied to known Russian domains even if a custom entry omitted the `ru@` prefix. The hard Russian deny overrides both permission and custom configuration.

## Previously obtained availability results

No public STUN requests were repeated for this catalog update. The following are the already obtained limited results from the Pornaul VM in Russia: one minimal IPv4 Binding request per listed endpoint, validated response source/transaction, and a 3.5-second timeout. The exact mapped address is intentionally omitted. No IPv6 requests were sent because the VM had no IPv6 default route. These checks measure only whether a server answered that VM at that time.

| Endpoint | Pornaul VM result | RTT |
| --- | --- | ---: |
| `stun.cloudflare.com:3478` | PASS, valid Binding Success | 61.9 ms |
| `stun.l.google.com:19302` | TIMEOUT | — |
| `stun.flashdance.cx:3478` | PASS, valid Binding Success | 79.1 ms |
| `global.stun.twilio.com:3478` | PASS, valid Binding Success | 94.3 ms |
| `stun.nextcloud.com:3478` | PASS, valid Binding Success | 105.0 ms |
| `stun.nextcloud.com:443` | TIMEOUT; excluded from catalog | — |
| `stun.telnyx.com:3478` | PASS, valid Binding Success | 107.4 ms |
| `eu-stun.xcally.com:15349` | PASS, valid Binding Success | 154.1 ms |
| `stun.freeswitch.org:3478` | PASS, valid Binding Success | 192.0 ms |
| `stun.sip.us:3478` | PASS, valid Binding Success | 200.8 ms |
| `us-stun.xcally.com:15349` | PASS, valid Binding Success | 220.7 ms |
| `stunserver2025.stunprotocol.org:3478` | PASS, valid Binding Success | 239.8 ms |
| `sg-stun.xcally.com:15349` | PASS, valid Binding Success | 310.8 ms |
| `stun.sipnet.net:3478` | PASS, valid Binding Success | 70.4 ms |

The separately obtained Arch results include valid responses from Cloudflare, Google, STUNProtocol, and all three XCALLY regions over IPv4 and IPv6. Google therefore remains present despite its single VM timeout. A timeout is not proof of filtering or service failure. A valid mapped endpoint is not proof of inbound reachability, NAT traversal, or suitability for another peer.

No provider result is generalized to other networks, operators, or times. No precise external address of the research machine is included.

## Verification and boundaries

Automated tests use local fake STUN responders and cover catalog membership and grouping, XCALLY operator grouping, Russian allow/deny and last priority, custom-provider handling, recent-success ordering, the shared eight-probe budget, sequential fallback, early stop, cancellation, and suppression when PRNL's own candidate sources are sufficient. Tests never send requests to public STUN services.

The catalog does not add TURN, a signaling service, or a transport. External STUN remains a last-resort endpoint observation; invitation candidates keep their source and unverified claim. Real inbound connectivity and NAT/CGNAT behavior must be evaluated separately. The existing DCUtR stability issue remains a release blocker.

## Bidirectional Genesis WAN validation

This limited run used two new task-owned profiles on Arch Linux (Mexico) and the Pornaul VM (Russia). Each profile began with a newly created identity, empty Registry/observations, and zero connected peers. VPS2 was not accessed or used as a PRNL participant, entry point, Relay, or coordinator. Both processes listened on IPv4 TCP and QUIC with OS-assigned ports, `-port-mapping disabled`, and `-relay-mode disabled`. No router, firewall, UPnP, NAT-PMP, route, or system service was changed. Test traffic used libp2p QUIC directly; SSH only transferred the test binary and carried CLI input/output.

The task binary was Linux amd64, built with `CGO_ENABLED=0` from worktree changes based on `6f983514b9d9665933fcf6bf3e5877392658503f`; its SHA-256 was `798877e804977f4ce8836b0fd82b6ab5e58a2f59c36488dea2acc0807aa51b53`. The binary was copied once to the VM and its SHA-256 was verified before launch. All exact external IP literals are omitted here; runtime address family, transport, and UDP port are retained so the path can be distinguished without publishing the research endpoints.

| Scenario | Result | Candidate provenance and provider requests | Runtime path and services | Timing / Ping |
| --- | --- | --- | --- | --- |
| A — Arch Advanced Invite → VM dial | The single-sided Advanced Invite dial did not connect: QUIC reported `timeout: no recent network activity`; no DHT routing peers or Relay path were available. After the old candidate expired, a fresh Interactive Invite/Accept/Confirm exchange succeeded. | Arch Advanced Invite: `external-stun`, `observed-unverified`, IPv4/QUIC. The successful Interactive Invite and VM Accept each contained `external-stun` candidates. Cloudflare answered; Arch recorded 2 Binding requests total (one for the first Advanced Invite and one for a fresh candidate), VM recorded 1. An earlier exchange was rejected as stale/expired; a fresh exchange was then completed. | **Direct QUIC**, no Relay; runtime endpoints matched the exchanged UDP ports: Arch external candidate `/ip4/[redacted]/udp/40865/quic-v1`, VM `/ip4/[redacted]/udp/59517/quic-v1`. Arch's local QUIC port was 33031 and VM's was 59517. TCP listeners were active but not selected. Control state revision 2 and peer discovery were observed on both nodes. | The successful fresh Interactive exchange and `connected direct` event were captured within a 5.5-second command sequence; exact dial duration was not separately instrumented. Explicit Ping: Arch→VM 310.8 ms; VM→Arch 261.4 ms. |
| B — VM Advanced Invite → Arch dial | The single-sided Advanced Invite dial did not connect: QUIC reported `timeout: no recent network activity`; no DHT routing peers or Relay path were available. Interactive Invite/Accept/Confirm then succeeded. | VM Advanced Invite: `external-stun`, `observed-unverified`, IPv4/QUIC. The successful Interactive Invite and Arch Accept each contained `external-stun` candidates. Cloudflare answered once on each profile: VM 1 Binding request, Arch 1. | **Direct QUIC**, no Relay; runtime endpoints matched the exchanged UDP ports: VM `/ip4/[redacted]/udp/49551/quic-v1`, Arch `/ip4/[redacted]/udp/19009/quic-v1`. VM's local QUIC port was 49551 and Arch's was 40345. TCP listeners were active but not selected. Control state revision 2 and peer discovery were observed on both nodes. | 48.4 seconds from the VM's Advanced Invite command to receipt of the `connected direct` event, including CLI/SSH exchange time. Explicit Ping: Arch→VM 299.3 ms; VM→Arch 259.3 ms. |

In both scenarios, `-port-mapping disabled` reported zero active mappings; the processes did not discover or request NAT-PMP/UPnP mappings. The VM had no selected IPv6 route, and only IPv4 listeners were configured for this test, so IPv6 was not tested. Reachability stayed `Unknown` on both profiles throughout; the successful pairwise connection does not promote either STUN observation to globally confirmed reachability.

After each authenticated connection, the request counts remained unchanged during an additional five-second observation window (A: Arch 2, VM 1; B: Arch 1, VM 1). No optional/manual or Russian provider was contacted, no external request was sent after connection, and no Relay circuit or Connection Coordination path was used.

The evidence indicates that, for these two network paths at that time, the one-sided Advanced Invite dial to an observed UDP endpoint timed out, while the signed Interactive exchange's coordinated direct QUIC checks succeeded. The timeout did not identify the NAT mapping/filtering type, and this result is not a general claim about NAT/CGNAT. The successful path is not a confirmed DCUtR upgrade: it was an Interactive Invite coordinated direct connection, with Relay disabled. The candidate's `observed-unverified` claim remains distinct from the later authenticated, live Direct connection.
