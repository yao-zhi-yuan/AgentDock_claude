package domain

import (
	"testing"
)

// §10.3.8 — the same logical action always carries the same action_id. Decide
// is called many times on the same state; the id must be identical every time,
// and must equal the pure ActionID() derivation.
func TestDecideActionIDIsStable(t *testing.T) {
	s := State{Exists: true, RunID: testRun, Status: StateReasoning, CurrentAttempt: 1}
	first := Decide(s)
	if first.Kind != CmdReason {
		t.Fatalf("Decide(Reasoning).Kind = %s, want Reason", first.Kind)
	}
	want := ActionID(testRun, 1, CmdReason)
	if first.ActionID != want {
		t.Fatalf("action id = %q, want %q", first.ActionID, want)
	}
	for i := 0; i < 1000; i++ {
		got := Decide(s)
		if got != first {
			t.Fatalf("Decide iteration %d = %+v, want %+v", i, got, first)
		}
	}
}

// §10.3.8 — different logical actions get different, stable ids; same action in
// the same attempt collides by design (idempotency anchor).
func TestActionIDDistinctPerKindAndAttempt(t *testing.T) {
	a1 := ActionID(testRun, 1, CmdReason)
	a2 := ActionID(testRun, 1, CmdVerify)
	a3 := ActionID(testRun, 2, CmdReason)
	if a1 == a2 {
		t.Fatalf("Reason and Verify share id %q", a1)
	}
	if a1 == a3 {
		t.Fatalf("attempt 1 and 2 Reason share id %q", a1)
	}
	if a1 != ActionID(testRun, 1, CmdReason) {
		t.Fatalf("ActionID not pure/stable")
	}
}

// Decide walks the happy path: Queued->StartAttempt, Reasoning->Reason,
// Verifying(unverified)->Verify, Verifying(verified)->Complete.
func TestDecideHappyPathProgression(t *testing.T) {
	cases := []struct {
		name string
		s    State
		want CommandKind
	}{
		{"queued", State{Exists: true, RunID: testRun, Status: StateQueued}, CmdStartAttempt},
		{"reasoning", State{Exists: true, RunID: testRun, Status: StateReasoning, CurrentAttempt: 1}, CmdReason},
		{"verifying-unverified", State{Exists: true, RunID: testRun, Status: StateVerifying, CurrentAttempt: 1}, CmdVerify},
		{"verifying-verified", State{Exists: true, RunID: testRun, Status: StateVerifying, CurrentAttempt: 1, Verified: true}, CmdComplete},
	}
	for _, tc := range cases {
		if got := Decide(tc.s).Kind; got != tc.want {
			t.Fatalf("%s: Decide = %s, want %s", tc.name, got, tc.want)
		}
	}
}

// §10.3.5 & §10.4.3 — a paused run produces no command (CmdNone, no action id).
func TestDecidePausedProducesNoCommand(t *testing.T) {
	paused := State{Exists: true, RunID: testRun, Status: StatePaused, PrePauseStatus: StateReasoning, CurrentAttempt: 1}
	for i := 0; i < 10; i++ {
		cmd := Decide(paused)
		if cmd.Kind != CmdNone {
			t.Fatalf("reconcile #%d on paused run produced %s, want None", i+1, cmd.Kind)
		}
		if cmd.ActionID != "" {
			t.Fatalf("reconcile #%d on paused run has action id %q, want empty", i+1, cmd.ActionID)
		}
	}
}

// §10.3.7 — a terminal (cancelled/succeeded/failed) run produces no command.
func TestDecideTerminalProducesNoCommand(t *testing.T) {
	for _, st := range []Status{StateCancelled, StateSucceeded, StateFailed} {
		cmd := Decide(State{Exists: true, RunID: testRun, Status: st})
		if cmd.Kind != CmdNone {
			t.Fatalf("Decide(%s) = %s, want None", st, cmd.Kind)
		}
	}
}

// Decide on a non-existent run is a no-op.
func TestDecideNoRunProducesNone(t *testing.T) {
	if cmd := Decide(initialState()); cmd.Kind != CmdNone {
		t.Fatalf("Decide(initial) = %s, want None", cmd.Kind)
	}
}

