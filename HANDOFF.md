# PRNL Connect Handoff

## Current task — NAT.6.0 ICE evidence confirmation

**Objective/result:** close the standalone Pion ICE packet-evidence gap using a bounded 3–5 trial Level 2 NAT↔NAT series. Three fully captured independent runs completed: two selected a nominated srflx↔srflx pair and exchanged payload both ways; one timed out before endpoint delivery. Candidate/socket, LAN/WAN packet, conntrack and route evidence are recorded in [`docs/reports/nat-6-0-cold-genesis-root-cause.md`](docs/reports/nat-6-0-cold-genesis-root-cause.md). No PRNL production code or dependencies changed.

**Branch/worktree/base:** `feature/nat-6-0-cold-genesis-investigation`, `/home/sly/PRNL Connect-nat60`, starting checkpoint `7f1505d0aa28ef064e2df29081b5dfefd888de1d`. Documentation checkpoint remains local; do not push or merge.

**Evidence:** seeds `20261221` (FAIL), `20261223` (PASS), `20261224` (PASS); each valid run used fresh network namespaces and conntrack state, one approximate Linux NAPT router per peer, no Relay/TURN or bypass route, and four capture outputs covering both endpoint sockets plus both routers' LAN/WAN interfaces. Observer candidates matched socket ports in the two passes; selected pair was nominated srflx↔srflx; no peer-reflexive candidates appeared. The failed run's A peer mapping changed from announced port `41101` to `19188`, remained UNREPLIED and delivered no checks to endpoint sockets. Passing runs retained candidate ports in peer mappings, showed bidirectional endpoint payload and OPEN conntrack flows. The inbound-check/response timing is consistent with Pion's triggered-check handling, but the three-run sample cannot isolate its causal contribution. Two controller setup/collection attempts were not valid network trials and are documented separately.

**Socket finding:** a second reader over `SharedNonQUICPacketConn` would compete for quic-go's shared non-QUIC packet channel and could consume STUN messages intended for PRNL. Pion-over-shared-socket is feasible only with one bounded dispatcher/owner for PRNL STUN and ICE traffic. Native Windows/runtime integration was not tested.

**Validation/checks:** Pion ICE v4.0.10 helper build and isolated trials ran sequentially; lab preflight, route/bypass checks, packet captures, conntrack review and namespace cleanup passed. `git diff --check` passed. Graphify 0.9.53 `--check`, `build`, and `--freshness` passed; freshness is CURRENT across 342 scoped inputs, with 5,225 nodes, 14,125 edges, 242 communities, and updated HTML. No full Go suite, vet, Race, cross-build, WAN or further lab matrix was run because production code/dependencies did not change and the authorized run budget is exhausted. Create one local commit next.

**Task-owned state:** no experiment processes remain; task namespace cleanup passed. Sanitized evidence is retained at `/var/tmp/prnl-nat60-evidence/ice-confirmation-summary.json`; raw captures and helper artifacts were removed after analysis. Persistent caches and user data were untouched.

**Invariants/exclusions:** no Relay/TURN, no alternate route, no outside network, no WAN/SSH, no production policy change, no NAT.6 implementation, no NAT.7, no Data Plane, no push or merge. Pion payload is not PRNL Peer-ID authentication or Invite v4 session proof. The Linux NAPT result is approximate and not a real-device NAT classification or measured success rate.

**Completion:** focused documentation, bounded experiments, and Graphify update are complete. Recheck final Git state and whitespace, create one local documentation checkpoint, report its SHA, and stop.
