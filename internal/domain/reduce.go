package domain

import (
	"errors"
	"fmt"
	"sort"
)

// Sentinel errors returned by Reduce / CanApply. Callers (store write-path,
// reconcile loop, tests) use errors.Is to branch on them.
var (
	// ErrIllegalTransition means the event is not a legal transition from the
	// current state (plan §6.1: illegal transitions must be rejected by a pure
	// function; the model never writes state directly).
	ErrIllegalTransition = errors.New("domain: illegal state transition")

	// ErrDuplicateSeq means two events share a seq (the per-run sequence must be
	// unique). At the store level duplicates are deduped by idempotency key; a
	// duplicate seq reaching Reduce is a hard error.
	ErrDuplicateSeq = errors.New("domain: duplicate event seq")

	// ErrSeqGap means the seq sequence is not gapless starting at 1.
	ErrSeqGap = errors.New("domain: event seq gap")

	// ErrRunIDMismatch means an event's run_id does not match the run being
	// reduced.
	ErrRunIDMismatch = errors.New("domain: event run_id mismatch")
)

// Reduce folds an event log into a State (plan §10.2, §3.3). It is a pure
// function: no wall-clock time, no randomness, no I/O, and no dependence on the
// input slice order (events are sorted by seq first, so the same *set* of
// events always yields the same State). Given the same events it always returns
// the same result — this is what makes crash recovery and event replay correct
// by construction.
//
// Behavior for the awkward cases (plan §10.3 "out-of-order / missing /
// duplicate"):
//   - out-of-order input: sorted by seq, then applied -> order-independent;
//   - missing seq (gap): ErrSeqGap;
//   - duplicate seq: ErrDuplicateSeq;
//   - illegal transition anywhere: ErrIllegalTransition.
//
// Reduce(nil) returns the deterministic initial state and no error.
func Reduce(events []Event) (State, error) {
	state := initialState()
	if len(events) == 0 {
		return state, nil
	}

	// Copy then sort by seq so the caller's slice is not mutated and the result
	// is independent of input ordering. sort.SliceStable keeps this fully
	// deterministic.
	sorted := make([]Event, len(events))
	copy(sorted, events)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Seq < sorted[j].Seq })

	expected := 1
	for _, ev := range sorted {
		switch {
		case ev.Seq < expected:
			return state, fmt.Errorf("%w: seq %d seen again (expected %d)", ErrDuplicateSeq, ev.Seq, expected)
		case ev.Seq > expected:
			return state, fmt.Errorf("%w: expected seq %d, got %d", ErrSeqGap, expected, ev.Seq)
		}
		next, err := applyEvent(state, ev)
		if err != nil {
			return state, err
		}
		state = next
		expected++
	}
	return state, nil
}

// CanApply reports whether event e is a legal transition from state s, without
// mutating anything. The store write-path and the reconcile loop call this
// before appending, so that state only ever changes through a validated event
// (plan §6.1). It returns nil if legal, or an ErrIllegalTransition-wrapped
// error otherwise.
func CanApply(s State, e Event) error {
	_, err := applyEvent(s, e)
	return err
}

