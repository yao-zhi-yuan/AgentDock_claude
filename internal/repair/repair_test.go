package repair

import "testing"

// Within the bound, a new (different) patch each round is allowed to repair.
func TestRepairAllowedWithinBound(t *testing.T) {
	p := DefaultPolicy()
	s := State{}
	for i := 0; i < p.MaxRounds; i++ {
		d, _ := p.Next(s, patch(i))
		if d != DecideRepair {
			t.Fatalf("round %d: got %v, want Repair", i, d)
		}
		s = s.Record(patch(i))
	}
	// After MaxRounds recorded rounds, the next decision must stop.
	d, reason := p.Next(s, patch(99))
	if d == DecideRepair {
		t.Fatalf("beyond bound should not repair; reason=%q", reason)
	}
}

// The bound sends the run to WaitingApproval (escalation on) rather than looping.
func TestRepairBoundEscalatesToApproval(t *testing.T) {
	p := Policy{MaxRounds: 3, EscalateOnStuck: true}
	s := State{Round: 3, PatchDigests: []string{"a", "b", "c"}}
	d, _ := p.Next(s, "d")
	if d != DecideWaitApproval {
		t.Fatalf("bound reached: got %v, want WaitApproval", d)
	}
}

// With escalation off, the bound fails (still terminal, never infinite).
func TestRepairBoundFailsWhenEscalationOff(t *testing.T) {
	p := Policy{MaxRounds: 2, EscalateOnStuck: false}
	s := State{Round: 2, PatchDigests: []string{"a", "b"}}
	d, _ := p.Next(s, "c")
	if d != DecideFail {
		t.Fatalf("bound reached (no escalation): got %v, want Fail", d)
	}
}

// An identical patch resubmitted must NOT loop: it escalates (or fails), so the
// same patch can never repair infinitely (plan §15.5).
func TestRepairIdenticalPatchDoesNotLoop(t *testing.T) {
	p := DefaultPolicy()
	s := State{Round: 1, PatchDigests: []string{"same"}}
	d, reason := p.Next(s, "same")
	if d == DecideRepair {
		t.Fatalf("identical patch should not repair; reason=%q", reason)
	}
	if d != DecideWaitApproval {
		t.Fatalf("identical patch with escalation: got %v, want WaitApproval", d)
	}
}

// A different patch after a prior one (under bound) still repairs.
func TestRepairProgressContinues(t *testing.T) {
	p := DefaultPolicy()
	s := State{Round: 1, PatchDigests: []string{"v1"}}
	if d, _ := p.Next(s, "v2"); d != DecideRepair {
		t.Fatalf("progressing patch under bound should repair, got %v", d)
	}
}

// Record advances round and appends the digest immutably.
func TestStateRecordImmutable(t *testing.T) {
	s := State{}
	s1 := s.Record("a")
	s2 := s1.Record("b")
	if s1.Round != 1 || s2.Round != 2 {
		t.Fatalf("rounds = %d,%d want 1,2", s1.Round, s2.Round)
	}
	if len(s.PatchDigests) != 0 {
		t.Fatalf("Record mutated the original state")
	}
	if len(s2.PatchDigests) != 2 || s2.PatchDigests[0] != "a" || s2.PatchDigests[1] != "b" {
		t.Fatalf("unexpected digests: %v", s2.PatchDigests)
	}
}

func patch(i int) string { return "patch-" + string(rune('a'+i)) }
