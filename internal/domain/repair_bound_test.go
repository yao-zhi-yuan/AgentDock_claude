package domain

import "testing"

// Decide must bound repair on the authoritative path: once a repairing run has
// used its budget (CurrentAttempt > MaxRepairRounds), Decide returns CmdFail
// instead of endlessly starting new attempts (plan §15.2/§15.5). Without this,
// a persistently-failing verifier would loop forever.
func TestDecideBoundsRepair(t *testing.T) {
	// Under the bound: repairing schedules another attempt.
	under := State{Exists: true, RunID: "r", Status: StateRepairing, Desired: DesiredRunning, CurrentAttempt: 1}
	if cmd := Decide(under); cmd.Kind != CmdStartAttempt {
		t.Fatalf("under bound: got %s, want StartAttempt", cmd.Kind)
	}

	// At/over the bound: repairing must fail, not loop.
	over := State{Exists: true, RunID: "r", Status: StateRepairing, Desired: DesiredRunning, CurrentAttempt: MaxRepairRounds + 1}
	if cmd := Decide(over); cmd.Kind != CmdFail {
		t.Fatalf("over bound (attempt %d): got %s, want Fail", over.CurrentAttempt, cmd.Kind)
	}
}

// The bound is stable/deterministic and the action id is scoped so re-deciding
// after a crash yields the same command.
func TestDecideFailActionIDStable(t *testing.T) {
	s := State{Exists: true, RunID: "r", Status: StateRepairing, Desired: DesiredRunning, CurrentAttempt: MaxRepairRounds + 1}
	a := Decide(s)
	b := Decide(s)
	if a.ActionID != b.ActionID || a.Kind != CmdFail {
		t.Fatalf("CmdFail action id not stable: %q vs %q", a.ActionID, b.ActionID)
	}
}
