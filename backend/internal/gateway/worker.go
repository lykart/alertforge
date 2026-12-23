package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/companion"
	"github.com/lykart/alertforge/internal/storage"
)

type Store interface {
	GatewaySnapshot(context.Context, time.Time) (storage.Publication, error)
	GatewayCheckpoint(context.Context) ([]byte, error)
	SaveGatewayCheckpoint(context.Context, []byte) error
}

type Publisher interface {
	Publish(context.Context, []byte) error
	Snapshot(context.Context, time.Time) (companion.Batch, error)
}

type Config struct {
	Target            string
	Sources           []string
	Alerts, Incidents bool
	Interval, Lease   time.Duration
}

type Status struct {
	Ticks    uint64 `json:"ticks"`
	Failures uint64 `json:"failures"`
	Firing   uint64 `json:"firing"`
	Resolved uint64 `json:"resolved"`
}

type Worker struct {
	store     Store
	publisher Publisher
	cfg       Config
	sources   map[string]bool
	tick      sync.Mutex
	mu        sync.Mutex
	status    Status
}

func New(store Store, publisher Publisher, cfg Config) (*Worker, error) {
	if store == nil || publisher == nil || strings.TrimSpace(cfg.Target) == "" ||
		cfg.Interval < time.Millisecond || cfg.Lease <= cfg.Interval || !cfg.Alerts && !cfg.Incidents {
		return nil, errors.New("invalid gateway configuration")
	}
	sources := map[string]bool{}
	for _, s := range cfg.Sources {
		if s != "" && !strings.HasPrefix(s, "am-") {
			sources[s] = true
		}
	}
	if len(cfg.Sources) == 0 {
		return nil, errors.New("gateway requires a source allowlist")
	}
	return &Worker{store: store, publisher: publisher, cfg: cfg, sources: sources}, nil
}

func (w *Worker) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

func (w *Worker) Run(ctx context.Context) {
	// Leave room for a retry even if a renewal times out.
	interval := min(w.cfg.Interval, w.cfg.Lease/3)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, interval)
		_ = w.Tick(attempt, time.Now())
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

const (
	maxSubjects = 4096
	maxBytes    = 8 << 20
)

var errLimit = errors.New("gateway snapshot exceeds publication limit")

type identity struct {
	Labels   map[string]string `json:"labels"`
	StartsAt time.Time         `json:"startsAt"`
}

type payload struct {
	identity
	Annotations map[string]string `json:"annotations,omitempty"`
	EndsAt      time.Time         `json:"endsAt"`
}

type checkpoint struct {
	Version    int
	Target     [32]byte
	Identities []identity
}

func (w *Worker) Tick(ctx context.Context, at time.Time) (err error) {
	w.tick.Lock()
	defer w.tick.Unlock()
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.status.Ticks++
		if err != nil {
			w.status.Failures++
		}
	}()
	at = at.UTC().Truncate(time.Millisecond)
	raw, err := w.store.GatewayCheckpoint(ctx)
	if err != nil {
		return err
	}
	var old checkpoint
	if raw != nil && (len(raw) > maxBytes || json.Unmarshal(raw, &old) != nil ||
		old.Version != 1 || len(old.Identities) > maxSubjects) {
		return errors.New("invalid gateway checkpoint")
	}
	next := checkpoint{Version: 1, Target: sha256.Sum256([]byte(w.cfg.Target))}
	desired, err := w.desired(ctx, at)
	if err != nil {
		return err
	}
	var closing []payload
	if old.Target == next.Target {
		for _, prev := range old.Identities {
			fp, err := alert.NewFingerprint("gateway", prev.Labels)
			if err != nil || prev.Labels["alertforge_origin"] != "alertforge" {
				return errors.New("invalid gateway identity")
			}
			prev.StartsAt = start(prev.StartsAt, at)
			if current, ok := desired[fp]; !ok {
				closing = append(closing, payload{identity: prev, EndsAt: at})
			} else if prev.StartsAt.Before(current.StartsAt) {
				current.StartsAt = prev.StartsAt
				desired[fp] = current
			}
		}
	}
	// Until every close succeeds the previous checkpoint remains authoritative.
	if err := w.send(ctx, closing, true); err != nil {
		return err
	}
	firing := make([]payload, 0, len(desired))
	keys := slices.SortedFunc(maps.Keys(desired), func(a, b alert.Fingerprint) int {
		return bytes.Compare(a[:], b[:])
	})
	for _, key := range keys {
		p := desired[key]
		next.Identities = append(next.Identities, p.identity)
		firing = append(firing, p)
	}
	if len(firing) == 0 && raw == nil {
		return nil
	}
	data, err := json.Marshal(next)
	if err != nil || len(data) > maxBytes {
		return errLimit
	}
	// Every tick renews all leases, so intent also covers partial or lost replies.
	if !bytes.Equal(raw, data) {
		if err := w.store.SaveGatewayCheckpoint(ctx, data); err != nil {
			return err
		}
	}
	return w.send(ctx, firing, false)
}

