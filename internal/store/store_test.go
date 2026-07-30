package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

func ctx() context.Context { return context.Background() }

// stores returns each Store implementation under a common name for table tests.
func stores(t *testing.T) map[string]Store {
	t.Helper()
	js, err := NewJSON(filepath.Join(t.TempDir(), "runs"))
	if err != nil {
		t.Fatalf("NewJSON: %v", err)
	}
	return map[string]Store{
		"memory": NewInMemory(),
		"json":   js,
	}
}

// Append assigns a gapless 1-based seq and ReadRun returns events in order.
func TestAppendAssignsGaplessSeq(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			in := []domain.Event{
				{Type: domain.EventRunCreated},
				{Type: domain.EventAttemptStarted},
				{Type: domain.EventReasoningCompleted},
			}
			appended, err := s.Append(ctx(), "run-x", in)
			if err != nil {
				t.Fatalf("Append: %v", err)
			}
			if len(appended) != 3 {
				t.Fatalf("appended %d events, want 3", len(appended))
			}
			got, err := s.ReadRun(ctx(), "run-x")
			if err != nil {
				t.Fatalf("ReadRun: %v", err)
			}
			for i, e := range got {
				if e.Seq != i+1 {
					t.Fatalf("event %d seq = %d, want %d", i, e.Seq, i+1)
				}
				if e.RunID != "run-x" {
					t.Fatalf("event %d run id = %q, want run-x", i, e.RunID)
				}
			}
			// The reduced state must be valid (gapless seq feeds Reduce).
			if _, err := domain.Reduce(got); err != nil {
				t.Fatalf("Reduce(stored) = %v, want nil", err)
			}
		})
	}
}

// §10.4.2 — appending the same idempotency key twice keeps exactly one event.
func TestIdempotencyKeyDedup(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ev := domain.Event{Type: domain.EventRunCreated, IdempotencyKey: "k1"}

			first, err := s.Append(ctx(), "run-y", []domain.Event{ev})
			if err != nil {
				t.Fatalf("Append#1: %v", err)
			}
			if len(first) != 1 {
				t.Fatalf("Append#1 appended %d, want 1", len(first))
			}

			// Re-append the SAME idempotency key.
			second, err := s.Append(ctx(), "run-y", []domain.Event{ev})
			if err != nil {
				t.Fatalf("Append#2: %v", err)
			}
			if len(second) != 0 {
				t.Fatalf("Append#2 appended %d, want 0 (deduped)", len(second))
			}

			got, err := s.ReadRun(ctx(), "run-y")
			if err != nil {
				t.Fatalf("ReadRun: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("log has %d events, want exactly 1 after dedup", len(got))
			}
		})
	}
}

// Dedup also applies within a single batch and across mixed batches.
func TestIdempotencyKeyDedupWithinBatch(t *testing.T) {
	s := NewInMemory()
	batch := []domain.Event{
		{Type: domain.EventRunCreated, IdempotencyKey: "a"},
		{Type: domain.EventAttemptStarted, IdempotencyKey: "b"},
		{Type: domain.EventReasoningPlanned, IdempotencyKey: "a"}, // dup of first
	}
	appended, err := s.Append(ctx(), "run-z", batch)
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if len(appended) != 2 {
		t.Fatalf("appended %d, want 2 (one deduped in-batch)", len(appended))
	}
}

// ReadRun of an unknown run yields an empty log that reduces to initial state.
func TestReadUnknownRunIsEmpty(t *testing.T) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) {
			got, err := s.ReadRun(ctx(), "nope")
			if err != nil {
				t.Fatalf("ReadRun: %v", err)
			}
			if len(got) != 0 {
				t.Fatalf("unknown run has %d events, want 0", len(got))
			}
			st, err := domain.Reduce(got)
			if err != nil {
				t.Fatalf("Reduce: %v", err)
			}
			if st.Exists {
				t.Fatalf("unknown run reduces to Exists=true")
			}
		})
	}
}

// ListRuns is deterministic (sorted), never map-iteration order.
func TestListRunsIsSorted(t *testing.T) {
	s := NewInMemory()
	for _, id := range []string{"c", "a", "b"} {
		if _, err := s.Append(ctx(), id, []domain.Event{{Type: domain.EventRunCreated}}); err != nil {
			t.Fatalf("Append %s: %v", id, err)
		}
	}
	ids, err := s.ListRuns(ctx())
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if !reflect.DeepEqual(ids, []string{"a", "b", "c"}) {
		t.Fatalf("ListRuns = %v, want [a b c]", ids)
	}
}

// JSONStore actually persists across independent instances over the same dir.
func TestJSONStorePersistsAcrossInstances(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runs")
	s1, err := NewJSON(dir)
	if err != nil {
		t.Fatalf("NewJSON#1: %v", err)
	}
	if _, err := s1.Append(ctx(), "run-p", []domain.Event{{Type: domain.EventRunCreated}}); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// Fresh instance, same dir — simulates a new CLI process.
	s2, err := NewJSON(dir)
	if err != nil {
		t.Fatalf("NewJSON#2: %v", err)
	}
	got, err := s2.ReadRun(ctx(), "run-p")
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	if len(got) != 1 || got[0].Type != domain.EventRunCreated {
		t.Fatalf("persisted log = %+v, want one RunCreated", got)
	}
}
