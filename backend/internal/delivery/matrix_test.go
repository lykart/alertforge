package delivery

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/notification"
)

const matrixFixture = "testdata/receivers.yaml"

func TestReceiverMatrix(t *testing.T) {
	s, err := Load(matrixFixture, "http://127.0.0.1:9093")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"discord":    {"discord/0"},
		"email":      {"email/0"},
		"incidentio": {"incidentio/0"},
		"jira":       {"jira/0"},
		"mattermost": {"mattermost/0"},
		"msteams":    {"msteams/0"},
		"msteamsv2":  {"msteamsv2/0"},
		"opsgenie":   {"opsgenie/0"},
		"pagerduty":  {"pagerduty/0"},
		"pushover":   {"pushover/0"},
		"rocketchat": {"rocketchat/0"},
		"slack":      {"slack/0"},
		"sns":        {"sns/0"},
		"telegram":   {"telegram/0"},
		"victorops":  {"victorops/0"},
		"webex":      {"webex/0"},
		"webhook":    {"webhook/0"},
		"wechat":     {"wechat/0"},
	}
	if got := s.Targets(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Targets() = %v, want %v", got, want)
	}
}

func sendMatrixJob(t *testing.T, receiver, address, stub string) error {
	t.Helper()
	data, err := os.ReadFile(matrixFixture)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "receivers.yaml")
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), address, stub)), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path, "http://127.0.0.1:9093")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	return s.Send(ctx, notification.Job{
		ID: "job-" + receiver, GroupID: "demo", Receiver: receiver,
		Mode: "live", Integration: receiver + "/0", Destination: s.Version(), Action: "open",
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Payload:   json.RawMessage(`{"alerts":[{"labels":{"alertname":"Demo"},"annotations":{},"startsAt":"2026-01-01T00:00:00Z"}],"groupLabels":{}}`),
	})
}

func TestReceiverMatrixHTTP(t *testing.T) {
	for _, tc := range []struct{ receiver, path, response string }{
		{"discord", "/discord", `{}`},
		{"incidentio", "/incidentio", `{}`},
		{"jira", "/jira/rest/api/2/issue", `{"key":"DEMO-1"}`},
		{"mattermost", "/mattermost", "ok"},
		{"msteams", "/msteams", "1"},
		{"msteamsv2", "/msteamsv2", "1"},
		{"opsgenie", "/opsgenie/v2/alerts", `{}`},
		{"pagerduty", "/pagerduty", `{"status":"success"}`},
		{"rocketchat", "/rocketchat/api/v1/chat.postMessage", `{"success":true}`},
		{"slack", "/slack", "ok"},
		{"sns", "/sns", `<PublishResponse><PublishResult><MessageId>demo</MessageId></PublishResult></PublishResponse>`},
		{"victorops", "/victorops/demo/oncall", `{}`},
		{"webex", "/webex", `{}`},
		{"wechat", "/wechat/message/send", `{"errcode":0}`},
	} {
		t.Run(tc.receiver, func(t *testing.T) {
			var posts atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /wechat/gettoken", func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `{"access_token":"demo"}`)
			})
			mux.HandleFunc("POST /jira/rest/api/2/search", func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `{"issues":[]}`)
			})
			mux.HandleFunc("POST "+tc.path, func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				if tc.receiver == "sns" {
					if r.PostFormValue("Action") != "Publish" || r.PostFormValue("Message") == "" {
						t.Error("expected an SNS publish request with a message")
					}
				} else {
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) == 0 {
						t.Errorf("expected a non-empty JSON notification, decode error: %v", err)
					}
				}
				_, _ = io.WriteString(w, tc.response)
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			if err := sendMatrixJob(t, tc.receiver, "http://127.0.0.1:8080", server.URL); err != nil {
				t.Fatal(err)
			}
			if got := posts.Load(); got != 1 {
				t.Fatalf("got %d notification requests, want 1", got)
			}
		})
	}
}

func TestPushoverProxyFailure(t *testing.T) {
	var connected atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connected.Store(r.Method == http.MethodConnect && r.Host == "api.pushover.net:443")
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	if err := sendMatrixJob(t, "pushover", "http://127.0.0.1:8080", proxy.URL); err == nil || !connected.Load() {
		t.Fatalf("expected a rejected Pushover tunnel, CONNECT = %t, error = %v", connected.Load(), err)
	}
}

func TestReceiverMatrixEmail(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	done := make(chan error, 1)
	go func() { done <- receiveMatrixEmail(listener) }()
	if err := sendMatrixJob(t, "email", "127.0.0.1:2525", listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SMTP server did not receive a message")
	}
}

func receiveMatrixEmail(listener net.Listener) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	c := textproto.NewConn(conn)
	for _, step := range []struct{ reply, command string }{
		{"220 localhost", "EHLO "},
		{"250 localhost", "MAIL FROM:<alerts@example.test>"},
		{"250 OK", "RCPT TO:<oncall@example.test>"},
		{"250 OK", "DATA"},
	} {
		if err := c.PrintfLine("%s", step.reply); err != nil {
			return err
		}
		line, err := c.ReadLine()
		if err != nil || !strings.HasPrefix(line, step.command) {
			return fmt.Errorf("expected %s, got %q (%v)", step.command, line, err)
		}
	}
	if err := c.PrintfLine("354 Send message"); err != nil {
		return err
	}
	message, err := c.ReadDotBytes()
	if err != nil || !strings.Contains(string(message), "Subject:") {
		return fmt.Errorf("expected a message with a subject (%v)", err)
	}
	if err := c.PrintfLine("250 OK"); err != nil {
		return err
	}
	if line, err := c.ReadLine(); err != nil || line != "QUIT" {
		return fmt.Errorf("expected QUIT, got %q (%v)", line, err)
	}
	return c.PrintfLine("221 Bye")
}
