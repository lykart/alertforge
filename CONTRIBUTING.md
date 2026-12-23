# Contributing

Use a short-lived branch from `main` and submit a focused pull request.
Use concise English commit messages and a squash merge. Include a test for
each changed behavior and document any configuration or API changes.

Run `task --list` to see the available tasks. `task fmt` formats sources.
`task check` checks formatting, module consistency, vet, lint, race-enabled
tests, example configurations and a static build. The race detector needs
CGO and a working C compiler. Task fetches the pinned linter through Go.

Run `task integration` with Docker Compose to exercise both database engines
and hybrid recovery. The task removes its temporary PostgreSQL container on
exit. To use an existing **dedicated test database**, set
`ALERTFORGE_TEST_POSTGRES_DSN` and run `go test -race -count=1 ./internal/storage`.
Tests apply migrations and write records. Never point them at production.

With Docker Compose and Python 3.9+, `task restore-test` verifies backups
and `task e2e` creates an isolated project without published ports. The
latter checks direct Prometheus and VMAlert resends alongside an independent
receiver, an AlertForge outage, offline expiry after restart, PostgreSQL
recovery and a 12 MiB filesystem. It removes its temporary credentials,
containers and volumes on exit. Use `task measure` for a SQLite baseline.

Edit SQL in `internal/storage/queries.sql` and versioned Goose migrations.
Run `task generate` with sqlc 1.31.1 and commit the regenerated bindings.
Use the common SQL subset and reference positional parameters in numeric
order: SQLite assigns slots in order of first appearance.

Run `task image` to build the container. With GoReleaser v2 installed,
`task snapshot` builds local Linux amd64/arm64 and macOS arm64 archives
and checksums, replacing `dist/` without publishing. Releases use SemVer.

For a versioned local build, run `task release:local VERSION=0.1.0` from a
clean checkout with GoReleaser v2, Docker and Python 3.9+. It creates a tag
only in a disposable local clone, skips publication and copies verified
archives, the native Linux container image and checksums to `dist/v0.1.0/`.
Move the results elsewhere before running `task snapshot`.

Use synthetic fixtures and redact sensitive data from reports.
