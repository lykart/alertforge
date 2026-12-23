package amimport

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

const manual = "manual action required"

var sections = strings.Fields("global route inhibit_rules receivers templates mute_time_intervals time_intervals tracing event_recorder")

// Only known schema keys can be printed. Custom headers, payload keys and
// unknown fields are identified by their position, never by their contents.
var printable = strings.Fields(`
name labels receiver routes match match_re matchers continue group_by group_wait group_interval repeat_interval
active_time_intervals mute_time_intervals time_intervals times start_time end_time weekdays months days_of_month years location
source_match source_match_re source_matchers target_match target_match_re target_matchers equal resolve_timeout
sns_configs discord_configs email_configs incidentio_configs jira_configs mattermost_configs msteams_configs
msteamsv2_configs opsgenie_configs pagerduty_configs pushover_configs rocketchat_configs slack_configs
victorops_configs telegram_configs webex_configs webhook_configs wechat_configs
send_resolved url url_file webhook_url webhook_url_file api_url api_url_file api_key api_key_file service_key
routing_key routing_key_file service_key_file token token_file bot_token bot_token_file app_token app_token_file
chat_id chat_id_file http_config tls_config smtp_tls_config ca_file cert_file key_file authorization
basic_auth username username_file password password_file credentials credentials_file bearer_token bearer_token_file
oauth2 client_id client_secret client_secret_file token_url proxy_url http_headers headers files secrets values
smtp_from smtp_smarthost smtp_auth_password smtp_auth_password_file smtp_auth_secret smtp_auth_secret_file
auth_password auth_password_file auth_secret auth_secret_file slack_api_url slack_api_url_file slack_app_token slack_app_token_file
telegram_bot_token telegram_bot_token_file opsgenie_api_key opsgenie_api_key_file victorops_api_key victorops_api_key_file
wechat_api_secret wechat_api_secret_file mattermost_webhook_url mattermost_webhook_url_file
sigv4 access_key secret_key to from text html title message payload timeout max_alerts path file_outputs webhook_outputs
topic_arn smarthost alert_source_token alert_source_token_file project issue_type user_key user_key_file token_id token_id_file
channel room_id api_secret api_secret_file corp_id agent_id rocketchat_token rocketchat_token_file rocketchat_token_id rocketchat_token_id_file
`)

type referenceCheck func(ref string, template, output bool) bool

func (r *Report) assess(cfg *yaml.Node, check referenceCheck) bool {
	valid := true
	for i := 0; i < len(cfg.Content); i += 2 {
		key, v := cfg.Content[i].Value, cfg.Content[i+1]
		if !slices.Contains(sections, key) {
			r.add(fmt.Sprintf("source[%d]", i/2), "invalid", "unknown section")
			valid = false
			continue
		}
		if key == "templates" && v.Kind != yaml.SequenceNode {
			return false
		}
		if key == "route" {
			continue
		}
		if !r.walk(v, key, key, check) {
			valid = false
		}
	}
	if field(field(cfg, "global"), "resolve_timeout") == nil {
		r.add("global.resolve_timeout", "unsupported", "default resolution timing (5m) is not simulated")
	}
	r.add("receivers", "unsupported", "integration defaults, fan-out, filtering, retries and resolved delivery are not simulated")
	r.add("templates", "unsupported", "built-in and custom notification rendering is not simulated")
	r.add("deployment.matcher_mode", manual, "verify default fallback versus classic or UTF-8 strict parsing")
	r.add("deployment.web", manual, "web configuration is outside the main YAML")
	r.add("deployment.flags", manual, "verify runtime flags, retention and topology separately")
	return valid
}

func (r *Report) walk(n *yaml.Node, path, key string, check referenceCheck) bool {
	if check == nil && (key == "path" || strings.HasSuffix(key, "_file")) && !isString(n) {
		return false
	}
	if n.Kind == yaml.ScalarNode && (key == "templates" || key == "files" || key == "path" || strings.HasSuffix(key, "_file")) {
		if check == nil {
			r.add(path, manual, "file reference unverified; check separately with the offline importer")
			return n.ShortTag() == "!!str" && n.Value != ""
		}
		if n.ShortTag() != "!!str" || !check(n.Value, key == "templates", key == "path") {
			r.add(path, manual, "bind a local file or matching template inside the source root within the import limits")
			return false
		}
		r.add(path, manual, "bind the source file by field path; file contents are not imported")
		return true
	}
	if n.Kind == yaml.SequenceNode && key == "templates" {
		for _, c := range n.Content {
			if c.Kind != yaml.ScalarNode {
				return false
			}
		}
	}
	switch {
	case path == "global.resolve_timeout":
		r.add(path, "unsupported", "resolution timing is not simulated")
	case strings.HasSuffix(key, "_configs") && n.Kind == yaml.MappingNode:
		r.add(path, "unsupported", "integration fan-out, filtering and retry behavior are not simulated")
		if field(n, "send_resolved") == nil {
			r.add(path+".send_resolved", "unsupported", "integration-specific resolved delivery default is not applied")
		}
	case path == "receivers" || key == "name" && strings.HasPrefix(path, "receivers["):
		r.add(path, manual, "bind receiver identifiers to delivery destinations")
	case strings.HasPrefix(path, "inhibit_rules"):
		r.add(path, "unsupported", "inhibition is not applied; suppressed alerts may match")
	case strings.Contains(path, "time_intervals"):
		r.add(path, "unsupported", "calendar windows and time zones do not suppress selection")
	case strings.HasPrefix(path, "global") || strings.HasPrefix(path, "receivers") || strings.HasPrefix(path, "tracing") || strings.HasPrefix(path, "event_recorder"):
		if n.Kind == yaml.ScalarNode {
			r.add(path, manual, "value omitted; reconfigure this setting and bind any inline secret externally")
		} else {
			r.add(path, "unsupported", "delivery, transport and telemetry settings are not executed")
		}
	default:
		r.add(path, "unsupported", "not represented in selection rules")
	}
	valid := true
	for i := 0; i < len(n.Content); i++ {
		childKey, childPath := key, fmt.Sprintf("%s[%d]", path, i)
		if n.Kind == yaml.MappingNode {
			childKey = n.Content[i].Value
			childPath = fmt.Sprintf("%s.field[%d]", path, i/2)
			if slices.Contains(printable, childKey) {
				childPath = path + "." + childKey
			}
			i++
		}
		if !r.walk(n.Content[i], childPath, childKey, check) {
			valid = false
		}
	}
	return valid
}
