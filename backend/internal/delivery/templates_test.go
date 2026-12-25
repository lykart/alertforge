package delivery

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/storage"
)

func incidentServer(t *testing.T) (string, <-chan string) {
	t.Helper()
	messages := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/webhook" {
			raw, err := io.ReadAll(r.Body)
			if err != nil || strings.Contains(string(raw), "Backlog") || strings.Contains(string(raw), "members") {
				t.Error("unexpected webhook content")
			}
			return
		}
		var msg struct{ Text string }
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
		}
		messages <- msg.Text
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1,"chat":{"id":1}}}`)
	}))
	t.Cleanup(server.Close)
	return server.URL, messages
}

func TestTelegramIncidentSnapshot(t *testing.T) {
	url, messages := incidentServer(t)
	dir := t.TempDir()
	fixtureFile(t, dir, "incident.tmpl", `{{ define "details" -}}
{{ range .Alerts }}{{ .Status }} {{ .Labels.alertname }} {{ with incident . -}}
{{ .MemberCount }} {{ .Duration }} {{ .URL }}
{{- range .Members }}|{{ .AlertName }}:{{ .Summary }}:{{ .Description }}{{ end }}
{{- end }}{{ end }}{{ end }}`)
	path := fixtureFile(t, dir, "config.yaml", `route: {receiver: demo}
templates: [incident.tmpl]
receivers:
- name: demo
  webhook_configs: [{url: '`+url+`/webhook', send_resolved: true}]
  telegram_configs:
  - api_url: `+url+`
    bot_token: '123:synthetic'
    chat_id: 1
    send_resolved: true
    parse_mode: HTML
    message: '{{ template "details" . }}'`)
	s, err := Load(path, "https://alerts.example.org/prefix/")
	if err != nil {
		t.Fatal(err)
	}
	policy, err := routing.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
- {name: outages, target: incident, receiver: demo, match: 'true', group_wait: 0s, group_interval: 3m}
`))
	if err != nil {
		t.Fatal(err)
	}
	p := routing.Planner{Policy: policy, Mode: "live", Receivers: s}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	alerts := []storage.Entry{{Sequence: 1, Kind: "opened", ObservedAt: at, Record: storage.Record{
		ID: "a", SourceID: "demo", Labels: map[string]string{"alertname": "Lag"},
		Occurrence: alert.Occurrence{Status: alert.Firing, StartsAt: at, ValidUntil: at.Add(time.Hour),
			Annotations: map[string]string{"summary": "Backlog > 10", "description": "Slow & busy"}},
	}}}
	i := incident.Incident{ID: "i", CreatedAt: at, UpdatedAt: at, State: "active", Group: incident.Group{
		Rule: "load", Members: []incident.Member{
			{OccurrenceID: "a", AlertName: "Lag", SourceID: "demo"},
			{OccurrenceID: "b", AlertName: "Slow", SourceID: "demo"},
		},
	}}
	var cp string
	for n, want := range []string{"firing load 2 1m0s", "", "", "resolved load 2 3m0s"} {
		now := at.Add(time.Duration(n+1) * time.Minute)
		decisions := []storage.Decision{{Sequence: 1, Incident: i}}
		switch n {
		case 1:
			alerts = nil
			decisions[0].Incident.State = "recovering"
			decisions[0].Incident.UpdatedAt = now
		case 2, 3:
			decisions = nil
		}
		next, _, batch, err := p.Plan(t.Context(), cp, now, alerts, decisions, nil)
		if err != nil {
			t.Fatal(err)
		}
		cp = next
		if want == "" && len(batch.Jobs) == 0 {
			continue
		}
		if len(batch.Jobs) != 2 || want == "" {
			t.Fatalf("step %d: got %d jobs", n, len(batch.Jobs))
		}
		for _, j := range batch.Jobs {
			if err := s.Send(t.Context(), j); err != nil {
				t.Fatal(err)
			}
		}
		want += " https://alerts.example.org/prefix/ui/incidents/i|Lag:Backlog &gt; 10:Slow &amp; busy|Slow::"
		select {
		case got := <-messages:
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		default:
			t.Fatal("missing Telegram message")
		}
	}
}

