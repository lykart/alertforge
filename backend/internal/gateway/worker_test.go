package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/companion"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage"
)

var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

type fixture struct {
	upstream                         companion.Batch
	upstreamErr                      error
	entries                          []storage.Entry
	decisions                        []storage.Decision
	muted                            map[string][]string
	saved                            []byte
	posts                            [][]payload
	saveErr, publishErr, snapshotErr error
}

func (f *fixture) Snapshot(context.Context, time.Time) (companion.Batch, error) {
	return f.upstream, f.upstreamErr
}

func TestUpstreamMemberSuppression(t *testing.T) {
	a := entry("node", "east")
	f := &fixture{entries: []storage.Entry{a}, decisions: []storage.Decision{decision("group", a)}}
	w := f.worker(t, "one", false)
	f.upstream.Silences = []companion.Silence{{Status: "active", Matchers: []companion.Matcher{{Name: "alertname", IsEqual: true, IsRegex: true, Value: "Lag|Busy"}}}}
	tick(t, w, 0)
	f.upstream = companion.Batch{Items: []companion.Item{{Labels: a.Record.Labels, State: "suppressed"}}}
	tick(t, w, 1)
	f.upstreamErr = errors.New("partial")
	if err := w.Tick(t.Context(), epoch.Add(2*time.Second)); err == nil || len(f.posts) != 0 {
		t.Fatal("suppression bypass")
	}
	f.upstreamErr = nil
	f.upstream = companion.Batch{}
	tick(t, w, 3)
	if len(f.posts) != 1 {
		t.Fatal("expected publication after suppression")
	}
}

func (f *fixture) GatewaySnapshot(context.Context, time.Time) (storage.Publication, error) {
	selected := map[string]bool{}
	for _, e := range f.entries {
		selected[e.Record.ID] = true
	}
	for _, d := range f.decisions {
		selected[d.Incident.ID] = true
	}
	return storage.Publication{RoutingInputs: storage.RoutingInputs{Alerts: f.entries, Incidents: f.decisions}, Muted: f.muted, Selected: selected}, f.snapshotErr
}

func (f *fixture) GatewayCheckpoint(context.Context) ([]byte, error) { return f.saved, nil }

func (f *fixture) SaveGatewayCheckpoint(_ context.Context, data []byte) error {
	if f.saveErr == nil {
		f.saved = data
	}
	return f.saveErr
}

func (f *fixture) Publish(_ context.Context, body []byte) error {
	var batch []payload
	if err := json.Unmarshal(body, &batch); err != nil {
		return err
	}
	f.posts = append(f.posts, batch)
	return f.publishErr
}

