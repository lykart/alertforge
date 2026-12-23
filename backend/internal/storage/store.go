package storage

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage/db"
)

type Config struct {
	SQLitePath     string
	PostgresDSN    string
	MaxBufferBytes int64
	Retention      Retention
	Annotations    AnnotationPolicy
}

type Store struct {
	companionSource string
	planner         NotificationPlanner
	state, history  *sql.DB
	maxBufferBytes  int64
	stateDir        string
	retention       Retention
	annotations     AnnotationPolicy
}

type Input struct {
	SourceID    string
	Labels      map[string]string
	Observation alert.Observation
	// InferStart is only for protocols that allow omitting the period start.
	InferStart bool
}

type Record struct {
	ID             string
	SourceID       string
	Labels         map[string]string
	Occurrence     alert.Occurrence
	ChangeKind     string    `json:",omitempty"`
	ChangeAt       time.Time `json:",omitzero"`
	ChangeRevision uint64    `json:",omitempty"`
}

type Entry struct {
	Sequence   int64
	Kind       string
	ObservedAt time.Time
	Record     Record
}

const maxBatch = 1000

func key(fp alert.Fingerprint) string { return hex.EncodeToString(fp[:]) }

// A late resolution must recover the same ID even if the opening was dropped.
func periodID(o alert.Occurrence) string {
	name := "https://github.com/lykart/alertforge/period/" + key(o.Fingerprint) + "/" + o.StartsAt.UTC().Format(time.RFC3339Nano)
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(name)).String()
}

func validTime(t time.Time) bool {
	return t.IsZero() || time.Unix(0, t.UnixNano()).Equal(t)
}

func (s *Store) Latest(ctx context.Context, fp alert.Fingerprint) (Record, error) {
	return latest(ctx, db.New(s.state), fp)
}

func latest(ctx context.Context, q *db.Queries, fp alert.Fingerprint) (Record, error) {
	data, err := q.State(ctx, key(fp))
	if err != nil {
		return Record{}, err
	}
	var r Record
	err = json.Unmarshal([]byte(data), &r)
	return r, err
}

