// Package audit records structured security-relevant events — every policy
// denial, output truncation, timeout kill, and sandbox lifecycle step (plan
// §13.6 "every refusal has an audit event"). Records are deterministic values
// (no wall clock inside the record unless the caller injects one) so tests can
// assert exactly what was audited.
package audit

import "sync"

// Kind classifies an audit record.
type Kind string

const (
	KindPolicyDenied     Kind = "policy_denied"
	KindPathTraversal    Kind = "path_traversal_blocked"
	KindNetworkDenied    Kind = "network_denied"
	KindOutputTruncated  Kind = "output_truncated"
	KindCommandTimeout   Kind = "command_timeout"
	KindSandboxCreated   Kind = "sandbox_created"
	KindSandboxDestroyed Kind = "sandbox_destroyed"
	KindToolRejected     Kind = "tool_rejected"
)

// Record is one audit entry. Fields are intentionally simple strings so records
// serialize cleanly and never carry secrets: callers must not put credentials in
// Subject/Detail (enforced by convention + the telemetry redaction in phase 7).
type Record struct {
	Kind    Kind
	RunID   string
	Tool    string
	Subject string // the resource/path/action the record concerns
	Detail  string // human-readable reason (no secrets)
}

// Sink receives audit records. Implementations must be safe for concurrent use.
type Sink interface {
	Emit(r Record)
}

// MemSink is an in-memory Sink for tests and the demo: it retains all records in
// order so assertions can verify a denial was actually audited.
type MemSink struct {
	mu      sync.Mutex
	records []Record
}

// NewMemSink returns an empty in-memory sink.
func NewMemSink() *MemSink { return &MemSink{} }

// Emit implements Sink.
func (m *MemSink) Emit(r Record) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records = append(m.records, r)
}

// Records returns a copy of all emitted records in order.
func (m *MemSink) Records() []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Record, len(m.records))
	copy(out, m.records)
	return out
}

// Count returns how many records of a kind were emitted.
func (m *MemSink) Count(k Kind) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.records {
		if r.Kind == k {
			n++
		}
	}
	return n
}

// Has reports whether any record of the given kind was emitted.
func (m *MemSink) Has(k Kind) bool { return m.Count(k) > 0 }
