package telemetry

import "go.opentelemetry.io/otel/attribute"

// attrKV converts a redaction-safe Attr into an OTel key/value. Both key and
// value have already passed SafeAttrs (forbidden keys dropped, value redacted),
// so this is a pure conversion.
func attrKV(a Attr) attribute.KeyValue {
	return attribute.String(a.Key, a.Value)
}
