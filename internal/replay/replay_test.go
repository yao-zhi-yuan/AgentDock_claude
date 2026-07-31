package replay

import (
	"testing"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

func ev(seq int, typ domain.EventType) domain.Event {
	return domain.Event{RunID: "r", Seq: seq, Type: typ}
}

// A matching stream (same types/seqs, differing only in audit fields) is NOT a
// divergence — replay must not false-flag legitimate reruns.
func TestNoDivergenceIgnoresAuditFields(t *testing.T) {
	expected := []domain.Event{ev(1, domain.EventRunCreated), ev(2, domain.EventAttemptStarted)}
	actual := []domain.Event{
		{RunID: "r", Seq: 1, Type: domain.EventRunCreated, CreatedAt: "2026-01-01T00:00:00Z", WorkerID: "A", FencingToken: 7},
		{RunID: "r", Seq: 2, Type: domain.EventAttemptStarted, WorkerID: "B", FencingToken: 9},
	}
	if d := CompareEventStreams(expected, actual); d != nil {
		t.Fatalf("audit-only differences must not diverge: %s", d)
	}
}

// A differing event type is a divergence at the right index.
func TestDivergenceOnType(t *testing.T) {
	expected := []domain.Event{ev(1, domain.EventRunCreated), ev(2, domain.EventReasoningCompleted)}
	actual := []domain.Event{ev(1, domain.EventRunCreated), ev(2, domain.EventRunFailed)}
	d := CompareEventStreams(expected, actual)
	if d == nil || d.Index != 1 || d.Field != "event_type" {
		t.Fatalf("expected type divergence at index 1, got %v", d)
	}
}

// A length mismatch is a divergence.
func TestDivergenceOnLength(t *testing.T) {
	expected := []domain.Event{ev(1, domain.EventRunCreated)}
	actual := []domain.Event{ev(1, domain.EventRunCreated), ev(2, domain.EventAttemptStarted)}
	d := CompareEventStreams(expected, actual)
	if d == nil || d.Field != "length" {
		t.Fatalf("expected length divergence, got %v", d)
	}
}

// A differing payload reason (e.g. two different failure causes) diverges.
func TestDivergenceOnPayloadReason(t *testing.T) {
	expected := []domain.Event{{RunID: "r", Seq: 1, Type: domain.EventRunFailed, Payload: domain.Payload{Reason: "arch"}}}
	actual := []domain.Event{{RunID: "r", Seq: 1, Type: domain.EventRunFailed, Payload: domain.Payload{Reason: "test"}}}
	d := CompareEventStreams(expected, actual)
	if d == nil || d.Field != "payload.reason" {
		t.Fatalf("expected reason divergence, got %v", d)
	}
}

// Review-driven: a difference in a reducer-READ payload field (attempt number)
// must diverge, because it reduces to a different State. This guards the earlier
// bug where the comparator ignored the fields the reducer actually reads.
func TestDivergenceOnReducerReadFields(t *testing.T) {
	base := domain.Event{RunID: "r", Seq: 2, Type: domain.EventAttemptStarted, Payload: domain.Payload{AttemptNumber: 1}}
	other := base
	other.Payload.AttemptNumber = 2
	if d := CompareEventStreams([]domain.Event{base}, []domain.Event{other}); d == nil || d.Field != "payload.attempt_number" {
		t.Fatalf("attempt_number difference must diverge, got %v", d)
	}

	pauseA := domain.Event{RunID: "r", Seq: 1, Type: domain.EventRunDesiredStateChanged, Payload: domain.Payload{Desired: domain.DesiredPaused}}
	pauseB := pauseA
	pauseB.Payload.Desired = domain.DesiredRunning
	if d := CompareEventStreams([]domain.Event{pauseA}, []domain.Event{pauseB}); d == nil || d.Field != "payload.desired" {
		t.Fatalf("desired-state difference must diverge, got %v", d)
	}
}

// A difference ONLY in an audit-only field the reducer ignores (workspace_digest)
// must NOT diverge — it does not change the reduced state.
func TestNoDivergenceOnAuditOnlyDigest(t *testing.T) {
	a := domain.Event{RunID: "r", Seq: 1, Type: domain.EventVerificationPassed, Payload: domain.Payload{WorkspaceDigest: "d1"}}
	b := a
	b.Payload.WorkspaceDigest = "d2"
	if d := CompareEventStreams([]domain.Event{a}, []domain.Event{b}); d != nil {
		t.Fatalf("audit-only digest difference must not diverge, got %s", d)
	}
}

// EventReplay is a pure re-reduce: same events -> same state, no model/tool.
func TestEventReplayIsPureRefold(t *testing.T) {
	events := []domain.Event{
		{RunID: "r", Seq: 1, Type: domain.EventRunCreated},
		{RunID: "r", Seq: 2, Type: domain.EventAttemptStarted, Payload: domain.Payload{AttemptNumber: 1}},
	}
	s1, err := EventReplay(events)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	s2, _ := EventReplay(events)
	if s1 != s2 {
		t.Fatalf("event replay not deterministic: %+v vs %+v", s1, s2)
	}
	if s1.Status != domain.StateReasoning {
		t.Fatalf("replayed status = %s, want Reasoning", s1.Status)
	}
}