func start(t, at time.Time) time.Time {
	if t.IsZero() || t.After(at) {
		return at
	}
	return t.UTC().Truncate(time.Millisecond)
}

func (w *Worker) desired(ctx context.Context, at time.Time) (map[alert.Fingerprint]payload, error) {
	var upstream guard
	if w.cfg.Incidents {
		batch, err := w.publisher.Snapshot(ctx, at)
		if err != nil {
			return nil, err
		}
		upstream, err = buildGuard(batch, at)
		if err != nil {
			return nil, err
		}
	}
	snapshot, err := w.store.GatewaySnapshot(ctx, at)
	if err != nil {
		return nil, err
	}
	out := map[alert.Fingerprint]payload{}
	size := 0
	add := func(labels, annotations map[string]string, source string, since time.Time) error {
		labels["alertforge_origin"], labels["alertforge_source"] = "alertforge", source
		maps.DeleteFunc(labels, func(_, v string) bool { return v == "" })
		fp, err := alert.NewFingerprint("gateway", labels)
		if err != nil {
			return err
		}
		p := payload{identity{labels, start(since, at)}, annotations, at.Add(w.cfg.Lease)}
		b, err := json.Marshal(p)
		size += len(b) + 1
		if err != nil || size > maxBytes-2 || len(out) >= maxSubjects {
			return errLimit
		}
		out[fp] = p
		return nil
	}
	direct := map[string]string{}
	for _, entry := range snapshot.Alerts {
		r := entry.Record
		o := r.Occurrence
		if !w.sources[r.SourceID] || r.ID == "" || len(snapshot.Muted[r.ID]) != 0 ||
			r.Labels["alertforge_origin"] == "alertforge" || o.Status != "" && o.Status != alert.Firing ||
			!o.ValidUntil.IsZero() && !o.ValidUntil.After(at) {
			continue
		}
		if w.cfg.Incidents && !upstream.blocks(r.Labels, r.SourceID) {
			if len(direct) >= maxSubjects {
				return nil, errLimit
			}
			direct[r.ID] = r.SourceID
		}
		if w.cfg.Alerts && snapshot.Selected[r.ID] {
			labels := map[string]string{}
			maps.Copy(labels, r.Labels)
			if err := add(labels, o.Annotations, r.SourceID, o.StartsAt); err != nil {
				return nil, err
			}
		}
	}
	if !w.cfg.Incidents {
		return out, nil
	}
incidents:
	for _, d := range snapshot.Incidents {
		i := d.Incident
		if i.ID == "" || !snapshot.Selected[i.ID] || len(snapshot.Muted[i.ID]) != 0 || len(i.Members) == 0 ||
			i.State != "active" && i.State != "recovering" || i.Labels["alertforge_origin"] == "alertforge" {
			continue
		}
		source := i.Members[0].SourceID
		for _, m := range i.Members {
			if m.SourceID == "" || direct[m.OccurrenceID] != m.SourceID {
				continue incidents
			}
			if m.SourceID != source {
				source = "mixed"
			}
		}
		labels := map[string]string{}
		maps.Copy(labels, i.Labels)
		labels["alertname"], labels["rule"] = i.Rule, i.Rule
		labels["severity"], labels["incident_id"] = i.Severity, i.ID
		if err := add(labels, nil, source, i.CreatedAt); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (w *Worker) send(ctx context.Context, items []payload, resolved bool) error {
	var first error
	for batch := range slices.Chunk(items, 100) {
		if err := ctx.Err(); err != nil {
			return err
		}
		body, err := json.Marshal(batch)
		if err != nil || len(body) > maxBytes {
			return errLimit
		}
		if err := w.publisher.Publish(ctx, body); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		w.mu.Lock()
		if resolved {
			w.status.Resolved += uint64(len(batch))
		} else {
			w.status.Firing += uint64(len(batch))
		}
		w.mu.Unlock()
	}
	return first
}
