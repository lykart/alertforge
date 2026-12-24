# Telegram notification templates

## Incidents

For Telegram in HTML mode, use the `demo.incident` template from
[incident.tmpl](templates/incident.tmpl). Load this file only in AlertForge:
the `incident` function is not part of upstream Alertmanager. Set `notifications.external_url`
to the public base URL including any `server.route_prefix`, for example
`https://alerts.example.org/monitor`. Do not append `/ui/`.

Use `notifications.mode: live` for receiver integrations, including a
local Telegram stub. `shadow` records plans and `test` uses the internal
sink; neither accepts `receivers_file` or `external_url`. For a local
exercise, copy [receivers.yaml](receivers.yaml) and its `templates/`
directory together. Save the routing policy below as `routes.yaml` and
set the following in the server configuration:

```yaml
notifications:
  mode: live
  policy_file: routes.yaml
  receivers_file: receivers.yaml
  external_url: https://alerts.example.org/monitor
```

Route incidents to a dedicated receiver. This example assumes that
[incident tracking](../../docs/reference/configuration.md#incident-tracking)
is enabled and that `environment` and `instance` are correlation labels.

```yaml
apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - name: incidents
    target: incident
    match: 'true'
    receiver: demo
    group_by: [environment, instance]
    group_wait: 0s
    group_interval: 2m
    repeat_interval: 3h
```

In the receiver's `telegram_configs` entry use:

```yaml
parse_mode: HTML
send_resolved: true
message: '{{ template "demo.incident" . }}'
```

For a receiver shared by alert and incident routes, branch on `{{ with incident . }}`
inside `{{ range .Alerts }}`,
not `.CommonLabels.incident_id`: a group can contain multiple incidents.
Existing custom templates keep their previous output until edited.
The example shows at most two incidents and four members per incident to
stay within Telegram's message limit. The count includes all members.

To exercise both opening and resolution with two synthetic alerts, a
local Telegram API and an AlertForge restart, run from the repository root:

```sh
task build
task test:telegram
```

## Individual alerts

Run the example against a temporary local Telegram API from the repository root:

```sh
go -C backend test ./internal/delivery -run TestTelegramTemplates -count=1 -v
```

The test substitutes the local server address and checks both firing and
resolved messages. No Telegram account is needed.

To use the example with your own local stub on port 8081, set
`notifications.mode` to `live`, point
`notifications.receivers_file` to `examples/notifications/receivers.yaml`,
set `notifications.external_url`, and route alerts to `demo` with
`group_by: [cluster, alertname]`. Supply an `instance` label and a `summary`
annotation. The template glob is relative to the receiver file.
