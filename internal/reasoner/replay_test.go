package reasoner

import (
	"context"
	"errors"
	"testing"
)

// Replay needs no model credentials and no network: it just drains a cassette.
func TestReplayNeedsNoCredentials(t *testing.T) {
	c := Cassette{Name: "succeed", Steps: []CassetteStep{{
		Events: []RecordedEvent{
			{Kind: EventTextDelta, Text: "analysis "},
			{Kind: EventTextDelta, Text: "complete"},
			{Kind: EventUsage, Usage: &Usage{TotalTokens: 12}},
			{Kind: EventFinish},
		},
	}}}
	r := NewReplay(c)
	res, err := r.Reason(context.Background(), Request{RunID: "x"})
	if err != nil {
		t.Fatalf("replay reason: %v", err)
	}
	if res.Summary != "analysis complete" {
		t.Fatalf("summary = %q, want %q", res.Summary, "analysis complete")
	}
}

// The same cassette replays identical normalized events every time (determinism
// — the basis of execution replay, plan §14.4).
func TestReplaySameCassetteSameEvents(t *testing.T) {
	c := Cassette{Steps: []CassetteStep{
		{Events: []RecordedEvent{{Kind: EventToolCall, ToolName: "repo.read", ToolArgs: map[string]string{"path": "a.go"}}, {Kind: EventFinish}}},
	}}
	first := drain(t, NewReplay(c))
	second := drain(t, NewReplay(c))
	if len(first) != len(second) {
		t.Fatalf("event count differs: %d vs %d", len(first), len(second))
	}
	for i := range first {
		if first[i].Kind != second[i].Kind {
			t.Fatalf("event %d kind differs: %s vs %s", i, first[i].Kind, second[i].Kind)
		}
	}
}

// A mid-stream interruption surfaces as a recoverable (transient) error, not a
// panic or a silent success (plan §14.4 "streaming interruption -> recoverable").
func TestReplayStreamInterruptionIsRecoverable(t *testing.T) {
	c := Cassette{Steps: []CassetteStep{{
		Events: []RecordedEvent{
			{Kind: EventTextDelta, Text: "partial"},
			{Kind: EventError, ErrCode: "interrupted"},
		},
	}}}
	_, err := NewReplay(c).Reason(context.Background(), Request{})
	if !errors.Is(err, ErrStreamInterrupted) {
		t.Fatalf("interruption: got %v, want ErrStreamInterrupted", err)
	}
}

// The token budget stops reasoning when exceeded (plan §14.4).
func TestCollectStreamBudgetExceeded(t *testing.T) {
	ch := make(chan StreamEvent, 3)
	ch <- StreamEvent{Kind: EventTextDelta, TextData: "hi"}
	ch <- StreamEvent{Kind: EventUsage, Usage: &Usage{TotalTokens: 100}}
	ch <- StreamEvent{Kind: EventFinish}
	close(ch)
	_, _, err := CollectStream(ch, Budget{MaxTokens: 50})
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("budget: got %v, want ErrBudgetExceeded", err)
	}
}

// An invalid recorded result maps to the invalid (non-retryable) class.
func TestReplayInvalidResult(t *testing.T) {
	c := Cassette{Steps: []CassetteStep{{Events: []RecordedEvent{{Kind: EventError, ErrCode: "invalid"}}}}}
	_, err := NewReplay(c).Reason(context.Background(), Request{})
	if !errors.Is(err, ErrProviderInvalid) {
		t.Fatalf("invalid: got %v, want ErrProviderInvalid", err)
	}
}

// An exhausted cassette is an explicit error, not a fake success.
func TestReplayExhaustedCassette(t *testing.T) {
	r := NewReplay(Cassette{Steps: []CassetteStep{{Events: []RecordedEvent{{Kind: EventFinish}}}}})
	if _, err := r.Reason(context.Background(), Request{}); err != nil {
		t.Fatalf("first step should succeed: %v", err)
	}
	if _, err := r.Reason(context.Background(), Request{}); err == nil {
		t.Fatalf("second step should fail (cassette exhausted)")
	}
}

// Successive Reason calls replay successive steps (attempt progression).
func TestReplayAdvancesPerCall(t *testing.T) {
	c := Cassette{Steps: []CassetteStep{
		{Events: []RecordedEvent{{Kind: EventTextDelta, Text: "one"}, {Kind: EventFinish}}},
		{Events: []RecordedEvent{{Kind: EventTextDelta, Text: "two"}, {Kind: EventFinish}}},
	}}
	r := NewReplay(c)
	r1, _ := r.Reason(context.Background(), Request{})
	r2, _ := r.Reason(context.Background(), Request{})
	if r1.Summary != "one" || r2.Summary != "two" {
		t.Fatalf("steps did not advance: %q then %q", r1.Summary, r2.Summary)
	}
}

func drain(t *testing.T, r *ReplayReasoner) []StreamEvent {
	t.Helper()
	ch, err := r.StreamReason(context.Background(), RichRequest{})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	var out []StreamEvent
	for ev := range ch {
		out = append(out, ev)
	}
	return out
}
