package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

const silenceBody = `{"matchers":[{"name":"service","op":"=","value":"demo"}],"startsAt":"2099-01-01T00:00:00Z","endsAt":"2099-01-02T00:00:00Z","comment":"maintenance"}`

func silenceRequest(t *testing.T, h http.Handler, path, body string, want int, headers ...string) []byte {
	t.Helper()
	method := http.MethodGet
	if body != "" {
		method = http.MethodPost
	}
	r := httptest.NewRequest(method, "/api/v1/silences"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	r.Header.Set("X-AlertForge-Write", "1")
	r.Header.Set("X-Source-ID", "spoof")
	for i := 0; i < len(headers); i += 2 {
		if headers[i+1] == "" {
			r.Header.Del(headers[i])
		} else {
			r.Header.Set(headers[i], headers[i+1])
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s: got %d, want %d with no-store: %s", method, path, w.Code, want, w.Body)
	}
	if want == 401 && w.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("missing challenge")
	}
	return w.Body.Bytes()
}

func TestSilenceAccessAndHistory(t *testing.T) {
	store, _ := openReader(t, storage.Config{})
	p, err := auth.LoadPolicies(config.Config{Auth: config.Auth{Default: &config.Policy{Type: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	h := publicHandler(store, p, "test")
	if got := silenceRequest(t, h, "", "", 200); strings.TrimSpace(string(got)) != `{"data":[],"writable":false}` {
		t.Fatalf("empty list: %s", got)
	}
	silenceRequest(t, h, "", silenceBody, 404)
	p.Silences = testSources(t)
	h = publicHandler(store, p, "test")
	silenceRequest(t, h, "", silenceBody, 401)
	if !strings.Contains(string(silenceRequest(t, h, "", "", 200)), `"writable":true`) {
		t.Fatal("configured writes should be visible to readers")
	}
	token := "Bearer east" + strings.Repeat("x", 32)
	data := silenceRequest(t, h, "", silenceBody, 200, "Authorization", token, "Origin", "http://example.com", "Sec-Fetch-Site", "same-origin")
	var s suppression.Silence
	if json.Unmarshal(data, &s) != nil || !validID(s.ID) || s.Revision != 1 || s.Actor != "east" || s.Status != "pending" {
		t.Fatalf("create: %s", data)
	}
	path := "/" + s.ID
	update := `{"id":"` + s.ID + `","revision":1,` + strings.Replace(silenceBody[1:], "maintenance", "extended", 1)
	silenceRequest(t, h, "", update, 200, "Authorization", token, "Origin", "https://example.com", "Sec-Fetch-Site", "same-origin")
	silenceRequest(t, h, "", update, 409, "Authorization", token)
	silenceRequest(t, h, path+"/expire", `{"revision":2}`, 401)
	silenceRequest(t, h, path+"/expire", `{"revision":1}`, 409, "Authorization", token)

	p, err = auth.LoadPolicies(config.Config{Auth: config.Auth{Silences: &config.Policy{Type: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	p.API = testSources(t)
	h = publicHandler(store, p, "test")
	silenceRequest(t, h, "", "", 401)
	silenceRequest(t, h, path, "", 401)
	data = silenceRequest(t, h, path+"/expire", `{"revision":2}`, 200)
	if json.Unmarshal(data, &s) != nil || s.Actor != "anonymous" || s.Status != "expired" || s.Revision != 3 || s.ExpiredAt.IsZero() {
		t.Fatalf("expire: %s", data)
	}
	var history struct {
		Data     []suppression.Silence `json:"data"`
		Writable bool                  `json:"writable"`
	}
	data = silenceRequest(t, h, path, "", 200, "Authorization", token)
	if json.Unmarshal(data, &history) != nil || !history.Writable || len(history.Data) != 3 || history.Data[1].Comment != "extended" {
		t.Fatalf("history: %s", data)
	}
}

func TestSilenceRequests(t *testing.T) {
	store, _ := openReader(t, storage.Config{})
	none := &config.Policy{Type: "none"}
	p, err := auth.LoadPolicies(config.Config{Auth: config.Auth{Silences: none, API: none}})
	if err != nil {
		t.Fatal(err)
	}
	h := publicHandler(store, p, "test")
	const path = "/00000000-0000-0000-0000-000000000001"
	silenceRequest(t, h, "/bad", "", 400)
	silenceRequest(t, h, "?actor=spoof", silenceBody, 400)
	silenceRequest(t, h, path, "", 404)
	silenceRequest(t, h, path+"/expire", `{"revision":1}`, 404)
	silenceRequest(t, h, "", silenceBody, 403, "Origin", "https://other.example", "Sec-Fetch-Site", "same-origin")
	for _, header := range [][2]string{
		{"X-AlertForge-Write", ""}, {"X-AlertForge-Write", "0"},
		{"Origin", "null"}, {"Origin", "http://other.example"}, {"Origin", "https://example.com"},
		{"Sec-Fetch-Site", "same-site"}, {"Sec-Fetch-Site", "cross-site"},
	} {
		silenceRequest(t, h, "", silenceBody, 403, header[0], header[1])
		silenceRequest(t, h, path+"/expire", `{"revision":1}`, 403, header[0], header[1])
	}
	silenceRequest(t, h, "", silenceBody, 415, "Content-Type", "text/plain")
	silenceRequest(t, h, "", strings.Repeat(" ", 64<<10)+silenceBody, 413)
	for _, body := range []string{
		`null`, `{}`, silenceBody + `{}`, `{"actor":"spoof",` + silenceBody[1:],
		`{"id":null,` + silenceBody[1:], `{"revision":1,` + silenceBody[1:],
		`{"id":"` + path[1:] + `",` + silenceBody[1:],
		strings.Replace(silenceBody, `"name"`, `"Name"`, 1),
		strings.Replace(silenceBody, `"op"`, `"op":"=","op"`, 1),
		strings.Replace(silenceBody, `"demo"`, `null`, 1),
		strings.Replace(silenceBody, "2099", "invalid", 1),
	} {
		silenceRequest(t, h, "", body, 400)
	}
	for _, body := range []string{`{}`, `{"revision":0}`, `{"revision":1.5}`, `{"revision":1,"actor":"spoof"}`} {
		silenceRequest(t, h, path+"/expire", body, 400)
	}
	silenceRequest(t, h, "", strings.Replace(silenceBody, "maintenance", "", 1), 422)
	silenceRequest(t, h, "", strings.Replace(silenceBody, "=", "!=", 1), 422)
	silenceRequest(t, h, "", strings.ReplaceAll(silenceBody, "2099", "2000"), 422)
	for err, want := range map[error]int{storage.ErrSilenceLimit: 413, errors.New("private details"): 503} {
		w := httptest.NewRecorder()
		silenceResponse(w, nil, err)
		if w.Code != want || strings.Contains(w.Body.String(), "private details") {
			t.Fatalf("unexpected error response: %d %s", w.Code, w.Body)
		}
	}
}
