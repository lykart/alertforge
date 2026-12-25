package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/event"
	"github.com/lykart/alertforge/internal/storage"
)

type fakeEventStore struct {
	source     string
	batch      event.Batch
	filter     event.Filter
	at         time.Time
	staleAfter time.Duration
	deadline   bool
	err        error
}

func (s *fakeEventStore) ApplyEvents(ctx context.Context, source string, b event.Batch, at time.Time) (event.Receipt, error) {
	s.source, s.batch, s.at = source, b, at
	_, s.deadline = ctx.Deadline()
	return event.Receipt{Accepted: 1, Duplicates: 1}, s.err
}

func (s *fakeEventStore) Events(ctx context.Context, f event.Filter, at time.Time, staleAfter time.Duration) (event.Report, error) {
	s.filter, s.at, s.staleAfter = f, at, staleAfter
	_, s.deadline = ctx.Deadline()
	return event.Report{Next: 42}, s.err
}

func eventRequest(method, query, body string) *http.Request {
	r := httptest.NewRequest(method, "/api/v1/events"+query, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer east"+strings.Repeat("x", 32))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	return r
}

func checkEventResponse(t *testing.T, h http.Handler, r *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d %s, want %d", r.Method, r.URL, w.Code, w.Body, want)
	}
	if want != 404 && want != 405 && w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing no-store")
	}
	if want == 200 && w.Header().Get("Content-Type") != "application/json" {
		t.Fatal("missing JSON content type")
	}
	return w
}

func TestEventAccess(t *testing.T) {
	internal, external := http.NewServeMux(), http.NewServeMux()
	registerEvents(internal, external, nil, auth.Policies{}, 0)
	checkEventResponse(t, internal, eventRequest("POST", "", ""), 404)
	checkEventResponse(t, external, eventRequest("GET", "", ""), 404)

	registerEvents(internal, external, nil, auth.Policies{Ingest: testSources(t), API: testSources(t)}, 0)
	checkEventResponse(t, internal, eventRequest("GET", "", ""), 405)
	checkEventResponse(t, external, eventRequest("POST", "", ""), 405)
	for method, mux := range map[string]*http.ServeMux{"GET": external, "POST": internal} {
		r := eventRequest(method, "", "")
		r.Header.Del("Authorization")
		w := checkEventResponse(t, mux, r, 401)
		if w.Header().Get("WWW-Authenticate") == "" {
			t.Fatal("missing challenge")
		}
	}
}

func TestEventIngest(t *testing.T) {
	store := &fakeEventStore{}
	mux := http.NewServeMux()
	registerEvents(mux, nil, store, auth.Policies{Ingest: testSources(t)}, 0)
	item := fmt.Sprintf(`{"id":"job-1","type":"deploy","occurredAt":%q}`, time.Now().UTC().Format(time.RFC3339))
	r := eventRequest("POST", "", `{"events":[`+item+`,`+item+`]}`)
	r.Header.Set("X-Source-ID", "west")
	w := checkEventResponse(t, mux, r, 200)
	var receipt event.Receipt
	if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || receipt.Accepted != 1 || receipt.Duplicates != 1 {
		t.Fatalf("receipt: %s", w.Body)
	}
	if store.source != "east" || len(store.batch.Events) != 2 || store.at.IsZero() || !store.deadline {
		t.Fatalf("apply: %+v", store)
	}
	for code, err := range map[int]error{409: storage.ErrEventConflict, 413: storage.ErrEventLimit, 503: context.Canceled} {
		store.err = fmt.Errorf("private detail: %w", err)
		w := checkEventResponse(t, mux, eventRequest("POST", "", `{"heartbeat":true}`), code)
		if strings.Contains(w.Body.String(), "private detail") {
			t.Fatal("exposed storage error")
		}
	}
}

func TestEventInvalidIngest(t *testing.T) {
	mux := http.NewServeMux()
	registerEvents(mux, nil, nil, auth.Policies{Ingest: testSources(t)}, 0)
	const body = `{"heartbeat":true}`
	for _, invalid := range []string{`{`, body + `{}`, `{"heartbeat":true,"source":"west"}`, `{"heartbeat":true,"heartbeat":true}`} {
		checkEventResponse(t, mux, eventRequest("POST", "", invalid), 400)
	}
	checkEventResponse(t, mux, eventRequest("POST", "?source=west", body), 400)
	checkEventResponse(t, mux, eventRequest("POST", "", body+strings.Repeat(" ", maxBodyBytes)), 413)
	for _, ct := range []string{"", "text/plain", "application/json; charset=utf-16"} {
		r := eventRequest("POST", "", body)
		r.Header.Set("Content-Type", ct)
		checkEventResponse(t, mux, r, 415)
	}
	r := eventRequest("POST", "", body)
	r.Header.Add("Content-Type", "application/json")
	checkEventResponse(t, mux, r, 415)
	r = eventRequest("POST", "", body)
	r.Header.Set("Content-Encoding", "gzip")
	checkEventResponse(t, mux, r, 415)
}

func TestEventRead(t *testing.T) {
	store := &fakeEventStore{}
	mux := http.NewServeMux()
	registerEvents(nil, mux, store, auth.Policies{API: testSources(t)}, time.Hour)
	for _, query := range []string{"unknown=1", "type=", "type=bad/type", "source=bad/source", "source=east&source=west",
		"before=0", "before=-1", "before=9223372036854775808", "limit=0", "limit=101", "limit=1&limit=1", "from=2025-02-29", "to=bad"} {
		checkEventResponse(t, mux, eventRequest("GET", "?"+query, ""), 400)
	}
	if !store.at.IsZero() {
		t.Fatal("invalid query reached storage")
	}
	w := checkEventResponse(t, mux, eventRequest("GET", "?source=west&type=job.done&before=99&limit=100", ""), 200)
	var report event.Report
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.Next != 42 || report.Data == nil {
		t.Fatalf("report: %s", w.Body)
	}
	today := store.at.UTC().Truncate(24 * time.Hour)
	want := event.Filter{SourceID: "west", Type: "job.done", Before: 99, Limit: 100, From: today.AddDate(0, 0, -6), To: today.AddDate(0, 0, 1)}
	if store.filter != want || store.staleAfter != time.Hour || !store.deadline {
		t.Fatalf("read: %+v", store)
	}
	store.err = context.DeadlineExceeded
	checkEventResponse(t, mux, eventRequest("GET", "", ""), 503)
}

func TestEventDays(t *testing.T) {
	at := time.Date(2026, 3, 1, 1, 0, 0, 0, time.FixedZone("east", 3*3600))
	today := time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		from, to int
		valid    bool
	}{
		{-729, -639, true}, {-730, -729, false}, {-89, 1, true}, {-90, 1, false},
		{0, 1, true}, {0, 2, false}, {0, 0, false}, {0, -1, false},
	} {
		from, to := today.AddDate(0, 0, tc.from), today.AddDate(0, 0, tc.to)
		query := "from=" + from.Format(time.DateOnly) + "&to=" + to.Format(time.DateOnly)
		f, ok := parseEventFilter(query, at)
		if ok != tc.valid || ok && (f.From != from || f.To != to || f.Limit != 20) {
			t.Fatalf("%s: %+v valid=%v", query, f, ok)
		}
	}
}
