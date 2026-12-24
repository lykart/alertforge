# Telegram notification template

Run the example against a temporary local Telegram API from the repository root:

```sh
go -C backend test ./internal/delivery -run TestTelegramTemplates -count=1 -v
```

The test substitutes the local server address and checks both firing and
resolved messages. No Telegram account is needed.

To use the example with your own local stub on port 8081, set
`notifications.receivers_file` to `examples/notifications/receivers.yaml`,
set `notifications.external_url`, and route alerts to `demo` with
`group_by: [cluster, alertname]`. Supply an `instance` label and a `summary`
annotation. The template glob is relative to the receiver file.
