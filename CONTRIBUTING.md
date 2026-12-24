# Contributing

Use a short-lived branch from `main` and submit a focused pull request.
Use concise English commit messages and a squash merge. Include a test for
each changed behavior and document any configuration or API changes.

Run tasks at the repository root with Go Task v3, Go 1.27.5+ and Node.js 24
with npm. `task --list` shows available tasks. `task fmt` formats sources.
`task check` checks formatting, module consistency, vet, lint, race-enabled
tests, example configurations and a static build. The race detector needs
CGO and a working C compiler. Task fetches the pinned linter through Go.

Run `task integration` with Docker Compose to exercise both database engines
and hybrid recovery. The task removes its temporary PostgreSQL container on
exit. To use an existing **dedicated test database**, set
`ALERTFORGE_TEST_POSTGRES_DSN` and run `go -C backend test -race -count=1 ./internal/storage`.
Tests apply migrations and write records. Never point them at production.

With Docker Compose and Python 3.9+, `task restore-test` verifies backups
and `task e2e` creates an isolated project without published ports. The
latter checks direct Prometheus and VMAlert resends alongside an independent
receiver, an AlertForge outage, offline expiry after restart, PostgreSQL
recovery and a 12 MiB filesystem. It removes its temporary credentials,
containers and volumes on exit. Use `task measure` for a SQLite baseline.

## Development

`backend/` owns the Go module; `frontend/` owns React, TypeScript and Vite.
Use `task dev` to run a disposable anonymous SQLite server on loopback
port 19093 and Vite at http://127.0.0.1:5173/ui/. POST synthetic alerts to
port 19093. Frontend edits reload automatically; rebuild for Go changes.
Run `docker compose --project-directory . -p alertforge-ui -f deploy/compose/dev.yaml down -v` to clean up.

For local Vite with an existing server, run `task frontend:install` then
`npm --prefix frontend run dev`. The `/api` proxy defaults to
`http://127.0.0.1:9093`; override it with `ALERTFORGE_PROXY`.

`task build` stages the Vite bundle for Go embedding. Use this instead of
a bare `go build` for distribution. Edit `docs/openapi.yaml` to change the
HTTP contract; `npm --prefix frontend run generate` refreshes its types.
After `task build`, run `task test:ui` for a Chromium smoke test with a
temporary database, synthetic alert and random loopback port.

Edit SQL in `backend/internal/storage/queries.sql` and versioned Goose migrations.
Run `task generate` with sqlc 1.31.1 and commit the regenerated bindings.
Use the common SQL subset and reference positional parameters in numeric
order: SQLite assigns slots in order of first appearance.

## Project website

The static Astro site in `website/` is separate from the embedded console.
Use `task website:dev` for local development and `task website:build` to
build the site into `website/dist/`. The build reuses the screenshots in
`docs/images/`. Only the generated site is uploaded to Pages.

Both tasks build the interactive demo under `demo/` from the same console
sources as the server. `task website:demo` rebuilds just the demo in
`website/public/demo/` after a Go or console change. Run `task test:demo`
after `task website:build` to check the static artifact in Chromium.
See [ADR 0039](docs/adr/0039-browser-demo.md) for the browser boundaries.

For the first deployment, select **GitHub Actions** as the source in
**Settings → Pages**. Run **Actions → Website → Run workflow** on the
default branch. The workflow reads the base path from the repository's
Pages settings. Deployment is manual and independent of application releases.

## Packaging

Run `task image` to build the container. With GoReleaser v2 installed,
`task snapshot` builds local Linux amd64/arm64 and macOS arm64 archives
and checksums, replacing `dist/` without publishing. Releases use SemVer.

For a versioned local build, run `task release:local VERSION=0.1.0` from a
clean checkout with GoReleaser v2, Helm, Docker and Python 3.12+. It creates a tag
only in a disposable local clone, skips publication and copies verified
archives, the native Linux container image and checksums to `dist/v0.1.0/`.
Move the results elsewhere before running `task snapshot`.
For an isolated check of committed archives use `task test:package`.
See [release checks](docs/release-gates.md) for the full sequence.

Use synthetic fixtures and redact sensitive data from reports.
