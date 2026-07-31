package store

import (
	"context"
	"testing"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

// created returns a minimal RunCreated event for seeding a run in tests.
func created(runID string) domain.Event {
	return domain.Event{Type: domain.EventRunCreated, IdempotencyKey: runID + "/create"}
}

// A fenced write with a stale token (below the floor) is rejected and writes
// nothing (plan §12.2/§12.4). This is the in-memory reference behaviour the
// PostgreSQL store must match under the integration suite.
func TestInMemoryAppendFencedRejectsStaleToken(t *testing.T) {
	ctx := context.Background()
	s := NewInMemory()

	// Seed the run (unfenced create, floor stays 0).
	if _, err := s.Append(ctx, "run", []domain.Event{created("run")}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Worker with token 2 writes an AttemptStarted; floor rises to 2.
	_, err := s.AppendFenced(ctx, "run", 1, 2, "B", []domain.Event{
		{Type: domain.EventAttemptStarted, IdempotencyKey: "run/a1/StartAttempt"},
	})
	if err != nil {
		t.Fatalf("fenced append token 2: %v", err)
	}
	if f, _ := s.FencingFloor(ctx, "run"); f != 2 {
		t.Fatalf("floor after token-2 write = %d, want 2", f)
	}

	// Stale worker with token 1 tries to write: must be fenced out, no event added.
	before, _ := s.ReadRun(ctx, "run")
	_, err = s.AppendFenced(ctx, "run", 2, 1, "A", []domain.Event{
		{Type: domain.EventReasoningCompleted, IdempotencyKey: "run/a1/Reason"},
	})
	if err != ErrFencedOut {
		t.Fatalf("stale token-1 write: got %v, want ErrFencedOut", err)
	}
	after, _ := s.ReadRun(ctx, "run")
	if len(after) != len(before) {
		t.Fatalf("fenced-out write mutated the log: %d -> %d events", len(before), len(after))
	}
}

// A fenced write stamps the writing worker/token onto the event for audit.
func TestInMemoryAppendFencedStampsWorkerAndToken(t *testing.T) {
	ctx := context.Background()
	s := NewInMemory()
	_, _ = s.Append(ctx, "run", []domain.Event{created("run")})

	if _, err := s.AppendFenced(ctx, "run", 1, 7, "worker-7", []domain.Event{
		{Type: domain.EventAttemptStarted, IdempotencyKey: "run/a1/StartAttempt"},
	}); err != nil {
		t.Fatalf("fenced append: %v", err)
	}
	evs, _ := s.ReadRun(ctx, "run")
	last := evs[len(evs)-1]
	if last.WorkerID != "worker-7" || last.FencingToken != 7 {
		t.Fatalf("event not stamped: worker=%q token=%d, want worker-7/7", last.WorkerID, last.FencingToken)
	}
}

// A fenced write whose fencing token passes the floor but whose expected version
// is stale returns ErrVersionConflict (the CAS), writing nothing — the fenced
// path shares the same version guard as AppendChecked.
func TestInMemoryAppendFencedVersionConflict(t *testing.T) {
	ctx := context.Background()
	s := NewInMemory()
	_, _ = s.Append(ctx, "run", []domain.Event{created("run")})

	// Current version is 1 (RunCreated). Assert the wrong expected version.
	before, _ := s.ReadRun(ctx, "run")
	_, err := s.AppendFenced(ctx, "run", 99 /*wrong*/, 5, "A", []domain.Event{
		{Type: domain.EventAttemptStarted, IdempotencyKey: "run/a1/StartAttempt"},
	})
	if err != ErrVersionConflict {
		t.Fatalf("stale version fenced write: got %v, want ErrVersionConflict", err)
	}
	after, _ := s.ReadRun(ctx, "run")
	if len(after) != len(before) {
		t.Fatalf("version-conflict fenced write mutated the log: %d -> %d", len(before), len(after))
	}
	// The floor must not have moved on a rejected write.
	if f, _ := s.FencingFloor(ctx, "run"); f != 0 {
		t.Fatalf("floor moved on a rejected write: %d, want 0", f)
	}
}

func TestInMemoryAppendFencedEqualTokenAllowed(t *testing.T) {
	ctx := context.Background()
	s := NewInMemory()
	_, _ = s.Append(ctx, "run", []domain.Event{created("run")})

	if _, err := s.AppendFenced(ctx, "run", 1, 3, "A", []domain.Event{
		{Type: domain.EventAttemptStarted, IdempotencyKey: "run/a1/StartAttempt"},
	}); err != nil {
		t.Fatalf("first fenced write: %v", err)
	}
	// Same token again (holder still alive) — allowed.
	if _, err := s.AppendFenced(ctx, "run", 2, 3, "A", []domain.Event{
		{Type: domain.EventReasoningCompleted, IdempotencyKey: "run/a1/Reason"},
	}); err != nil {
		t.Fatalf("equal-token write: %v", err)
	}
	if f, _ := s.FencingFloor(ctx, "run"); f != 3 {
		t.Fatalf("floor = %d, want 3", f)
	}
}
