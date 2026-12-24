package amimport

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

const (
	maxPreviewBytes = 256 << 10
	maxPreviewNodes = 4096
	maxPreviewDepth = 32
)

// Preview assesses selection only, without resolving files or running amtool.
func Preview(data []byte) (Report, error) {
	return PreviewWithMatcherMode(data, MatcherFallback)
}

func PreviewWithMatcherMode(data []byte, mode string) (Report, error) {
	r := Report{Baseline: baseline, Importer: "v1alpha1"}
	r.add("source", manual, "Preview only: upstream amtool check-config was not run; unsupported settings and file references are unverified")
	parser, _ := r.matcherParser(mode)
	if parser == nil {
		return r.fail("deployment.matcher_mode", "expected fallback, classic or utf8-strict")
	}
	if len(data) > maxPreviewBytes || !utf8.Valid(data) {
		return r.fail("source", "expected UTF-8 YAML of at most 256 KiB")
	}
	cfg := parse(data, maxPreviewDepth, maxPreviewNodes)
	if cfg == nil {
		return r.fail("source", "expected one simple YAML mapping within preview limits (4096 nodes, depth 32)")
	}
	if !previewShape(cfg) || !r.assess(cfg, nil) {
		return r.fail("source", "invalid or unsupported configuration structure")
	}
	return r.translate(field(cfg, "route"), field(cfg, "receivers"), parser)
}

func isString(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str"
}

func sequence(n *yaml.Node, valid func(*yaml.Node) bool) bool {
	if n.Kind != yaml.SequenceNode {
		return false
	}
	for _, item := range n.Content {
		if !valid(item) {
			return false
		}
	}
	return true
}

func mapping(n *yaml.Node) bool { return n.Kind == yaml.MappingNode }

var labelName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func labelMap(n *yaml.Node) bool {
	if !mapping(n) {
		return false
	}
	for i := 0; i < len(n.Content); i += 2 {
		if !labelName.MatchString(n.Content[i].Value) || !isString(n.Content[i+1]) {
			return false
		}
	}
	return true
}

func previewShape(cfg *yaml.Node) bool {
	for i := 0; i < len(cfg.Content); i += 2 {
		key, v := cfg.Content[i].Value, cfg.Content[i+1]
		switch key {
		case "route":
			if !previewRoute(v, true) {
				return false
			}
		case "receivers":
			if !sequence(v, previewReceiver) {
				return false
			}
		case "global", "tracing", "event_recorder":
			if !mapping(v) {
				return false
			}
		case "inhibit_rules", "mute_time_intervals", "time_intervals":
			if !sequence(v, mapping) {
				return false
			}
		}
	}
	return true
}

func previewReceiver(n *yaml.Node) bool {
	if !mapping(n) {
		return false
	}
	for i := 0; i < len(n.Content); i += 2 {
		key, v := n.Content[i].Value, n.Content[i+1]
		switch key {
		case "name":
			if !isString(v) || strings.TrimSpace(v.Value) == "" {
				return false
			}
		case "labels":
			if !labelMap(v) {
				return false
			}
		default:
			if !strings.HasSuffix(key, "_configs") || !slices.Contains(printable, key) || !sequence(v, mapping) {
				return false
			}
		}
	}
	return true
}

func previewRoute(n *yaml.Node, root bool) bool {
	if !mapping(n) {
		return false
	}
	for i := 0; i < len(n.Content); i += 2 {
		key, v := n.Content[i].Value, n.Content[i+1]
		switch key {
		case "receiver", "group_wait", "group_interval", "repeat_interval":
			if !isString(v) || v.Value == "" {
				return false
			}
		case "continue":
			if v.Kind != yaml.ScalarNode || v.ShortTag() != "!!bool" {
				return false
			}
		case "routes":
			if !sequence(v, func(child *yaml.Node) bool { return previewRoute(child, false) }) {
				return false
			}
		case "active_time_intervals", "mute_time_intervals":
			if root {
				return false
			}
			fallthrough
		case "group_by", "matchers":
			if !sequence(v, isString) {
				return false
			}
		case "labels", "match", "match_re":
			if !labelMap(v) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
