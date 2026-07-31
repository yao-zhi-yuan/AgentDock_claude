package telemetry

// Observer bridges the controller's reconcile-path telemetry callbacks to the
// Metrics registry, so real runs populate the §16.4 metrics. It structurally
// satisfies controller.Observer WITHOUT telemetry importing controller (Go
// interfaces are satisfied structurally), keeping the dependency direction
// clean: the controller depends on nothing here; the wiring code (cmd/) hands
// this to WithObserver.
type Observer struct {
	m *Metrics
}

// NewObserver wraps a Metrics registry as a controller observer.
func NewObserver(m *Metrics) *Observer { return &Observer{m: m} }

// OnReconcile records one reconcile cycle.
func (o *Observer) OnReconcile(_ string) { o.m.IncReconcile() }

// OnVerification records a verification pass/fail.
func (o *Observer) OnVerification(_ string, passed bool) {
	if passed {
		o.m.IncVerifyPass()
	} else {
		o.m.IncVerifyFail()
	}
}

// OnRepairRound records a repair round.
func (o *Observer) OnRepairRound(_ string) { o.m.IncRepairRound() }

// OnRunState records a terminal run-state transition.
func (o *Observer) OnRunState(_ string, state string) { o.m.IncRunState(state) }
