package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lykart/alertforge/internal/event"
	"github.com/lykart/alertforge/internal/storage/db"
)

var (
	ErrEventConflict     = errors.New("event ID reused with different content")
	ErrEventLimit        = errors.New("event aggregate limit exceeded")
	ErrEventBackpressure = errors.New("event history queue full")
)

type pendingEvent struct {
	Record event.Record
	Hash   string
}

func (s *Store) ApplyEvents(ctx context.Context, source string, b event.Batch, at time.Time) (event.Receipt, error) {
	var receipt event.Receipt
	if source == "" || source == s.companionSource || !utf8.ValidString(source) || strings.ContainsRune(source, 0) || !validTime(at) {
		return receipt, errors.New("invalid event source or time")
	}
	if err := event.Validate(b, at); err != nil {
		return receipt, err
	}
	touch := db.TouchEventSourceParams{SourceID: source, SeenNs: at.UnixNano()}
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		for _, i := range b.Events {
			digest := event.Digest(i)
			old, err := q.EventDigest(ctx, db.EventDigestParams{SourceID: source, EventType: i.Type, ExternalID: i.ID})
			if err == nil {
				if old != digest {
					return ErrEventConflict
				}
				receipt.Duplicates++
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			ns := i.OccurredAt.UnixNano()
			if !touch.EventNs.Valid || ns > touch.EventNs.Int64 {
				touch.EventNs = sql.NullInt64{Int64: ns, Valid: true}
			}
			if err := q.SaveEventReceipt(ctx, db.SaveEventReceiptParams{SourceID: source, EventType: i.Type, ExternalID: i.ID, Digest: digest, OccurredNs: ns}); err != nil {
				return err
			}
			p := pendingEvent{Record: event.Record{SourceID: source, Type: i.Type, ID: i.ID, OccurredAt: i.OccurredAt.UTC(), ObservedAt: at.UTC(), Labels: i.Labels, Weight: i.Weight}}
			if i.DistinctKey != "" {
				p.Hash = fmt.Sprintf("%x", sha256.Sum256([]byte(i.DistinctKey)))
			}
			if s.state == s.history {
				if err := writeEvent(ctx, q, p); err != nil {
					return err
				}
			} else {
				raw, err := json.Marshal(struct{ Event pendingEvent }{p})
				if err != nil {
					return err
				}
				if err := s.enqueueHistory(ctx, q, raw, true, time.Time{}); err != nil {
					return err
				}
			}
			receipt.Accepted++
		}
		return q.TouchEventSource(ctx, touch)
	})
	if err != nil {
		return event.Receipt{}, err
	}
	return receipt, nil
}

func writeEvent(ctx context.Context, q *db.Queries, p pendingEvent) error {
	r := p.Record
	seq, err := q.NextSequence(ctx)
	if err != nil {
		return err
	}
	labels, err := json.Marshal(r.Labels)
	if err != nil {
		return err
	}
	n, err := q.AddEvent(ctx, db.AddEventParams{Seq: seq, SourceID: r.SourceID, EventType: r.Type, ExternalID: r.ID, OccurredNs: r.OccurredAt.UnixNano(), ObservedNs: r.ObservedAt.UnixNano(), Labels: string(labels), Weight: r.Weight})
	if err != nil || n == 0 {
		return err
	}
	key := db.EventDayParams{DayUtc: r.OccurredAt.UTC().Format(time.DateOnly), SourceID: r.SourceID, EventType: r.Type}
	d, err := q.EventDay(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		d = db.EventDaily{DayUtc: key.DayUtc, SourceID: key.SourceID, EventType: key.EventType}
	} else if err != nil {
		return err
	}
	if d.Weight > math.MaxInt64-r.Weight {
		return ErrEventLimit
	}
	d.Total++
	d.Weight += r.Weight
	if p.Hash != "" && !d.Capped && !strings.Contains(d.Hashes, p.Hash+"\n") {
		if d.DistinctCount == 256 {
			d.Capped = true
			d.Hashes = ""
		} else {
			d.Hashes += p.Hash + "\n"
			d.DistinctCount++
		}
	}
	return q.SaveEventDay(ctx, db.SaveEventDayParams(d))
}

func (s *Store) Events(ctx context.Context, f event.Filter, at time.Time, stale time.Duration) (event.Report, error) {
	out := event.Report{Data: []event.Record{}, Daily: []event.Daily{}, Sources: []event.Source{}, StaleAfterSeconds: int64(stale / time.Second)}
	if f.Limit < 1 || f.Limit > 100 || f.Before < 0 || !f.To.After(f.From) || f.To.Sub(f.From) > 90*24*time.Hour {
		return out, errors.New("invalid event filter")
	}
	sources, err := db.New(s.state).EventSources(ctx, f.SourceID)
	if err != nil {
		return out, err
	}
	out.SourcesTruncated = len(sources) > 200
	for _, src := range sources[:min(200, len(sources))] {
		row := event.Source{SourceID: src.SourceID, LastSeenAt: time.Unix(0, src.SeenNs).UTC(), Status: "fresh"}
		if at.Sub(row.LastSeenAt) >= stale {
			row.Status = "stale"
		}
		if src.EventNs.Valid {
			row.LastEventAt = time.Unix(0, src.EventNs.Int64).UTC()
		}
		out.Sources = append(out.Sources, row)
	}
	h, err := s.HistoryStatus(ctx)
	out.History = event.History{Available: h.Available, PendingBytes: h.PendingBytes, Dropped: h.Dropped}
	if err != nil || !h.Available {
		return out, err
	}
	if f.Before == 0 {
		f.Before = math.MaxInt64
	}
	err = transaction(ctx, s.history, func(q *db.Queries) error {
		days, err := q.EventDays(ctx, db.EventDaysParams{DayUtc: f.From.UTC().Format(time.DateOnly), DayUtc_2: f.To.UTC().Format(time.DateOnly), SourceID: f.SourceID, EventType: f.Type})
		if err != nil {
			return err
		}
		out.DailyTruncated = len(days) > 500
		for _, d := range days[:min(len(days), 500)] {
			out.Daily = append(out.Daily, event.Daily{Day: d.DayUtc, SourceID: d.SourceID, Type: d.EventType, Count: d.Total, Weight: d.Weight, Distinct: int(d.DistinctCount), Capped: d.Capped})
		}
		rows, err := q.EventRows(ctx, db.EventRowsParams{OccurredNs: f.From.UnixNano(), OccurredNs_2: f.To.UnixNano(), Seq: f.Before, SourceID: f.SourceID, EventType: f.Type, Limit: int32(f.Limit + 1)})
		if err != nil {
			return err
		}
		for j, r := range rows {
			if j == f.Limit {
				out.Next = rows[j-1].Seq
				break
			}
			rec := event.Record{Sequence: r.Seq, SourceID: r.SourceID, Type: r.EventType, ID: r.ExternalID, OccurredAt: time.Unix(0, r.OccurredNs).UTC(), ObservedAt: time.Unix(0, r.ObservedNs).UTC(), Weight: r.Weight}
			if err := json.Unmarshal([]byte(r.Labels), &rec.Labels); err != nil {
				return err
			}
			out.Data = append(out.Data, rec)
		}
		return nil
	})
	return out, err
}