func transaction(ctx context.Context, pool *sql.DB, fn func(*db.Queries) error) error {
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Match SQLite's immediate writer lock and serialize journal order, including first inserts.
	if _, ok := pool.Driver().(*stdlib.Driver); ok {
		if _, err := tx.ExecContext(ctx, "SELECT singleton FROM storage_meta WHERE singleton = 1 FOR UPDATE"); err != nil {
			return err
		}
	}
	if err := fn(db.New(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Apply(ctx context.Context, batch []Input) error {
	if len(batch) == 0 || len(batch) > maxBatch {
		return errors.New("expected 1 to 1000 observations")
	}
	return transaction(ctx, s.state, func(q *db.Queries) error {
		var at time.Time
		for i, in := range batch {
			if s.companionSource != "" && in.SourceID == s.companionSource {
				return errors.New("reserved companion source")
			}
			if err := s.applyOne(ctx, q, in); err != nil {
				return fmt.Errorf("observation %d: %w", i, err)
			}
			if in.Observation.ObservedAt.After(at) {
				at = in.Observation.ObservedAt
			}
		}
		return s.planNotifications(ctx, q, at, true)
	})
}

func (s *Store) applyOne(ctx context.Context, q *db.Queries, in Input) error {
	if !utf8.ValidString(in.SourceID) || strings.ContainsRune(in.SourceID, 0) {
		return errors.New("invalid source ID for history storage")
	}
	for k, v := range in.Labels {
		if !utf8.ValidString(k) || !utf8.ValidString(v) {
			return errors.New("invalid UTF-8 in labels")
		}
	}
	for k, v := range in.Observation.Annotations {
		if !utf8.ValidString(k) || !utf8.ValidString(v) {
			return errors.New("invalid UTF-8 in annotations")
		}
	}
	fp, err := alert.NewFingerprint(in.SourceID, in.Labels)
	if err != nil {
		return err
	}
	o := in.Observation
	o.Fingerprint = fp
	o.Annotations = s.annotations.Filter(fp, o.Annotations)
	if !validTime(o.StartsAt) || !validTime(o.ObservedAt) || !validTime(o.EndsAt) {
		return errors.New("time outside Unix nanosecond range")
	}
	r, err := latest(ctx, q, fp)
	var current *alert.Occurrence
	switch {
	case errors.Is(err, sql.ErrNoRows):
		r = Record{SourceID: in.SourceID, Labels: in.Labels}
	case err != nil:
		return err
	default:
		r.Occurrence.Annotations = s.annotations.Filter(fp, r.Occurrence.Annotations)
		current = &r.Occurrence
	}
	if in.InferStart && o.StartsAt.IsZero() {
		if !inferStart(&o, current) {
			return nil
		}
	}
	result, err := alert.Apply(current, o, alert.DefaultResolveTimeout)
	if err != nil {
		return err
	}
	at := o.ObservedAt.UTC()
	switch result.Change {
	case alert.Unchanged:
		return nil
	case alert.EarlierPeriod:
		if o.Status != alert.Resolved {
			return nil
		}
		// Defer historical lookup to the destination even when it is offline.
		late, err := alert.Apply(nil, o, alert.DefaultResolveTimeout)
		if err != nil {
			return err
		}
		r.Occurrence = late.Current
		r.ID = periodID(r.Occurrence)
		return s.journal(ctx, q, Entry{Kind: "late_resolution", ObservedAt: at, Record: r})
	}
	if result.Previous != nil {
		r.Occurrence = *result.Previous
		if err := s.journal(ctx, q, Entry{Kind: string(r.Occurrence.Status), ObservedAt: at, Record: r}); err != nil {
			return err
		}
	}
	if result.Current.Revision == 1 {
		r.ID = periodID(result.Current)
	}
	r.Occurrence = result.Current
	return s.save(ctx, q, Entry{Kind: string(result.Change), ObservedAt: at, Record: r})
}

// Infer under the writer lock so concurrent senders cannot invent two starts.
func inferStart(o *alert.Observation, current *alert.Occurrence) bool {
	if current != nil && o.ObservedAt.Before(current.LastSeenAt) {
		return false
	}
	if o.Status == alert.Resolved {
		if current == nil {
			o.StartsAt = o.EndsAt
			return true
		}
		if o.EndsAt.Before(current.StartsAt) {
			return false
		}
		o.StartsAt = current.StartsAt
		return true
	}
	o.StartsAt = o.ObservedAt
	if current != nil && current.Status == alert.Firing && current.ValidUntil.After(o.ObservedAt) {
		o.StartsAt = current.StartsAt
	}
	return true
}

func (s *Store) save(ctx context.Context, q *db.Queries, e Entry) error {
	o := e.Record.Occurrence
	if !validTime(o.ValidUntil) {
		return errors.New("deadline outside Unix nanosecond range")
	}
	state := e.Record
	if s.planner != nil && e.Kind != string(alert.Renewed) {
		state.ChangeKind, state.ChangeAt, state.ChangeRevision = e.Kind, e.ObservedAt, o.Revision
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	err = q.SaveState(ctx, db.SaveStateParams{
		Fingerprint: key(o.Fingerprint), Snapshot: string(data),
		DeadlineNs: sql.NullInt64{Int64: o.ValidUntil.UnixNano(), Valid: !o.ValidUntil.IsZero()},
	})
	if err != nil || e.Kind == string(alert.Renewed) {
		return err
	}
	return s.journal(ctx, q, e)
}

func (s *Store) Expire(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit < 1 || limit > maxBatch || now.IsZero() || !validTime(now) {
		return 0, errors.New("invalid expiry time or batch limit")
	}
	count := 0
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		due, err := q.Due(ctx, db.DueParams{
			DeadlineNs: sql.NullInt64{Int64: now.UnixNano(), Valid: true}, Limit: int32(limit),
		})
		if err != nil {
			return err
		}
		for _, snapshot := range due {
			var r Record
			if err := json.Unmarshal([]byte(snapshot), &r); err != nil {
				return err
			}
			expired, ok := alert.Expire(r.Occurrence, now)
			if !ok {
				continue
			}
			r.Occurrence = expired
			r.Occurrence.Annotations = s.annotations.Filter(expired.Fingerprint, expired.Annotations)
			if err := s.save(ctx, q, Entry{Kind: string(alert.Expired), ObservedAt: now.UTC(), Record: r}); err != nil {
				return err
			}
			count++
		}
		if count > 0 {
			return s.planNotifications(ctx, q, now, true)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}
