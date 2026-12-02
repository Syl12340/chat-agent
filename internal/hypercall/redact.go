package hypercall

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	pemSecret      = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`)
	bearerSecret   = regexp.MustCompile(`(?i)\bbearer[ \t]+[A-Za-z0-9._~+/=-]+`)
	basicSecret    = regexp.MustCompile(`(?i)\bbasic[ \t]+[A-Za-z0-9+/=]{6,}`)
	jwtSecret      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	awsKeySecret   = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	urlCredSecret  = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s/:@]+:)[^\s@]+(@)`)
	prefixedSecret = regexp.MustCompile(`(?i)\b(?:sk-|ghp_|github_pat_)[A-Za-z0-9_-]+`)
	configSecret   = regexp.MustCompile(`(?im)\b(?:[A-Z0-9_]*(?:PASSWORD|PASSWD|SECRET|API_KEY|ACCESS_TOKEN|APP_TOKEN))\s*[:=][^\r\n]*`)
)

// ScrubText is a second layer of protection for declared response fields.
// Handlers still select an explicit projection before calling it.
func ScrubText(text string) string {
	text = pemSecret.ReplaceAllString(text, "[REDACTED PRIVATE KEY]")
	text = bearerSecret.ReplaceAllString(text, "Bearer [REDACTED]")
	text = basicSecret.ReplaceAllString(text, "Basic [REDACTED]")
	text = jwtSecret.ReplaceAllString(text, "[REDACTED JWT]")
	text = awsKeySecret.ReplaceAllString(text, "[REDACTED AWS KEY]")
	text = urlCredSecret.ReplaceAllString(text, "${1}[REDACTED]${2}")
	text = prefixedSecret.ReplaceAllString(text, "[REDACTED]")
	return configSecret.ReplaceAllString(text, "[REDACTED CONFIG]")
}

func redact(value any) any {
	switch value := value.(type) {
	case string:
		return ScrubText(value)
	case []any:
		for i := range value {
			value[i] = redact(value[i])
		}
	case map[string]any:
		for key, item := range value {
			name := strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(key))
			switch {
			case strings.Contains(name, "token"), strings.Contains(name, "secret"),
				strings.Contains(name, "passw"), strings.Contains(name, "privatekey"),
				strings.Contains(name, "apikey"), name == "authorization", name == "cookie":
				value[key] = "[REDACTED]"
			default:
				value[key] = redact(item)
			}
		}
	}
	return value
}

func project(value any) (json.RawMessage, error) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > MaxReply-1024 {
		return nil, errPayload
	}
	var normalized any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&normalized); err != nil {
		return nil, errPayload
	}
	raw, err = json.Marshal(redact(normalized))
	if err != nil || len(raw) > MaxReply-1024 {
		return nil, errPayload
	}
	return raw, nil
}
