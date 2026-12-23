package companion

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

var decodeAt = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

const (
	firingJSON = `{"status":"firing","labels":{"alertname":"Example"},"annotations":{},
		"startsAt":"2026-01-01T16:34:06.573184+05:00","endsAt":"0001-01-01T00:00:00Z",
		"generatorURL":"","fingerprint":"720a6f8ec1b2dfc0"}`
	activeJSON = `{"annotations":{},"endsAt":"2026-01-01T12:05:00.000Z","fingerprint":"720a6f8ec1b2dfc0",
		"receivers":[{"name":"test"}],"startsAt":"2026-01-01T11:34:06.573Z",
		"status":{"inhibitedBy":[],"mutedBy":[],"silencedBy":[],"state":"active"},
		"updatedAt":"2026-01-01T11:34:06.573Z","labels":{"alertname":"Example"}}`
	silenceJSON = `{"id":"s1","status":{"state":"active"},"updatedAt":"2026-01-01T11:00:00Z",
		"comment":"","createdBy":"test","startsAt":"2026-01-01T11:00:00Z","endsAt":"2026-01-01T13:00:00Z",
		"matchers":[{"name":"alertname","value":"Example","isRegex":false}]}`
)

func groupJSON(alerts ...string) string {
	return `{"version":"4","receiver":"test","status":"firing","groupKey":"{}:{}","truncatedAlerts":2,
		"notification_reason":"first notification","groupLabels":{},"commonLabels":{},"commonAnnotations":{},
		"routeLabels":{},"externalURL":"http://example.test","alerts":[` + strings.Join(alerts, ",") + `]}`
}

func TestGroupedWebhook(t *testing.T) {
	resolved := strings.NewReplacer("firing", "resolved", "Example", "Other", "720a", "1234",
		"0001-01-01T00:00:00Z", "2026-01-01T11:55:00Z").Replace(firingJSON)
	echo := strings.NewReplacer(`"alertname"`, `"alertforge_origin":"alertforge","alertname"`, "720a", "aaaa").Replace(firingJSON)
	b, err := DecodeWebhook([]byte(groupJSON(firingJSON, resolved, firingJSON, echo)), decodeAt)
	if err != nil || len(b.Items) != 2 || b.Truncated != 2 || b.Ignored != 1 {
		t.Fatalf("group: %+v, %v", b, err)
	}
	a, r := b.Items[0], b.Items[1]
	if a.Resolved || !a.EndsAt.IsZero() || a.StartsAt.Format(time.RFC3339Nano) != "2026-01-01T11:34:06.573184Z" ||
		!r.Resolved || !r.EndsAt.Equal(decodeAt.Add(-5*time.Minute)) {
		t.Fatalf("wrong periods: %+v", b.Items)
	}
}

func TestWebhookRejectsInvalidGroup(t *testing.T) {
	ok := groupJSON(firingJSON)
	for _, bad := range []string{
		groupJSON(), ok + `{}`, strings.Replace(ok, `"4"`, `"3"`, 1),
		strings.Replace(ok, `"truncatedAlerts":2`, `"truncatedAlerts":-1`, 1),
		strings.Replace(ok, `"status"`, `"Status"`, 1),
		strings.Replace(ok, `"labels":`, `"labels":{},"labels":`, 1),
		strings.Replace(ok, `"Example"`, `null`, 1),
		strings.Replace(ok, `"Example"`, `"\ud800"`, 1),
		groupJSON(firingJSON, strings.Replace(firingJSON, "firing", "unknown", 1)),
		groupJSON(strings.Replace(firingJSON, "firing", "resolved", 1)),
		groupJSON(strings.Replace(firingJSON, "2026-", "0001-", 1)),
		groupJSON(firingJSON, strings.Replace(firingJSON, "720a", "aaaa", 1)),
		groupJSON(strings.Repeat(firingJSON+",", 1000) + firingJSON),
		ok + strings.Repeat(" ", 8<<20),
	} {
		if b, err := DecodeWebhook([]byte(bad), decodeAt); err == nil || !reflect.DeepEqual(b, Batch{}) {
			t.Fatalf("accepted invalid webhook: %.100s", bad)
		}
	}
}

func TestInvalidSnapshotData(t *testing.T) {
	for _, bad := range []string{
		"null", "[] []", `[{}]`, `[null]`, `[{"labels":{},"labels":{}}]`,
		`[` + strings.Repeat(activeJSON+",", 1000) + activeJSON + `]`,
	} {
		if _, err := decodeAlerts([]byte(bad), decodeAt); err == nil {
			t.Fatalf("accepted invalid array: %.100s", bad)
		}
	}
	for _, part := range []string{`"annotations":{},`, `"receivers":[{"name":"test"}],`, `"fingerprint":"720a6f8ec1b2dfc0",`,
		`"updatedAt":"2026-01-01T11:34:06.573Z",`, `"inhibitedBy":[],`, `"mutedBy":[],`, `"silencedBy":[],`,
		`"endsAt":"2026-01-01T12:05:00.000Z",`, `"startsAt":"2026-01-01T11:34:06.573Z",`} {
		bad := strings.Replace(activeJSON, part, "", 1)
		if _, err := decodeAlerts([]byte("["+bad+"]"), decodeAt); err == nil {
			t.Errorf("accepted missing %s", part)
		}
	}
	for _, bad := range []string{
		strings.Replace(activeJSON, "active", "unknown", 1),
		strings.Replace(activeJSON, "active", "suppressed", 1),
		strings.Replace(activeJSON, "[]", `["id"]`, 1),
		strings.Replace(activeJSON, "[]", "null", 1),
		strings.Replace(activeJSON, "12:05", "11:05", 1),
		strings.Replace(activeJSON, "720a", "abcd", 1),
		strings.Replace(activeJSON, "Example", "Other", 1),
		strings.Replace(activeJSON, `"annotations":{}`, `"annotations":{"note":"different"}`, 1),
	} {
		if _, err := decodeAlerts([]byte("["+activeJSON+","+bad+"]"), decodeAt); err == nil {
			t.Errorf("accepted ambiguous snapshot: %s", bad)
		}
	}
	for _, bad := range []string{
		strings.Replace(silenceJSON, `"isRegex":false`, `"isEqual":true`, 1),
		strings.Replace(silenceJSON, `"comment":"",`, "", 1),
		strings.Replace(silenceJSON, `"value":"Example",`, "", 1),
		strings.Replace(silenceJSON, "active", "unknown", 1),
		strings.Replace(silenceJSON, "11:00", "bad", 1),
	} {
		if _, err := decodeSilences([]byte("[" + bad + "]")); err == nil {
			t.Errorf("accepted invalid silence: %s", bad)
		}
	}
}
