package delivery

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	commoncfg "github.com/prometheus/common/config"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/storage"
)

func fixtureFile(t *testing.T, dir, name, data string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPushoverTLS(t *testing.T) {
	var sent atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Store(r.URL.Path == "/1/messages.json" && r.URL.Query().Get("message") != "")
		_, _ = io.WriteString(w, `{"status":1}`)
	}))
	defer server.Close()
	dir := t.TempDir()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	ca := fixtureFile(t, dir, "ca.pem", string(cert))
	path := fixtureFile(t, dir, "receivers.yaml", `route: {receiver: demo}
receivers:
- name: demo
  pushover_configs:
  - user_key: demo
    token: demo
    http_config:
      tls_config: {server_name: example.com, ca_file: `+ca+`}
`)
	s, err := load(path, "http://localhost", commoncfg.WithDialContextFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "api.pushover.net:443" {
			return nil, errors.New("unexpected host")
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(t.Context(), demoJob(s, "pushover/0")); err != nil || !sent.Load() {
		t.Fatalf("pushover: %v", err)
	}
}

func demoJob(s *Sender, id string) notification.Job {
	return notification.Job{Mode: "live", Receiver: "demo", Integration: id, Destination: s.Version(), GroupID: "group", Action: "open", CreatedAt: time.Now().UTC(), Payload: json.RawMessage(`{"alerts":[{"labels":{"alertname":"Lag"},"annotations":{},"startsAt":"2026-01-01T00:00:00Z"}],"groupLabels":{}}`)}
}

func TestReceiverErrors(t *testing.T) {
	for _, code := range []int{401, 429, 503, 408, 0} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if code == 0 {
					panic(http.ErrAbortHandler)
				}
				if code == 408 {
					select {
					case <-r.Context().Done():
					case <-time.After(150 * time.Millisecond):
					}
					return
				}
				w.WriteHeader(code)
				_, _ = io.WriteString(w, "private-response")
			}))
			defer server.Close()
			path := fixtureFile(t, t.TempDir(), "receivers.yaml", `route: {receiver: demo}
receivers:
- name: demo
  webhook_configs:
  - url: `+server.URL+`/private-path
    timeout: 50ms
`)
			s, err := Load(path, "")
			if err != nil {
				t.Fatal(err)
			}
			j := demoJob(s, "webhook/0")
			err = s.Send(t.Context(), j)
			if err == nil || errors.Is(err, notification.ErrPermanent) != (code == 401) || strings.Contains(err.Error(), "private") {
				t.Fatalf("classification %d: %v", code, err)
			}
			if code != 401 {
				retry, ok := errors.AsType[*notification.RetryAfterError](err)
				if !ok || retry.Uncertain != (code == 408 || code == 0) {
					t.Fatalf("unexpected acknowledgement classification %d: %+v", code, retry)
				}
			}
			j.Destination = "changed"
			if !errors.Is(s.Send(t.Context(), j), notification.ErrPermanent) {
				t.Fatal("destination mismatch")
			}
		})
	}
}

func TestTelegramResponse(t *testing.T) {
	for _, code := range []int{200, 401, 429} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var msg struct{ Text string }
				if json.NewDecoder(r.Body).Decode(&msg) != nil || len([]rune(msg.Text)) != 4096 || !strings.HasSuffix(r.URL.Path, "/sendMessage") {
					t.Error("unexpected Telegram request")
				}
				w.WriteHeader(code)
				switch code {
				case 200:
					_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1,"chat":{"id":1}}}`)
				case 401:
					_, _ = io.WriteString(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
				case 429:
					_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 12","parameters":{"retry_after":12}}`)
				}
			}))
			defer server.Close()
			dir := t.TempDir()
			token := fixtureFile(t, dir, "token", "123:synthetic")
			path := fixtureFile(t, dir, "config.yaml", `route: {receiver: demo}
receivers:
- name: demo
  telegram_configs:
  - api_url: `+server.URL+`
    bot_token_file: `+token+`
    chat_id: 1
    parse_mode: ""
    message: `+strings.Repeat("ø", 4100))
			s, err := Load(path, "")
			if err != nil {
				t.Fatal(err)
			}
			err = s.Send(t.Context(), demoJob(s, "telegram/0"))
			retry, ok := errors.AsType[*notification.RetryAfterError](err)
			if code == 200 && err != nil || code == 401 && !errors.Is(err, notification.ErrPermanent) || code == 429 && (!ok || retry.Delay != 12*time.Second) {
				t.Fatalf("response %d: %#v", code, err)
			}
		})
	}
}

