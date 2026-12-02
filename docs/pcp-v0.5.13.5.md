# v0.5.13.5 — PCP Support

**Status:** implementation and controlled gateway capability probes complete; no PCP-capable gateway was observed on the two tested paths. This is a research candidate, not a production release. No merge, push, or release is part of this stage.

## Checkpoint and carried limits

The accepted v0.5.13.4.4 checkpoint was at `42acb64` before its documentation and integration checkpoint. Its code and the recorded checkpoint were fast-forwarded into `main`; `main` and `origin/main` were verified at `3c818556c4b6b6c7d5d2872e3f5f06c58e08595f`. The PCP work is isolated on `feature/pcp-support`, created from that checkpoint.

The previous stage's remaining WAN and Windows limits remain open: the WAN results cover only the tested Arch↔Pornaul VM paths, do not generalize to NAT/CGNAT, and native Windows runtime plus Windows↔VM WAN behavior remain unverified. The failed post-connect `peer-assisted-response-rejected` result remains unexplained and is carried forward to NAT Behavior Profiling. Security validation was not relaxed.

The prior Windows EXE size change was a build-flag difference, not a source or dependency reduction. Both artifacts report Go 1.27.3, `windows/amd64`, CGO disabled, and `trimpath`; the 30,104,064-byte artifact additionally used `-ldflags='-s -w'`. The 42,451,456-byte artifact retained symbol/debug sections (15 PE sections, including seven `.zdebug_*`/GDB sections); the stripped artifact had eight PE sections and no `go tool nm` symbols. Both were PE32+ AMD64 console binaries with the same dependency graph and only a statically listed `kernel32.dll` import. Cross-build inspection is not native Windows runtime validation.

## Gateway capability research

Only the OS-selected default IPv4 gateway was contacted. No subnet scan, mapping request, router configuration change, or firewall request was made.

| Path | PCP v2 ANNOUNCE observation | Interpretation |
|---|---|---|
| Arch Linux, current default IPv4 gateway | UDP send failed immediately with connection refused; no valid PCP response | No PCP responder was available on this gateway path during the probe. This says nothing about other routers or networks. |
| Pornaul VM, current default IPv4 gateway | Received an 8-byte NAT-PMP response: version `0`, response opcode `128`, result `1` (unsupported version) to the PCP v2 request | The gateway exposed NAT-PMP version behavior and did not accept this PCP v2 ANNOUNCE. No PCP MAP request was sent. |

Capability probing used one bounded unicast PCP ANNOUNCE to UDP/5351 per gateway. ANNOUNCE has no opcode-specific payload and lifetime zero; it is used only to detect a PCP responder. The PRNL implementation uses the same conservative rule: it attempts PCP mappings only after a successful, valid PCP v2 ANNOUNCE. A gateway that supports MAP but does not answer unicast ANNOUNCE will therefore remain on the existing fallback protocols.

No real PCP MAP, TCP/UDP lease renewal, or router-side deletion was evidenced, because neither tested gateway confirmed PCP support. Fake protocol tests cover those operations instead. The VM's observed NAT-PMP compatibility response is consistent with NAT-PMP's version-0 / PCP-version-2 distinction; it is not proof about every gateway implementation.

## Go library and license review

