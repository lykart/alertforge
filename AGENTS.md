# Working on AlertForge

- Read the relevant decisions in `docs/adr/` and inspect the working tree first.
- Keep code, comments, examples, documentation and commit messages in English.
  Use synthetic data. Never include local notes, credentials or live deployment
  details in commits, fixtures, logs, images or release archives.
- Use Go Task (`task --list`). Run `task fmt` and `task check` for Go changes.
  Exercise the real backends when changing persistence.
- Keep the domain deterministic. Pass time explicitly; isolate transport,
  configuration, storage and delivery behind their respective boundaries.
- Prefer standard Go packages and small consumer-owned interfaces. Introduce
  new packages and dependencies only when required by a working feature.
- Keep examples, tests and the README aligned with shipped functionality.
  Document significant trade-offs in a new ADR.
