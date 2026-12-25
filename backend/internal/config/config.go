package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

const (
	maxBytes         = 1 << 20
	defaultStatePath = "data/alertforge.db"
)

type Config struct {
	EventStaleAfter time.Duration `yaml:"event_stale_after"`
	APIVersion      string        `yaml:"apiVersion"`
	Kind            string        `yaml:"kind"`
	Server          struct {
		Listen             string        `yaml:"listen"`
		InternalListen     string        `yaml:"internal_listen"`
		TLS                *TLS          `yaml:"tls"`
		RoutePrefix        string        `yaml:"route_prefix"`
		CORSOrigin         string        `yaml:"cors_origin"`
		AlertmanagerIngest bool          `yaml:"alertmanager_ingest"`
		ResolveTimeout     time.Duration `yaml:"resolve_timeout"`
		MatcherMode        string        `yaml:"matcher_mode"`
	} `yaml:"server"`
	Auth          Auth           `yaml:"auth"`
	OIDC          *OIDC          `yaml:"oidc"`
	Roles         []Role         `yaml:"roles"`
	Storage       Storage        `yaml:"storage"`
	Sources       []Source       `yaml:"sources"`
	Retention     Retention      `yaml:"retention"`
	Incidents     *Incidents     `yaml:"incidents"`
	Notifications *Notifications `yaml:"notifications"`
	Companion     *Companion     `yaml:"companion"`
	Gateway       *Gateway       `yaml:"gateway"`
	Cluster       *Cluster       `yaml:"cluster"`
}

type Gateway struct {
	URL       string        `yaml:"url"`
	TokenFile string        `yaml:"token_file"`
	Sources   []string      `yaml:"sources"`
	Alerts    bool          `yaml:"alerts"`
	Incidents bool          `yaml:"incidents"`
	Interval  time.Duration `yaml:"interval"`
	Lease     time.Duration `yaml:"lease"`
}

type Companion struct {
	URL       string        `yaml:"url"`
	TokenFile string        `yaml:"token_file"`
	SourceID  string        `yaml:"source_id"`
	Interval  time.Duration `yaml:"interval"`
	Webhook   bool          `yaml:"webhook"`
	Misses    int           `yaml:"missing_snapshots"`
	Grace     time.Duration `yaml:"missing_grace"`
}

type Notifications struct {
	SuppressionFile   string                   `yaml:"suppression_file"`
	ReceiversFile     string                   `yaml:"receivers_file"`
	ExternalURL       string                   `yaml:"external_url"`
	MinInterval       time.Duration            `yaml:"min_interval"`
	ReceiverIntervals map[string]time.Duration `yaml:"receiver_intervals"`
	PolicyFile        string                   `yaml:"policy_file"`
	Mode              string                   `yaml:"mode"`
}

type Incidents struct {
	PolicyFile      string        `yaml:"policy_file"`
	Wait            time.Duration `yaml:"wait"`
	StableFor       time.Duration `yaml:"stable_for"`
	FlapWindow      time.Duration `yaml:"flap_window"`
	FlapTransitions int           `yaml:"flap_transitions"`
	MinMembers      *int          `yaml:"min_members"`
}

type Storage struct {
	State          Database  `yaml:"state"`
	History        *Database `yaml:"history"`
	MaxBufferBytes int64     `yaml:"max_buffer_bytes"`
}

type Database struct {
	Driver      string `yaml:"driver"`
	Path        string `yaml:"path"`
	DSNFile     string `yaml:"dsn_file"`
	AutoMigrate *bool  `yaml:"auto_migrate,omitempty"`
}

func (s Storage) PostgresAutoMigrate() bool {
	db := s.State
	if s.History != nil {
		db = *s.History
	}
	return db.AutoMigrate == nil || *db.AutoMigrate
}

