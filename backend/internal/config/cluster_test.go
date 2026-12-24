package config

import (
	"strings"
	"testing"
	"time"
)

const clusterHeader = `apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {listen: ':9093', internal_listen: '127.0.0.1:9094'}
`

const clusterSettings = `cluster:
  mode: gossip
  name: demo
  node: node-a
  bind: '127.0.0.1:19094'
  key_file: /missing/gossip.key
`

func TestCluster(t *testing.T) {
	cfg, err := parse([]byte(clusterHeader))
	if err != nil || cfg.Cluster != nil {
		t.Fatalf("unexpected cluster: %+v, %v", cfg.Cluster, err)
	}
	cfg, err = parse([]byte(clusterHeader + clusterSettings))
	if err != nil {
		t.Fatal(err)
	}
	if c := cfg.Cluster; c == nil || c.Advertise != "127.0.0.1:19094" || c.PeerTimeout != 5*time.Second {
		t.Fatalf("cluster defaults: %+v", c)
	}
	cfg, err = parse([]byte(clusterHeader + strings.Replace(clusterSettings, "127.0.0.1", "", 1) + "  advertise: '127.0.0.1:19094'"))
	if err != nil || cfg.Cluster.Bind != "0.0.0.0:19094" {
		t.Fatalf("wildcard bind: %+v, %v", cfg.Cluster, err)
	}
	wildcard := strings.Replace(clusterSettings, "127.0.0.1", "[::]", 1)
	for _, timeout := range []time.Duration{time.Second, 1500 * time.Millisecond, 10 * time.Second} {
		input := clusterHeader + wildcard + `  advertise: '[::1]:19094'
  peers: ['node-b.example.test:19094', '[::1]:19095', '127.0.0.1:19096']
  peer_timeout: ` + timeout.String()
		cfg, err := parse([]byte(input))
		if err != nil || cfg.Cluster.PeerTimeout != timeout || len(cfg.Cluster.Peers) != 3 || cfg.Cluster.Advertise != "[::1]:19094" {
			t.Fatalf("cluster: %+v, %v", cfg.Cluster, err)
		}
	}
}

func TestInvalidCluster(t *testing.T) {
	for _, change := range [][2]string{
		{"mode: gossip", "mode: unknown"},
		{"name: demo", "name: bad/name"},
		{"node: node-a", "node: false"},
		{"key_file: /missing/gossip.key", ""},
		{"127.0.0.1:19094", "localhost:19094"},
		{"127.0.0.1:19094", "127.0.0.1:0"},
		{"127.0.0.1:19094", ":19094"},
		{"127.0.0.1:19094", "0.0.0.0:19094"},
		{"127.0.0.1:19094", "127.0.0.1:9093"},
		{"127.0.0.1:19094", "[::ffff:127.0.0.1]:09094"},
		{"127.0.0.1:19094", ":9094'\n  advertise: '127.0.0.1:19094"},
	} {
		input := strings.Replace(clusterSettings, change[0], change[1], 1)
		if _, err := parse([]byte(clusterHeader + input)); err == nil || !strings.Contains(err.Error(), "cluster") {
			t.Errorf("expected cluster error for %q: %v", change, err)
		}
	}
	for _, extra := range []string{
		"  advertise: '[::]:19094'", "  advertise: '127.0.0.1'",
		"  peers: null", "  peers: [true]", "  peers: ['node-b']",
		"  peers: ['bad host:1']", "  peers: ['node-b:65536']", "  peers: [':123']",
		"  peers: ['0.0.0.0:123']", "  peers: ['node-b:0']",
		"  peer_timeout: 0s", "  peer_timeout: 999ms", "  peer_timeout: 10001ms", "  peer_timeout: 5",
		"storage: {state: {driver: postgres, dsn_file: missing}}",
		"storage: {history: {driver: postgres, dsn_file: missing}}",
		"companion: {url: 'http://example.test'}",
		"gateway: {url: 'http://example.test', sources: [direct], alerts: true}\nnotifications: {policy_file: routes.yaml}",
	} {
		if _, err := parse([]byte(clusterHeader + clusterSettings + extra)); err == nil || !strings.Contains(err.Error(), "cluster") {
			t.Errorf("expected cluster error for %q: %v", extra, err)
		}
	}
}
