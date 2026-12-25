package history

import (
	"encoding/hex"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

type Alert struct {
	ID          string            `json:"id"`
	SourceID    string            `json:"sourceId"`
	Fingerprint string            `json:"fingerprint"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	Status      alert.Status      `json:"status"`
	Revision    uint64            `json:"revision"`
	StartsAt    time.Time         `json:"startsAt"`
	FirstSeenAt time.Time         `json:"firstSeenAt"`
	LastSeenAt  time.Time         `json:"lastSeenAt"`
	ValidUntil  time.Time         `json:"validUntil,omitzero"`
	EndsAt      time.Time         `json:"endsAt,omitzero"`
}

func View(r storage.Record) Alert {
	o := r.Occurrence
	if o.ValidUntil.Equal(alert.OpenEnded()) {
		o.ValidUntil = time.Time{}
	}
	if o.Annotations == nil {
		o.Annotations = map[string]string{}
	}
	return Alert{
		ID: r.ID, SourceID: r.SourceID, Fingerprint: hex.EncodeToString(o.Fingerprint[:]),
		Labels: r.Labels, Annotations: o.Annotations, Status: o.Status, Revision: o.Revision,
		StartsAt: o.StartsAt, FirstSeenAt: o.FirstSeenAt, LastSeenAt: o.LastSeenAt,
		ValidUntil: o.ValidUntil, EndsAt: o.EndsAt,
	}
}

type Change struct {
	Sequence   int64     `json:"sequence"`
	Kind       string    `json:"kind"`
	ObservedAt time.Time `json:"observedAt"`
	Alert      Alert     `json:"alert"`
}

func Changes(rows []storage.Entry) []Change {
	items := make([]Change, len(rows))
	for i, r := range rows {
		items[i] = Change{r.Sequence, r.Kind, r.ObservedAt, View(r.Record)}
	}
	return items
}
