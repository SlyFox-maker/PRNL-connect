# NAT.7.1 — Targeted Connectivity Improvements

**Status:** Targeted diagnostics started; no production defect confirmed. This checkpoint records bounded results and setup limitations; it does not claim all NAT.7.1 priorities closed.

## Scope and artifacts

- Branch: `feature/nat-7-1-connectivity-improvements`; base `a97e5b01f0a21c9c3c803deab442304b4c01a419`.
- Production binary: standard Linux binary from source `49de6d7d15b252b69e95e232d6baf75bfa25c11d`, SHA-256 `7b0990fadfd238530e7360fe2b5115329299af39ff03af3bb36cbd6a0fdc6c7d`.
- Immutable LAB.7 evidence remains in the original report, manifest and outcome JSON. No row was modified or replaced.
- Lab preflight was VERIFIED before NAT.7.1 runs: external network disabled, task namespaces available, OOM=0, MemAvailable about 1.03 GiB, free swap 4.84 GiB, PSI near 0, task filesystem free about 6.3 GiB. Runs were sequential and task-owned cleanup passed.

## Targeted diagnostic results

| Question | Execution | Result | Interpretation |
|---|---|---|---|
| Correct coordinator-assisted H13-like check | New standard-binary v6 run, seed 770712, A=ADM/APDF, B=EIM/APDF, third task-owned coordinator, Direct target required, no independent-observer override, both Invite directions | **TIMEOUT / INCONCLUSIVE**. Environment, coordinator and v6 readiness stages passed; both directions timed out before a successful v6 session (`interactive_v6_scenarios=0`), no grant flow, authentication or proof. Cleanup and packet-capture setup passed. | This is a new NAT.7.1 diagnostic execution, separate from H13's immutable LAB.7 setup failure. It does not establish a coordinator grant or target-path regression. The sanitized runner reported zero candidate packet tuples, so the next discriminator requires diagnosing the v6 readiness/candidate lifecycle, not repeating this exact run. Run id `7fb3fd9250983bed63cc`; JSONL is task-local at `/var/tmp/prnl-nat71-results/h13-corrected.jsonl` and is not committed. |
| H11 with full 120-second active window | Attempted same H11 UDP QUIC-blocked profile with `--connect-timeout 120`; no production deadline or attempt budget changed | **SETUP/HARNESS FAILURE; no network result.** The stock lab CLI rejected 120 seconds at its 5..90 bound. A temporary local bound adjustment admitted parsing but the runner returned `harness_result_invalid` before creating a valid JSONL record. The temporary harness edit was reverted. | No conclusion about the 120-second Core behavior, TCP fallback, candidate freshness, or Relay preservation. Do not count as TIMEOUT. A follow-up needs a runner path that preserves its bounded structured-result contract at the production deadline; no additional run was made. |

## Evidence review

- LAB.7 H03–H06 remain packet-verified TIMEOUTs with no ICE nomination. The available outcomes show EIM observer mapping differs from ADM peer-specific mappings where applicable. This is consistent with the declared model and does not by itself identify a production defect. Candidate eligibility and packet delivery remain distinct; no predictor policy or budgets were changed.
- H08 still shows matching N+1 mappings without nomination. No authenticated causal failure boundary was exposed; ICE role/check synchronization and candidate-pair eligibility remain unresolved rather than attributed to production.
- H11 nominated ICE, but the fixture blocks only peer QUIC datagrams and does not independently control peer TCP NAT policy. The 120-second attempt did not produce valid harness evidence, so no transport fallback claim is possible.
- H14's authenticated Relay fallback remains preserved evidence. This NAT.7.1 execution did not invalidate it.
- No Regression Knowledge Base defect entry is warranted: neither targeted run established a production regression. No production source, predictor portfolio, strategy order, weights, deadlines or budgets changed.

## Disposition

The coordinator check did not complete authenticated connectivity, and the full-window H11 diagnostic was blocked by the harness result contract. ADM/APDM cause attribution and actual transport-failure fallback are still open within the authorized NAT.7.1 scope. No further identical experiment should run without a setup fix or a discriminating hypothesis. No WAN, push, merge, Invite redesign, NAT.7.2, or Grand Challenge work was performed.