func TestSplitDelivery(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	messages := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Version, Status, Receiver, GroupKey, Text string
			GroupLabels                               map[string]string
			Alerts                                    []struct {
				Annotations  map[string]string
				GeneratorURL string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Error(err)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			messages <- m.Text
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":2,"chat":{"id":1}}}`)
			return
		}
		if m.Version != "4" || m.GroupKey == "" || m.GroupLabels["cluster"] != "west" || len(m.Alerts) != 1 ||
			m.Alerts[0].Annotations["summary"] != "private-summary" || m.Alerts[0].GeneratorURL != "https://metrics.example.org/graph" {
			t.Error("invalid webhook snapshot")
		}
		messages <- m.Receiver + ":" + m.Status
	}))
	defer server.Close()
	dir := t.TempDir()
	fixtureFile(t, dir, "demo.tmpl", `{{ define "demo" }}{{ .Status }}:{{ .CommonLabels.alertname }} {{ (index .Alerts 0).GeneratorURL }}{{ end }}`)
	path := fixtureFile(t, dir, "receivers.yaml", fmt.Sprintf(`route: {receiver: ops}
templates: [demo.tmpl]
receivers:
- name: ops
  webhook_configs: [{url: '%[1]s/webhook', send_resolved: true}]
  telegram_configs:
  - api_url: '%[1]s'
    bot_token: '123:demo'
    chat_id: 1
    send_resolved: false
    message: '{{ template "demo" . }}'
- name: lead
  webhook_configs: [{url: '%[1]s/lead', send_resolved: true}]
`, server.URL))
	s, err := Load(path, "http://localhost:9093")
	must(err)
	p, err := routing.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
- name: demo
  receiver: ops
  target: alert
  match: 'true'
  group_by: [cluster]
  group_wait: 0s
  group_interval: 1s
  escalations: [{after: 2s, receiver: lead}]
`))
	must(err)
	at := time.Unix(100000, 0).UTC()
	cfg := storage.Config{SQLitePath: filepath.Join(dir, "state.db"), PostgresDSN: "host='" + filepath.Join(dir, "offline") + "' user=demo sslmode=disable"}
	db, err := storage.Open(ctx, cfg)
	must(err)
	planner := routing.Planner{Policy: p, Mode: "live", Receivers: s}
	must(db.ConfigureNotifications(ctx, planner, at))
	a := storage.Input{SourceID: "demo", Labels: map[string]string{"alertname": "Lag", "cluster": "west"}, Observation: alert.Observation{Status: alert.Firing, StartsAt: at, ObservedAt: at, Annotations: map[string]string{"summary": "private-summary"}}}
	a.Observation.GeneratorURL = "https://metrics.example.org/graph"
	must(db.Apply(ctx, []storage.Input{a}))
	must(db.Close())
	db, err = storage.Open(ctx, cfg)
	must(err)
	defer func() { _ = db.Close() }()
	must(db.ConfigureNotifications(ctx, planner, at))
	drain := func(want ...string) {
		t.Helper()
		for _, expected := range want {
			j, ok, err := db.Claim(ctx, at, time.Minute)
			must(err)
			if !ok {
				t.Fatalf("missing %s", expected)
			}
			must(s.Send(ctx, j))
			must(db.Finish(ctx, j, at, "delivered"))
			select {
			case got := <-messages:
				if got != expected {
					t.Fatalf("got %q want %q", got, expected)
				}
			default:
				t.Fatal("missing request")
			}
		}
		if _, ok, err := db.Claim(ctx, at, time.Minute); ok || err != nil {
			t.Fatalf("unexpected dispatch: %v", err)
		}
	}
	drain("ops:firing", "firing:Lag https://metrics.example.org/graph")
	at = at.Add(2 * time.Second)
	must(db.AdvanceNotifications(ctx, at))
	drain("lead:firing")
	at = at.Add(time.Second)
	a.Observation.Status, a.Observation.ObservedAt, a.Observation.EndsAt = alert.Resolved, at, at
	must(db.Apply(ctx, []storage.Input{a}))
	drain("ops:resolved", "lead:resolved")
	jobs, err := db.Notifications(ctx, "", 0, 20)
	must(err)
	data, err := json.Marshal(jobs)
	must(err)
	if len(jobs) != 5 || strings.Contains(string(data), "private-summary") || strings.Contains(string(data), a.Observation.GeneratorURL) || strings.Contains(string(data), s.Version()) {
		t.Fatal("unexpected public history")
	}
}
