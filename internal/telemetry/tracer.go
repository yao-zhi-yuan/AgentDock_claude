package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// Tracer wraps an OTel TracerProvider backed by an in-memory span recorder, so
// the harness produces a real OTel trace (plan §16.3 span hierarchy) with NO
// collector required for tests/demo. A production setup swaps the recorder for
// an OTLP exporter to a collector/Jaeger; the span-building API is identical.
type Tracer struct {
	tp       *trace.TracerProvider
	recorder *tracetest.SpanRecorder
	tracer   oteltrace.Tracer
}

// NewTracer builds an in-memory tracer. Callers Close it to flush.
func NewTracer() *Tracer {
	rec := tracetest.NewSpanRecorder()
	tp := trace.NewTracerProvider(trace.WithSpanProcessor(rec))
	return &Tracer{tp: tp, recorder: rec, tracer: tp.Tracer("agentdock")}
}

// Start begins a span with redaction-safe attributes. Every attribute value is
// redacted and forbidden keys are dropped (the single choke point, so a secret
// cannot reach a span). Returns the child context and an end func.
func (t *Tracer) Start(ctx context.Context, name string, attrs map[string]string) (context.Context, func()) {
	ctx, span := t.tracer.Start(ctx, name)
	for _, a := range SafeAttrs(attrs) {
		span.SetAttributes(attrKV(a))
	}
	return ctx, func() { span.End() }
}

// Spans returns the recorded spans (for assertions/audit-timeline building).
func (t *Tracer) Spans() []trace.ReadOnlySpan {
	return t.recorder.Ended()
}

// Close flushes and shuts down the provider.
func (t *Tracer) Close(ctx context.Context) error { return t.tp.Shutdown(ctx) }
