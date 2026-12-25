package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/config/receiver"
	"github.com/prometheus/alertmanager/nflog"
	"github.com/prometheus/alertmanager/notify"
	"github.com/prometheus/alertmanager/notify/telegram"
	"github.com/prometheus/alertmanager/template"
	commoncfg "github.com/prometheus/common/config"
	"github.com/prometheus/common/model"
	telebot "gopkg.in/telebot.v3"

	"github.com/lykart/alertforge/internal/notification"
)

type endpoint struct{ receiver, integration string }
type thread struct {
	endpoint
	group string
}

type Sender struct {
	templates      *template.Template
	receiverLabels map[string]map[string]string
	receiverOrder  []string
	version        string
	integrations   map[endpoint]*notify.Integration
	targets        map[string][]string
	clientLocks    map[endpoint]chan struct{}
	telegramData   map[endpoint]incidentLookup
	threadsMu      sync.Mutex
	threads        map[thread]*nflog.Store
}

var errInvalid = errors.New("invalid receiver configuration or templates")

func Load(path, externalURL string) (*Sender, error) {
	return load(path, externalURL)
}

func load(path, externalURL string, opts ...commoncfg.HTTPClientOption) (s *Sender, err error) {
	// Third-party decoders can panic on null integration entries.
	defer func() {
		if recover() != nil {
			s, err = nil, errInvalid
		}
	}()
	u, err := url.Parse(externalURL)
	if err != nil || externalURL != "" && (u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "") {
		return nil, errors.New("invalid notifications.external_url")
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 4<<20 {
		return nil, errors.New("cannot read receiver file or file exceeds 4 MiB")
	}
	cfg, err := config.LoadFile(path)
	if err != nil {
		return nil, errInvalid
	}
	check, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, check) {
		return nil, errInvalid
	}
	t, err := template.FromGlobs(cfg.Templates, incidentLookup(nil).register)
	if err != nil {
		return nil, errInvalid
	}
	t.ExternalURL = u
	s = &Sender{version: fmt.Sprintf("%x", sha256.Sum256(raw)), integrations: map[endpoint]*notify.Integration{}, targets: map[string][]string{}, threads: map[thread]*nflog.Store{}}
	s.templates = t
	s.receiverLabels = make(map[string]map[string]string)
	s.clientLocks = make(map[endpoint]chan struct{})
	s.telegramData = make(map[endpoint]incidentLookup)
	logger := slog.New(slog.DiscardHandler)
	for _, rc := range cfg.Receivers {
		s.receiverOrder = append(s.receiverOrder, rc.Name)
		s.receiverLabels[rc.Name] = rc.Labels
		s.targets[rc.Name] = nil
		configs := rc.TelegramConfigs
		rc.TelegramConfigs = nil
		list, err := receiver.BuildReceiverIntegrations(rc, t, logger, opts...)
		if err != nil {
			return nil, errInvalid
		}
		for i, c := range configs {
			if c.Timeout <= 0 || c.Timeout > 10*time.Second {
				c.Timeout = 10 * time.Second
			}
			lookup := make(incidentLookup)
			tg, err := template.FromGlobs(cfg.Templates, lookup.register)
			if err != nil {
				return nil, errInvalid
			}
			tg.ExternalURL = u
			n, err := telegram.New(c, tg, logger, opts...)
			if err != nil {
				return nil, errInvalid
			}
			list = append(list, notify.NewIntegration(n, c, "telegram", i, rc.Name))
			s.telegramData[endpoint{rc.Name, fmt.Sprintf("telegram/%d", i)}] = lookup
		}
		for i := range list {
			it := &list[i]
			id := fmt.Sprintf("%s/%d", it.Name(), it.Index())
			key := endpoint{rc.Name, id}
			s.integrations[key] = it
			// These notifiers update client credentials during Notify.
			if it.Name() == "telegram" || it.Name() == "wechat" {
				s.clientLocks[key] = make(chan struct{}, 1)
			}
			s.targets[rc.Name] = append(s.targets[rc.Name], id)
		}
	}
	return s, nil
}

