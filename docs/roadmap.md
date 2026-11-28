# Roadmap

The current v0.4 release adds Dynamic Bootstrap Recovery to Control Protocol state exchange, discovery, route candidates, and the TUI Network Inspector. It does not forward user traffic. See [Dynamic Bootstrap and Recovery](dynamic-bootstrap.md). Future stages require separate implementation tasks.

- **v0.6 — Multi-Transport Manager & Xray Integration:** add versioned transport negotiation and per-transport handlers over the protected Control Plane. See [Transport Negotiation and Access Exchange](transport-negotiation.md).
- **Relay and Exit Nodes:** implement transit and egress services with explicit permission, basic resource limits, and Admission Control before accepting sessions. See [Distributed Load Balancing and Admission Control](load-balancing.md).
- **Quality Monitor & Intelligent Egress Selection:** measure route and egress quality, introduce bounded dynamic load balancing and Fair Queuing, and select among alternative Next Hops and Exit nodes. See [Distributed Load Balancing and Admission Control](load-balancing.md) and [Resource Reachability and Egress Selection](resource-reachability.md).
