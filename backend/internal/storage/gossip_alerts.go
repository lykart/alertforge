package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage/db"
)

var errGossipAlert = errors.New("invalid replicated alert")

func validGossipLabels(labels map[string]string) bool {
	_, empty := labels[""]
	return !empty
}

func validateGossipAlert(r *Record, at time.Time, compact bool) error {
	o := r.Occurrence
	if len(r.SourceID) > 256 || strings.ContainsRune(r.SourceID, 0) || !validGossipLabels(r.Labels) || !validGossipLabels(o.Annotations) ||
		!validTime(o.StartsAt) || !validTime(o.ReportedStart) || !validTime(o.FirstSeenAt) || !validTime(o.LastSeenAt) || !validTime(o.ValidUntil) || !validTime(o.EndsAt) ||
		o.StartsAt.IsZero() || o.FirstSeenAt.Before(o.StartsAt) || o.LastSeenAt.Before(o.FirstSeenAt) || o.LastSeenAt.After(at.Add(time.Minute)) {
		return errGossipAlert
	}
	fp, err := alert.NewFingerprint(r.SourceID, r.Labels)
	if err != nil {
		return errGossipAlert
	}
	if compact {
		r.Occurrence.Fingerprint = fp
		r.ID = periodID(r.Occurrence)
	} else if fp != o.Fingerprint || r.ID != periodID(o) {
		return errGossipAlert
	}
	switch o.Status {
	case alert.Firing:
		if !o.ValidUntil.After(o.LastSeenAt) || !o.EndsAt.IsZero() {
			return errGossipAlert
		}
	case alert.Expired:
		if !o.ValidUntil.IsZero() || !o.EndsAt.After(o.LastSeenAt) || o.EndsAt.After(at.Add(time.Minute)) {
			return errGossipAlert
		}
	case alert.Resolved:
		if !o.ValidUntil.IsZero() || o.EndsAt.Before(o.StartsAt) || o.EndsAt.After(o.LastSeenAt) {
			return errGossipAlert
		}
	default:
		return errGossipAlert
	}
	return nil
}

// State revisions and journal sequences belong to one database, not the cluster.
func newerAlert(a, b alert.Occurrence) bool {
	if (!a.ReportedStart.IsZero() || !b.ReportedStart.IsZero()) && !a.LastSeenAt.Equal(b.LastSeenAt) {
		return a.LastSeenAt.After(b.LastSeenAt)
	}
	if !a.StartsAt.Equal(b.StartsAt) {
		return a.StartsAt.After(b.StartsAt)
	}
	if (a.Status == alert.Resolved) != (b.Status == alert.Resolved) {
		return a.Status == alert.Resolved
	}
	deadline := func(o alert.Occurrence) time.Time {
		if o.Status == alert.Firing {
			return o.ValidUntil
		}
		return o.EndsAt
	}
	if x, y := deadline(a), deadline(b); !x.Equal(y) {
		return x.After(y)
	}
	if a.Status != b.Status {
		return a.Status == alert.Expired
	}
	if !a.LastSeenAt.Equal(b.LastSeenAt) {
		return a.LastSeenAt.After(b.LastSeenAt)
	}
	if !a.FirstSeenAt.Equal(b.FirstSeenAt) {
		return a.FirstSeenAt.Before(b.FirstSeenAt)
	}
	if a.GeneratorURL != b.GeneratorURL {
		return a.GeneratorURL > b.GeneratorURL
	}
	if !a.ReportedStart.Equal(b.ReportedStart) {
		return a.ReportedStart.Before(b.ReportedStart)
	}
	if a.ImplicitEnd != b.ImplicitEnd {
		return !a.ImplicitEnd
	}
	if maps.Equal(a.Annotations, b.Annotations) {
		return false
	}
	x, _ := json.Marshal(a.Annotations)
	y, _ := json.Marshal(b.Annotations)
	return bytes.Compare(x, y) > 0
}

func (s *Store) mergeGossipAlert(ctx context.Context, q *db.Queries, r Record, at time.Time, compact bool, added *[]Entry) (bool, error) {
	if err := validateGossipAlert(&r, at, compact); err != nil {
		return false, err
	}
	o := &r.Occurrence
	if expired, ok := alert.Expire(*o, at); ok {
		*o = expired
	}
	if o.Status != alert.Firing {
		o.GeneratorURL = ""
		o.ImplicitEnd = false
		if o.EndsAt.Before(at.AddDate(0, 0, -s.retention.OccurrenceDays)) {
			return false, nil
		}
	} else {
		o.GeneratorURL = alert.GeneratorLink(o.GeneratorURL)
	}
	o.Annotations = s.annotations.Filter(o.Fingerprint, o.Annotations)
	current, err := latest(ctx, q, o.Fingerprint)
	found := err == nil
	if !found && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	prev := current.Occurrence
	if found && !newerAlert(*o, prev) {
		return false, nil
	}
	r.ChangeKind, r.ChangeAt, r.ChangeRevision = "", time.Time{}, 0
	kind := alert.Opened
	o.Revision = 1
	if found && prev.StartsAt.Equal(o.StartsAt) {
		o.Revision = prev.Revision + 1
		r.ChangeKind, r.ChangeAt, r.ChangeRevision = current.ChangeKind, current.ChangeAt, current.ChangeRevision
		switch {
		case !o.ReportedStart.IsZero():
			kind = alert.AlertmanagerChange(prev, *o)
		case prev.Status != alert.Firing:
			kind = alert.Restored
		case !maps.Equal(prev.Annotations, o.Annotations):
			kind = alert.Updated
		default:
			kind = alert.Renewed
		}
	} else if found && prev.Status == alert.Firing {
		end, status := prev.ValidUntil, alert.Expired
		start, observed := o.StartsAt, o.FirstSeenAt
		if start.Before(prev.StartsAt) {
			start, observed = o.LastSeenAt, o.LastSeenAt
		}
		if start.Before(end) {
			end, status = start, alert.Superseded
		}
		prev.Status, prev.EndsAt, prev.ValidUntil, prev.GeneratorURL = status, end, time.Time{}, ""
		prev.ReportedStart = time.Time{}
		prev.ImplicitEnd = false
		prev.Revision++
		current.Occurrence = prev
		if err := s.journal(ctx, q, Entry{Kind: string(status), ObservedAt: observed, Record: current}); err != nil {
			return false, err
		}
	}
	if found && !o.ReportedStart.IsZero() && !prev.StartsAt.Equal(o.StartsAt) {
		o.Revision = prev.Revision + 1
	}
	observed := o.LastSeenAt
	switch o.Status {
	case alert.Resolved:
		if kind == alert.Opened || o.ReportedStart.IsZero() {
			kind = alert.Closed
		}
	case alert.Expired:
		kind, observed = alert.Change(alert.Expired), o.EndsAt
	case alert.Firing:
		if kind == alert.Opened {
			observed = o.FirstSeenAt
		}
	}
	return needsReplan(kind, prev, *o, at), s.saveInput(ctx, q, Entry{Kind: string(kind), ObservedAt: observed, Record: r}, !found, added)
}
