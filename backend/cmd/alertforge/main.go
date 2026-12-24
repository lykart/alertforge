package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/companion"
	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/delivery"
	"github.com/lykart/alertforge/internal/gateway"
	"github.com/lykart/alertforge/internal/httpapi"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/shadow"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

var version = "dev"

const usage = `usage: alertforge {serve|validate|migrate} [--config alertforge.yaml] | version
       alertforge transfer --from SOURCE.yaml --to DESTINATION.yaml
       alertforge replay [--config alertforge.yaml] --from RFC3339 --to RFC3339 [--source ID] [--label key=value ...]
       alertforge check-rules --rules FILE [--fixtures FILE]
       alertforge correlate --policy FILE [--check | --config alertforge.yaml --at RFC3339]
       alertforge trace-routes --policy FILE [--check | --config alertforge.yaml --from RFC3339 --to RFC3339]
       alertforge compare --baseline FILE --candidate FILE [--evidence FILE] [--config alertforge.yaml] --from RFC3339 --to RFC3339 [--source ID] [--label key=value ...]
       alertforge import-alertmanager --root DIR --file FILE --baseline v0.35.1 --amtool PATH [--format json|text]`

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(os.Args[1:]); err != nil {
		slog.Error("alertforge failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	return runCLI(args, os.Stdout)
}

func runCLI(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		_, err := fmt.Fprintln(out, usage)
		return err
	case "version":
		if len(args) != 1 {
			return errors.New(usage)
		}
		_, err := fmt.Fprintln(out, "alertforge", version)
		return err
	case "check-rules", "import-alertmanager":
		return offlineCommand(args, out)
	case "transfer":
		return transferCommand(args[1:], out)
	case "serve", "validate", "migrate", "replay", "compare", "correlate", "trace-routes":
	default:
		return errors.New(usage)
	}

	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	path := flags.String("config", "alertforge.yaml", "path to the YAML configuration")
	var from, to, source string
	var labels []string
	var comparison comparisonFiles
	var policyFile, instant string
	var check bool
	if args[0] == "trace-routes" {
		flags.StringVar(&policyFile, "policy", "", "RoutingPolicy file")
		flags.BoolVar(&check, "check", false, "validate routing without opening storage")
		flags.StringVar(&from, "from", "", "start time (RFC3339)")
		flags.StringVar(&to, "to", "", "end time (RFC3339)")
	}
	if args[0] == "correlate" {
		flags.StringVar(&policyFile, "policy", "", "CorrelationPolicy file")
		flags.StringVar(&instant, "at", "", "exclusive observation cutoff (RFC3339, default now)")
		flags.BoolVar(&check, "check", false, "validate the policy without opening storage")
	}
	if args[0] == "compare" {
		flags.StringVar(&comparison.baseline, "baseline", "", "reference RuleSet")
		flags.StringVar(&comparison.candidate, "candidate", "", "proposed RuleSet")
		flags.StringVar(&comparison.evidence, "evidence", "", "optional evidence JSON")
	}
	if args[0] == "replay" || args[0] == "compare" {
		flags.StringVar(&from, "from", "", "start time (RFC3339)")
		flags.StringVar(&to, "to", "", "end time (RFC3339)")
		flags.StringVar(&source, "source", "", "source ID")
		flags.Func("label", "exact key=value match (repeatable)", func(value string) error {
			labels = append(labels, value)
			return nil
		})
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	var plan *comparisonPlan
	var routes *routing.Policy
	if args[0] == "trace-routes" {
		data, err := readInput(policyFile, 256<<10)
		if err != nil {
			return fmt.Errorf("--policy: %w", err)
		}
		routes, err = routing.Parse(data)
		if err != nil {
			return err
		}
		if check {
			if from != "" || to != "" {
				return errors.New("--check cannot be combined with a trace window")
			}
			_, err = fmt.Fprintln(out, "routing policy valid", routes.Version)
			return err
		}
	}
	if args[0] == "compare" {
		var err error
		plan, err = comparison.load()
		if err != nil {
			return err
		}
	}
	var policy *correlation.Policy
	var at time.Time
	if args[0] == "correlate" {
		data, err := readInput(policyFile, 256<<10)
		if err != nil {
			return fmt.Errorf("--policy: %w", err)
		}
		policy, err = correlation.Parse(data)
		if err != nil {
			return err
		}
		if check {
			if instant != "" {
				return errors.New("--at cannot be combined with --check")
			}
			_, err = fmt.Fprintln(out, "correlation policy valid", policy.Version)
			return err
		}
		at, err = correlation.ParseAt(instant)
		if err != nil {
			return err
		}
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	var incidents *shadow.Worker
	var adapters httpapi.Adapters
	adapters.AlertmanagerIngest = cfg.Server.AlertmanagerIngest
	adapters.EventStaleAfter = cfg.EventStaleAfter
	var publisher *companion.Client
	if g := cfg.Gateway; g != nil && (args[0] == "serve" || args[0] == "validate") {
		publisher, err = companion.NewClient(g.URL, g.TokenFile)
		if err != nil {
			return fmt.Errorf("gateway: %w", err)
		}
	}
	var companionSource string
	if c := cfg.Companion; c != nil && (args[0] == "serve" || args[0] == "validate") {
		companionSource = c.SourceID
		w := &companion.Worker{Settings: companion.Settings{SourceID: c.SourceID, Misses: c.Misses, Grace: c.Grace}, Interval: c.Interval, Webhook: c.Webhook}
		if c.URL != "" {
			w.Client, err = companion.NewClient(c.URL, c.TokenFile)
			if err != nil {
				return fmt.Errorf("companion: %w", err)
			}
		}
		adapters.Companion = w
	}
	var planner storage.NotificationPlanner
	var sender *delivery.Sender
	if n := cfg.Notifications; n != nil && (args[0] == "serve" || args[0] == "validate") {
		data, err := readInput(n.PolicyFile, 256<<10)
		if err != nil {
			return fmt.Errorf("notifications.policy_file: %w", err)
		}
		p, err := routing.Parse(data)
		if err != nil {
			return fmt.Errorf("notifications.policy_file: %w", err)
		}
		plan := routing.Planner{Policy: p, Mode: n.Mode, Gossip: cfg.Cluster != nil}
		if n.SuppressionFile != "" {
			raw, err := readInput(n.SuppressionFile, 256<<10)
			if err != nil {
				return fmt.Errorf("notifications.suppression_file: %w", err)
			}
			plan.Suppression, err = suppression.Parse(raw)
			if err != nil {
				return fmt.Errorf("notifications.suppression_file: %w", err)
			}
		}
		if n.Mode == "live" {
			sender, err = delivery.Load(n.ReceiversFile, n.ExternalURL)
			if err != nil {
				return err
			}
			plan.Receivers = sender
			for name := range n.ReceiverIntervals {
				if len(sender.Targets()[name]) == 0 {
					return fmt.Errorf("notifications.receiver_intervals: unknown receiver %q", name)
				}
			}
			adapters.ReceiverLabels = sender.ReceiverLabels()
			if err := plan.Validate(); err != nil {
				return err
			}
		} else {
			adapters.ReceiverLabels = make(map[string]map[string]string)
			for _, route := range p.Routes {
				adapters.ReceiverLabels[route.Receiver] = nil
				for _, escalation := range route.Escalations {
					adapters.ReceiverLabels[escalation.Receiver] = nil
				}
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
	if i := cfg.Incidents; i != nil && (args[0] == "serve" || args[0] == "validate") {
		data, err := readInput(i.PolicyFile, 256<<10)
		if err != nil {
			return fmt.Errorf("incidents.policy_file: %w", err)
		}
		p, err := correlation.Parse(data)
		if err != nil {
			return fmt.Errorf("incidents.policy_file: %w", err)
		}
		incidents = shadow.New(p, incident.Settings{Wait: i.Wait, StableFor: i.StableFor, FlapWindow: i.FlapWindow, FlapTransitions: i.FlapTransitions}, *i.MinMembers)
	}
	if args[0] == "validate" {
		_, err := fmt.Fprintln(out, "configuration valid")
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dsn, err := cfg.Storage.ReadPostgresDSN()
	if err != nil {
		return err
	}
	db := storage.Config{
		SQLitePath:     cfg.Storage.State.Path,
		PostgresDSN:    dsn,
		MaxBufferBytes: cfg.Storage.MaxBufferBytes,
		Retention:      storage.Retention{OccurrenceDays: cfg.Retention.OccurrenceDays, JournalDays: cfg.Retention.JournalDays},
		Annotations:    storage.AnnotationPolicy{Redact: cfg.Retention.RedactAnnotations, SamplePercent: cfg.Retention.AnnotationSamplePercent},
	}
	if policy != nil {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		store, err := storage.OpenReadOnly(ctx, db)
		if err != nil {
			return err
		}
		report, err := correlation.Run(ctx, store, policy, at, time.Now().UTC())
		if err := errors.Join(err, store.Close()); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(report)
	}
	if args[0] == "migrate" {
		if err := storage.Migrate(ctx, db); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, "storage migrations applied")
		return err
	}
	if args[0] == "replay" || args[0] == "compare" || routes != nil {
		filter, err := replay.Parse(from, to, source, labels)
		if err != nil {
			return err
		}
		store, err := storage.OpenReadOnly(ctx, db)
		if err != nil {
			return err
		}
		if routes != nil {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			trace, err := routing.Run(ctx, store, routes, filter, time.Now().UTC())
			if err := errors.Join(err, store.Close()); err != nil {
				return err
			}
			return json.NewEncoder(out).Encode(trace)
		}
		result, err := replay.Run(ctx, store, filter, time.Now().UTC())
		if err := errors.Join(err, store.Close()); err != nil {
			return err
		}
		if plan != nil {
			return plan.run(ctx, result, out)
		}
		return json.NewEncoder(out).Encode(result)
	}

	policies, err := auth.LoadPoliciesContext(ctx, cfg)
	if err != nil {
		return err
	}
	openStore := storage.Open
	if cfg.Cluster != nil {
		openStore = storage.OpenGossip
	}
	store, err := openStore(ctx, db)
	if err != nil {
		return err
	}
	if err := store.ConfigureCompanion(ctx, companionSource); err != nil {
		return errors.Join(err, store.Close())
	}
	if err := store.ConfigureNotifications(ctx, planner, time.Now().UTC()); err != nil {
		return errors.Join(errors.New("cannot initialize notification outbox; check policy, schema and queue capacity"), store.Close())
	}
	if g := cfg.Gateway; g != nil {
		adapters.Gateway, err = gateway.New(store, publisher, gateway.Config{Target: g.URL, Sources: g.Sources, Alerts: g.Alerts, Incidents: g.Incidents, Interval: g.Interval, Lease: g.Lease})
		if err != nil {
			return errors.Join(err, store.Close())
		}
	}
	if w := adapters.Companion; w != nil {
		w.Store = store
	}
	background, cancel := context.WithCancel(ctx)
	var cluster *clusterState
	if cfg.Cluster != nil {
		var incidentVersion string
		if incidents != nil {
			incidentVersion = incidents.Version()
		}
		cluster, err = startCluster(background, cfg.Cluster, store, incidentVersion)
		if err != nil {
			cancel()
			return errors.Join(err, store.Close())
		}
		adapters.Cluster = &httpapi.Cluster{
			Node: cfg.Cluster.Node, Addresses: cluster.peer.Addresses, LastMerge: cluster.lastMerge.Load, Pages: cluster.pages.Load,
			Failures: cluster.failures.Load, SettleUntil: time.Now().Add(cfg.Cluster.PeerTimeout),
		}
	}
	var supervisor sync.WaitGroup
	supervisor.Go(func() {
		store.RunCoordinated(background, func(workerCtx context.Context) {
			var workers sync.WaitGroup
			if w := adapters.Gateway; w != nil {
				workers.Go(func() { w.Run(workerCtx) })
			}
			if w := adapters.Companion; w != nil && w.Client != nil {
				workers.Go(func() { w.Run(workerCtx) })
			}
			workers.Go(func() { store.Run(workerCtx) })
			if sender != nil {
				workers.Go(func() {
					if cluster == nil {
						notification.RunLiveWithIntervals(workerCtx, store, sender, cfg.Notifications.MinInterval, nil, cfg.Notifications.ReceiverIntervals)
						return
					}
					select {
					case <-workerCtx.Done():
						return
					case <-time.After(time.Until(adapters.Cluster.SettleUntil)):
					}
					notification.RunLiveWithIntervals(workerCtx, store, sender, cfg.Notifications.MinInterval, cluster.deliveries, cfg.Notifications.ReceiverIntervals)
				})
			}
			if cfg.Notifications != nil && cfg.Notifications.Mode == "test" {
				workers.Go(func() { notification.Run(workerCtx, store, notification.TestSink{}) })
			}
			if incidents != nil {
				workers.Go(func() { incidents.Run(workerCtx, store) })
			}
			workers.Wait()
		})
	})
	err = httpapi.Serve(ctx, cfg.Server.Listen, cfg.Server.InternalListen, version, store, policies, adapters)
	cancel()
	supervisor.Wait()
	if cluster != nil {
		err = errors.Join(err, cluster.Close())
	}
	return errors.Join(err, store.Close())
}
