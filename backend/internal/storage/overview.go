package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

type Overview struct {
	Active, Critical, Sources int64
	Severity                  []Count
	Activity                  []Bucket
	Top                       []Count
	Recent                    []Entry
}

type Count struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

type Bucket struct {
	From  time.Time `json:"from"`
	Count int64     `json:"count"`
}

// Overview leaves history slices nil when only operational state is available.
func (s *Store) Overview(ctx context.Context, now time.Time, window time.Duration, historyAvailable bool) (Overview, error) {
	var out Overview
	from := now.UTC().Add(-window)
	if historyAvailable && (window < overviewBuckets || now.IsZero() || !validTime(now) || !validTime(from)) {
		return Overview{}, errors.New("invalid overview interval")
	}
	if err := s.overviewState(ctx, &out); err != nil {
		return Overview{}, err
	}
	if !historyAvailable {
		return out, nil
	}
	if err := s.overviewActivity(ctx, &out, from, window); err != nil {
		return Overview{}, err
	}
	if err := s.overviewTop(ctx, &out, from.UnixNano(), now.UnixNano()); err != nil {
		return Overview{}, err
	}
	if err := s.overviewRecent(ctx, &out, from.UnixNano(), now.UnixNano()); err != nil {
		return Overview{}, err
	}
	return out, nil
}

// PostgreSQL text cannot contain NUL. Protect escaped backslashes first, then
// encode NUL and SOH as ordered pairs so binary ordering survives LIMIT.
func overviewJSON(column string) string {
	return `replace(replace(replace(` + column + `, '\\', '\u005c'), '\u0001', '\u0001\u0002'), '\u0000', '\u0001\u0001')`
}

var overviewDecode = strings.NewReplacer("\x01\x01", "\x00", "\x01\x02", "\x01")

func (s *Store) overviewState(ctx context.Context, out *Overview) error {
	fields := `json_extract(doc, '$.SourceID'), json_extract(doc, '$.Occurrence.Status'),
		json_extract(doc, '$.Labels.severity')`
	if _, pg := s.state.Driver().(*stdlib.Driver); pg {
		fields = `(doc::json ->> 'SourceID') COLLATE "C", (doc::json #>> '{Occurrence,Status}') COLLATE "C",
			(doc::json #>> '{Labels,severity}') COLLATE "C"`
	}
	query := `WITH docs AS (SELECT ` + overviewJSON("snapshot") + ` AS doc FROM alert_state),
		state(source_id, status, severity) AS (SELECT ` + fields + ` FROM docs)
		SELECT NULL AS name, count(DISTINCT source_id) AS total FROM state
		UNION ALL
		SELECT coalesce(nullif(severity, ''), 'unknown'), count(*) FROM state
		WHERE status = 'firing' GROUP BY 1
		ORDER BY total DESC, name`
	rows, err := s.state.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	out.Severity = []Count{}
	for rows.Next() {
		var name sql.NullString
		var n int64
		if err := rows.Scan(&name, &n); err != nil {
			return err
		}
		if !name.Valid {
			out.Sources = n
			continue
		}
		out.Active += n
		if name.String == "critical" {
			out.Critical = n
		}
		out.Severity = append(out.Severity, Count{overviewDecode.Replace(name.String), n})
	}
	return rows.Err()
}

const overviewBuckets = 24

func (s *Store) overviewActivity(ctx context.Context, out *Overview, from time.Time, window time.Duration) error {
	// Compute boundaries without multiplying a Unix timestamp or rounding to floats.
	out.Activity = make([]Bucket, overviewBuckets)
	args := make([]any, overviewBuckets+1)
	var ranges []string
	for i := range out.Activity {
		k := time.Duration(i)
		start := from.Add(window/overviewBuckets*k + window%overviewBuckets*k/overviewBuckets)
		out.Activity[i].From = start
		args[i] = start.UnixNano()
		ranges = append(ranges, fmt.Sprintf("(%d, CAST($%d AS BIGINT), CAST($%d AS BIGINT))", i, i+1, i+2))
	}
	args[overviewBuckets] = from.Add(window).UnixNano()
	query := `WITH buckets(idx, lo, hi) AS (VALUES ` + strings.Join(ranges, ",") + `)
		SELECT idx, count(*) FROM buckets JOIN alert_changes ON observed_ns >= lo AND observed_ns < hi
		WHERE kind = 'opened' GROUP BY idx`
	rows, err := s.history.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var i int
		var n int64
		if err := rows.Scan(&i, &n); err != nil {
			return err
		}
		out.Activity[i].Count = n
	}
	return rows.Err()
}

const overviewChanges = ` FROM alert_changes c
	JOIN alert_occurrences o ON o.id = c.occurrence_id
	JOIN alert_identities i ON i.fingerprint = o.fingerprint
	WHERE c.observed_ns >= $1 AND c.observed_ns < $2`

func (s *Store) overviewTop(ctx context.Context, out *Overview, from, to int64) error {
	labels := overviewJSON("i.labels")
	name := `json_extract(` + labels + `, '$.alertname')`
	if _, pg := s.history.Driver().(*stdlib.Driver); pg {
		name = `(` + labels + `::json ->> 'alertname') COLLATE "C"`
	}
	query := `SELECT coalesce(nullif(` + name + `, ''), 'unknown') AS name, count(*) AS total` +
		overviewChanges + ` AND c.kind = 'opened' GROUP BY 1 ORDER BY total DESC, name LIMIT 5`
	rows, err := s.history.QueryContext(ctx, query, from, to)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	out.Top = make([]Count, 0, 5)
	for rows.Next() {
		var c Count
		if err := rows.Scan(&c.Name, &c.Count); err != nil {
			return err
		}
		c.Name = overviewDecode.Replace(c.Name)
		out.Top = append(out.Top, c)
	}
	return rows.Err()
}

func (s *Store) overviewRecent(ctx context.Context, out *Overview, from, to int64) error {
	const query = `SELECT c.seq, c.kind, c.observed_ns, c.schema_version, c.occurrence_id,
		i.source_id, i.labels, c.snapshot` + overviewChanges + ` ORDER BY c.observed_ns DESC, c.seq DESC LIMIT 8`
	rows, err := s.history.QueryContext(ctx, query, from, to)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	out.Recent = make([]Entry, 0, 8)
	for rows.Next() {
		var e Entry
		var observed, version int64
		var labels, snapshot []byte
		r := &e.Record
		if err := rows.Scan(&e.Sequence, &e.Kind, &observed, &version, &r.ID, &r.SourceID, &labels, &snapshot); err != nil {
			return err
		}
		if version != 1 {
			return errors.New("unsupported journal version")
		}
		if err := json.Unmarshal(labels, &r.Labels); err != nil {
			return err
		}
		if err := json.Unmarshal(snapshot, &r.Occurrence); err != nil {
			return err
		}
		e.ObservedAt = time.Unix(0, observed).UTC()
		out.Recent = append(out.Recent, e)
	}
	return rows.Err()
}
