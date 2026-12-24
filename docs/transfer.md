# Verified offline database transfer

Move a single SQLite database to a single PostgreSQL 17+ database, or the
reverse. The command does not merge databases or support split State/History.
The source and destination must already use the current schema. Use the same
binary for both configurations.

1. Stop **all** writers, including notification and Gateway workers. Back
   up the source and verify the backup. Keep the original data and policy
   files until cutover is complete.
2. Prepare a new empty destination with its own configuration. Run these
   commands from the directory used to resolve configuration paths:

   ```sh
   alertforge migrate --config destination.yaml
   alertforge transfer --from source.yaml --to destination.yaml
   ```

3. Check exit status zero and `verified: true` in the JSON report. It lists
   counts, not data. Transfer reads a consistent snapshot, copies application
   tables into one transaction and compares ordered rows before commit.
   The destination retains its own migration bookkeeping. On a failure
   inspect the destination before retrying; use a fresh database.
4. Start only the destination. Check readiness, source counts, alert IDs,
   event totals, audit entries and pending deliveries. Policies, templates,
   secrets and external receiver state are not copied. Keep equivalent
   configuration to avoid invalidating pending jobs. Browser sessions
   require a new login.

To roll back before accepting writes, stop the destination and restart the
untouched source. After accepting new writes a reverse transfer requires a
fresh target. Do not start both copies: they contain the same delivery jobs.
