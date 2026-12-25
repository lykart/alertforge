# Console access and audit

The same installation can use browser sign-in, separate service credentials
and anonymous probes. Existing Basic, Bearer and anonymous policies continue
to work without OIDC. See the [policy table](../reference/configuration.md#access-policies).

## Browser origins and paths

`server.cors_origin` is a fully anchored Go regular expression matching
the entire browser origin, including scheme and non-default port. Escape
literal dots. Empty disables CORS. Only public `/api/v2/` routes support
cross-origin GET, POST and DELETE, with OPTIONS preflight cached for 600
seconds. Credentials mode `include` is not enabled. Use explicit
Authorization headers; cookie-based cross-origin silence writes remain
blocked. CORS is not an access policy. UI sessions and native API requests
remain same-origin.

For `server.route_prefix: /monitor`, configure both the OIDC provider and
`oidc.redirect_url` with `https://alerts.example.test/monitor/auth/callback`.
Preserve the prefix at the proxy. The embedded UI uses the configured path
at runtime; for Vite development set `ALERTFORGE_ROUTE_PREFIX=/monitor`.
The prefix must start with `/` and have no trailing slash except for `/`.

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

## Local Keycloak test

Run `task test:oidc` from the repository root with Docker, Node.js and
OpenSSL 3+ installed. The test builds the application image, starts a
disposable Keycloak 26.4.7 realm and opens the console in Chromium.
Both HTTPS origins are local. The test generates a certificate, client
secret, service token and four synthetic users in a private temporary
directory. It removes the containers and directory when the run ends.

The confidential client requires S256 and has an optional `groups` client
scope with a Group Membership mapper. Set **Token Claim Name** to `groups`,
enable **Add to ID token** and disable **Full group path** for bare group
names. The fixture checks the viewer, operator and reviewer separately,
denies access to an unassigned user, and verifies that the service token
only authorizes ingestion. The 30-second token lifetime is shorter than
the one-minute local session limit. Restarting the application clears
sessions while retaining the operator's silence audit records.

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
`auth.silences`, `auth.audit` and `auth.reload` never inherit `auth.default`.

## Administrative history

Query `GET /api/v1/audit/events?limit=20` for all administrative events.
`GET /api/v1/audit` returns only committed silence creations, edits and
expirations, with the original actor, silence ID and revision. Both require
`auth.audit`. Pass `next` as `before` for the next page (maximum 100).
State retains these records independently of History retention.

The additional events have revision zero:

- `config.reload` on `notifications` records a successful HTTP reload or
  SIGHUP. The audit entry commits with the notification replan. If the
  transaction fails, the process keeps its previous configuration.
- `access.denied` identifies the attempted operation: `silence.write`
  (v1 and v2), `config.reload` or `audit.read` (either endpoint).
  Only authenticated role or browser write restrictions produce entries.
  If State cannot record a denial, the request stays forbidden and the
  server logs the operation without request details.

These events use the verified `basic:username`, `bearer:source-id` or
`oidc:sub`, `system:sighup` for signals, or `anonymous` for a public
reload. Invalid, control-containing or oversized actors are `redacted`.
No request bodies, URL parameters, credentials or session IDs are copied.
Missing or invalid credentials, anonymous denials, permission probes,
successful reads and rejected configuration files do not add records.
