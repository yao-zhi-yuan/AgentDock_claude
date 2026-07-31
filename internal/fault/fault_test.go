package fault

import (
	"errors"
	"testing"
)

// A tool-error rule targeting a specific tool fires only on the configured
// occurrence, deterministically.
func TestToolErrorFiresOnOccurrence(t *testing.T) {
	in := NewInjector(Rule{Kind: KindToolError, Tool: "repo.search", Occurrence: 2})
	// call 1: no fault
	if _, fired := in.ForTool("repo.search"); fired {
		t.Fatalf("call 1 should not fire")
	}
	// call 2: fault
	k, fired := in.ForTool("repo.search")
	if !fired || k != KindToolError {
		t.Fatalf("call 2 should fire tool-error, got %v %v", k, fired)
	}
	// call 3: no fault (occurrence was 2, times default... occurrence-only fires once)
	if _, fired := in.ForTool("repo.search"); fired {
		t.Fatalf("call 3 should not fire")
	}
}

// A rule targeting a specific tool does not fire for a different tool.
func TestToolFaultIsTargeted(t *testing.T) {
	in := NewInjector(Rule{Kind: KindToolTimeout, Tool: "repo.test", Occurrence: 1})
	if _, fired := in.ForTool("repo.read"); fired {
		t.Fatalf("rule for repo.test must not fire for repo.read")
	}
	if _, fired := in.ForTool("repo.test"); !fired {
		t.Fatalf("rule should fire for repo.test on occurrence 1")
	}
}

// Occurrence 0 means every matching call fires, up to Times.
func TestEveryCallWithTimesCap(t *testing.T) {
	in := NewInjector(Rule{Kind: KindToolError, Tool: "", Occurrence: 0, Times: 2})
	fires := 0
	for i := 0; i < 5; i++ {
		if _, fired := in.ForTool("any"); fired {
			fires++
		}
	}
	if fires != 2 {
		t.Fatalf("Times=2 should cap firings at 2, got %d", fires)
	}
}

// Worker-kill fires on the configured reconcile step only.
func TestWorkerKillOnStep(t *testing.T) {
	in := NewInjector(Rule{Kind: KindWorkerKill, Occurrence: 3})
	for step := 1; step <= 5; step++ {
		got := in.ForWorker(step)
		want := step == 3
		if got != want {
			t.Fatalf("step %d: kill=%v, want %v", step, got, want)
		}
	}
}

// Worker-kill rules are not returned by ForTool, and tool rules not by ForWorker.
func TestFaultChannelsSeparate(t *testing.T) {
	in := NewInjector(
		Rule{Kind: KindWorkerKill, Occurrence: 1},
		Rule{Kind: KindToolError, Occurrence: 1},
	)
	// ForWorker sees only the kill rule.
	if !in.ForWorker(1) {
		t.Fatalf("worker kill should fire on step 1")
	}
	// ForTool sees only the tool rule.
	if k, fired := in.ForTool("x"); !fired || k != KindToolError {
		t.Fatalf("tool error should fire, got %v %v", k, fired)
	}
}

// ErrorFor maps kinds to distinct sentinel errors.
func TestErrorForMapping(t *testing.T) {
	if !errors.Is(ErrorFor(KindToolTimeout), ErrInjectedTimeout) {
		t.Fatal("timeout mapping")
	}
	if !errors.Is(ErrorFor(KindToolInvalidResult), ErrInjectedInvalid) {
		t.Fatal("invalid mapping")
	}
	if !errors.Is(ErrorFor(KindWorkerKill), ErrInjectedKill) {
		t.Fatal("kill mapping")
	}
}

// The injector is deterministic: the same rule set + same call sequence yields
// the same firing pattern (basis of replay).
func TestInjectorDeterministic(t *testing.T) {
	rules := []Rule{{Kind: KindToolError, Tool: "t", Occurrence: 2}}
	pattern := func() []bool {
		in := NewInjector(rules...)
		var out []bool
		for i := 0; i < 4; i++ {
			_, fired := in.ForTool("t")
			out = append(out, fired)
		}
		return out
	}
	a, b := pattern(), pattern()
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("non-deterministic firing at %d: %v vs %v", i, a, b)
		}
	}
}
