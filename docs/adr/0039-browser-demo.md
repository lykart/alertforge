# 0039. Run a synthetic console on static hosting

Status: Accepted

## Context

Visitors should be able to trace a notification and compare edited policies
without installing AlertForge or sharing a writable public server.

## Decision

Build the console separately in Vite's `demo` mode. Use hash navigation so
reloading a deep link only requests the static index. Route the console's API
client to a dedicated Web Worker. The worker runs the Go read, preview and
silence handlers against an in-memory synthetic journal. The incident worker
and routing engine derive incident decisions and shadow jobs from that journal.
No listener, credential files, database or delivery worker is needed.

## Consequences

The first visit downloads a compressed WebAssembly engine (about 10 MB).
The browser must support WebAssembly and gzip decompression streams. The
worker starts with a new recording on reload. Local silences affect the
muted view, not historical plans. The demo does not model storage performance,
authentication, continuous ingestion or delivery. Language and theme remain
browser preferences. The server build does not ship the demo engine.
