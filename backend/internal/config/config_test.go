package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAlertmanagerAdapters(t *testing.T) {
	const header = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\nserver: {listen: ':9093'}\n"
	const routes = "notifications: {policy_file: routes.yaml}\n"
	const publish = "gateway: {url: 'http://example.test', sources: [direct], alerts: true}"
	c, err := parse([]byte(header + routes + publish))
	if err != nil || c.Gateway.Lease != 2*time.Minute || c.Companion != nil {
		t.Fatalf("defaults: %+v %v", c.Gateway, err)
	}
	for _, bad := range []string{
		publish,
		routes + strings.Replace(publish, "direct", "am-demo", 1),
		routes + strings.Replace(publish, "direct", "direct, direct", 1),
		routes + strings.Replace(publish, "alerts: true", "incidents: true", 1),
		routes + strings.Replace(publish, "alerts: true", "alerts: true, interval: 10s, lease: 12s", 1),
		"companion: {webhook: true}",
		"companion: {url: 'http://example.test', source_id: direct}",
		"companion: {url: 'http://example.test', missing_snapshots: 1, missing_grace: 1m}",
		"companion: {url: 'http://example.test', missing_snapshots: 3}",
	} {
		if _, err := parse([]byte(header + bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestIncidents(t *testing.T) {
	const prefix = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\nserver: {listen: ':9093'}\nincidents: "
	cfg, err := parse([]byte(prefix + "{policy_file: rules.yaml, wait: 2m, stable_for: 5s, flap_window: 1h, flap_transitions: 5}"))
	if err != nil || cfg.Incidents.Wait != 2*time.Minute || *cfg.Incidents.MinMembers != 1 {
		t.Fatalf("invalid settings: %v", err)
	}
	for _, bad := range []string{"{}", "null", "{policy_file: false}", "{policy_file: x, wait: -1s}", "{policy_file: x, stable_for: 1}", "{policy_file: x, flap_window: 1m}", "{policy_file: x, min_members: 0}", "{policy_file: x, mode: live}"} {
		if _, err := parse([]byte(prefix + bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestNotifications(t *testing.T) {
	const header = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\nserver: {listen: ':9093'}\nnotifications: "
	cfg, err := parse([]byte(header + "{policy_file: routes.yaml}"))
	if err != nil || cfg.Notifications.Mode != "shadow" {
		t.Fatalf("default mode: %v", err)
	}
	cfg, err = parse([]byte(header + "{mode: live, policy_file: routes.yaml, receivers_file: receivers.yaml}"))
	if err != nil || cfg.Notifications.MinInterval != time.Second {
		t.Fatalf("live default: %v", err)
	}
	for _, bad := range []string{"null", "{}", "{policy_file: 123}", "{policy_file: x, mode: live}", "{policy_file: x, mode: true}", "{policy_file: x, url: test}", "{policy_file: x, mode: test, receivers_file: y}", "{policy_file: x, mode: live, receivers_file: y, min_interval: 6s}"} {
		if _, err := parse([]byte(header + bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestReceiverIntervals(t *testing.T) {
	const header = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\nserver: {listen: ':9093'}\nnotifications:\n  policy_file: routes.yaml\n"
	const live = header + "  mode: live\n  receivers_file: receivers.yaml\n  receiver_intervals: "
	cfg, err := parse([]byte(live + "{ops.fast: 1ms, slow: '5s'}"))
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Notifications
	if n.MinInterval != time.Second || n.ReceiverIntervals["ops.fast"] != time.Millisecond || n.ReceiverIntervals["slow"] != 5*time.Second {
		t.Fatalf("unexpected intervals: %+v", n)
	}
	for _, bad := range []string{
		"null", "[]", "1s", "{123: 1s}", "{' ': 1s}", "{ops: 1s, ops: 2s}",
		"{ops: null}", "{ops: true}", "{ops: 1000000}", "{ops: [1s]}", "{ops: invalid}",
		"{ops: 0s}", "{ops: 999us}", "{ops: 5001ms}",
	} {
		if _, err := parse([]byte(live + bad)); err == nil {
			t.Errorf("accepted receiver_intervals: %s", bad)
		}
	}
	for _, bad := range []string{"  receiver_intervals: {ops: 1s}", "  mode: test\n  receiver_intervals: {}"} {
		if _, err := parse([]byte(header + bad)); err == nil {
			t.Errorf("accepted outside live mode: %s", bad)
		}
	}
}

func TestParse(t *testing.T) {
	const header = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\n"
	const valid = header + "server:\n  listen: '[::1]:9093'\n"
	cfg, err := parse([]byte(valid))
	if err != nil || cfg.Server.Listen != "[::1]:9093" {
		t.Fatalf("IPv6 configuration: %+v, %v", cfg, err)
	}
	if got := cfg.Storage; got.State != (Database{Driver: "sqlite", Path: "data/alertforge.db"}) ||
		got.History != nil || got.MaxBufferBytes != 0 {
		t.Fatalf("default storage: %+v", got)
	}

	for name, input := range map[string]string{
		"unknown field":  valid + "  listne: ':1234'\n",
		"null key":       valid + "null: ignored\n",
		"nested null":    valid + "  ~: ignored\n",
		"duplicate":      valid + "  listen: ':1234'\n",
		"extra document": valid + "---\n" + valid,
		"missing server": header,
		"future version": strings.Replace(valid, "v1alpha1", "v2", 1),
		"invalid port":   strings.Replace(valid, "9093", "65536", 1),
		"ephemeral port": strings.Replace(valid, "9093", "0", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parse([]byte(input)); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}

func TestInternalListen(t *testing.T) {
	const base = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\nserver:\n"
	cfg, err := parse([]byte(base + "  listen: ':9093'\n  internal_listen: '[::1]:9094'\n"))
	if err != nil || cfg.Server.InternalListen != "[::1]:9094" {
		t.Fatalf("internal listen: %q, %v", cfg.Server.InternalListen, err)
	}

	for name, address := range map[string]string{
		"empty":                "''",
		"null":                 "null",
		"number":               "9094",
		"missing port":         "'127.0.0.1'",
		"hostname":             "'localhost:9094'",
		"invalid port":         "':65536'",
		"ephemeral port":       "':0'",
		"same address":         "'[::1]:9093'",
		"same normalized IP":   "'[0:0:0:0:0:0:0:1]:9093'",
		"same normalized port": "'[::1]:09093'",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parse([]byte(base + "  listen: '[::1]:9093'\n  internal_listen: " + address + "\n"))
			if err == nil || !strings.Contains(err.Error(), "server.internal_listen") {
				t.Fatalf("expected internal_listen error, got %v", err)
			}
		})
	}
	if _, err := parse([]byte(base + "  listen: ':9093'\n  internal_listen: '0.0.0.0:9093'\n")); err == nil {
		t.Fatal("accepted equivalent wildcard addresses")
	}
}

func TestStorageConfiguration(t *testing.T) {
	const base = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\nserver:\n  listen: ':9093'\n"
	for _, field := range []string{"state", "history"} {
		for suffix, want := range map[string]bool{"": true, ", auto_migrate: true": true, ", auto_migrate: false": false} {
			cfg, err := parse([]byte(base + "storage:\n  " + field + ": {driver: postgres, dsn_file: /missing" + suffix + "}\n"))
			if err != nil || cfg.Storage.PostgresAutoMigrate() != want {
				t.Fatalf("%s%s: expected auto migration %t, error: %v", field, suffix, want, err)
			}
		}
	}
	for _, tt := range []struct {
		name        string
		yaml        string
		want        Database
		historyFile string
		bufferBytes int64
	}{
		{
			name: "sqlite file",
			yaml: "  state: {path: /data/test.db}\n",
			want: Database{Driver: "sqlite", Path: "/data/test.db"},
		},
		{
			name: "postgres only",
			yaml: "  state: {driver: postgres, dsn_file: /missing/state}\n",
			want: Database{Driver: "postgres", DSNFile: "/missing/state"},
		},
		{
			name:        "split storage",
			yaml:        "  history: {driver: postgres, dsn_file: /missing/history}\n  max_buffer_bytes: 4096\n",
			want:        Database{Driver: "sqlite", Path: "data/alertforge.db"},
			historyFile: "/missing/history",
			bufferBytes: 4096,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parse([]byte(base + "storage:\n" + tt.yaml))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Storage.State != tt.want || cfg.Storage.MaxBufferBytes != tt.bufferBytes {
				t.Fatalf("storage: %+v", cfg.Storage)
			}
			if tt.historyFile == "" {
				if cfg.Storage.History != nil {
					t.Fatal("expected co-located history")
				}
			} else if cfg.Storage.History == nil || *cfg.Storage.History != (Database{Driver: "postgres", DSNFile: tt.historyFile}) {
				t.Fatalf("history database: %+v", cfg.Storage.History)
			}
		})
	}

	for name, input := range map[string]string{
		"unknown":               "storage: {states: {}}\n",
		"inline DSN":            "storage: {state: {driver: postgres, dsn: test}}\n",
		"duplicate":             "storage: {state: {driver: sqlite, driver: postgres}}\n",
		"null storage":          "storage: null\n",
		"null state":            "storage: {state: null}\n",
		"null history":          "storage: {history: null}\n",
		"null buffer":           "storage: {max_buffer_bytes: null}\n",
		"unknown driver":        "storage: {state: {driver: mysql}}\n",
		"invalid path type":     "storage: {state: {path: false}}\n",
		"blank path":            "storage: {state: {path: ' '}}\n",
		"in-memory SQLite":      "storage: {state: {path: ':memory:'}}\n",
		"SQLite DSN file":       "storage: {state: {driver: sqlite, dsn_file: /missing}}\n",
		"SQLite migration flag": "storage: {state: {driver: sqlite, auto_migrate: false}}\n",
		"migration string":      "storage: {state: {driver: postgres, dsn_file: /missing, auto_migrate: 'false'}}\n",
		"postgres missing file": "storage: {state: {driver: postgres}}\n",
		"postgres with path":    "storage: {state: {driver: postgres, dsn_file: /missing, path: file}}\n",
		"SQLite history":        "storage: {history: {driver: sqlite}}\n",
		"history missing file":  "storage: {history: {driver: postgres}}\n",
		"history with path":     "storage: {history: {driver: postgres, dsn_file: /missing, path: file}}\n",
		"history with PG state": "storage: {state: {driver: postgres, dsn_file: /a}, history: {driver: postgres, dsn_file: /b}}\n",
		"negative buffer":       "storage: {history: {driver: postgres, dsn_file: /missing}, max_buffer_bytes: -1}\n",
		"float buffer":          "storage: {history: {driver: postgres, dsn_file: /missing}, max_buffer_bytes: 1.5}\n",
		"buffer out of range":   "storage: {history: {driver: postgres, dsn_file: /missing}, max_buffer_bytes: 9223372036854775808}\n",
		"buffer without split":  "storage: {max_buffer_bytes: 10}\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parse([]byte(base + input)); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}

func TestReadPostgresDSN(t *testing.T) {
	file := filepath.Join(t.TempDir(), "dsn")
	const dsn = "postgres://user:example@postgres.invalid/db"
	if err := os.WriteFile(file, []byte(dsn+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, storage := range []Storage{
		{State: Database{Driver: "postgres", DSNFile: file}},
		{State: Database{Driver: "sqlite"}, History: &Database{Driver: "postgres", DSNFile: file}},
	} {
		got, err := storage.ReadPostgresDSN()
		if err != nil {
			t.Fatal(err)
		}
		if got != dsn {
			t.Fatal("DSN was not read and trimmed")
		}
	}
	if err := os.WriteFile(file, []byte(" \n"), 0600); err != nil {
		t.Fatal(err)
	}
	storage := Storage{State: Database{Driver: "postgres", DSNFile: file}}
	if _, err := storage.ReadPostgresDSN(); err == nil {
		t.Fatal("empty DSN file accepted")
	}
}
