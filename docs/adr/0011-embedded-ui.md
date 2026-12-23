# 0011. Separate development trees, one runtime

Status: Accepted

## Context

Browser development benefits from a separate dependency graph and fast
reloads. Standalone installations must not require a second server.

## Decision

Keep the Go module in `backend/` and the React application in `frontend/`.
Generate TypeScript types from the read API contract. Proxy `/api` through
Vite in development. Stage the production bundle under the HTTP package
before compilation and embed it in the binary. Serve `/ui/` on the public
listener. The UI policy controls static assets; the read policy controls
all data, even when the shell is anonymous.

## Consequences

Node.js is a build dependency only. Go-only tests can run without generated
assets, but distributing a plain Go build can omit the UI. Use the root
tasks, Dockerfile or GoReleaser for complete builds. Routing a deep link
to the shell must not turn missing API endpoints into successful HTML.
