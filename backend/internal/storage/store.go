package storage

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage/db"
)

type Config struct {
	SQLitePath         string
	PostgresDSN        string
	DisableAutoMigrate bool
	MaxBufferBytes     int64
	Retention          Retention
	Annotations        AnnotationPolicy
}

type Store struct {
	ingest          ingestGroup
	gossipIncidents bool
	leading         atomic.Bool
	companionSource string
	plannerMu       sync.RWMutex
	planner         NotificationPlanner
	state, history  *sql.DB
	maxBufferBytes  int64
	migrateHistory  bool
	stateDir        string
	retention       Retention
	annotations     AnnotationPolicy
}

type Input struct {
	SourceID    string
	Labels      map[string]string
	Observation alert.Observation
	// InferStart is only for protocols that allow omitting the period start.
	InferStart   bool
	Alertmanager bool
	ImplicitEnd  bool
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
const MaxIngestBatch = 10_000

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
		if err := checkLeader(ctx, tx); err != nil {
			return err
		}
	}
	if err := fn(db.New(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Apply(ctx context.Context, batch []Input) error {
	if len(batch) == 0 || len(batch) > MaxIngestBatch {
		return fmt.Errorf("expected 1 to %d observations", MaxIngestBatch)
	}
	return transaction(ctx, s.state, s.applyBatch(ctx, batch))
}

func (s *Store) applyBatch(ctx context.Context, batch []Input) func(*db.Queries) error {
	return func(q *db.Queries) error {
		if s.stateDir != "" && len(batch) >= 16 {
			if err := q.PrepareAlertBatch(ctx, s.state == s.history); err != nil {
				return err
			}
		}
		var at time.Time
		var replan bool
		var added []Entry
		for i, in := range batch {
			if s.companionSource != "" && in.SourceID == s.companionSource {
				return errors.New("reserved companion source")
			}
			changed, err := s.applyOne(ctx, q, in, &added)
			if err != nil {
				return fmt.Errorf("observation %d: %w", i, err)
			}
			replan = replan || changed
			if in.Observation.ObservedAt.After(at) {
				at = in.Observation.ObservedAt
			}
		}
		if len(added) == len(batch) {
			return s.planAdditions(ctx, q, at, added)
		}
		return s.planNotifications(ctx, q, at, replan)
	}
}

// A lease extension leaves the old wake-up conservative. A lapsed lease
// may already have disappeared from the checkpoint before expiry runs.
func needsReplan(change alert.Change, before, after alert.Occurrence, at time.Time) bool {
	return change != alert.Renewed || !before.ValidUntil.After(at) || after.ValidUntil.Before(before.ValidUntil) ||
		!before.APIStart().Equal(after.APIStart()) ||
		before.GeneratorURL != after.GeneratorURL || !before.FirstSeenAt.Equal(after.FirstSeenAt)
}

func (s *Store) applyOne(ctx context.Context, q *db.Queries, in Input, added *[]Entry) (bool, error) {
	if !utf8.ValidString(in.SourceID) || strings.ContainsRune(in.SourceID, 0) {
		return false, errors.New("invalid source ID for history storage")
	}
	for k, v := range in.Labels {
		if !utf8.ValidString(k) || !utf8.ValidString(v) {
			return false, errors.New("invalid UTF-8 in labels")
		}
	}
	for k, v := range in.Observation.Annotations {
		if !utf8.ValidString(k) || !utf8.ValidString(v) {
			return false, errors.New("invalid UTF-8 in annotations")
		}
	}
	fp, err := alert.NewFingerprint(in.SourceID, in.Labels)
	if err != nil {
		return false, err
	}
	o := in.Observation
	o.Fingerprint = fp
	o.Annotations = s.annotations.Filter(fp, o.Annotations)
	if !validTime(o.StartsAt) || !validTime(o.ReportedStart) || !validTime(o.ObservedAt) || !validTime(o.EndsAt) {
		return false, errors.New("time outside Unix nanosecond range")
	}
	r, err := latest(ctx, q, fp)
	var current *alert.Occurrence
	switch {
	case errors.Is(err, sql.ErrNoRows):
		r = Record{SourceID: in.SourceID, Labels: in.Labels}
	case err != nil:
		return false, err
	default:
		r.Occurrence.Annotations = s.annotations.Filter(fp, r.Occurrence.Annotations)
		current = &r.Occurrence
	}
	var result alert.Result
	if in.Alertmanager {
		result, err = alert.ApplyAlertmanager(current, o, in.ImplicitEnd)
	} else {
		if current != nil && !current.ReportedStart.IsZero() && o.StartsAt.Equal(current.ReportedStart) {
			o.ReportedStart, o.StartsAt = current.ReportedStart, current.StartsAt
		}
		if in.InferStart && o.StartsAt.IsZero() && !inferStart(&o, current) {
			return false, nil
		}
		result, err = alert.Apply(current, o, alert.DefaultResolveTimeout)
	}
	if err != nil {
		return false, err
	}
	at := o.ObservedAt.UTC()
	switch result.Change {
	case alert.Unchanged:
		return false, nil
	case alert.EarlierPeriod:
		if o.Status != alert.Resolved {
			return false, nil
		}
		// Defer historical lookup to the destination even when it is offline.
		late, err := alert.Apply(nil, o, alert.DefaultResolveTimeout)
		if err != nil {
			return false, err
		}
		r.Occurrence = late.Current
		r.ID = periodID(r.Occurrence)
		return false, s.journal(ctx, q, Entry{Kind: "late_resolution", ObservedAt: at, Record: r})
	}
	if result.Previous != nil {
		r.Occurrence = *result.Previous
		if err := s.journal(ctx, q, Entry{Kind: string(r.Occurrence.Status), ObservedAt: at, Record: r}); err != nil {
			return false, err
		}
	}
	if current == nil || !result.Current.StartsAt.Equal(current.StartsAt) {
		r.ID = periodID(result.Current)
	}
	replan := needsReplan(result.Change, r.Occurrence, result.Current, at)
	r.Occurrence = result.Current
	entry := Entry{Kind: string(result.Change), ObservedAt: at, Record: r}
	return replan, s.saveInput(ctx, q, entry, current == nil, added)
}

func (s *Store) saveInput(ctx context.Context, q *db.Queries, entry Entry, fresh bool, added *[]Entry) error {
	if err := s.save(ctx, q, entry); err != nil {
		return err
	}
	if fresh && added != nil && entry.Kind == string(alert.Opened) && s.currentPlanner() != nil {
		entry.Sequence = int64(entry.Record.Occurrence.Revision)
		*added = append(*added, entry)
	}
	return nil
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
	if s.currentPlanner() != nil && e.Kind != string(alert.Renewed) {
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
	// Wire metadata belongs only to active state, not the history journal.
	e.Record.Occurrence.GeneratorURL = ""
	e.Record.Occurrence.ReportedStart = time.Time{}
	e.Record.Occurrence.ImplicitEnd = false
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
