package telemetry

import (
	"context"
	"sync"
)

// Metrics holds the harness's required counters/gauges (plan §16.4). To keep the
// MVP hermetic and collector-free, this is a simple in-process registry with
// atomic-safe counters; it can be bridged to an OTel meter for export, but the
// default demo/CI path needs no external system. Every metric the plan lists is
// represented so the "what proves the harness works" story is concrete.
type Metrics struct {
	mu sync.Mutex

	RunsByState        map[string]int64 // run count by terminal/observed state
	RunDurationsMillis []int64          // per-run durations
	ReconcileCount     int64
	RepairRounds       int64
	ToolCalls          int64
	ToolErrors         int64
	TokenUsage         int64
	LeaseTakeovers     int64
	PolicyDenials      int64
	VerificationPass   int64
	VerificationFail   int64
	ReplayDivergences  int64
}

// NewMetrics returns a zeroed registry.
func NewMetrics() *Metrics {
	return &Metrics{RunsByState: map[string]int64{}}
}

func (m *Metrics) IncRunState(state string) { m.mu.Lock(); m.RunsByState[state]++; m.mu.Unlock() }
func (m *Metrics) ObserveRunDuration(ms int64) {
	m.mu.Lock()
	m.RunDurationsMillis = append(m.RunDurationsMillis, ms)
	m.mu.Unlock()
}
func (m *Metrics) IncReconcile()        { m.add(&m.ReconcileCount, 1) }
func (m *Metrics) IncRepairRound()      { m.add(&m.RepairRounds, 1) }
func (m *Metrics) IncToolCall()         { m.add(&m.ToolCalls, 1) }
func (m *Metrics) IncToolError()        { m.add(&m.ToolErrors, 1) }
func (m *Metrics) AddTokens(n int64)    { m.add(&m.TokenUsage, n) }
func (m *Metrics) IncLeaseTakeover()    { m.add(&m.LeaseTakeovers, 1) }
func (m *Metrics) IncPolicyDenial()     { m.add(&m.PolicyDenials, 1) }
func (m *Metrics) IncVerifyPass()       { m.add(&m.VerificationPass, 1) }
func (m *Metrics) IncVerifyFail()       { m.add(&m.VerificationFail, 1) }
func (m *Metrics) IncReplayDivergence() { m.add(&m.ReplayDivergences, 1) }

func (m *Metrics) add(p *int64, n int64) {
	m.mu.Lock()
	*p += n
	m.mu.Unlock()
}

// MetricsSnapshot is a lock-free copy of the metrics for reporting/assertions.
type MetricsSnapshot struct {
	RunsByState        map[string]int64
	RunDurationsMillis []int64
	ReconcileCount     int64
	RepairRounds       int64
	ToolCalls          int64
	ToolErrors         int64
	TokenUsage         int64
	LeaseTakeovers     int64
	PolicyDenials      int64
	VerificationPass   int64
	VerificationFail   int64
	ReplayDivergences  int64
}

// Snapshot returns a consistent, lock-free copy for reporting/assertions.
func (m *Metrics) Snapshot() MetricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := MetricsSnapshot{
		RunsByState:        map[string]int64{},
		RunDurationsMillis: append([]int64(nil), m.RunDurationsMillis...),
		ReconcileCount:     m.ReconcileCount,
		RepairRounds:       m.RepairRounds,
		ToolCalls:          m.ToolCalls,
		ToolErrors:         m.ToolErrors,
		TokenUsage:         m.TokenUsage,
		LeaseTakeovers:     m.LeaseTakeovers,
		PolicyDenials:      m.PolicyDenials,
		VerificationPass:   m.VerificationPass,
		VerificationFail:   m.VerificationFail,
		ReplayDivergences:  m.ReplayDivergences,
	}
	for k, v := range m.RunsByState {
		cp.RunsByState[k] = v
	}
	return cp
}

// noopContext is a tiny helper so callers can thread a context without importing
// context in every metric call site; kept unexported.
var _ = context.Background
