# DCUtR Integration Test Stabilization

## Status

Unresolved and release-blocking. Track the investigation in v0.5.10; do not publish a public release until the timeout cause is understood and repeatable validation passes. This is currently classified as a test reliability issue; no DCUtR production behavior was changed by v0.5.8 Connection Coordination or the v0.5.9 Recovery integration.

## Observed evidence

- On the v0.5.7 `main` baseline (`476df17`), three repetitions of `TestLocal(QUIC)?DCUtRUpgradeThroughRelay` included a failure in `TestLocalQUICDCUtRUpgradeThroughRelay`. It timed out after about 10 seconds with zero DCUtR attempts, while the relay reservation and relay connection were present.
- On v0.5.8, earlier full or targeted runs also intermittently failed the TCP or QUIC relay-upgrade test. Repeated isolated runs passed, and the final full serial test suite passed.
- On the v0.5.9 development branch, three repeated isolated runs of the TCP DCUtR, QUIC DCUtR, and relay-preservation tests passed. This does not explain or clear the previously observed intermittent zero-attempt timeout.
- On the v0.5.10 stabilization branch (2026-11-29), the serial full suite failed once in `TestLocalQUICDCUtRUpgradeThroughRelay` after the Relay reservation, relayed connection, and Ping had succeeded. The endpoint reported `failed to initiateHolePunch` while reading the DCUtR `CONNECT` message because the remote stream was reset. The monitor still showed zero counted attempts/successes/failures, so the event was a protocol/setup error before the tracer's normal attempt counter. One immediate isolated rerun of that exact test passed in 0.31 seconds. The full-suite failure is therefore intermittent; its trigger and relationship to preceding tests remain unproven.
- On v0.5.13.1, the tracer and TUI were extended to separate direct dial, coordination, synchronized attempt start, candidate absence, and pre-attempt protocol/setup errors. The targeted DCUtR regression tests passed three isolated repetitions and the full serial Go suite passed. This improves classification but does not identify the trigger of the older intermittent failure and does not clear the blocker.
- WAN testing in v0.5.13.1 confirmed a direct mapped path and a separate forced relay-only path. No WAN DCUtR attempt was claimed: the `-relay-only` diagnostic gate intentionally blocks direct participant connections, while the opt-in local DCUtR bypass is restricted to loopback addresses. See [the v0.5.13.1 WAN report](connectivity-diagnostics-v0.5.13.1.md#wan-test-matrix).
- The DCUtR service and its test source were unchanged from v0.5.7. The failure therefore predates Connection Coordination; the available runs do not establish a precise root cause.

The observed behavior is consistent with a timing-sensitive local relay/DCUtR setup or event-start path, but that remains a hypothesis. A zero-attempt timeout should be distinguished from a started punch that fails its direct dial.

## Follow-up

In v0.5.10, inspect the relay reservation and DCUtR event sequence on each endpoint, identify why a local QUIC test can reach its timeout before a tracer attempt starts, and verify cleanup between repetitions. Keep the test's protections intact; do not hide the issue by weakening the diagnostic gate, removing assertions, or arbitrarily increasing the timeout. Track any production fix separately if the investigation finds one.

## Scope boundary

This task does not change the coordination protocol or add Recovery strategy selection. It is not evidence about real NAT behavior. WAN and CGNAT testing also remains scheduled for v0.5.10.
