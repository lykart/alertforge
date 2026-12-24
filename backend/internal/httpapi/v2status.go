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
	started := time.Now().UTC()
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		current := adapters
		if adapters.Current != nil {
			current = adapters.Current()
		}
		projection := current.PublicConfig
		if projection == "" {
			projection = publicProjection(current)
		}
		writeStatus(w, adapters.Cluster, info, started, projection)
	})
}

func (a Adapters) ReceiverNames() []string {
	if a.ReceiverOrder != nil {
		return a.ReceiverOrder
	}
	return slices.Sorted(maps.Keys(a.ReceiverLabels))
}

func publicProjection(adapters Adapters) string {
	// Only project public receiver metadata, never configuration files or integration URLs.
	receivers := adapters.ReceiverLabels
	list := make([]receiverRef, 0, len(receivers)+1)
	for _, name := range adapters.ReceiverNames() {
		list = append(list, receiverRef{Name: name, Labels: receivers[name]})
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
	return string(projection)
}

func writeStatus(w http.ResponseWriter, c *Cluster, info map[string]string, started time.Time, projection string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	cluster := map[string]any{"status": "disabled", "peers": []string{}}
	if c != nil {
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
		"uptime": started, "versionInfo": info, "config": map[string]string{"original": projection}, "cluster": cluster,
	})
}
