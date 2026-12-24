package alert

import (
	"net/url"
	"regexp"
	"strings"
)

var credentialParam = regexp.MustCompile(`(?i)[?&#;/](?:[^?&#;/=]*(?:token|secret|password|passwd|api[_-]?key|signature|credential|authorization)|key|auth|sig|session(?:id)?|code)=`)

func GeneratorLink(raw string) string {
	if raw == "" || len(raw) > 16<<10 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(raw, " \t\r\n\\") {
		return ""
	}
	decoded, err := url.QueryUnescape(raw)
	if err != nil || credentialParam.MatchString(decoded) {
		return ""
	}
	return raw
}