func TestTelegramLegacyIncidentAndOrdinaryAlert(t *testing.T) {
	url, messages := incidentServer(t)
	path := fixtureFile(t, t.TempDir(), "config.yaml", `route: {receiver: demo}
receivers:
- name: demo
  telegram_configs:
  - api_url: `+url+`
    bot_token: '123:synthetic'
    chat_id: 1
    parse_mode: ""
    message: '{{ range .Alerts }}{{ with incident . }}{{ .ID }}:{{ .Duration }}:{{ .MemberCount }}:{{ .URL }}{{ else }}ordinary{{ end }};{{ end }}'`)
	s, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	j := demoJob(s, "telegram/0")
	j.CreatedAt = time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC)
	j.Action = "update"
	j.Payload = json.RawMessage(`{"alerts":[
		{"labels":{"incident_id":"a"},"startsAt":"2026-01-01T00:00:00Z"},
		{"labels":{"incident_id":"b"},"startsAt":"2026-01-01T00:01:00Z","endsAt":"2026-01-01T00:04:00Z"}
	]}`)
	for _, tc := range []struct{ target, want string }{
		{"incident", "a:10m0s:0:;b:3m0s:0:;"},
		{"alert", "ordinary;ordinary;"},
	} {
		j.Target = tc.target
		if err := s.Send(t.Context(), j); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-messages:
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		default:
			t.Fatal("missing Telegram message")
		}
	}
}

func TestTelegramTemplates(t *testing.T) {
	messages := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct{ Text string }
		if r.Method != http.MethodPost || r.URL.Path != "/bot123:synthetic/sendMessage" || json.NewDecoder(r.Body).Decode(&msg) != nil {
			t.Error("unexpected Telegram request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		messages <- msg.Text
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1,"chat":{"id":1}}}`)
	}))
	defer server.Close()

	dir := t.TempDir()
	example := os.DirFS("../../../examples/notifications")
	if err := os.CopyFS(dir, example); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "receivers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	path := fixtureFile(t, dir, "receivers.yaml", strings.Replace(string(raw), "http://127.0.0.1:8081", server.URL, 1))
	s, err := Load(path, "https://alerts.example.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ action, end, header string }{
		{"open", "", "[FIRING] Lag / west\ndemo: 1 firing, 0 resolved"},
		{"resolved", `,"endsAt":"2025-01-01T12:05:00Z"`, "[RESOLVED] Lag / west\ndemo: 0 firing, 1 resolved"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			j := demoJob(s, "telegram/0")
			j.Action = tc.action
			j.Payload = json.RawMessage(`{"groupLabels":{"cluster":"west"},"alerts":[{
				"labels":{"alertname":"Lag","instance":"queue-1","cluster":"west"},
				"annotations":{"summary":"Backlog > 10"},
				"generatorURL":"https://metrics.example.org/graph",
				"startsAt":"2025-01-01T12:00:00Z"` + tc.end + `}]}`)
			if err := s.Send(t.Context(), j); err != nil {
				t.Fatal(err)
			}
			want := tc.header + "\nqueue-1: Backlog > 10 (12:00:00)\nhttps://metrics.example.org/graph\nhttps://alerts.example.org"
			select {
			case got := <-messages:
				if got != want {
					t.Fatalf("got %q, want %q", got, want)
				}
			default:
				t.Fatal("missing Telegram request")
			}
		})
	}
	t.Run("invalid", func(t *testing.T) {
		fixtureFile(t, dir, "templates/broken.tmpl", `{{ define "broken" }}{{ if }}`)
		if _, err := Load(path, ""); !errors.Is(err, errInvalid) {
			t.Fatalf("invalid template: %v", err)
		}
	})
}
