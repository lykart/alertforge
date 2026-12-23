package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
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
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Server     struct {
		Listen         string `yaml:"listen"`
		InternalListen string `yaml:"internal_listen"`
	} `yaml:"server"`
	Auth          Auth           `yaml:"auth"`
	Storage       Storage        `yaml:"storage"`
	Sources       []Source       `yaml:"sources"`
	Retention     Retention      `yaml:"retention"`
	Incidents     *Incidents     `yaml:"incidents"`
	Notifications *Notifications `yaml:"notifications"`
}

type Notifications struct {
	SuppressionFile string        `yaml:"suppression_file"`
	ReceiversFile   string        `yaml:"receivers_file"`
	ExternalURL     string        `yaml:"external_url"`
	MinInterval     time.Duration `yaml:"min_interval"`
	PolicyFile      string        `yaml:"policy_file"`
	Mode            string        `yaml:"mode"`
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
	Driver  string `yaml:"driver"`
	Path    string `yaml:"path"`
	DSNFile string `yaml:"dsn_file"`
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
	if cfg.Server.InternalListen != "" {
		internalListen, err := validateListen(cfg.Server.InternalListen, "server.internal_listen")
		if err != nil {
			return Config{}, err
		}
		if internalListen == listen {
			return Config{}, errors.New("server.internal_listen must differ from server.listen")
		}
	}
	if err := cfg.Storage.validate(); err != nil {
		return Config{}, err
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
	if n := cfg.Notifications; n != nil {
		if n.PolicyFile == "" {
			return Config{}, errors.New("notifications.policy_file is required")
		}
		if n.Mode == "" {
			n.Mode = "shadow"
		}
		switch n.Mode {
		case "shadow", "test":
			if n.ReceiversFile != "" || n.ExternalURL != "" || n.MinInterval != 0 {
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
	if group, ok := strings.CutPrefix(field, "auth."); ok {
		if _, policyField, ok := strings.Cut(group, "."); ok {
			schemaField = policyField
		}
	}
	switch schemaField {
	case "sources":
		if node.Kind != yaml.SequenceNode || node.ShortTag() != "!!seq" {
			return fmt.Errorf("%s must be a sequence", field)
		}
		if len(node.Content) > maxSources {
			return fmt.Errorf("%s must contain at most %d entries", field, maxSources)
		}
	case "retention.redact_annotations":
		if node.Kind != yaml.SequenceNode || node.ShortTag() != "!!seq" {
			return fmt.Errorf("%s must be a sequence", field)
		}
	case "notifications", "incidents", "storage", "storage.state", "storage.history", "sources[]", "retention",
		"auth", "auth.default", "auth.ingest", "auth.api", "auth.ui", "auth.metrics", "auth.probes", "auth.silences":
		if node.Kind != yaml.MappingNode || node.ShortTag() != "!!map" {
			return fmt.Errorf("%s must be a mapping", field)
		}
	case "notifications.suppression_file", "notifications.policy_file", "notifications.mode", "notifications.receivers_file", "notifications.external_url", "notifications.min_interval", "incidents.policy_file", "incidents.wait", "incidents.stable_for", "incidents.flap_window",
		"storage.state.driver", "storage.state.path", "storage.state.dsn_file",
		"storage.history.driver", "storage.history.path", "storage.history.dsn_file",
		"sources[].id", "sources[].token_file", "server.internal_listen", "type", "users_file", "source_id":
		if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" ||
			strings.TrimSpace(node.Value) == "" || strings.ContainsRune(node.Value, 0) {
			return fmt.Errorf("%s must be a non-empty string", field)
		}
	case "retention.redact_annotations[]":
		if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
			return fmt.Errorf("%s must be a string", field)
		}
	case "incidents.min_members", "incidents.flap_transitions", "storage.max_buffer_bytes", "retention.occurrence_days", "retention.journal_days",
		"retention.annotation_sample_percent":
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
