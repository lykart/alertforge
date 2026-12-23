package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/storage"
)

type overviewView struct {
	AsOf      time.Time          `json:"asOf"`
	Active    int64              `json:"active"`
	Critical  int64              `json:"critical"`
	Sources   int64              `json:"sources"`
	Severity  []storage.Count    `json:"severity"`
	History   historyView        `json:"history"`
	Recording *overviewRecording `json:"recording,omitempty"`
}

type overviewRecording struct {
	Activity         []storage.Bucket `json:"activity"`
	Top              []storage.Count  `json:"top"`
	Recent           []history.Change `json:"recent"`
	OutsideRetention bool             `json:"outsideRetention"`
}

func writeOverview(ctx context.Context, w http.ResponseWriter, store reader, window time.Duration, status historyView) {
	now := time.Now().UTC()
	s, err := store.Overview(ctx, now, window, status.Available)
	if err != nil {
		http.Error(w, "Overview unavailable", http.StatusServiceUnavailable)
		return
	}
	v := overviewView{AsOf: now, Active: s.Active, Critical: s.Critical, Sources: s.Sources, Severity: s.Severity, History: status}
	if v.Severity == nil {
		v.Severity = []storage.Count{}
	}
	if status.Available {
		v.Recording = &overviewRecording{
			Activity: s.Activity, Top: s.Top, Recent: history.Changes(s.Recent),
			OutsideRetention: window > time.Duration(store.JournalDays())*24*time.Hour,
		}
		if v.Recording.Top == nil {
			v.Recording.Top = []storage.Count{}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