The pinned go-libp2p v0.50.0 NAT package provides NAT-PMP and UPnP integration but no PCP implementation. The small candidate `github.com/sashahilton00/go-pcp` at `v0.0.0-20200216003203-0d1bc4d3e81a` exposes ANNOUNCE and MAP/renew/delete methods and is marked MIT by its module metadata; the exact revision's [LICENSE](https://github.com/sashahilton00/go-pcp/blob/0d1bc4d3e81a/LICENSE) names Sasha Hilton, copyright 2020. Its upstream README explicitly warns that compliance is incomplete, the server connection was untested, PCP options were not implemented in methods, and message handling could be buggy. Since that code would own retries, listeners, and event lifetimes that do not fit PRNL's bounded existing manager, this stage uses a small standard-library subset instead. The candidate was not added; `go.mod`, `go.sum`, `THIRD_PARTY_NOTICES.md`, and `LICENSES/` remain unchanged. See the [candidate package metadata and README](https://pkg.go.dev/github.com/sashahilton00/go-pcp@v0.0.0-20200216003203-0d1bc4d3e81a).

## Implementation

- Add a small standard-library PCP v2 adapter inside `internal/portmapping`; no dependency was added and `THIRD_PARTY_NOTICES.md` did not need a dependency entry.
- Probe only the OS-selected default IPv4 gateway. The PCP client binds to the route-selected local IPv4 address and checks that the PCP header's client address matches the actual socket source. It uses the connected UDP socket to accept replies only from that gateway, caps response size at the PCP 1100-byte protocol limit, and has a finite deadline/cancellation path.
- Use PCP ANNOUNCE for capability detection, then MAP only the active PRNL IPv4 TCP and UDP/QUIC listeners already selected by the existing manager. There is no THIRD_PARTY option, arbitrary-port mapping, DMZ behavior, firewall-rule request, or IPv6 pinhole implementation.
- Request a finite lease no longer than the existing two-hour policy. PCP nonces remain stable for each listener during the gateway object's lifetime; renewals suggest the last assigned external endpoint. The existing mapping worker schedules jittered renewal, expires stale hints, deletes owned leases on normal shutdown, and re-evaluates after network-generation changes. If a request response is lost or malformed, PRNL makes one bounded best-effort deletion with the same nonce; any remaining lease is finite.
- Respect a PCP error response's retry lifetime for the same mapping request. The existing automatic gateway tries PCP first, then NAT-PMP, then UPnP; a PCP MAP refusal remains non-fatal and the existing protocols continue to serve as fallback.
- Extend `PortMapping` Snapshot and Automation CLI `diagnostics --json` with `protocol_capabilities`, showing detected/unavailable/not-checked state and sanitized reason. A successful PCP MAP remains `mapped · unverified`; it is not treated as proof of inbound reachability.
- `-port-mapping disabled` does not construct the port-mapping manager and therefore sends no PCP, NAT-PMP, or UPnP discovery or mapping requests.

## Validation

Automated fake-based tests cover PCP packet layout and IPv4-mapped address encoding, ANNOUNCE response validation, MAP success and invalid/malformed responses, request/response nonce matching, TCP/UDP scope, stable nonce for renew/delete, suggested endpoint on renewal, finite lifetime enforcement, request error-lifetime suppression, fallback from a PCP MAP rejection to NAT-PMP, JSON capability diagnostics, and manager shutdown deletion. Existing tests continue to cover NAT-PMP renewal/delete, UPnP ownership, no supported gateway, and network-generation invalidation. Automated tests never contact a router or create mappings.

Completed checks:

- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -p 1 -count=1 -timeout 600s ./...` — passed; `internal/node` integration tests took about 267 seconds.
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go test -race -p 1 -count=1 ./internal/portmapping` — passed.
- `GOMAXPROCS=1 GOMEMLIMIT=450MiB go vet -p 1 ./...` — passed.
- Static cross-builds passed for Linux amd64 and Windows amd64 with `CGO_ENABLED=0`, `-p 1`, `-buildvcs=false`, and `-trimpath`. The Windows output was inspected as PE32+ AMD64 console executable. This does not validate Windows runtime behavior.
- `git diff --check` — passed. Temporary cross-build binaries were removed; persistent Go caches remained at the configured user locations.

The Arch and Pornaul VM probes above are the only real gateway tests in this stage. No VPS2 was used, no Russian STUN provider was queried, and no system/router/firewall settings were changed. Since PCP was not supported on either checked path, real PCP lease creation and renewal remain unverified.

## Limits and follow-up

- Existing automatic mapping covers the default IPv4 gateway and active IPv4 TCP/UDP listeners only. PCP IPv6 MAP and firewall pinhole behavior are not implemented.
- PCP does not necessarily reach an upstream NAT or carrier NAT. A successful mapping, on a future supported gateway, would still be labeled unverified until independent reachability evidence exists.
- PCP ANNOUNCE is a conservative capability gate; no MAP request is used as a probe when ANNOUNCE fails.
- An abrupt process crash can leave a PCP lease until its finite expiry. Normal shutdown attempts explicit deletion. The manager's established network-generation policy discards the old endpoint and lets the old gateway's bounded lease expire rather than sending a delete through a changed network.
- Native Windows runtime, Windows↔VM WAN tests, broad NAT/CGNAT behavior, and the unexplained `peer-assisted-response-rejected` observation remain open. The last item is reserved for NAT Behavior Profiling.
- Do not start NAT Behavior Profiling as part of this stage.

## Manual verification

On an authorized network, run the research binary with an isolated test profile and mapping enabled, then request `diagnostics --json`. Inspect `snapshot.PortMapping.protocol_capabilities` for PCP ANNOUNCE state, and inspect `protocol`/`mappings` for the actual fallback protocol. Stop the process normally and verify that PRNL attempts lease deletion. To verify the safety switch, launch with `-port-mapping disabled` and confirm no port-mapping discovery/mapping activity appears. Do not treat an `available` PCP ANNOUNCE or `mapped · unverified` status as public reachability.

## References

- [RFC 6887 — Port Control Protocol](https://www.rfc-editor.org/rfc/rfc6887.html): PCP v2 packet format, ANNOUNCE, MAP nonces, finite lifetime, renewal, and deletion.
- [RFC 6886 — NAT-PMP](https://www.rfc-editor.org/rfc/rfc6886.html): NAT-PMP version 0 and its response to unsupported versions, and its relationship to PCP.
- Existing mapper design: [Automatic Port Mapping Research](automatic-port-mapping-research.md).
- Existing capability and deployment analysis: [PCP and NAT Behavior Research](pcp-and-nat-behavior-research.md).
