# Future Transport Negotiation and Access Exchange

This document records the design target for **v0.6 — Multi-Transport Manager & Xray Integration**. PRNL CONNECT v0.4 does not negotiate Data Plane transports, issue transport credentials, or create transit sessions. The existing `/pornaul/control/1.0.0` implementation supports bounded node-state exchange; its current one-request/one-response stream format must not be assumed to support the asynchronous exchange below. Introducing this envelope requires an explicitly versioned, compatible Control Plane extension and its own implementation task.

## Message envelope and dispatch

Future transport messages will travel only over authenticated, encrypted libp2p Control Plane connections. A bounded universal envelope will contain:

```json
{
  "type": "transport.request",
  "transport_id": "<registered transport ID>",
  "schema_version": "<transport message schema version>",
  "request_id": "<unique request correlation ID>",
  "payload": {}
}
```

`type` distinguishes requests, responses, errors, revocations, and session lifecycle messages. `request_id` correlates an answer to the initiating request; it is not an authorization token. The envelope carries a transport-specific payload whose request and response schemas are owned by that transport handler. The exact types, version syntax, size limits, deadlines, and error codes will be specified with the v0.6 protocol extension. Unknown message types, unregistered transport IDs, unsupported schema versions, malformed payloads, and unmatched responses must fail explicitly without altering other sessions.

A Transport Dispatcher will validate the common envelope, bind it to the authenticated remote Peer ID, and route it to a handler in an extensible Transport Handler Registry. Handlers will declare their Transport ID, supported schema versions, capabilities, and independent request/response validators. Registering another handler should not require changing the envelope or the main Control Protocol dispatch logic. Peers will negotiate the intersection of supported transport IDs, versions, and capabilities before sending a transport-specific request. No common version or required capability means negotiation fails cleanly. An asynchronous request may receive a later answer or a separate rejection; implementations must correlate, expire, and cancel pending requests without assuming one stream equals one session.

## Authorization and admission

An authenticated Peer ID establishes who sent a request, not permission to use a transport. Before creating a session or issuing access parameters, the receiving node must check its enabled service, the requester's authorization, transport policy, [Admission Control](load-balancing.md), and current resource limits. Rejection must not create a partially active session. Where the transport supports it, access will be individual to the authorized peer or session, limited in time and scope, and revocable; revocation and expiry must close or disable the associated access as the transport permits. A transport that cannot enforce those properties must declare the limitation and be governed by an explicit policy rather than silently claiming revocability.

Request IDs alone do not prevent replay. Session-creation and credential-issuing requests need bounded freshness, an authenticated requester binding, expiry, and a replay cache or equivalent idempotency rule. Retries must not allocate duplicate sessions or issue unintended extra access. Pending requests, active sessions, credential lifetimes, and revocations have separate lifecycle management with timeouts, cancellation, cleanup after disconnect, and resource accounting. Control Plane capacity remains reserved during Data Plane overload.

## Confidentiality and next-hop scope

Transport credentials and access parameters are private responses to the authorized adjacent peer. They must never enter the public Peer Registry, DHT, State Propagation, route advertisements, logs, diagnostics, or Snapshot APIs. Public capability declarations may identify supported transport IDs and versions, but they are not credentials or proof of service readiness. Diagnostic events should contain only non-secret status and correlation data that cannot grant access.

Negotiation follows [Next-Hop Routing](next-hop-routing.md): each node selects and negotiates only its own next hop. An upstream node does not choose later hops or distribute another node's credentials. A route candidate is insufficient to request transit; the immediate neighbor must provide and authorize the relevant service. Transport-specific Data Plane traffic remains outside Control Plane streams.

## Delivery boundary

The v0.6 work will define the concrete envelope extension, handler API, version matrix, per-transport schemas, replay limits, authorization rules, and lifecycle tests before activating any transport. This document adds no runtime behavior.
