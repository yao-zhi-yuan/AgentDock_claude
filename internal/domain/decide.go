package domain

import "fmt"

// CommandKind is the type of the single next action the reconcile loop should
// take. Decide returns exactly one command per cycle (plan §3.3 "Decide one
// action").
type CommandKind string

const (
	// CmdNone means "do nothing this cycle": the run is paused, terminal, or
	// otherwise has no legal side-effecting work. It carries no action_id and
	// must never cause a side effect (plan §10.4 pause invariant).
	CmdNone CommandKind = "None"

	CmdStartAttempt CommandKind = "StartAttempt"
	CmdReason       CommandKind = "Reason"
	CmdVerify       CommandKind = "Verify"
	CmdComplete     CommandKind = "Complete"
	// CmdFail terminates a run that has exhausted its bounded-repair budget
	// (plan §15.2/§15.5): the reconcile loop turns it into a RunFailed event.
	CmdFail CommandKind = "Fail"
)

// MaxRepairRounds is the default bound on repair attempts on the authoritative
// reconcile path (plan §15.2 default 3). A run makes an initial attempt plus at
// most this many repair attempts; beyond that Decide returns CmdFail. It is a
// domain constant (not injected) so Decide stays a pure function of State.
const MaxRepairRounds = 3

// Command is the decider's output: the one action to perform next, plus the
// stable action_id it must be recorded under. For a given logical action the
// action_id is ALWAYS the same value (plan §3.4, §10.3) — it is derived purely
// from run_id, attempt number and the command kind, so re-deciding after a crash
// yields the identical id and the append is idempotent.
type Command struct {
	Kind     CommandKind
	ActionID string
	RunID    string
	// Attempt is the attempt this command belongs to (0 for CmdStartAttempt of
	// the first attempt / for CmdNone).
	Attempt int
}

// Decide chooses the single next command for a state (plan §10.2). It is a pure
// function of the state: same state -> same command -> same action_id. It never
// reads a clock or randomness.
//
// A paused run, a terminal run, or a run that does not yet exist yields CmdNone
// with no action_id, guaranteeing the pause/terminal no-side-effect invariants
// (plan §10.4).
func Decide(s State) Command {
	// No run, paused, or terminal -> no work, no side effect.
	if !s.Exists || s.Status == StatePaused || s.Status.IsTerminal() {
		return Command{Kind: CmdNone, RunID: s.RunID}
	}
	// A run whose desired state is cancelled but not yet observed-cancelled: the
	// only legal move is to record cancellation, which the loop does via a
	// dedicated path, so Decide produces no forward work here.
	if s.Desired == DesiredCancelled {
		return Command{Kind: CmdNone, RunID: s.RunID}
	}

	switch s.Status {
	case StateQueued:
		// Start attempt #1. Action id is scoped to the (not-yet-incremented)
		// next attempt so it is stable across re-decide.
		return command(CmdStartAttempt, s.RunID, s.CurrentAttempt+1)
	case StateReasoning:
		return command(CmdReason, s.RunID, s.CurrentAttempt)
	case StateVerifying:
		if s.Verified {
			return command(CmdComplete, s.RunID, s.CurrentAttempt)
		}
		return command(CmdVerify, s.RunID, s.CurrentAttempt)
	case StateRepairing:
		// Bounded repair (plan §15.2): a run gets at most MaxRepairRounds repair
		// attempts. CurrentAttempt counts attempts (1 = the first, pre-repair
		// attempt); once it exceeds 1+MaxRepairRounds the run must stop instead of
		// looping forever. This makes "stuck" an explicit terminal outcome on the
		// authoritative reconcile path, not just a policy in an isolated package.
		if s.CurrentAttempt > MaxRepairRounds {
			return command(CmdFail, s.RunID, s.CurrentAttempt)
		}
		return command(CmdStartAttempt, s.RunID, s.CurrentAttempt+1)
	default:
		// Provisioning / Acting / WaitingApproval are driven by phase 2+ workers;
		// phase 1's fake loop does not traverse them, so no command is emitted.
		return Command{Kind: CmdNone, RunID: s.RunID}
	}
}

// command builds a Command with a deterministic action id.
func command(kind CommandKind, runID string, attempt int) Command {
	return Command{
		Kind:     kind,
		ActionID: ActionID(runID, attempt, kind),
		RunID:    runID,
		Attempt:  attempt,
	}
}

// ActionID derives the stable action id for a logical action. It is a pure
// string function — the same (run, attempt, kind) always produces the same id,
// which is the idempotency anchor for at-least-once execution (plan §3.4). No
// randomness, no time.
func ActionID(runID string, attempt int, kind CommandKind) string {
	return fmt.Sprintf("%s/a%d/%s", runID, attempt, kind)
}