func (s *Sender) Version() string                              { return s.version }
func (s *Sender) RouteTemplates() *template.Template           { return s.templates }
func (s *Sender) ReceiverLabels() map[string]map[string]string { return s.receiverLabels }
func (s *Sender) ReceiverOrder() []string                      { return s.receiverOrder }
func (s *Sender) Targets() map[string][]string                 { return s.targets }
func (s *Sender) SendResolved(name, id string) bool {
	it := s.integrations[endpoint{name, id}]
	return it != nil && it.SendResolved()
}

func (s *Sender) Send(ctx context.Context, j notification.Job) (err error) {
	defer func() {
		if recover() != nil {
			err = notification.ErrPermanent
		}
	}()
	key := endpoint{j.Receiver, j.Integration}
	it := s.integrations[key]
	if j.Mode != "live" || j.Destination != s.version || it == nil || j.GroupID == "" || j.Action == "resolved" && !it.SendResolved() {
		return notification.ErrPermanent
	}
	var data struct {
		Alerts      []deliveryAlert `json:"alerts"`
		GroupLabels model.LabelSet  `json:"groupLabels"`
		RouteLabels model.LabelSet  `json:"routeLabels"`
	}
	if json.Unmarshal(j.Payload, &data) != nil || len(data.Alerts) == 0 {
		return notification.ErrPermanent
	}
	alerts := make([]*alert.Alert, len(data.Alerts))
	for i, a := range data.Alerts {
		alerts[i] = alert.New(a.Alert, j.CreatedAt, false)
	}
	reason := notify.ReasonFirstNotification
	switch j.Action {
	case "open", "escalate":
	case "update":
		reason = notify.ReasonNewAlertsInGroup
	case "resolved":
		reason = notify.ReasonAllAlertsResolved
	case "repeat":
		reason = notify.ReasonRepeatIntervalElapsed
	default:
		return notification.ErrPermanent
	}
	ctx = notify.WithGroupKey(ctx, j.GroupID)
	ctx = notify.WithReceiverName(ctx, j.Receiver)
	ctx = notify.WithGroupLabels(ctx, data.GroupLabels)
	if len(data.RouteLabels) > 0 {
		input := s.templates.Data(j.Receiver, data.GroupLabels, data.RouteLabels, notify.ReasonUnknown.String(), alerts...)
		render := s.templates.RouteLabelRenderer(input)
		rendered := make(model.LabelSet, len(data.RouteLabels))
		for key := range data.RouteLabels {
			if value, err := render(string(key)); err == nil {
				rendered[key] = model.LabelValue(value)
			}
		}
		ctx = notify.WithRouteLabels(ctx, rendered)
	}
	ctx = notify.WithNow(ctx, j.CreatedAt)
	ctx = notify.WithNotificationReason(ctx, reason)
	k := thread{key, j.GroupID}
	if lock := s.clientLocks[key]; lock != nil {
		select {
		case lock <- struct{}{}:
			defer func() { <-lock }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if lookup := s.telegramData[key]; lookup != nil && j.Target == "incident" {
		defer clear(lookup)
		lookup.populate(data.Alerts, j.CreatedAt, s.templates.ExternalURL)
	}
	if it.Name() == "slack" {
		// The dispatcher serializes access to each group's store.
		s.threadsMu.Lock()
		if j.Action == "open" || s.threads[k] == nil {
			if len(s.threads) >= 10000 {
				clear(s.threads)
			}
			s.threads[k] = nflog.NewStore(nil)
		}
		ctx = notify.WithNflogStore(ctx, s.threads[k])
		s.threadsMu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	v := it.Notify(ctx, alerts...)
	if v.Err() == nil {
		if it.Name() == "slack" && j.Action == "resolved" {
			s.threadsMu.Lock()
			delete(s.threads, k)
			s.threadsMu.Unlock()
		}
		return nil
	}
	if v.Reason() == notify.AuthErrorReason || !v.ShouldRetry() && v.Reason() != notify.RateLimitedReason {
		return notification.ErrPermanent
	}
	if flood, ok := errors.AsType[telebot.FloodError](v.Err()); ok {
		return &notification.RetryAfterError{Delay: time.Duration(min(flood.RetryAfter, 86400)) * time.Second}
	}
	retry := &notification.RetryAfterError{Delay: v.Delay()}
	switch v.Reason() {
	case notify.DefaultReason, notify.RequestErrorReason, notify.ContextCanceledReason, notify.ContextDeadlineExceededReason:
		retry.Uncertain = true
	}
	return retry
}
