package storage

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/storage/db"
	"github.com/lykart/alertforge/internal/suppression"
)

func TestActiveAlerts(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		ctx := t.Context()
		if err := Migrate(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		s, err := Open(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		in, passive := splitInput(), splitInput()
		start := in.Observation.ObservedAt
		passive.Observation.ValidUntil = start.Add(time.Hour)
		if err := s.Apply(ctx, []Input{in, passive}); err != nil {
			t.Fatal(err)
		}
		s.companionSource = passive.SourceID
		in.Observation.ObservedAt = start.Add(4 * time.Minute)
		in.Observation.ValidUntil = start.Add(10 * time.Minute)
		if err := s.Apply(ctx, []Input{in}); err != nil {
			t.Fatal(err)
		}
		v := silenceInput(start.Add(6 * time.Minute))
		v.Matchers = []suppression.Matcher{
			{Name: "alertforge_source", Op: "=", Value: in.SourceID},
			{Name: "alertname", Op: "=~", Value: "High.*"},
		}
		v.EndsAt = start.Add(8 * time.Minute)
		silence, err := s.SaveSilence(ctx, v, "operator", in.Observation.ObservedAt)
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range []time.Time{start.Add(5 * time.Minute), v.StartsAt, v.EndsAt} {
			got, err := s.ActiveAlerts(ctx, at)
			if err != nil || len(got) != 1 {
				t.Fatalf("at %v: %v %v", at, got, err)
			}
			r := got[0].Record
			if r.SourceID != in.SourceID || !r.Occurrence.LastSeenAt.Equal(in.Observation.ObservedAt) ||
				!r.Occurrence.ValidUntil.Equal(in.Observation.ValidUntil) || r.Labels["alertforge_source"] != "" {
				t.Fatalf("unexpected state: %+v", r)
			}
			var want []string
			if at.Equal(v.StartsAt) {
				want = []string{silence.ID}
			}
			if !slices.Equal(got[0].SilencedBy, want) {
				t.Fatalf("at %v: silences %v, want %v", at, got[0].SilencedBy, want)
			}
		}
		if got, err := s.ActiveAlerts(ctx, in.Observation.ValidUntil); err != nil || len(got) != 0 {
			t.Fatalf("expired: %v %v", got, err)
		}
	})
}

func TestActiveAlertsCheckpoint(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	in := splitInput()
	if err := s.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	at := in.Observation.ObservedAt
	rows, err := s.ActiveAlerts(ctx, at)
	if err != nil || len(rows) != 1 {
		t.Fatalf("active: %v %v", rows, err)
	}
	snapshot := fmt.Sprintf(`{
		"Receivers": {%[1]q:["api","mail","ops"]},
		"SelectedGroups": {"legacy":{"Receiver":"ops","GroupBy":["alertname"],"Members":[%[1]q]}},
		"Muted": {%[1]q:["inhibit:parent","mute:weekend","inactive:shift","silence:stale"]}
	}`, rows[0].Record.ID)
	if err := db.New(s.state).SaveRoutingCheckpoint(ctx, db.SaveRoutingCheckpointParams{Snapshot: snapshot}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ActiveAlerts(ctx, at)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Receivers, []string{"api", "mail", "ops"}) ||
		len(got[0].InhibitedBy) != 0 || len(got[0].SilencedBy) != 0 ||
		!slices.Equal(got[0].MutedBy, []string{"weekend", "shift"}) {
		t.Fatalf("checkpoint: %+v %v", got, err)
	}
	if groups := got[0].Groups; len(groups) != 1 || groups[0].ID != "legacy" || groups[0].Receiver != "ops" ||
		!slices.Equal(groups[0].GroupBy, []string{"alertname"}) || len(groups[0].RouteLabels) != 0 {
		t.Fatalf("legacy groups: %+v", groups)
	}
}

func TestActiveAlertsLimit(t *testing.T) {
	s := recordingSQLite(t)
	ctx := t.Context()
	_, err := s.state.ExecContext(ctx, `WITH RECURSIVE n(i) AS (
		SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < $1
	) INSERT INTO alert_state (fingerprint, deadline_ns, snapshot) SELECT i, 2, '{}' FROM n`, maxActiveEntries+1)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.ActiveAlerts(ctx, time.Unix(0, 1)); !errors.Is(err, ErrRecordingLimit) || got != nil {
		t.Fatalf("got %d entries, error %v", len(got), err)
	}
}
