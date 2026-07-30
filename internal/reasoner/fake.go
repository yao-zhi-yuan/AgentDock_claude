// Package reasoner defines the Reasoner seam and phase-1's deterministic
// FakeReasoner. No model, no Eino, no network (plan §10.1). Phase 5 adds an
// EinoReasoner and a ReplayReasoner behind the same interface (plan §14).
package reasoner

import "context"

// Request is the input to one reasoning step. Phase 1 uses a minimal shape;
// phase 5 extends it (messages, failure evidence, budget) without breaking the
// interface. AllowedTools is the allowlist the controller enforces the result
// against.
type Request struct {
	RunID        string
	Attempt      int
	TaskSummary  string
	AllowedTools []string
}

// ToolCall is a single proposed tool invocation from the reasoner. In phase 1
// the fake reasoner uses this only to exercise the controlled-failure path when
// it proposes a tool that is not on the allowlist (plan §10.4).
type ToolCall struct {
	Name string
	Args map[string]string
}

// Result is the normalized output of a reasoning step. A result with no tool
// calls means "reasoning is complete, proceed to verification". Any tool call
// must name an allowed tool; the controller rejects the rest.
type Result struct {
	Summary   string
	ToolCalls []ToolCall
}

// Reasoner turns a request into a normalized result. Implementations must not
// write the database or the host filesystem (plan §14.3); they only propose.
type Reasoner interface {
	Reason(ctx context.Context, req Request) (Result, error)
}

// Mode selects the FakeReasoner's deterministic behavior.
type Mode int

const (
	// ModeSucceed: return a clean completion that drives the run to success.
	ModeSucceed Mode = iota
	// ModeIllegalToolCall: propose a tool that is NOT on the allowlist, so the
	// controller must convert it into a controlled failure (plan §10.4.4). The
	// reasoner itself does not panic or error — it returns a well-formed result
	// that happens to be illegal, exactly as a real misbehaving model might.
	ModeIllegalToolCall
)

// FakeReasoner is a fully deterministic Reasoner: same request -> same result,
// no clock, no randomness, no I/O. It is the only reasoner in phase 1.
type FakeReasoner struct {
	Mode Mode
}

// NewFake returns a FakeReasoner in ModeSucceed.
func NewFake() *FakeReasoner { return &FakeReasoner{Mode: ModeSucceed} }

// Reason implements Reasoner deterministically.
func (f *FakeReasoner) Reason(_ context.Context, req Request) (Result, error) {
	switch f.Mode {
	case ModeIllegalToolCall:
		return Result{
			Summary: "attempted a disallowed tool",
			ToolCalls: []ToolCall{
				{Name: "host.shell", Args: map[string]string{"cmd": "rm -rf /"}},
			},
		}, nil
	default:
		return Result{
			Summary: "fake reasoning complete for " + req.RunID,
		}, nil
	}
}

var _ Reasoner = (*FakeReasoner)(nil)
