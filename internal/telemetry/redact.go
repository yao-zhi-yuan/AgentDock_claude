// Package telemetry provides OpenTelemetry tracing, metrics, and — most
// importantly for a security-sensitive harness — a redaction layer that keeps
// secrets out of spans (plan §16.3 "must NOT write to trace: model keys, db
// passwords, full environment, home directory, un-redacted prompt content").
//
// The tracer/meter setup uses the OTel SDK; in tests and the default demo a
// no-op/in-memory exporter is used so nothing leaves the process and no
// collector is required. Redaction is a pure function, exhaustively unit-tested.
package telemetry

import (
	"regexp"
	"strings"
)

// redactPatterns matches secret-shaped substrings that must never appear in a
// span attribute or log. Each is replaced with a fixed marker. All are
// case-insensitive and cover quoted values so JSON/YAML forms are also caught.
var redactPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)sk-[A-Za-z0-9_\-]{8,}`), // OpenAI-style keys
	// key: value / key=value creds, including quoted keys ("password":) and
	// quoted values ("x" or 'x'), so JSON/YAML forms are also caught.
	regexp.MustCompile(`(?i)(api[_-]?key|secret|password|passwd|pwd|token|access[_-]?token|refresh[_-]?token|private[_-]?key)"?\s*[:=]\s*("[^"]*"|'[^']*'|[^\s,}]+)`),
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._\-]+`), // bearer tokens
	// DSNs with embedded credentials, any common scheme, case-insensitive.
	regexp.MustCompile(`(?i)(postgres|postgresql|mysql|mongodb|redis|amqp|rediss)://[^@\s"']+@[^\s"']+`),
	regexp.MustCompile(`[A-Za-z0-9_\-]{40,}`), // long token-like blobs
}

const redactionMarker = "[REDACTED]"

// Redact removes secret-shaped content from a string before it is attached to a
// span or emitted (plan §16.3). It also strips an absolute home-directory prefix
// so user paths are not leaked. It is conservative: it prefers over-redacting to
// leaking.
func Redact(s string) string {
	out := s
	for _, re := range redactPatterns {
		out = re.ReplaceAllString(out, redactionMarker)
	}
	out = redactHome(out)
	return out
}

// homeRe matches a unix home directory prefix like /Users/<name> or /home/<name>.
var homeRe = regexp.MustCompile(`(/Users/[^/\s]+|/home/[^/\s]+)`)

func redactHome(s string) string { return homeRe.ReplaceAllString(s, "[HOME]") }

// ForbiddenKeys are span-attribute keys that must never be set (a hard denylist
// on top of value redaction). Attempting to set one is dropped by SafeAttrs.
// Keys are compared case-insensitively AND with '-'/'_' normalized, so
// "API-KEY", "api_key", "apikey" are all covered.
var ForbiddenKeys = map[string]struct{}{
	"apikey":           {},
	"password":         {},
	"passwd":           {},
	"pwd":              {},
	"secret":           {},
	"authorization":    {},
	"dbpassword":       {},
	"databaseurl":      {},
	"dsn":              {},
	"connectionstring": {},
	"token":            {},
	"accesstoken":      {},
	"refreshtoken":     {},
	"privatekey":       {},
	"cookie":           {},
	"openaiapikey":     {},
	"env":              {}, // full environment dump
}

// normalizeKey lowercases and strips '-'/'_' so denylist matching is robust to
// naming style (api-key / api_key / apikey all normalize to "apikey").
func normalizeKey(k string) string {
	k = strings.ToLower(k)
	k = strings.ReplaceAll(k, "-", "")
	k = strings.ReplaceAll(k, "_", "")
	return k
}

// Attr is a redaction-safe span attribute.
type Attr struct {
	Key   string
	Value string
}

// SafeAttrs filters a set of key/value attributes: forbidden keys are dropped
// entirely, and every remaining value is redacted. This is the single choke
// point spans go through, so a caller cannot accidentally attach a secret.
func SafeAttrs(kv map[string]string) []Attr {
	out := make([]Attr, 0, len(kv))
	for k, v := range kv {
		if _, forbidden := ForbiddenKeys[normalizeKey(k)]; forbidden {
			continue
		}
		out = append(out, Attr{Key: k, Value: Redact(v)})
	}
	return out
}
