// Package fault provides deterministic fault injection for the harness (plan
// §16.2). Faults prove the runtime's defenses hold under realistic failures: a
// tool that times out, errors, or returns an invalid result, and a worker that
// is killed. Injection is driven by explicit, configurable triggers (which tool,
// which occurrence) and is fully deterministic — no randomness — so a fault
// scenario reproduces exactly and can be replayed.
package fault

import (
	"errors"
	"sync"
)

// Kind is a fault type (plan §16.2 four kinds).
type Kind string

const (
	KindToolTimeout       Kind = "tool-timeout"
	KindToolError         Kind = "tool-error"
	KindToolInvalidResult Kind = "tool-invalid-result"
	KindWorkerKill        Kind = "worker-kill"
)

// Injected errors surfaced to the caller. The runtime maps these onto its own
// handling (bounded retry, cancel, controlled failure, takeover).
var (
	ErrInjectedTimeout = errors.New("fault: injected tool timeout")
	ErrInjectedError   = errors.New("fault: injected tool error")
	ErrInjectedInvalid = errors.New("fault: injected invalid tool result")
	ErrInjectedKill    = errors.New("fault: injected worker kill")
)

// Rule declares when a fault fires (plan §16.2 "configurable trigger conditions").
// A rule targets a tool by name and fires on the Nth matching call (Occurrence,
// 1-based). Occurrence 0 means "every call". Times, if >0, caps how many times
// the rule may fire in total.
type Rule struct {
	Kind       Kind
	Tool       string // tool name to match; "" matches any tool
	Occurrence int    // fire on this 1-based call count (0 = every matching call)
	Times      int    // max total firings (0 = unlimited)
}

// Injector decides, deterministically, whether a fault fires for a given tool
// call. It is safe for concurrent use. It tracks per-rule match counts so
// Occurrence and Times are honored exactly.
type Injector struct {
	mu    sync.Mutex
	rules []Rule
	// matched counts, per rule index, how many matching calls have been seen.
	matched []int
	// fired counts, per rule index, how many times the rule has actually fired.
	fired []int
}

// NewInjector builds an injector over a fixed rule set.
func NewInjector(rules ...Rule) *Injector {
	return &Injector{
		rules:   rules,
		matched: make([]int, len(rules)),
		fired:   make([]int, len(rules)),
	}
}

// ForTool reports the fault (if any) that fires for a call to tool. It advances
// the per-rule match counters, so calling it once per tool invocation yields the
// deterministic Occurrence/Times behavior. Returns ("", false) when no fault
// fires. The first matching rule (in declaration order) wins.
func (in *Injector) ForTool(tool string) (Kind, bool) {
	in.mu.Lock()
	defer in.mu.Unlock()

	for i := range in.rules {
		r := in.rules[i]
		if r.Kind == KindWorkerKill {
			continue // worker-kill is not a tool fault; see ForWorker
		}
		if r.Tool != "" && r.Tool != tool {
			continue
		}
		in.matched[i]++
		if !ruleFires(r, in.matched[i], in.fired[i]) {
			continue
		}
		in.fired[i]++
		return r.Kind, true
	}
	return "", false
}

// ForWorker reports whether a worker-kill fault fires on the given 1-based
// reconcile step. Worker-kill rules use Occurrence as the step to kill on.
func (in *Injector) ForWorker(step int) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	for i := range in.rules {
		r := in.rules[i]
		if r.Kind != KindWorkerKill {
			continue
		}
		in.matched[i]++
		if r.Occurrence != 0 && r.Occurrence != step {
			continue
		}
		if r.Times != 0 && in.fired[i] >= r.Times {
			continue
		}
		in.fired[i]++
		return true
	}
	return false
}

// ErrorFor maps a fault kind to its injected error.
func ErrorFor(k Kind) error {
	switch k {
	case KindToolTimeout:
		return ErrInjectedTimeout
	case KindToolError:
		return ErrInjectedError
	case KindToolInvalidResult:
		return ErrInjectedInvalid
	case KindWorkerKill:
		return ErrInjectedKill
	default:
		return nil
	}
}

// ruleFires decides whether a rule with the given match count and prior firings
// should fire now. Occurrence 0 => every matching call; otherwise only on the
// Occurrence-th matching call. Times caps total firings.
func ruleFires(r Rule, matchCount, firedCount int) bool {
	if r.Times != 0 && firedCount >= r.Times {
		return false
	}
	if r.Occurrence == 0 {
		return true
	}
	return matchCount == r.Occurrence
}