// ReadPostgresDSN loads the secret only when opening or migrating storage.
func (s Storage) ReadPostgresDSN() (string, error) {
	file, field := s.State.DSNFile, "storage.state.dsn_file"
	if s.History != nil {
		file, field = s.History.DSNFile, "storage.history.dsn_file"
	}
	if file == "" {
		return "", nil
	}
	f, err := os.Open(file)
	if err != nil {
		return "", fmt.Errorf("cannot open %s", field)
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return "", fmt.Errorf("cannot read %s", field)
	}
	dsn := strings.TrimSpace(string(data))
	if len(data) > maxBytes || dsn == "" {
		return "", fmt.Errorf("%s must contain a non-empty PostgreSQL DSN no larger than 1 MiB", field)
	}
	return dsn, nil
}

func Load(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return Config{}, err
	}
	if len(data) > maxBytes {
		return Config{}, errors.New("configuration exceeds 1 MiB")
	}
	return parse(data)
}

func parse(data []byte) (Config, error) {
	var doc yaml.Node
	if err := yaml.Load(data, &doc); err != nil {
		return Config{}, fmt.Errorf("invalid configuration: %w", err)
	}
	if err := checkNodes(&doc, ""); err != nil {
		return Config{}, err
	}
	samplePercent := 100
	cfg := Config{Retention: Retention{
		OccurrenceDays:          90,
		JournalDays:             30,
		AnnotationSamplePercent: &samplePercent,
	}}
	if err := doc.Load(&cfg, yaml.WithKnownFields(), yaml.WithUniqueKeys()); err != nil {
		return Config{}, fmt.Errorf("invalid configuration: %w", err)
	}
	if cfg.APIVersion != "alertforge.io/v1alpha1" || cfg.Kind != "Configuration" {
		return Config{}, errors.New("expected apiVersion alertforge.io/v1alpha1 and kind Configuration")
	}
	listen, err := validateListen(cfg.Server.Listen, "server.listen")
	if err != nil {
		return Config{}, err
	}
	if t := cfg.Server.TLS; t != nil && (t.CertFile == "" || t.KeyFile == "") {
		return Config{}, errors.New("server.tls requires cert_file and key_file")
	}
	if prefix := cfg.Server.RoutePrefix; prefix != "" {
		if !routePrefixPattern.MatchString(prefix) || path.Clean(prefix) != prefix {
			return Config{}, errors.New("server.route_prefix requires a clean absolute path without a trailing slash")
		}
		if prefix == "/" {
			cfg.Server.RoutePrefix = ""
		}
	}
	if origin := cfg.Server.CORSOrigin; origin != "" {
		if _, err := regexp.Compile(origin); err != nil {
			return Config{}, errors.New("server.cors_origin requires a valid regular expression")
		}
		if _, err := regexp.Compile("^(?:" + origin + ")$"); err != nil {
			return Config{}, errors.New("server.cors_origin cannot be anchored")
		}
	}
	var internalListen string
	if cfg.Server.InternalListen != "" {
		internalListen, err = validateListen(cfg.Server.InternalListen, "server.internal_listen")
		if err != nil {
			return Config{}, err
		}
		if internalListen == listen {
			return Config{}, errors.New("server.internal_listen must differ from server.listen")
		}
	}
	if cfg.EventStaleAfter == 0 {
		cfg.EventStaleAfter = 5 * time.Minute
	}
	if cfg.EventStaleAfter < time.Second || cfg.EventStaleAfter > 30*24*time.Hour || cfg.EventStaleAfter%time.Second != 0 {
		return Config{}, errors.New("event_stale_after requires whole seconds from 1s to 720h")
	}
	if err := cfg.Storage.validate(); err != nil {
		return Config{}, err
	}
	if cfg.Cluster != nil {
		if err := cfg.validateCluster(listen, internalListen); err != nil {
			return Config{}, err
		}
	}
	if err := cfg.Retention.validate(); err != nil {
		return Config{}, err
	}
	if err := ValidateSources(cfg.Sources); err != nil {
		return Config{}, err
	}
	if cfg.Auth.Ingest != nil && len(cfg.Sources) != 0 {
		return Config{}, errors.New("auth.ingest and legacy sources cannot both be configured")
	}
	if err := cfg.Auth.validate(); err != nil {
		return Config{}, err
	}
	if err := cfg.validateAccess(); err != nil {
		return Config{}, err
	}
	if c := cfg.Companion; c != nil {
		if c.SourceID == "" {
			c.SourceID = "am-default"
		}
		if !sourceIDPattern.MatchString(c.SourceID) || !strings.HasPrefix(c.SourceID, "am-") || len(c.SourceID) == 3 {
			return Config{}, errors.New("companion.source_id requires an am- prefix and a source name")
		}
		if c.URL == "" && !c.Webhook {
			return Config{}, errors.New("companion requires url or webhook")
		}
		if c.Webhook && cfg.Auth.Default == nil && cfg.Auth.Ingest == nil && len(cfg.Sources) == 0 {
			return Config{}, errors.New("companion.webhook requires an ingestion policy")
		}
		if c.URL == "" && (c.TokenFile != "" || c.Interval != 0 || c.Misses != 0 || c.Grace != 0) {
			return Config{}, errors.New("companion polling settings require url")
		}
		if c.Interval == 0 {
			c.Interval = 30 * time.Second
		}
		if c.Interval < time.Second || c.Interval > time.Hour {
			return Config{}, errors.New("companion.interval must be 1s to 1h")
		}
		if c.Misses != 0 || c.Grace != 0 {
			if c.Misses < 2 || c.Misses > 100 || c.Grace < c.Interval || c.Grace > 7*24*time.Hour {
				return Config{}, errors.New("inferred recovery requires 2 to 100 missing_snapshots and missing_grace between interval and 7d")
			}
		}
	}
	if g := cfg.Gateway; g != nil {
		if g.URL == "" || len(g.Sources) == 0 || (!g.Alerts && !g.Incidents) || cfg.Notifications == nil {
			return Config{}, errors.New("gateway requires url, sources, notifications and alerts or incidents")
		}
		if g.Incidents && cfg.Incidents == nil {
			return Config{}, errors.New("gateway.incidents requires incident tracking")
		}
		unique := map[string]bool{}
		for _, source := range g.Sources {
			if !sourceIDPattern.MatchString(source) || strings.HasPrefix(source, "am-") || unique[source] {
				return Config{}, errors.New("gateway.sources requires unique direct source IDs outside am-")
			}
			unique[source] = true
		}
		if g.Interval == 0 {
			g.Interval = 30 * time.Second
		}
		if g.Lease == 0 {
			g.Lease = 4 * g.Interval
		}
		if g.Interval < time.Second || g.Interval > 10*time.Minute || g.Lease < 3*g.Interval || g.Lease > time.Hour {
			return Config{}, errors.New("gateway requires interval 1s to 10m and lease between three intervals and 1h")
		}
	}
	if cfg.Server.ResolveTimeout < 0 || cfg.Server.ResolveTimeout > 365*24*time.Hour {
		return Config{}, errors.New("server.resolve_timeout must be positive and at most 8760h")
	}
	switch cfg.Server.MatcherMode {
	case "", "fallback", "classic", "utf8-strict":
	default:
		return Config{}, errors.New("server.matcher_mode requires fallback, classic or utf8-strict")
	}
	if n := cfg.Notifications; n != nil {
		if n.PolicyFile == "" {
			return Config{}, errors.New("notifications.policy_file is required")
		}
		if n.Mode == "" {
			n.Mode = "shadow"
		}
		switch n.Mode {
		case "shadow", "test":
			if n.ReceiversFile != "" || n.ExternalURL != "" || n.MinInterval != 0 || n.ReceiverIntervals != nil {
				return Config{}, errors.New("receiver settings require live mode")
			}
		case "live":
			if n.ReceiversFile == "" {
				return Config{}, errors.New("notifications.receivers_file is required in live mode")
			}
			if n.MinInterval == 0 {
				n.MinInterval = time.Second
			}
			if n.MinInterval < time.Millisecond || n.MinInterval > 5*time.Second {
				return Config{}, errors.New("notifications.min_interval must be between 1ms and 5s")
			}
			for name, interval := range n.ReceiverIntervals {
				if interval < time.Millisecond || interval > 5*time.Second {
					return Config{}, fmt.Errorf("notifications.receiver_intervals[%q] must be between 1ms and 5s", name)
				}
			}
		default:
			return Config{}, errors.New("notifications.mode must be shadow, test or live")
		}
	}
	if i := cfg.Incidents; i != nil {
		if i.PolicyFile == "" {
			return Config{}, errors.New("incidents.policy_file is required")
		}
		if i.Wait < 0 || i.Wait > 24*time.Hour || i.StableFor < 0 || i.StableFor > 24*time.Hour {
			return Config{}, errors.New("incidents.wait and stable_for must be between 0s and 24h")
		}
		if i.FlapWindow != 0 || i.FlapTransitions != 0 {
			if i.FlapWindow < time.Second || i.FlapWindow > 24*time.Hour || i.FlapTransitions < 2 || i.FlapTransitions > 100 {
				return Config{}, errors.New("incidents requires flap_window of 1s to 24h and flap_transitions of 2 to 100")
			}
		}
		if i.MinMembers == nil {
			i.MinMembers = new(1)
		}
		if *i.MinMembers < 1 || *i.MinMembers > 10000 {
			return Config{}, errors.New("incidents.min_members must be between 1 and 10000")
		}
	}
	return cfg, nil
}

