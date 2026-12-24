package httpapi

import (
	"encoding/json"
	"maps"
	"net/http"
	"runtime"
	"runtime/debug"
	"slices"
	"time"
)

func v2Status(version string, adapters Adapters) http.Handler {
	info := map[string]string{"version": version, "goVersion": runtime.Version(), "revision": "", "branch": "", "buildUser": "", "buildDate": ""}
	if build, ok := debug.ReadBuildInfo(); ok {
		for _, s := range build.Settings {
			if s.Key == "vcs.revision" {
				info["revision"] = s.Value
			}
		}
	}
	// Only project public receiver metadata, never configuration files or integration URLs.
	receivers := adapters.ReceiverLabels
	list := make([]receiverRef, 0, len(receivers)+1)
	for _, name := range slices.Sorted(maps.Keys(receivers)) {
		list = append(list, receiverRef{Name: name})
	}
	// Grafana parses config.original as Alertmanager YAML and requires a root.
	root := adapters.DefaultReceiver
	if root == "" {
		root = "alertforge-no-default"
		for {
			if _, exists := receivers[root]; !exists {
				break
			}
			root += "-"
		}
		list = append(list, receiverRef{Name: root})
	}
	route := map[string]any{"receiver": root}
	if len(adapters.DefaultGroupBy) > 0 {
		route["group_by"] = adapters.DefaultGroupBy
	}
	projection, _ := json.Marshal(map[string]any{"route": route, "receivers": list})
	started := time.Now().UTC()
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		cluster := map[string]any{"status": "disabled", "peers": []string{}}
		if c := adapters.Cluster; c != nil {
			status := "ready"
			if time.Now().Before(c.SettleUntil) {
				status = "settling"
			}
			addresses := c.Addresses()
			peers := make([]map[string]string, 0, len(addresses))
			for _, name := range slices.Sorted(maps.Keys(addresses)) {
				peers = append(peers, map[string]string{"name": name, "address": addresses[name]})
			}
			cluster = map[string]any{"name": c.Node, "status": status, "peers": peers}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"uptime": started, "versionInfo": info, "config": map[string]string{"original": string(projection)}, "cluster": cluster,
		})
	})
}
