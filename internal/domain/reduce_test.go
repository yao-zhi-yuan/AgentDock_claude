package domain

import (
	"errors"
	"reflect"
	"testing"
)

const testRun = "run-1"

// happyPathEvents returns the canonical create->succeeded event log used by the
// demo (plan §10.5): RunCreated, AttemptStarted, ReasoningCompleted,
// VerificationPassed, RunSucceeded. Seqs are gapless from 1.
func happyPathEvents() []Event {
	return []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated, Payload: Payload{ScenarioID: "demo", SpecHash: "hash-abc"}},
		{RunID: testRun, Seq: 2, Type: EventAttemptStarted, Payload: Payload{AttemptNumber: 1}},
		{RunID: testRun, Seq: 3, Type: EventReasoningCompleted, Payload: Payload{ReasoningSummary: "ok"}},
		{RunID: testRun, Seq: 4, Type: EventVerificationPassed},
		{RunID: testRun, Seq: 5, Type: EventRunSucceeded},
	}
}

// §10.3.1 — empty events yield the initial state.
func TestReduceEmptyIsInitialState(t *testing.T) {
	got, err := Reduce(nil)
	if err != nil {
		t.Fatalf("Reduce(nil) error = %v, want nil", err)
	}
	want := State{Exists: false, Status: StateNone, Desired: DesiredRunning}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Reduce(nil) = %+v, want %+v", got, want)
	}
	if got.Status != StateNone {
		t.Fatalf("initial status = %q, want empty StateNone", got.Status)
	}

	got2, err := Reduce([]Event{})
	if err != nil {
		t.Fatalf("Reduce([]) error = %v", err)
	}
	if !reflect.DeepEqual(got, got2) {
		t.Fatalf("Reduce(nil) and Reduce([]) differ: %+v vs %+v", got, got2)
	}
}

// §10.3.2 & §10.3.10 — reducing the same sequence repeatedly yields identical
// results (determinism). Runs many iterations; any hidden clock/rand/map-order
// dependence would eventually diverge.
func TestReduceIsDeterministic(t *testing.T) {
	events := happyPathEvents()
	first, err := Reduce(events)
	if err != nil {
		t.Fatalf("Reduce error = %v", err)
	}
	for i := 0; i < 1000; i++ {
		got, err := Reduce(events)
		if err != nil {
			t.Fatalf("Reduce iteration %d error = %v", i, err)
		}
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("Reduce iteration %d diverged:\n got=%+v\nwant=%+v", i, got, first)
		}
	}
	if first.Status != StateSucceeded {
		t.Fatalf("happy path final status = %q, want Succeeded", first.Status)
	}
	if !first.Verified {
		t.Fatalf("happy path Verified = false, want true")
	}
}

// §10.3.9 — out-of-order input is order-independent (Reduce sorts by seq).
func TestReduceOutOfOrderIsOrderIndependent(t *testing.T) {
	sortedResult, err := Reduce(happyPathEvents())
	if err != nil {
		t.Fatalf("Reduce(sorted) error = %v", err)
	}

	reversed := happyPathEvents()
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	got, err := Reduce(reversed)
	if err != nil {
		t.Fatalf("Reduce(reversed) error = %v", err)
	}
	if !reflect.DeepEqual(got, sortedResult) {
		t.Fatalf("reversed input diverged:\n got=%+v\nwant=%+v", got, sortedResult)
	}
}

// §10.3.9 — a missing seq (gap) is an explicit error, not silently absorbed.
func TestReduceMissingSeqRejected(t *testing.T) {
	events := happyPathEvents()
	// Drop seq 3 -> gap between 2 and 4.
	gapped := []Event{events[0], events[1], events[3], events[4]}
	_, err := Reduce(gapped)
	if !errors.Is(err, ErrSeqGap) {
		t.Fatalf("Reduce(gapped) error = %v, want ErrSeqGap", err)
	}
}

// §10.3.9 — a duplicate seq is an explicit error.
func TestReduceDuplicateSeqRejected(t *testing.T) {
	events := happyPathEvents()
	dup := append([]Event{}, events...)
	dup = append(dup, Event{RunID: testRun, Seq: 2, Type: EventReasoningCompleted})
	_, err := Reduce(dup)
	if !errors.Is(err, ErrDuplicateSeq) {
		t.Fatalf("Reduce(dup) error = %v, want ErrDuplicateSeq", err)
	}
}

// §10.3.3 — an illegal event order is rejected by the guard.
func TestReduceIllegalOrderRejected(t *testing.T) {
	// ReasoningCompleted before any AttemptStarted: from Queued this is illegal.
	events := []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated},
		{RunID: testRun, Seq: 2, Type: EventReasoningCompleted},
	}
	_, err := Reduce(events)
	if !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("Reduce(illegal) error = %v, want ErrIllegalTransition", err)
	}
}

// §10.3.4 — terminal states never advance.
func TestReduceTerminalCannotAdvance(t *testing.T) {
	terminals := []Status{StateSucceeded, StateFailed, StateCancelled}
	for _, term := range terminals {
		s := State{Exists: true, RunID: testRun, Status: term}
		err := CanApply(s, Event{RunID: testRun, Seq: 99, Type: EventAttemptStarted})
		if !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("CanApply(AttemptStarted) from %s = %v, want ErrIllegalTransition", term, err)
		}
	}
}

// §10.4.1 — manually constructing Succeeded -> Acting must fail. Acting is
// entered via ToolCallPlanned; from a Succeeded run any event is illegal.
func TestSucceededToActingRejected(t *testing.T) {
	succeeded := State{Exists: true, RunID: testRun, Status: StateSucceeded, Verified: true}
	err := CanApply(succeeded, Event{RunID: testRun, Seq: 6, Type: EventToolCallPlanned})
	if !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("Succeeded -> Acting = %v, want ErrIllegalTransition", err)
	}
}

// Integrity: RunSucceeded before VerificationPassed must be rejected — success
// cannot be fabricated without verification (plan state-machine.md).
func TestSucceedRequiresVerification(t *testing.T) {
	// Drive to Verifying but skip VerificationPassed.
	events := []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated},
		{RunID: testRun, Seq: 2, Type: EventAttemptStarted},
		{RunID: testRun, Seq: 3, Type: EventReasoningCompleted},
		{RunID: testRun, Seq: 4, Type: EventRunSucceeded},
	}
	_, err := Reduce(events)
	if !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("RunSucceeded without VerificationPassed = %v, want ErrIllegalTransition", err)
	}
}

// run_id mismatch is rejected once the run exists.
func TestReduceRunIDMismatchRejected(t *testing.T) {
	events := []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated},
		{RunID: "other-run", Seq: 2, Type: EventAttemptStarted},
	}
	_, err := Reduce(events)
	if !errors.Is(err, ErrRunIDMismatch) {
		t.Fatalf("run_id mismatch = %v, want ErrRunIDMismatch", err)
	}
}
