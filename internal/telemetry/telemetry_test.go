package telemetry

import (
	"context"
	"strings"
	"testing"
)

// Redact removes every forbidden secret shape (plan §16.3).
func TestRedactSecrets(t *testing.T) {
	cases := []string{
		"my key is sk-ABCDEF0123456789",
		"api_key=supersecretvalue",
		"Authorization: Bearer abc.def.ghi",
		"dsn postgres://user:pass@host:5432/db",
		"blob AKIA1234567890ABCDEF1234567890ABCDEF1234",
	}
	for _, in := range cases {
		out := Redact(in)
		if strings.Contains(out, "sk-ABCDEF") || strings.Contains(out, "supersecretvalue") ||
			strings.Contains(out, "abc.def.ghi") || strings.Contains(out, "user:pass") {
			t.Fatalf("secret leaked through redaction: %q -> %q", in, out)
		}
		if !strings.Contains(out, redactionMarker) {
			t.Fatalf("expected a redaction marker in %q", out)
		}
	}
}

// Review-driven: DSN scheme variants, case, and quoted credential values must
// all be redacted (the bypasses an independent review found).
func TestRedactDSNAndQuotedCredsBypasses(t *testing.T) {
	leaky := map[string]string{
		"postgresql scheme": "database_url=postgresql://u:p@h/db",
		"case-insensitive":  "Postgres://u:sekret@h/db",
		"mysql scheme":      "mysql://root:toor@h/db",
		"quoted json pw":    `{"password":"hunter2secret"}`,
		"quoted yaml pw":    `password: "hunter2secret"`,
		"single-quoted":     "token: 'abc123secretval'",
	}
	for name, in := range leaky {
		out := Redact(in)
		for _, secret := range []string{"sekret", "toor", "hunter2secret", "abc123secretval", "u:p@h"} {
			if strings.Contains(out, secret) {
				t.Fatalf("%s: secret %q leaked: %q -> %q", name, secret, in, out)
			}
		}
	}
}

// Home directory prefixes are stripped so user paths do not leak.
func TestRedactHome(t *testing.T) {
	if out := Redact("/Users/alice/secret/file"); strings.Contains(out, "alice") {
		t.Fatalf("home dir leaked: %q", out)
	}
	if out := Redact("/home/bob/x"); strings.Contains(out, "bob") {
		t.Fatalf("home dir leaked: %q", out)
	}
}

// A clean string is unchanged.
func TestRedactCleanUnchanged(t *testing.T) {
	in := "reconcile run r-1 attempt 2 status Verifying"
	if out := Redact(in); out != in {
		t.Fatalf("clean string altered: %q -> %q", in, out)
	}
}

// SafeAttrs drops forbidden keys entirely and redacts remaining values.
func TestSafeAttrsDropsForbiddenKeys(t *testing.T) {
	attrs := SafeAttrs(map[string]string{
		"api_key":  "sk-xxxxxxxxxxxx",
		"password": "hunter2",
		"run_id":   "r-1",
		"prompt":   "fix the bug; token=abcdef0123456789abcdef",
	})
	for _, a := range attrs {
		if a.Key == "api_key" || a.Key == "password" {
			t.Fatalf("forbidden key %q was not dropped", a.Key)
		}
		if strings.Contains(a.Value, "abcdef0123456789abcdef") {
			t.Fatalf("secret leaked in attr value: %q", a.Value)
		}
	}
	// run_id survives.
	found := false
	for _, a := range attrs {
		if a.Key == "run_id" && a.Value == "r-1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("benign run_id attribute was dropped")
	}
}

// The tracer records a span hierarchy and never leaks a secret attribute
// (plan §16.3 span structure + no-secret rule).
func TestTracerRecordsSpansAndRedacts(t *testing.T) {
	ctx := context.Background()
	tr := NewTracer()
	defer tr.Close(ctx)

	runCtx, endRun := tr.Start(ctx, "Run", map[string]string{"run_id": "r-1", "api_key": "sk-should-drop"})
	reasonCtx, endReason := tr.Start(runCtx, "Reasoning", map[string]string{"prompt": "token=deadbeefdeadbeefdeadbeef00"})
	_, endTool := tr.Start(reasonCtx, "ToolCall", map[string]string{"tool": "repo.read"})
	endTool()
	endReason()
	endRun()

	spans := tr.Spans()
	if len(spans) != 3 {
		t.Fatalf("expected 3 spans, got %d", len(spans))
	}
	// Span parent/child relationships must be correct (plan §16.3 hierarchy):
	// find Run (root) and assert ToolCall's ancestry chains up to it.
	byName := map[string]int{}
	for i, s := range spans {
		byName[s.Name()] = i
	}
	run := spans[byName["Run"]]
	reasoning := spans[byName["Reasoning"]]
	toolcall := spans[byName["ToolCall"]]
	if run.Parent().IsValid() {
		t.Fatalf("Run should be a root span (no valid parent)")
	}
	if reasoning.Parent().SpanID() != run.SpanContext().SpanID() {
		t.Fatalf("Reasoning parent should be Run")
	}
	if toolcall.Parent().SpanID() != reasoning.SpanContext().SpanID() {
		t.Fatalf("ToolCall parent should be Reasoning")
	}
	for _, s := range spans {
		for _, a := range s.Attributes() {
			v := a.Value.AsString()
			if strings.Contains(v, "sk-should-drop") || strings.Contains(v, "deadbeefdeadbeef") {
				t.Fatalf("span %q leaked a secret attribute: %s=%s", s.Name(), a.Key, v)
			}
			if string(a.Key) == "api_key" {
				t.Fatalf("forbidden key present on span %q", s.Name())
			}
		}
	}
}

// Metrics counters accumulate and snapshot consistently.
func TestMetricsCounters(t *testing.T) {
	m := NewMetrics()
	m.IncToolCall()
	m.IncToolCall()
	m.IncToolError()
	m.IncLeaseTakeover()
	m.IncVerifyFail()
	m.IncReplayDivergence()
	m.IncRunState("Succeeded")
	m.AddTokens(350)

	s := m.Snapshot()
	if s.ToolCalls != 2 || s.ToolErrors != 1 || s.LeaseTakeovers != 1 ||
		s.VerificationFail != 1 || s.ReplayDivergences != 1 || s.TokenUsage != 350 {
		t.Fatalf("unexpected metrics snapshot: %+v", s)
	}
	if s.RunsByState["Succeeded"] != 1 {
		t.Fatalf("run-state counter wrong: %+v", s.RunsByState)
	}
}
