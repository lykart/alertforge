# 0033. Target client compatibility rather than feature parity

Status: Accepted

For v0.1.0, existing senders, Grafana and amtool should be able to use
the stable Alertmanager v2 HTTP contract and management paths without
client code changes. Test request and response semantics, errors, access
and externally visible state against the pinned server. Document required
configuration changes. Keep migration, delivery and HA as product checks.

Do not duplicate the upstream UI, CLI, internal notification log or
cluster protocol to satisfy this contract. Experimental RPC and Event
Recorder formats, distributed tracing and a standalone template CLI are
not release gates. History and audit serve native investigation workflows;
they do not implement an upstream event stream for external consumers.

Expose probe aliases under the existing service policy. Apply optional TLS,
client verification, path prefix and API v2 CORS at the public listener.
Keep a separately bound service listener independent for private senders
and probes. Transport authentication does not grant application roles.
