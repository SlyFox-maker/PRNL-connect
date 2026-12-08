# Connectivity Core Freeze r2 — Integration Review

Date: 2026-12-08

## Review scope and result

The full first-parent range from the Connectivity Core Freeze baseline
`dd15c464bc5693af804ea28807507bbe30efd2a8` through the Arch validation
checkpoint `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4` was reviewed. The two
Genesis implementation commits are `dd60308f0035a68c5185ffcb468b6b026e66a644`
and `85877904a878b437c2fe49211125e32981b7c21d`.

**Review result: no blocking issue found.** The `13b8e23` checkpoint adds
regression coverage and validation documentation only. Production behavior in
the earlier commits is confined to Interactive v3 dialing/session lifecycle,
peer-assisted coordination and endpoint refresh, and a testable extraction of
the existing sequential UPnP discovery fallback. No dependency, Control JSON
schema, DHT protocol, route authorization, registry persistence or Data Plane
code changed in this range.

The review checked authentication, candidate consent boundaries, freshness,
resource bounds and worker shutdown against source and tests. Coordination uses
authenticated libp2p streams and endpoint-signed, session/target-bound offers.
The coordinator cannot rewrite either offer; the destination Peer ID is still
authenticated by libp2p. Candidates are revalidated against address policy and
local receipt-time TTLs. Message size, candidate count, session lifetime,
per-peer requests, concurrent dials and operation deadlines remain bounded.
Work is tied to the existing service, Core, Recovery and Interactive v3
contexts; no parallel Host or Recovery worker was added.

Manual `Connect(target Peer ID)` is the initiating user's explicit request.
The already-advertised coordination capability permits the target to answer a
request from an authenticated connected coordinator with its own signed
candidate offer. This grants no transit, Exit, or user-traffic permission.
Interactive v3 still requires its existing Accept, transcript and proof checks.
No existing consent or authentication check was weakened.

## Published refs

| Ref | Published SHA / target |
| --- | --- |
| `main` at fast-forward integration | `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4` |
| `validation/peer-assisted-genesis` | `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4` |
| `connectivity-core-freeze-r2` annotated tag object | `b6c7730f7c06d4c73c6e97ee68a5eadb47861016` |
| `connectivity-core-freeze-r2` peeled commit | `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4` |
| original `connectivity-core-freeze` peeled commit | `dd15c464bc5693af804ea28807507bbe30efd2a8` |

The original freeze tag was not changed. The GitHub Release facility was not
used. `main` now includes a documentation-only commit after the r2 tag; the tag
remains on the exact reviewed and tested code checkpoint.

## Data Plane checkpoint preservation

These branches were published without changing their commit contents, merge
base, or history. They remain independent of `main`; no Data Plane branch was
merged or rebased.

| Branch | Preserved commit |
| --- | --- |
| `data-plane-v0.6.1-research` | `5b0a219971d4719c217e8dcc8800c9dac8b7a875` |
| `feature/v0.6.2-modular-dataplane-xray-poc` | `d0fc766a04cdf4eb2ba347dbc1d3d9dc06719d6a` |
| `feature/v0.6.3-symmetric-xray-runtime` | `79c2159ce614a531a67c606a310d3f7f9db41082` |

The three checkpoint trees were checked for private-key/certificate and common
token patterns, suspicious credential/key paths, binary diffs and oversized
blobs. Each scan returned zero matches; no binary diff entries or blobs over
5 MiB were found. The original commit SHAs are unchanged.

## Validation evidence and limits

The Go tree at `13b8e23` is byte-for-byte the tree already validated in the
Arch checkpoint report. Its results are reused; the full suite was not repeated
because this integration adds no Go changes after that tested commit.

- Local Linux tests — **PASS**, including Interactive v3, asymmetric Genesis,
  peer-assisted Genesis/endpoint reuse, cancellation, deadline, resource,
  worker lifecycle and Direct-budget-to-Relay regressions.
- Targeted Race Detector — **PASS** for `internal/node` and
  `internal/coordination`.
- Full `go test -p 1 ./... -count=1 -timeout 900s` — **PASS**.
- Full `go vet -p 1 ./...` — **PASS**.
- Linux amd64 and Windows amd64 `CGO_ENABLED=0` cross-builds — **PASS**.
- Physical Windows runtime — **NOT RUN**.
- Peer-Assisted Genesis physical field trials — **OPEN**.
- WAN validation — **NOT RUN**.

The exact commands, durations, resource limits and the local relay fixture are
in [Peer-assisted Genesis — Arch final validation](peer-assisted-genesis-arch-validation.md).
No WAN, SSH endpoint or external service probe was run. Git fetch/push used the
configured origin remote for the explicitly requested ref operations.

## Graphify

The project-scoped `--check`, `build` and final `--freshness` passed after the
integration documentation updates. The generated graph covers the complete
scoped input set and `graphify-out/graph.html` was verified as a non-empty HTML
document. Generated files remain ignored and were not published.

Connectivity Core Freeze r2 is an integration checkpoint, not a public
production release. No GitHub Release was created. Stop here before Advanced
Adaptive NAT Traversal Research.