var routePrefixPattern = regexp.MustCompile(`^/[a-zA-Z0-9._~/-]*$`)

func validateListen(address, field string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	if err != nil || (host != "" && ip == nil) {
		return "", fmt.Errorf("%s must be an IP address and port or :port", field)
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", fmt.Errorf("%s port must be between 1 and 65535", field)
	}
	if ip.IsUnspecified() {
		host = ""
	} else if ip != nil {
		host = ip.String()
	}
	return net.JoinHostPort(host, strconv.FormatUint(n, 10)), nil
}

func (s *Storage) validate() error {
	if s.State.Driver == "" {
		s.State.Driver = "sqlite"
	}
	switch s.State.Driver {
	case "sqlite":
		if s.State.AutoMigrate != nil {
			return errors.New("storage.state.auto_migrate requires the postgres driver")
		}
		if s.State.DSNFile != "" {
			return errors.New("storage.state.dsn_file requires the postgres driver")
		}
		if s.State.Path == "" {
			s.State.Path = defaultStatePath
		}
		if s.State.Path == ":memory:" {
			return errors.New("sqlite storage.state.path must name a file")
		}
	case "postgres":
		if s.State.DSNFile == "" || s.State.Path != "" {
			return errors.New("postgres storage.state requires dsn_file and forbids path")
		}
	default:
		return errors.New("storage.state.driver must be sqlite or postgres")
	}
	if s.History != nil {
		if s.State.Driver != "sqlite" {
			return errors.New("storage.history can only be set with sqlite state")
		}
		if s.History.Driver != "postgres" || s.History.DSNFile == "" || s.History.Path != "" {
			return errors.New("storage.history requires driver postgres and dsn_file and forbids path")
		}
	}
	if s.MaxBufferBytes < 0 {
		return errors.New("storage.max_buffer_bytes must be non-negative")
	}
	if s.MaxBufferBytes > 0 && s.History == nil {
		return errors.New("storage.max_buffer_bytes requires separate storage.history")
	}
	return nil
}

