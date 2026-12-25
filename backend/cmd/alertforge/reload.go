package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"reflect"
	"sync"
	"syscall"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/delivery"
	"github.com/lykart/alertforge/internal/httpapi"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/shadow"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

type notificationConfig struct {
	planner   storage.NotificationPlanner
	sender    *delivery.Sender
	adapters  httpapi.Adapters
	incidents *shadow.Worker
}

type notificationRuntime struct {
	loading sync.Mutex
	mu      sync.RWMutex
	current *notificationConfig
	store   *storage.Store
}

func (r *notificationRuntime) projection() httpapi.Adapters {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.current.adapters
}

func (r *notificationRuntime) Send(ctx context.Context, job notification.Job) error {
	r.mu.RLock()
	sender := r.current.sender
	r.mu.RUnlock()
	return sender.Send(ctx, job)
}

func (r *notificationRuntime) reload(ctx context.Context, path string, startup config.Config, actor string) error {
	if !r.loading.TryLock() {
		return errors.New("reload in progress")
	}
	defer r.loading.Unlock()
	cfg, err := config.Load(path)
	if err != nil {
		return errors.New("invalid server configuration")
	}
	if n, old := cfg.Notifications, startup.Notifications; n != nil && old != nil {
		if n.Mode != old.Mode || n.MinInterval != old.MinInterval || !reflect.DeepEqual(n.ReceiverIntervals, old.ReceiverIntervals) {
			return errors.New("delivery mode and rate changes require restart")
		}
		startup.Notifications = n
	}
	if !reflect.DeepEqual(cfg, startup) {
		return errors.New("server settings require restart")
	}
	next, err := loadNotifications(cfg)
	if err != nil {
		return errors.New("invalid policy or receiver configuration")
	}
	if next.incidents != nil && next.incidents.Version() != r.current.incidents.Version() {
		return errors.New("incident changes require restart")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.store.ReloadNotifications(ctx, next.planner, time.Now().UTC(), actor); err != nil {
		return errors.New("notification reload transaction failed")
	}
	r.current = next
	slog.Info("notification configuration reloaded")
	return nil
}

func watchReload(ctx context.Context, reload func(context.Context, string) error, wg *sync.WaitGroup) func() {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				if err := reload(ctx, "system:sighup"); err != nil {
					slog.Error("reload rejected", "reason", err)
				}
			}
		}
	})
	return func() { signal.Stop(hup) }
}

// Project only the validated policy document, without operator comments.
func editorYAML(data []byte) (string, error) {
	var root yaml.Node
	if err := yaml.Load(data, &root); err != nil {
		return "", err
	}
	var strip func(*yaml.Node)
	strip = func(n *yaml.Node) {
		n.HeadComment, n.LineComment, n.FootComment = "", "", ""
		for _, child := range n.Content {
			strip(child)
		}
	}
	strip(&root)
	out, err := yaml.Dump(&root)
	return string(out), err
}

func loadNotifications(cfg config.Config) (*notificationConfig, error) {
	var incidents *shadow.Worker
	var adapters httpapi.Adapters
	var planner storage.NotificationPlanner
	var sender *delivery.Sender
	if n := cfg.Notifications; n != nil {
		data, err := readInput(n.PolicyFile, 256<<10)
		if err != nil {
			return nil, fmt.Errorf("notifications.policy_file: %w", err)
		}
		p, err := routing.Parse(data)
		if err != nil {
			return nil, fmt.Errorf("notifications.policy_file: %w", err)
		}
		adapters.Policies.Routing, err = editorYAML(data)
		if err != nil {
			return nil, errors.New("cannot render routing policy")
		}
		plan := routing.Planner{Policy: p, Mode: n.Mode, Gossip: cfg.Cluster != nil}
		if n.SuppressionFile != "" {
			raw, err := readInput(n.SuppressionFile, 256<<10)
			if err != nil {
				return nil, fmt.Errorf("notifications.suppression_file: %w", err)
			}
			plan.Suppression, err = suppression.Parse(raw)
			if err != nil {
				return nil, fmt.Errorf("notifications.suppression_file: %w", err)
			}
		}
		if n.Mode == "live" {
			sender, err = delivery.Load(n.ReceiversFile, n.ExternalURL)
			if err != nil {
				return nil, err
			}
			plan.Receivers = sender
			for name := range n.ReceiverIntervals {
				if len(sender.Targets()[name]) == 0 {
					return nil, fmt.Errorf("notifications.receiver_intervals: unknown receiver %q", name)
				}
			}
			adapters.ReceiverLabels = sender.ReceiverLabels()
			adapters.ReceiverOrder = sender.ReceiverOrder()
			adapters.RouteTemplates = sender.RouteTemplates()
		} else {
			adapters.ReceiverLabels = make(map[string]map[string]string)
			for _, route := range p.Routes {
				adapters.ReceiverLabels[route.Receiver] = nil
				for _, escalation := range route.Escalations {
					adapters.ReceiverLabels[escalation.Receiver] = nil
				}
			}
		}
		if err := plan.Validate(); err != nil {
			return nil, err
		}
		adapters.Calendar = plan.Suppression
		adapters.Policies.RoutingOverview = httpapi.NewRoutingOverview(p)
		if route := p.AlertmanagerRouteYAML(); route != "" {
			adapters.PublicConfig, err = statusConfig(route, cfg.Server.ResolveTimeout, adapters.ReceiverNames(), adapters.ReceiverLabels, plan.Suppression)
			if err != nil {
				return nil, err
			}
		}
		for _, route := range p.Routes {
			if route.Target == "alert" && route.Match == "true" && !route.Continue {
				adapters.DefaultReceiver, adapters.DefaultGroupBy = route.Receiver, route.GroupBy
				break
			}
		}
		planner = plan.WithCache()
	}
	if i := cfg.Incidents; i != nil {
		data, err := readInput(i.PolicyFile, 256<<10)
		if err != nil {
			return nil, fmt.Errorf("incidents.policy_file: %w", err)
		}
		p, err := correlation.Parse(data)
		if err != nil {
			return nil, fmt.Errorf("incidents.policy_file: %w", err)
		}
		adapters.Policies.CorrelationOverview = httpapi.NewCorrelationOverview(p)
		adapters.Policies.Correlation, err = editorYAML(data)
		if err != nil {
			return nil, errors.New("cannot render correlation policy")
		}
		incidents = shadow.New(p, incident.Settings{Wait: i.Wait, StableFor: i.StableFor, FlapWindow: i.FlapWindow, FlapTransitions: i.FlapTransitions}, *i.MinMembers)
	}
	return &notificationConfig{planner: planner, sender: sender, adapters: adapters, incidents: incidents}, nil
}
