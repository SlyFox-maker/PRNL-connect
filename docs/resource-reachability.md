# Future Resource Reachability and Egress Selection

This is an architectural decision for work after v0.3.3. No resource probing, Exit service, proxying, or automatic traffic redirection is implemented now.

The Resource Reachability Cache will be independent of the Peer Registry and Next-Hop Routing Table. A resource key will contain a domain name or IP address, port, and network protocol. Probe results must distinguish TCP, UDP, DNS, and application-protocol reachability rather than treating HTTP/HTTPS as the only resources. Records may represent a local connection attempt or an attempt through one specific Exit peer. They will have `reachable`, `unreachable`, `unknown`, or `stale` status; positive and negative TTLs; probe type; error reason; latency; success percentage; measurement count; and last-check time. Records will be bounded in memory and by expiry and probe frequency.

A future Egress Selector will compare multiple permitted Exit peers for the same resource using both the quality of the PRNL route to the Exit and the Exit-to-resource result. Geography may be an additional preference, but is not required. An Exit must explicitly permit Exit Service and resource checks. Planned checks include limited startup work and on-demand checks, with abuse controls and no network-wide polling of every peer for every resource. Other peers' unverified claims are not proof of resource reachability, and user connection history must not be broadcast. Active connections must retain their chosen route for their lifetime rather than switching it on every cache refresh.

These records will never be mixed into next-hop route advertisements: a route to an Exit peer says nothing about the Exit's ability or permission to reach a particular internet resource.