func (f *fixture) worker(t *testing.T, target string, alerts bool) *Worker {
	t.Helper()
	w, err := New(f, f, Config{Target: target, Sources: []string{"east", "west", "am-east"},
		Alerts: alerts, Incidents: true, Interval: time.Second, Lease: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func entry(id, source string) storage.Entry {
	return storage.Entry{Record: storage.Record{ID: id, SourceID: source,
		Labels:     map[string]string{"alertname": "Lag", "instance": id, "alertforge_source": "spoof"},
		Occurrence: alert.Occurrence{StartsAt: epoch.Add(time.Hour), Status: alert.Firing, Annotations: map[string]string{"summary": "lagging"}}}}
}

func decision(id string, members ...storage.Entry) storage.Decision {
	i := incident.Incident{ID: id, State: "active", Severity: "warning", CreatedAt: epoch.Add(-time.Hour)}
	i.Rule = "LagGroup"
	for _, e := range members {
		i.Members = append(i.Members, incident.Member{SourceID: e.Record.SourceID, OccurrenceID: e.Record.ID})
	}
	return storage.Decision{Incident: i}
}

func tick(t *testing.T, w *Worker, seconds int) {
	t.Helper()
	if err := w.Tick(t.Context(), epoch.Add(time.Duration(seconds)*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestEligibilityAndSuppression(t *testing.T) {
	a, b := entry("a", "east"), entry("b", "west")
	loop := entry("loop", "east")
	loop.Record.Labels["alertforge_origin"] = "alertforge"
	f := &fixture{entries: []storage.Entry{a, b, loop, entry("mirror", "am-east"), entry("near", "east-1"), entry("muted", "east")},
		muted:     map[string][]string{"muted": {"silence"}, "hidden": {"inhibition"}},
		decisions: []storage.Decision{decision("group", a, b), decision("empty"), decision("hidden", a)}}
	for _, e := range f.entries[2:] {
		f.decisions = append(f.decisions, decision("bad-"+e.Record.ID, a, e))
	}
	w := f.worker(t, "one", true)
	tick(t, w, 0)
	if len(f.posts) != 1 || len(f.posts[0]) != 3 {
		t.Fatalf("unexpected publications: %+v", f.posts)
	}
	got := map[string]string{}
	for _, p := range f.posts[0] {
		if p.Labels["alertforge_origin"] != "alertforge" || !p.EndsAt.Equal(epoch.Add(5*time.Second)) {
			t.Fatal(p)
		}
		got[p.Labels["instance"]+p.Labels["incident_id"]] = p.Labels["alertforge_source"]
	}
	if !maps.Equal(got, map[string]string{"a": "east", "b": "west", "group": "mixed"}) || a.Record.Labels["alertforge_source"] != "spoof" {
		t.Fatal(got)
	}
	f.muted["a"] = []string{"silence"}
	tick(t, w, 1)
	if len(f.posts) != 3 || len(f.posts[1]) != 2 || f.posts[2][0].Labels["instance"] != "b" {
		t.Fatal(f.posts)
	}
	for _, p := range f.posts[1] {
		if !p.EndsAt.Equal(epoch.Add(time.Second)) || p.StartsAt.After(p.EndsAt) {
			t.Fatal(p)
		}
	}
}

func TestUncertainPublicationAndSeverityAcrossRestarts(t *testing.T) {
	a := entry("a", "east")
	lost := errors.New("lost reply")
	f := &fixture{entries: []storage.Entry{a}, decisions: []storage.Decision{decision("stable", a)}, publishErr: lost}
	try := func(n int) {
		t.Helper()
		if err := f.worker(t, "one", false).Tick(t.Context(), epoch.Add(time.Duration(n)*time.Second)); !errors.Is(err, lost) {
			t.Fatal(err)
		}
	}
	try(0)
	f.decisions[0].Incident.Severity = "critical"
	try(1)
	if len(f.posts) != 2 || f.posts[1][0].Labels["severity"] != "warning" || !f.posts[1][0].EndsAt.Equal(epoch.Add(time.Second)) {
		t.Fatal(f.posts)
	}
	f.publishErr = nil
	tick(t, f.worker(t, "one", false), 2)
	if len(f.posts) != 4 || !maps.Equal(f.posts[2][0].Labels, f.posts[0][0].Labels) ||
		f.posts[3][0].Labels["severity"] != "critical" || f.posts[3][0].Labels["incident_id"] != "stable" {
		t.Fatal(f.posts)
	}
	f.decisions[0].Incident.State = "resolved"
	tick(t, f.worker(t, "one", false), 3)
	tick(t, f.worker(t, "one", false), 4)
	if len(f.posts) != 5 || !maps.Equal(f.posts[4][0].Labels, f.posts[3][0].Labels) || !f.posts[4][0].EndsAt.Equal(epoch.Add(3*time.Second)) {
		t.Fatal(f.posts)
	}
}

func TestLeaseRetryAndTargetIsolation(t *testing.T) {
	f := &fixture{entries: []storage.Entry{entry("a", "west")}}
	w := f.worker(t, "target-one", true)
	tick(t, w, 0)
	f.publishErr = errors.New("timeout")
	if err := w.Tick(t.Context(), epoch.Add(time.Second)); err == nil {
		t.Fatal("missing failure")
	}
	f.publishErr = nil
	tick(t, w, 2)
	p := f.posts[2][0]
	if !p.StartsAt.Equal(epoch) || !p.EndsAt.Equal(epoch.Add(7*time.Second)) || p.Annotations["summary"] != "lagging" ||
		w.Status() != (Status{Ticks: 3, Failures: 1, Firing: 2}) {
		t.Fatal(p, w.Status())
	}
	if bytes.Contains(f.saved, []byte("target-one")) || bytes.Contains(f.saved, []byte("lagging")) {
		t.Fatal("unexpected checkpoint contents")
	}
	f.entries = nil
	tick(t, f.worker(t, "two", true), 3)
	if len(f.posts) != 3 {
		t.Fatal("old identity sent to new endpoint")
	}
}

func TestCheckpointAndSnapshotFailures(t *testing.T) {
	f := &fixture{entries: []storage.Entry{entry("a", "east")}, saveErr: errors.New("storage unavailable")}
	w := f.worker(t, "one", true)
	if err := w.Tick(t.Context(), epoch); err == nil || len(f.posts) > 0 {
		t.Fatal("published without durable intent")
	}
	f.saveErr = nil
	tick(t, w, 0)
	f.entries = nil
	f.snapshotErr = errors.New("snapshot unavailable")
	if err := w.Tick(t.Context(), epoch); err == nil || len(f.posts) != 1 {
		t.Fatal("closed on incomplete state")
	}
	f.snapshotErr = nil
	tick(t, w, 0)
	p := f.posts[1][0]
	if p.StartsAt.After(p.EndsAt) || !p.EndsAt.Equal(epoch) || w.Status().Resolved != 1 {
		t.Fatal(p)
	}
}

func TestBoundedBatches(t *testing.T) {
	f := &fixture{}
	for n := range 101 {
		f.entries = append(f.entries, entry(fmt.Sprint(n), "west"))
	}
	w := f.worker(t, "one", true)
	tick(t, w, 0)
	if len(f.posts) != 2 || len(f.posts[0]) != 100 || len(f.posts[1]) != 1 {
		t.Fatal("unexpected batch sizes")
	}
	for n := 101; n <= maxSubjects; n++ {
		f.entries = append(f.entries, entry(fmt.Sprint(n), "west"))
	}
	if err := w.Tick(t.Context(), epoch); !errors.Is(err, errLimit) || len(f.posts) != 2 {
		t.Fatal("partial snapshot published")
	}
}