// applyEvent is the single per-event transition function. It embeds the guard:
// every legal transition is written here explicitly; anything not listed is
// rejected. This is the whole state machine.
func applyEvent(s State, e Event) (State, error) {
	// Terminal states never advance (plan §6.1, §10.3).
	if s.Status.IsTerminal() {
		return s, fmt.Errorf("%w: run is terminal (%s), cannot apply %s",
			ErrIllegalTransition, s.Status, e.Type)
	}

	// run_id consistency once the run exists.
	if s.Exists && e.RunID != "" && e.RunID != s.RunID {
		return s, fmt.Errorf("%w: event run_id %q != run %q", ErrRunIDMismatch, e.RunID, s.RunID)
	}

	// Cross-cutting control events are legal from many states; handle them first.
	switch e.Type {
	case EventRunDesiredStateChanged:
		return applyDesiredStateChange(s, e)
	case EventRunCancelled:
		// Cancel is legal from any non-terminal state (terminal already handled
		// above). It is durable and moves the run to the Cancelled terminal.
		if !s.Exists {
			return s, illegal(s, e)
		}
		ns := s
		ns.Status = StateCancelled
		ns.Desired = DesiredCancelled
		ns.PrePauseStatus = StateNone
		ns.LastSeq = e.Seq
		return ns, nil
	}

	// Lifecycle transitions keyed on (current status, event type).
	switch s.Status {
	case StateNone:
		if e.Type == EventRunCreated {
			ns := State{
				Exists:     true,
				RunID:      e.RunID,
				ScenarioID: e.Payload.ScenarioID,
				SpecHash:   e.Payload.SpecHash,
				Status:     StateQueued,
				Desired:    DesiredRunning,
				LastSeq:    e.Seq,
			}
			return ns, nil
		}

	case StateQueued:
		if e.Type == EventAttemptStarted {
			return startAttempt(s, e), nil
		}

	case StateProvisioning:
		if e.Type == EventWorkspaceProvisioned {
			return withStatus(s, StateReasoning, e), nil
		}

	case StateReasoning:
		switch e.Type {
		case EventReasoningPlanned:
			return withStatus(s, StateReasoning, e), nil // self-loop, records seq
		case EventReasoningCompleted:
			ns := withStatus(s, StateVerifying, e)
			return ns, nil
		case EventToolCallPlanned:
			return withStatus(s, StateActing, e), nil
		case EventRunFailed:
			return fail(s, e), nil
		}

	case StateActing:
		switch e.Type {
		case EventToolCallCompleted:
			return withStatus(s, StateVerifying, e), nil
		case EventToolCallFailed, EventRunFailed:
			return fail(s, e), nil
		}

	case StateVerifying:
		switch e.Type {
		case EventVerificationPlanned:
			return withStatus(s, StateVerifying, e), nil
		case EventVerificationPassed:
			ns := s
			ns.Verified = true
			ns.LastSeq = e.Seq
			return ns, nil
		case EventVerificationFailed:
			return withStatus(s, StateRepairing, e), nil
		case EventRunSucceeded:
			// Integrity rule: a run can only succeed once verification has
			// passed. The reasoner cannot fabricate success.
			if !s.Verified {
				return s, fmt.Errorf("%w: RunSucceeded before VerificationPassed", ErrIllegalTransition)
			}
			return withStatus(s, StateSucceeded, e), nil
		case EventRunFailed:
			return fail(s, e), nil
		}

	case StateRepairing:
		switch e.Type {
		case EventAttemptStarted:
			return startAttempt(s, e), nil
		case EventRunFailed:
			return fail(s, e), nil
		}

	case StateWaitingApproval:
		switch e.Type {
		case EventApprovalResolved:
			return withStatus(s, StateReasoning, e), nil
		case EventRunFailed:
			return fail(s, e), nil
		}

	case StatePaused:
		// Only resume (handled in applyDesiredStateChange) or cancel (handled
		// above) may leave Paused. Any other event is illegal.
	}

	return s, illegal(s, e)
}

// applyDesiredStateChange handles Pause (Running->Paused) and Resume
// (Paused->prior status). Cancel is a dedicated event, not routed here.
func applyDesiredStateChange(s State, e Event) (State, error) {
	if !s.Exists {
		return s, illegal(s, e)
	}
	switch e.Payload.Desired {
	case DesiredPaused:
		// Pause is legal only from an active (running, non-paused, non-terminal)
		// state. Double-pause is rejected.
		if !s.Status.IsActive() {
			return s, illegal(s, e)
		}
		ns := s
		ns.PrePauseStatus = s.Status
		ns.Status = StatePaused
		ns.Desired = DesiredPaused
		ns.LastSeq = e.Seq
		return ns, nil
	case DesiredRunning:
		// Resume is legal only from Paused; it restores the exact prior status
		// so execution continues on the same path (state recovery, plan §10.5).
		if s.Status != StatePaused {
			return s, illegal(s, e)
		}
		ns := s
		ns.Status = s.PrePauseStatus
		ns.PrePauseStatus = StateNone
		ns.Desired = DesiredRunning
		ns.LastSeq = e.Seq
		return ns, nil
	default:
		return s, fmt.Errorf("%w: unsupported desired state %q (use RunCancelled to cancel)",
			ErrIllegalTransition, e.Payload.Desired)
	}
}

// startAttempt begins a new attempt: increments the attempt counter, clears the
// per-attempt Verified flag, and moves to Reasoning.
func startAttempt(s State, e Event) State {
	ns := s
	next := s.CurrentAttempt + 1
	if e.Payload.AttemptNumber > 0 {
		next = e.Payload.AttemptNumber
	}
	ns.CurrentAttempt = next
	ns.Verified = false
	ns.Status = StateReasoning
	ns.LastSeq = e.Seq
	return ns
}

// withStatus returns s with a new status and the event's seq recorded.
func withStatus(s State, to Status, e Event) State {
	ns := s
	ns.Status = to
	ns.LastSeq = e.Seq
	return ns
}

// fail moves the run to the Failed terminal, recording the reason from payload.
func fail(s State, e Event) State {
	ns := s
	ns.Status = StateFailed
	ns.FailureReason = e.Payload.Reason
	ns.LastSeq = e.Seq
	return ns
}

func illegal(s State, e Event) error {
	return fmt.Errorf("%w: cannot apply %s in state %s", ErrIllegalTransition, e.Type, s.Status)
}
