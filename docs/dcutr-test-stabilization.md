# DCUtR Integration Test Stabilization

## Status

Unresolved and release-blocking. Track the investigation in v0.5.10; do not publish a public release until the timeout cause is understood and repeatable validation passes. This is currently classified as a test reliability issue; no DCUtR production behavior was changed by v0.5.8 Connection Coordination or the v0.5.9 Recovery integration.

## Observed evidence

- On the v0.5.7 `main` baseline (`476df17`), three repetitions of `TestLocal(QUIC)?DCUtRUpgradeThroughRelay` included a failure in `TestLocalQUICDCUtRUpgradeThroughRelay`. It timed out after about 10 seconds with zero DCUtR attempts, while the relay reservation and relay connection were present.
- On v0.5.8, earlier full or targeted runs also intermittently failed the TCP or QUIC relay-upgrade test. Repeated isolated runs passed, and the final full serial test suite passed.
- On the v0.5.9 development branch, three repeated isolated runs of the TCP DCUtR, QUIC DCUtR, and relay-preservation tests passed. This does not explain or clear the previously observed intermittent zero-attempt timeout.
- The DCUtR service and its test source were unchanged from v0.5.7. The failure therefore predates Connection Coordination; the available runs do not establish a precise root cause.

The observed behavior is consistent with a timing-sensitive local relay/DCUtR setup or event-start path, but that remains a hypothesis. A zero-attempt timeout should be distinguished from a started punch that fails its direct dial.

## Follow-up

In v0.5.10, inspect the relay reservation and DCUtR event sequence on each endpoint, identify why a local QUIC test can reach its timeout before a tracer attempt starts, and verify cleanup between repetitions. Keep the test's protections intact; do not hide the issue by weakening the diagnostic gate, removing assertions, or arbitrarily increasing the timeout. Track any production fix separately if the investigation finds one.

## Scope boundary

This task does not change the coordination protocol or add Recovery strategy selection. It is not evidence about real NAT behavior. WAN and CGNAT testing also remains scheduled for v0.5.10.
