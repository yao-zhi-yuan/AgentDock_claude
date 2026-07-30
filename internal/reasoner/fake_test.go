package reasoner

import (
	"context"
	"reflect"
	"testing"
)

func TestFakeReasonerSucceedsDeterministically(t *testing.T) {
	f := NewFake()
	req := Request{RunID: "run-1", Attempt: 1, AllowedTools: []string{"repo.read"}}

	first, err := f.Reason(context.Background(), req)
	if err != nil {
		t.Fatalf("Reason: %v", err)
	}
	if len(first.ToolCalls) != 0 {
		t.Fatalf("ModeSucceed produced tool calls: %+v", first.ToolCalls)
	}
	// Determinism: identical result every call.
	for i := 0; i < 100; i++ {
		got, err := f.Reason(context.Background(), req)
		if err != nil {
			t.Fatalf("Reason iter %d: %v", i, err)
		}
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("Reason iter %d diverged: %+v vs %+v", i, got, first)
		}
	}
}

// The illegal-tool-call mode returns a well-formed result (no panic, no error)
// that proposes a disallowed tool. Converting that into a controlled failure is
// the controller's job, tested in the controller package (plan §10.4.4).
func TestFakeReasonerIllegalToolCallMode(t *testing.T) {
	f := &FakeReasoner{Mode: ModeIllegalToolCall}
	got, err := f.Reason(context.Background(), Request{RunID: "run-1", AllowedTools: []string{"repo.read"}})
	if err != nil {
		t.Fatalf("Reason should not error, got %v", err)
	}
	if len(got.ToolCalls) != 1 {
		t.Fatalf("want exactly one (illegal) tool call, got %d", len(got.ToolCalls))
	}
	if got.ToolCalls[0].Name != "host.shell" {
		t.Fatalf("illegal tool name = %q, want host.shell", got.ToolCalls[0].Name)
	}
}
