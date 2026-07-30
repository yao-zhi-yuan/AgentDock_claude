// Package domain holds the pure, deterministic state machine for a Run.
//
// Design rules (plan §3.3, §10.3):
//   - The event log is authoritative. State is a pure projection of events:
//     Reduce(events) -> State.
//   - Reduce/Decide/guard use NO wall-clock time, NO randomness, NO network,
//     and NO map-iteration-order dependence. Given the same events they always
//     produce the same state and the same command (including the same action_id).
//   - State is never written directly. It only changes by appending an Event and
//     re-Reducing. A pure guard rejects illegal transitions.
//
// This package imports only the standard library. It has no knowledge of the
// store, the reasoner, Eino, Docker, or PostgreSQL.
package domain

// Status is the observed lifecycle state of a Run (plan §6.1). All eleven
// states are defined here even though phase 1's fake loop only traverses a
// subset; the enum is the frozen contract, the traversed subset is an
// implementation detail of the current phase.
type Status string

const (
	// StateNone is the initial state of an empty event log: the run does not
	// exist yet. Reduce(nil) yields this.
	StateNone Status = ""

	StateQueued          Status = "Queued"
	StateProvisioning    Status = "Provisioning"
	StateReasoning       Status = "Reasoning"
	StateActing          Status = "Acting"
	StateVerifying       Status = "Verifying"
	StateRepairing       Status = "Repairing"
	StateWaitingApproval Status = "WaitingApproval"
	StatePaused          Status = "Paused"

	// Terminal states (plan §6.1). Once terminal a run cannot advance.
	StateSucceeded Status = "Succeeded"
	StateFailed    Status = "Failed"
	StateCancelled Status = "Cancelled"
)

// IsTerminal reports whether the status is one of the three terminal states.
func (s Status) IsTerminal() bool {
	switch s {
	case StateSucceeded, StateFailed, StateCancelled:
		return true
	default:
		return false
	}
}

// IsActive reports whether the run exists and is neither terminal nor paused,
// i.e. a state from which the reconcile loop may produce work.
func (s Status) IsActive() bool {
	return s != StateNone && s != StatePaused && !s.IsTerminal()
}

// DesiredState is the operator's intent for a run, decoupled from the observed
// Status (plan §6.2 desired_state vs observed_state). Pause/Resume/Cancel are
// expressed as desired-state changes carried by RunDesiredStateChanged events,
// never as in-memory flags — so they are durable and cross-process.
type DesiredState string

const (
	DesiredRunning   DesiredState = "Running"
	DesiredPaused    DesiredState = "Paused"
	DesiredCancelled DesiredState = "Cancelled"
)

// State is the full reduced projection of a run's event log. It is a plain
// value type: comparing two States for equality (reflect.DeepEqual) is how the
// determinism tests assert Reduce is pure.
type State struct {
	// Exists is false only for the initial (empty-log) state.
	Exists bool

	RunID      string
	ScenarioID string
	SpecHash   string

	// Status is the observed lifecycle state.
	Status Status
	// Desired is the operator intent (Running/Paused/Cancelled).
	Desired DesiredState

	// PrePauseStatus records the status a run was in when it was paused, so
	// Resume can restore the exact prior status (state recovery, plan §10.5).
	PrePauseStatus Status

	// CurrentAttempt is the 1-based attempt number; 0 before the first attempt.
	CurrentAttempt int

	// Verified is true once the current attempt's verification has passed. It is
	// what lets Decide choose Complete over Verify. Reset when a new attempt
	// starts.
	Verified bool

	// LastSeq is the seq of the most recently applied event (0 for empty log).
	LastSeq int

	// FailureReason, when non-empty, explains a transition into Failed.
	FailureReason string
}

// initialState is the deterministic result of reducing an empty event log
// (plan §10.3 "empty events yield the initial state").
func initialState() State {
	return State{
		Exists:  false,
		Status:  StateNone,
		Desired: DesiredRunning,
	}
}
