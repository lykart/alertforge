package storage

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/companion"
	"github.com/lykart/alertforge/internal/storage/db"
)

type companionCheckpoint struct {
	Status companion.Status
	Active map[string]companion.Alert
}

func readCompanion(ctx context.Context, q *db.Queries) (companionCheckpoint, error) {
	var c companionCheckpoint
	raw, err := q.AdapterCheckpoint(ctx, "companion")
	if errors.Is(err, sql.ErrNoRows) {
		c.Active = map[string]companion.Alert{}
		return c, nil
	}
	if err != nil {
		return c, err
	}
	err = json.Unmarshal([]byte(raw), &c)
	return c, err
}

func (c companionCheckpoint) save(ctx context.Context, q *db.Queries) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if len(raw) > 16<<20 || len(c.Active) > 10000 {
		return ErrRecordingLimit
	}
	return q.SaveAdapterCheckpoint(ctx, db.SaveAdapterCheckpointParams{Adapter: "companion", Snapshot: string(raw)})
}

// Keep the passive source reserved even if polling is later disabled.
func (s *Store) ConfigureCompanion(ctx context.Context, source string) error {
	return transaction(ctx, s.state, func(q *db.Queries) error {
		c, err := readCompanion(ctx, q)
		if err != nil {
			return err
		}
		s.companionSource = c.Status.SourceID
		if source == "" || source == s.companionSource {
			return nil
		}
		if s.companionSource != "" {
			return errors.New("companion source differs from existing State")
		}
		s.companionSource = source
		c.Status.SourceID = source
		return c.save(ctx, q)
	})
}

func (s *Store) CompanionStatus(ctx context.Context) (companion.Status, error) {
	c, err := readCompanion(ctx, db.New(s.state))
	if err != nil {
		return companion.Status{}, err
	}
	c.Status.Alerts = make([]companion.Alert, 0, len(c.Active))
	for _, key := range slices.Sorted(maps.Keys(c.Active)) {
		c.Status.Alerts = append(c.Status.Alerts, c.Active[key])
	}
	if c.Status.Silences == nil {
		c.Status.Silences = []companion.Silence{}
	}
	return c.Status, nil
}

func (s *Store) CompanionFailure(ctx context.Context, at time.Time) error {
	return transaction(ctx, s.state, func(q *db.Queries) error {
		c, err := readCompanion(ctx, q)
		if err != nil {
			return err
		}
		c.Status.LastFailure = at.UTC()
		c.Status.Failures++
		for k, a := range c.Active {
			a.Missing, a.MissingSince = 0, time.Time{}
			c.Active[k] = a
		}
		return c.save(ctx, q)
	})
}

func (s *Store) ObserveCompanion(ctx context.Context, cfg companion.Settings, b companion.Batch, full bool, at time.Time) error {
	if cfg.SourceID == "" || cfg.SourceID != s.companionSource || at.IsZero() || !validTime(at) || len(b.Items) > maxBatch || full && b.Truncated != 0 {
		return errors.New("invalid companion batch")
	}
	at = at.UTC()
	return transaction(ctx, s.state, func(q *db.Queries) error {
		c, err := readCompanion(ctx, q)
		if err != nil {
			return err
		}
		st := &c.Status
		if full && (!at.After(st.LastSuccess) || at.Before(st.LastWebhook) || at.Before(st.LastFailure)) {
			return nil
		}
		seen := map[string]bool{}
		for _, item := range b.Items {
			if item.Labels["alertforge_origin"] == "alertforge" {
				st.Ignored++
				continue
			}
			fp, err := alert.NewFingerprint(cfg.SourceID, item.Labels)
			if err != nil {
				return err
			}
			k := key(fp)
			seen[k] = true
			// API v2 timestamps have millisecond precision even when the webhook has nanoseconds.
			o := alert.Observation{StartsAt: item.StartsAt.UTC().Truncate(time.Millisecond), ObservedAt: at, Annotations: item.Annotations, Status: alert.Firing, ValidUntil: alert.OpenEnded()}
			if item.Resolved {
				o.Status, o.EndsAt, o.ValidUntil = alert.Resolved, item.EndsAt.UTC().Truncate(time.Millisecond), time.Time{}
			}
			if _, err := s.applyOne(ctx, q, Input{SourceID: cfg.SourceID, Labels: item.Labels, Observation: o}, nil); err != nil {
				return err
			}
			r, err := latest(ctx, q, fp)
			if err != nil {
				return err
			}
			if r.Occurrence.Status != alert.Firing {
				delete(c.Active, k)
				continue
			}
			if !r.Occurrence.StartsAt.Equal(o.StartsAt) || r.Occurrence.LastSeenAt.After(at) {
				continue
			}
			a := c.Active[k]
			if full || a.ID != r.ID {
				a = companion.Alert{ID: r.ID, State: item.State, SilencedBy: item.SilencedBy, InhibitedBy: item.InhibitedBy, MutedBy: item.MutedBy}
				if a.State == "" {
					a.State = "unknown"
				}
			}
			a.Missing, a.MissingSince = 0, time.Time{}
			c.Active[k] = a
		}
		st.Ignored += b.Ignored
		if !full {
			if at.After(st.LastWebhook) {
				st.LastWebhook = at
			}
			st.Truncated += b.Truncated
			return c.save(ctx, q)
		}
		st.LastSuccess, st.Silences = at, b.Silences
		for _, k := range slices.Sorted(maps.Keys(c.Active)) {
			if seen[k] {
				continue
			}
			a := c.Active[k]
			if a.Missing == 0 {
				a.MissingSince = at
			}
			a.Missing++
			c.Active[k] = a
			if cfg.Misses < 2 || a.Missing < cfg.Misses || at.Sub(a.MissingSince) < cfg.Grace {
				continue
			}
			var fp alert.Fingerprint
			if n, err := hex.Decode(fp[:], []byte(k)); err != nil || n != len(fp) {
				return errors.New("invalid companion identity")
			}
			r, err := latest(ctx, q, fp)
			if err != nil {
				return err
			}
			if r.ID != a.ID || r.Occurrence.Status != alert.Firing {
				return errors.New("inconsistent companion identity")
			}
			r.Occurrence.ValidUntil = at
			r.Occurrence, _ = alert.Expire(r.Occurrence, at)
			if err := s.save(ctx, q, Entry{Kind: "inferred_end", ObservedAt: at, Record: r}); err != nil {
				return err
			}
			st.Inferred++
			delete(c.Active, k)
		}
		return c.save(ctx, q)
	})
}
