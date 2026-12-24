# Console access and audit

The same installation can use browser sign-in, separate service credentials
and anonymous probes. Existing Basic, Bearer and anonymous policies continue
to work without OIDC. See the [policy table](../README.md#access-policies).

## Browser sign-in

Register a confidential authorization-code client with the HTTPS callback
shown below. Require PKCE S256. Allow the `openid` and `groups` scopes and
include groups as a string array in the ID token when using group membership.
Serve the console and `/auth/` on the same HTTPS origin. Forward `/ui/`,
`/auth/` and the public API without rewriting the host. Keep callback query
strings and cookies out of proxy logs.

```yaml
oidc:
  issuer: https://identity.example.test
  client_id: alertforge
  client_secret_file: /run/secrets/oidc-client
  redirect_url: https://alerts.example.test/auth/callback
  session_ttl: 1h
roles:
  - name: viewers
    groups: [monitoring]
  - name: operators
    groups: [oncall]
  - name: reviewers
    subjects: ["oidc:example-reviewer"]
  - name: senders
    subjects: ["bearer:monitoring"]
auth:
  ui: {type: oidc, roles: [viewers, operators, reviewers]}
  api: {type: oidc, roles: [viewers, operators, reviewers]}
  silences: {type: oidc, roles: [operators]}
  audit: {type: oidc, roles: [reviewers]}
  ingest:
    type: bearer
    roles: [senders]
    sources:
      - {id: monitoring, token_file: /run/secrets/monitoring}
  metrics: {type: basic, users_file: /run/secrets/scrapers}
  probes: {type: none}
```

`validate` checks syntax offline. `serve` reads credential files and performs
issuer discovery. Opening `/ui/` starts login; a verified callback opens
Overview. The browser receives a Secure, HttpOnly, SameSite=Lax session
cookie. Sessions end at the earlier of ID token expiry or `session_ttl`
(1 minute to 24 hours, default 1 hour). Restart clears sessions. Sign out
ends the local session; the identity provider may still have a session.

## Permission boundaries

Each list of roles is an **OR**. A member matches an exact `basic:username`,
`bearer:source-id`, `oidc:sub` or an OIDC group. Roles apply to endpoint
groups, not individual alert rows. Each endpoint verifies its own policy;
UI access alone never authorizes API reads. Missing credentials return
401, authenticated principals without a matching role receive 403.
Without `roles`, Basic and Bearer admit every identity configured in
that policy. Anonymous policies cannot have roles.

OIDC requires explicit UI and API roles. It is not accepted for ingestion,
metrics, probes or the default. In OIDC mode administrative policies can
be omitted, use OIDC roles or explicitly use `none` for public access.
`auth.silences` and `auth.audit` never inherit `auth.default`.

## Administrative history

System shows the audit log when enabled. Query `GET /api/v1/audit?limit=20`
and pass `next` as `before` for the next page (maximum 100). State records
each committed silence creation, edit and expiry with sequence, time, actor,
resource ID and revision. Anonymous writes have actor `anonymous`.
Schema 8 imports existing revisions. Records persist independently of
History retention. No comments, matchers, session IDs or tokens are copied.
This log covers successful administrative changes, not login attempts,
read access, configuration file edits or offline commands.
