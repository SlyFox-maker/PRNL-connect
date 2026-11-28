# Future Distributed Load Balancing and Admission Control

This document records a future design. PRNL CONNECT does not currently accept transit sessions, provide an Exit service, measure resource reachability, or balance user traffic. Route candidates in the current Control Plane are not forwarding paths.

## Load and capacity model

Each node will estimate its own load automatically from CPU and RAM use, network throughput and saturation, active session count, link latency, and queue depth and wait time. Operators will be able to set bandwidth and concurrent-session limits, including separate limits for Relay and Exit service. Measurements must distinguish configured capacity from observed utilization and service readiness. A node with an advertised role is not necessarily available to accept a new session.

Load reports shared with direct neighbors through the Control Protocol will be bounded, aggregated, and time-limited. They may include capacity bands, utilization bands, queue pressure, admission state, measurement time, and a monotonic state revision. They must not disclose individual sessions, destinations, resource checks, or user connection history. Remote reports are hints, not proof of available capacity; recipients must validate size, age, revision, and sender identity, and use local observations when choosing a route. The existing Control Protocol version and schema must be extended deliberately and documented before these fields are transmitted.

## Admission and routing

Before accepting a new transit session, a Relay or Exit will enforce its local bandwidth and session limits and reject admission when overloaded or when the required service is not explicitly enabled. It will reserve enough CPU, memory, bandwidth, and queue capacity for the Control Plane so discovery, state exchange, and shutdown remain responsive under Data Plane load. Fair Queuing will prevent one participant or flow from monopolizing shared bandwidth; the exact scheduling policy and abuse limits belong to the Relay and Exit implementation.

Local route cost may later incorporate measured path quality and load, with stale reports penalized or ignored. A route decision must also satisfy transport compatibility, verified connectivity, service permission, and admission policy. The selector should retain several eligible Next Hop and Exit alternatives. Hysteresis, minimum hold times, and separate overload and recovery thresholds should prevent constant route or admission-state switching. Existing sessions should keep their selected route when possible; overload should primarily affect admission of new sessions. A broken route may require a separately specified recovery mechanism.

## Resource-aware egress

The future Quality Monitor and Intelligent Egress Selector will combine quality inside PRNL with the selected Exit's demonstrated ability to reach a specific resource. The [Resource Reachability Cache](resource-reachability.md) remains independent of the Peer Registry and Next-Hop Routing Table. Its local or Exit-specific results can inform egress selection, but a low route cost or an unverified remote claim does not establish resource reachability. Multiple alternative Exit nodes may be kept for one resource. Selection must respect explicit Exit Service and probe permission and must not cause network-wide probing for each destination.

## Delivery stages

- **Relay and Exit Nodes:** implement basic local resource limits, Control Plane reservation, service permission, and Admission Control before accepting transit sessions. Keep overload rejection explicit and preserve established sessions where possible.
- **Quality Monitor & Intelligent Egress Selection:** add quality measurements, bounded aggregate load exchange, dynamic route costs, alternative selection, Fair Queuing policy, and hysteresis. Integrate resource-specific reachability without distributing user history.

Neither stage is implemented by this document. Any future protocol fields, admission errors, metric retention, and selection rules require their own implementation task and tests.