// §10.3.5 — Pause after progress: the run enters Paused and Decide yields no
// action; the pre-pause status is preserved for resume.
func TestPauseThenNoNewAction(t *testing.T) {
	events := []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated},
		{RunID: testRun, Seq: 2, Type: EventAttemptStarted},
		{RunID: testRun, Seq: 3, Type: EventRunDesiredStateChanged, Payload: Payload{Desired: DesiredPaused}},
	}
	s, err := Reduce(events)
	if err != nil {
		t.Fatalf("Reduce error = %v", err)
	}
	if s.Status != StatePaused {
		t.Fatalf("status = %s, want Paused", s.Status)
	}
	if s.PrePauseStatus != StateReasoning {
		t.Fatalf("PrePauseStatus = %s, want Reasoning", s.PrePauseStatus)
	}
	if Decide(s).Kind != CmdNone {
		t.Fatalf("Decide(paused) produced a command")
	}
}

// §10.3.6 — Resume continues the original path: status is restored to exactly
// the pre-pause status and Decide resumes the same command it would have made.
func TestResumeContinuesOriginalPath(t *testing.T) {
	events := []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated},
		{RunID: testRun, Seq: 2, Type: EventAttemptStarted},
		{RunID: testRun, Seq: 3, Type: EventRunDesiredStateChanged, Payload: Payload{Desired: DesiredPaused}},
		{RunID: testRun, Seq: 4, Type: EventRunDesiredStateChanged, Payload: Payload{Desired: DesiredRunning}},
	}
	s, err := Reduce(events)
	if err != nil {
		t.Fatalf("Reduce error = %v", err)
	}
	if s.Status != StateReasoning {
		t.Fatalf("resumed status = %s, want Reasoning", s.Status)
	}
	if s.Desired != DesiredRunning {
		t.Fatalf("resumed desired = %s, want Running", s.Desired)
	}
	if s.PrePauseStatus != StateNone {
		t.Fatalf("PrePauseStatus after resume = %s, want cleared", s.PrePauseStatus)
	}
	if got := Decide(s).Kind; got != CmdReason {
		t.Fatalf("Decide(resumed) = %s, want Reason (same path)", got)
	}
}

// Double-pause is illegal.
func TestDoublePauseRejected(t *testing.T) {
	events := []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated},
		{RunID: testRun, Seq: 2, Type: EventRunDesiredStateChanged, Payload: Payload{Desired: DesiredPaused}},
		{RunID: testRun, Seq: 3, Type: EventRunDesiredStateChanged, Payload: Payload{Desired: DesiredPaused}},
	}
	if _, err := Reduce(events); err == nil {
		t.Fatalf("double pause accepted, want rejection")
	}
}

// Resume without a prior pause is illegal.
func TestResumeWithoutPauseRejected(t *testing.T) {
	events := []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated},
		{RunID: testRun, Seq: 2, Type: EventRunDesiredStateChanged, Payload: Payload{Desired: DesiredRunning}},
	}
	if _, err := Reduce(events); err == nil {
		t.Fatalf("resume without pause accepted, want rejection")
	}
}

// §10.3.7 — Cancel stops the run: it becomes terminal and Decide yields nothing.
func TestCancelStops(t *testing.T) {
	events := []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated},
		{RunID: testRun, Seq: 2, Type: EventAttemptStarted},
		{RunID: testRun, Seq: 3, Type: EventRunCancelled},
	}
	s, err := Reduce(events)
	if err != nil {
		t.Fatalf("Reduce error = %v", err)
	}
	if s.Status != StateCancelled {
		t.Fatalf("status = %s, want Cancelled", s.Status)
	}
	if !s.Status.IsTerminal() {
		t.Fatalf("Cancelled not terminal")
	}
	if Decide(s).Kind != CmdNone {
		t.Fatalf("Decide(cancelled) produced a command")
	}
	// Further events are rejected.
	if err := CanApply(s, Event{RunID: testRun, Seq: 4, Type: EventReasoningCompleted}); err == nil {
		t.Fatalf("event after cancel accepted, want rejection")
	}
}

// Cancel is legal even from Paused.
func TestCancelFromPaused(t *testing.T) {
	events := []Event{
		{RunID: testRun, Seq: 1, Type: EventRunCreated},
		{RunID: testRun, Seq: 2, Type: EventRunDesiredStateChanged, Payload: Payload{Desired: DesiredPaused}},
		{RunID: testRun, Seq: 3, Type: EventRunCancelled},
	}
	s, err := Reduce(events)
	if err != nil {
		t.Fatalf("Reduce error = %v", err)
	}
	if s.Status != StateCancelled {
		t.Fatalf("status = %s, want Cancelled", s.Status)
	}
}
