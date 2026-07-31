// Package repair implements the bounded-repair policy (plan §15.2): after a
// verification failure the agent may repair, but only a bounded number of times,
// and never by resubmitting an identical patch. When the bound is hit (or the
// same patch repeats) the run does NOT silently fail forever — it moves to a
// terminal Failed or to WaitingApproval, so "stuck" is an explicit, auditable
// outcome (plan §15.5 "repair beyond three rounds -> Failed or WaitingApproval;
// the same patch may not repair infinitely").
package repair

import "fmt"

// Decision is what the policy says to do after a verification failure.
type Decision int

const (
	// DecideRepair: schedule another repair round.
	DecideRepair Decision = iota
	// DecideFail: give up — move the run to Failed (bound exhausted).
	DecideFail
	// DecideWaitApproval: escalate to a human (WaitingApproval) instead of failing
	// silently, used when the outcome cannot be safely auto-decided.
	DecideWaitApproval
)

func (d Decision) String() string {
	switch d {
	case DecideRepair:
		return "Repair"
	case DecideFail:
		return "Fail"
	case DecideWaitApproval:
		return "WaitApproval"
	default:
		return "Unknown"
	}
}

// Policy bounds repair. MaxRounds is the hard cap (plan default 3). EscalateOnStuck
// selects WaitingApproval instead of Fail when progress stalls (same patch), so a
// human can intervene rather than the run just dying.
type Policy struct {
	MaxRounds       int
	EscalateOnStuck bool
}

// DefaultPolicy is the plan's default: at most 3 repair rounds.
func DefaultPolicy() Policy { return Policy{MaxRounds: 3, EscalateOnStuck: true} }

// State tracks repair progress across rounds for one run. It is a plain value the
// caller persists via events; the policy is a pure function of it.
type State struct {
	// Round is the number of repair rounds already attempted (0 before the first).
	Round int
	// PatchDigests are the digests of patches seen so far, newest last, used to
	// detect an identical patch being resubmitted.
	PatchDigests []string
}

// Next decides what to do given the current state and the digest of the patch the
// agent just produced for this round. It is pure and deterministic.
//
// Rules (plan §15.5):
//   - if this patch digest equals the immediately previous one, the agent is not
//     making progress: escalate to WaitingApproval (or Fail if escalation off) —
//     never loop on an identical patch;
//   - if the round count has reached MaxRounds, stop (Fail, or WaitingApproval if
//     escalation is on);
//   - otherwise, allow another repair round.
func (p Policy) Next(s State, newPatchDigest string) (Decision, string) {
	// Identical-patch guard: compare against the most recent prior digest.
	if n := len(s.PatchDigests); n > 0 && s.PatchDigests[n-1] == newPatchDigest {
		if p.EscalateOnStuck {
			return DecideWaitApproval, "identical patch resubmitted; escalating to approval"
		}
		return DecideFail, "identical patch resubmitted; failing (no progress)"
	}
	// Bound check: Round counts completed repair rounds.
	if s.Round >= p.MaxRounds {
		if p.EscalateOnStuck {
			return DecideWaitApproval, fmt.Sprintf("repair bound reached (%d rounds); escalating to approval", p.MaxRounds)
		}
		return DecideFail, fmt.Sprintf("repair bound reached (%d rounds); failing", p.MaxRounds)
	}
	return DecideRepair, fmt.Sprintf("scheduling repair round %d of %d", s.Round+1, p.MaxRounds)
}

// Record advances the state after a repair round is scheduled with a patch.
func (s State) Record(patchDigest string) State {
	return State{
		Round:        s.Round + 1,
		PatchDigests: append(append([]string(nil), s.PatchDigests...), patchDigest),
	}
}
