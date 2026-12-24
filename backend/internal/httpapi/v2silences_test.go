package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/storage"
)

const v2SilenceBody = `{"matchers":[{"name":"service","value":"demo","isRegex":false},{"name":"region","value":"dev.*","isRegex":true,"isEqual":false}],"startsAt":"2099-01-01T00:00:00Z","endsAt":"2099-01-02T00:00:00Z","createdBy":"display","comment":"maintenance","annotations":{"ticket":"123"}}`

func v2SilenceRequest(t *testing.T, h http.Handler, method, path, body string, want int, headers ...string) string {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v2/"+path, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s: got %d, want %d with no-store: %s", method, path, w.Code, want, w.Body)
	}
	return strings.TrimSpace(w.Body.String())
}

func TestV2SilenceLifecycle(t *testing.T) {
	store, _ := openReader(t, storage.Config{})
	p, err := auth.LoadPolicies(config.Config{Auth: config.Auth{API: &config.Policy{Type: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	p.Silences = testSources(t)
	h := http.NewServeMux()
	registerV2Silences(h, store, p)
	registerSilences(h, store, p)
	east := "Bearer east" + strings.Repeat("x", 32)
	west := "Bearer west" + strings.Repeat("x", 32)
	over := strings.Replace(v2SilenceBody, `"matchers":[`, `"matchers":[`+
		strings.Repeat(`{"name":"service","value":"demo","isRegex":true},`, 32), 1)
	v2SilenceRequest(t, h, "POST", "silences", over, 413, "Authorization", east)
	post := func(body string) string {
		t.Helper()
		raw := v2SilenceRequest(t, h, "POST", "silences", body, 200, "Authorization", east)
		var result map[string]string
		if json.Unmarshal([]byte(raw), &result) != nil || !validID(result["silenceID"]) {
			t.Fatal(raw)
		}
		return result["silenceID"]
	}
	get := func(id string) v2Silence {
		t.Helper()
		raw := v2SilenceRequest(t, h, "GET", "silence/"+id, "", 200)
		var s v2Silence
		if json.Unmarshal([]byte(raw), &s) != nil || s.ID != id || s.CreatedBy == nil || *s.CreatedBy != "display" || s.Annotations["ticket"] != "123" || s.UpdatedAt.IsZero() || strings.Contains(raw, `"actor"`) {
			t.Fatal(raw)
		}
		return s
	}
	id := post(v2SilenceBody)
	if s := get(id); s.Status.State != "pending" || !*s.Matchers[0].IsEqual || *s.Matchers[1].IsEqual || !*s.Matchers[1].IsRegex {
		t.Fatal(s)
	}
	update := `{"id":"` + id + `","actor":"spoof",` + strings.Replace(v2SilenceBody[1:], "maintenance", "extended", 1)
	if post(update) != id || *get(id).Comment != "extended" {
		t.Fatal("comment edit replaced silence")
	}
	silenceRequest(t, h, "", `{"createdBy":"spoof",`+silenceBody[1:], 400, "Authorization", west)
	head, err := store.Silences(t.Context(), id, time.Now())
	if err != nil || len(head) != 2 || head[0].Revision != 2 {
		t.Fatalf("history: %v %v", head, err)
	}
	if _, err := store.ReplaceSilence(t.Context(), head[1], "west", time.Now()); !errors.Is(err, storage.ErrSilenceConflict) {
		t.Fatalf("stale replacement: %v", err)
	}
	newID := post(strings.Replace(update, "demo", "prod", 1))
	if newID == id || get(id).Status.State != "expired" {
		t.Fatal("matcher edit did not replace silence")
	}
	for range 2 {
		if body := v2SilenceRequest(t, h, "DELETE", "silence/"+newID, "", 200, "Authorization", west); body != "" {
			t.Fatal(body)
		}
	}
	if s := get(newID); s.Status.State != "expired" || !s.StartsAt.Equal(*s.EndsAt) {
		t.Fatal(s)
	}
	audit, err := store.Audit(t.Context(), 0, 10)
	if err != nil || len(audit) != 5 {
		t.Fatalf("audit: %v %v", audit, err)
	}
	for i, row := range audit {
		if i == 0 && row.Actor != "west" || i > 0 && row.Actor != "east" {
			t.Fatalf("wrong audit identity: %+v", row)
		}
	}
}

func TestV2SilenceFilters(t *testing.T) {
	store, _ := openReader(t, storage.Config{})
	none := &config.Policy{Type: "none"}
	p, err := auth.LoadPolicies(config.Config{Auth: config.Auth{API: none, Silences: none}})
	if err != nil {
		t.Fatal(err)
	}
	h := http.NewServeMux()
	registerV2Silences(h, store, p)
	v2SilenceRequest(t, h, "POST", "silences", v2SilenceBody, 200)
	active := strings.NewReplacer("2099-01-01", "2020-01-01", "demo", "other").Replace(v2SilenceBody)
	v2SilenceRequest(t, h, "POST", "silences", active, 200)
	for query, want := range map[string]string{
		"":                        "active,pending",
		"active=false":            "pending",
		"pending=false":           "active",
		"pending=nope":            "active",
		"active=false&active=YES": "active,pending",
		"pending=true&pending=0":  "active",
		"active=":                 "active,pending",
		"filter=%zz":              "active,pending",
		"pending=false&active=false&expired=false":                                                      "",
		"filter=" + url.QueryEscape(`service="demo"`) + "&filter=" + url.QueryEscape(`region!~"dev.*"`): "pending",
		"filter=" + url.QueryEscape(`service=~"demo"`):                                                  "",
		"filter=" + url.QueryEscape(`region!~"dev1"`):                                                   "",
	} {
		raw := v2SilenceRequest(t, h, "GET", "silences?"+query, "", 200)
		var rows []v2Silence
		if json.Unmarshal([]byte(raw), &rows) != nil || rows == nil {
			t.Fatal(raw)
		}
		var states []string
		for _, row := range rows {
			states = append(states, row.Status.State)
		}
		if strings.Join(states, ",") != want {
			t.Fatalf("%s: %s", query, raw)
		}
	}
	for _, raw := range []string{"broken", ""} {
		got := v2SilenceRequest(t, h, "GET", "silences?filter="+raw, "", 400)
		if got != `"bad matcher format: `+raw+`"` {
			t.Fatal(got)
		}
	}
}

func TestV2SilenceAccess(t *testing.T) {
	store, _ := openReader(t, storage.Config{})
	p, err := auth.LoadPolicies(config.Config{Auth: config.Auth{Silences: &config.Policy{Type: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	p.API = testSources(t)
	h := http.NewServeMux()
	registerV2Silences(h, store, p)
	const path = "silence/00000000-0000-0000-0000-000000000001"
	v2SilenceRequest(t, h, "GET", "silences", "", 401)
	v2SilenceRequest(t, h, "GET", path, "", 401)
	v2SilenceRequest(t, h, "DELETE", path, "", 404)
	for _, headers := range [][]string{{"Origin", "null"}, {"Origin", "https://other.example", "Sec-Fetch-Site", "same-origin"}, {"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"}} {
		v2SilenceRequest(t, h, "POST", "silences", v2SilenceBody, 403, headers...)
		v2SilenceRequest(t, h, "DELETE", path, "", 403, headers...)
	}
	for _, media := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		v2SilenceRequest(t, h, "POST", "silences", v2SilenceBody, 415, "Content-Type", media)
	}
	for _, body := range []string{v2SilenceBody + "{}", strings.Replace(v2SilenceBody, "dev.*", "[", 1)} {
		v2SilenceRequest(t, h, "POST", "silences", body, 400)
	}
	for body, field := range map[string]string{
		"": "silence", "null": "comment", "{}": "comment",
		strings.Replace(v2SilenceBody, `"isRegex":false`, `"other":false`, 1): "matchers.0.isRegex",
		strings.Replace(v2SilenceBody, "createdBy", "actor", 1):               "createdBy",
	} {
		raw := v2SilenceRequest(t, h, "POST", "silences", body, 422)
		var result struct {
			Code    int
			Message string
		}
		if json.Unmarshal([]byte(raw), &result) != nil || result.Code != 602 || result.Message != field+" in body is required" {
			t.Fatal(raw)
		}
	}
	v2SilenceRequest(t, h, "POST", "silences", v2SilenceBody, 200, "Origin", "http://example.com", "Sec-Fetch-Site", "same-origin")
	for _, policy := range []*auth.Policy{nil, p.API} {
		mux := http.NewServeMux()
		registerV2Silences(mux, store, auth.Policies{Silences: policy})
		want := 401
		if policy == nil {
			want = 404
		}
		v2SilenceRequest(t, mux, "POST", "silences", v2SilenceBody, want)
		v2SilenceRequest(t, mux, "DELETE", path, "", want)
	}
}
