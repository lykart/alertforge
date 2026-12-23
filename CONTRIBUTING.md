# Contributing

Use a short-lived branch from `main` and submit a focused pull request.
Use concise English commit messages and a squash merge. Include a test for
each changed behavior and document any configuration or API changes.

Run `task --list` to see the available tasks. `task fmt` formats sources.
`task check` checks formatting, module consistency, vet, lint, race-enabled
tests, example configurations and a static build. The race detector needs
CGO and a working C compiler. Task fetches the pinned linter through Go.

Run `task image` to build the container. With GoReleaser v2 installed,
`task snapshot` builds local Linux amd64/arm64 and macOS arm64 archives
and checksums, replacing `dist/` without publishing. Releases use SemVer.

Use synthetic fixtures and redact sensitive data from reports.