func checkNodes(node *yaml.Node, field string) error {
	schemaField := field
	if name, ok := strings.CutPrefix(field, "notifications.receiver_intervals."); ok {
		if strings.TrimSpace(name) == "" || strings.ContainsRune(name, 0) {
			return errors.New("notifications.receiver_intervals requires non-empty receiver names")
		}
		schemaField = "notifications.min_interval"
	}
	if group, ok := strings.CutPrefix(field, "auth."); ok {
		if _, policyField, ok := strings.Cut(group, "."); ok {
			schemaField = policyField
			if policyField == "roles[]" {
				schemaField = "roleName"
			}
		}
	}
	switch schemaField {
	case "sources", "gateway.sources", "roles", "roles[].subjects", "roles[].groups":
		if node.Kind != yaml.SequenceNode || node.ShortTag() != "!!seq" {
			return fmt.Errorf("%s must be a sequence", field)
		}
		if len(node.Content) > maxSources {
			return fmt.Errorf("%s must contain at most %d entries", field, maxSources)
		}
	case "retention.redact_annotations", "cluster.peers":
		if node.Kind != yaml.SequenceNode || node.ShortTag() != "!!seq" {
			return fmt.Errorf("%s must be a sequence", field)
		}
	case "server.alertmanager_ingest", "companion.webhook", "gateway.alerts", "gateway.incidents",
		"storage.state.auto_migrate", "storage.history.auto_migrate":
		if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!bool" {
			return fmt.Errorf("%s must be a boolean", field)
		}
	case "server.tls", "cluster", "gateway", "companion", "notifications", "notifications.receiver_intervals", "incidents", "storage", "storage.state", "storage.history", "sources[]", "retention",
		"auth", "auth.default", "auth.ingest", "auth.api", "auth.ui", "auth.metrics", "auth.probes", "auth.silences", "auth.audit", "auth.reload", "oidc", "roles[]":
		if node.Kind != yaml.MappingNode || node.ShortTag() != "!!map" {
			return fmt.Errorf("%s must be a mapping", field)
		}
	case "event_stale_after", "server.resolve_timeout", "notifications.suppression_file", "notifications.policy_file", "notifications.mode", "notifications.receivers_file", "notifications.external_url", "notifications.min_interval", "incidents.policy_file", "incidents.wait", "incidents.stable_for", "incidents.flap_window",
		"server.tls.cert_file", "server.tls.key_file", "server.tls.client_ca_file", "server.route_prefix", "server.cors_origin",
		"companion.url", "companion.token_file", "companion.source_id", "companion.interval", "companion.missing_grace",
		"gateway.url", "gateway.token_file", "gateway.sources[]", "gateway.interval", "gateway.lease",
		"cluster.mode", "cluster.name", "cluster.node", "cluster.bind", "cluster.advertise", "cluster.peers[]", "cluster.key_file", "cluster.peer_timeout",
		"storage.state.driver", "storage.state.path", "storage.state.dsn_file",
		"storage.history.driver", "storage.history.path", "storage.history.dsn_file",
		"oidc.issuer", "oidc.client_id", "oidc.client_secret_file", "oidc.redirect_url", "oidc.session_ttl",
		"roleName", "roles[].name", "roles[].subjects[]", "roles[].groups[]", "sources[].id", "sources[].token_file", "server.internal_listen", "server.matcher_mode", "type", "users_file", "source_id":
		if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" ||
			strings.TrimSpace(node.Value) == "" || strings.ContainsRune(node.Value, 0) {
			return fmt.Errorf("%s must be a non-empty string", field)
		}
		if field == "cluster.peer_timeout" {
			d, err := time.ParseDuration(node.Value)
			if err != nil || d < time.Second || d > 10*time.Second {
				return errors.New("cluster.peer_timeout must be between 1s and 10s")
			}
		}
	case "retention.redact_annotations[]":
		if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
			return fmt.Errorf("%s must be a string", field)
		}
	case "incidents.min_members", "incidents.flap_transitions", "storage.max_buffer_bytes", "retention.occurrence_days", "retention.journal_days",
		"companion.missing_snapshots", "retention.annotation_sample_percent":
		if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!int" {
			return fmt.Errorf("%s must be an integer", field)
		}
	}

	for i, child := range node.Content {
		childField := field
		if node.Kind == yaml.MappingNode {
			if i%2 == 0 {
				if child.ShortTag() != "!!str" {
					return fmt.Errorf("line %d: configuration keys must be strings", child.Line)
				}
				continue
			}
			childField = node.Content[i-1].Value
			if field != "" {
				childField = field + "." + childField
			}
		} else if node.Kind == yaml.SequenceNode {
			childField += "[]"
		}
		if err := checkNodes(child, childField); err != nil {
			return err
		}
	}
	return nil
}
