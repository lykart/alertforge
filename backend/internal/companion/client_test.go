package companion

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFullSnapshot(t *testing.T) {
	suppressed := strings.NewReplacer("active", "suppressed", `"silencedBy":[]`, `"silencedBy":["s1"]`,
		`"mutedBy":[]`, `"mutedBy":["night"]`, `"inhibitedBy":[]`, `"inhibitedBy":["source"]`).Replace(activeJSON)
	pending := strings.NewReplacer("active", "unprocessed", "Example", "Pending", "720a", "1234").Replace(activeJSON)
	echo := strings.NewReplacer(`"alertname"`, `"alertforge_origin":"alertforge","alertname"`, "720a", "aaaa").Replace(activeJSON)
	negative := strings.NewReplacer("s1", "s2", `"isRegex":false`, `"isRegex":true,"isEqual":false`).Replace(silenceJSON)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer sample-token" {
			t.Error("expected authenticated GET")
		}
		switch r.URL.Path {
		case "/prefix/api/v2/alerts":
			if r.URL.Query().Encode() != "active=true&inhibited=true&silenced=true&unprocessed=true" {
				t.Error("incomplete alert query")
			}
			_, _ = io.WriteString(w, "["+strings.Join([]string{suppressed, pending, suppressed, echo}, ",")+"]")
		case "/prefix/api/v2/silences":
			if r.URL.RawQuery != "" {
				t.Error("unexpected silence filter")
			}
			_, _ = io.WriteString(w, "["+silenceJSON+","+silenceJSON+","+negative+"]")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("sample-token\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(srv.URL+"/prefix/", file)
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Snapshot(t.Context(), decodeAt)
	if err != nil || len(b.Items) != 2 || b.Ignored != 1 || len(b.Silences) != 2 {
		t.Fatalf("snapshot: %+v, %v", b, err)
	}
	a := b.Items[0]
	if a.State != "suppressed" || a.SilencedBy[0] != "s1" || a.MutedBy[0] != "night" ||
		a.InhibitedBy[0] != "source" || b.Items[1].State != "unprocessed" ||
		!b.Silences[0].Matchers[0].IsEqual || b.Silences[1].Matchers[0].IsEqual || !b.Silences[1].Matchers[0].IsRegex {
		t.Fatalf("wrong suppression data: %+v", b)
	}
}

func TestSnapshotAtomicFailure(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"partial": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(206)
			_, _ = io.WriteString(w, "[]")
		},
		"range": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Range", "items 0-0/2")
			_, _ = io.WriteString(w, "[]")
		},
		"short": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "20")
			_, _ = io.WriteString(w, "[]")
		},
		"oversize": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "[]"+strings.Repeat(" ", 8<<20))
		},
		"malformed": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `[{"private":`)
		},
		"conflict": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "["+silenceJSON+","+strings.Replace(silenceJSON, "test", "other", 1)+"]")
		},
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/private", http.StatusTemporaryRedirect)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var followed atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v2/alerts":
					_, _ = io.WriteString(w, "["+activeJSON+"]")
				case "/api/v2/silences":
					handler(w, r)
				default:
					followed.Store(true)
				}
			}))
			defer srv.Close()
			c, err := NewClient(srv.URL, "")
			if err != nil {
				t.Fatal(err)
			}
			b, err := c.Snapshot(t.Context(), decodeAt)
			if err == nil || !reflect.DeepEqual(b, Batch{}) || followed.Load() ||
				strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), srv.URL) {
				t.Fatalf("unsafe result: %+v, %v", b, err)
			}
		})
	}
}
