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
)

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
