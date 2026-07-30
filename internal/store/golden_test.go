package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

// golden_test.go implements the Golden Trace acceptance (plan §11.5): a fixed
// event log stored under testdata/golden/ must reduce to a fixed, pre-recorded
// state, compared FIELD BY FIELD (not just the final Status). This is the
// regression anchor for the reducer: any change to Reduce that alters the
// projection of a known log fails here.

// repoRootFromTest walks up from the test's working directory to the module root
// (the directory containing go.mod), so testdata paths resolve regardless of the
// package the test runs in.
func repoRootFromTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not find repo root (go.mod) from working dir")
		}
		dir = parent
	}
}

// TestGoldenTrace asserts Reduce(golden events) == golden state, field by field.
func TestGoldenTrace(t *testing.T) {
	root := repoRootFromTest(t)
	base := filepath.Join(root, "testdata", "golden")

	cases := []string{"run-success-with-repair"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			eventsBytes, err := os.ReadFile(filepath.Join(base, name+".events.json"))
			if err != nil {
				t.Fatalf("read golden events: %v", err)
			}
			stateBytes, err := os.ReadFile(filepath.Join(base, name+".state.json"))
			if err != nil {
				t.Fatalf("read golden state: %v", err)
			}

			var events []domain.Event
			if err := json.Unmarshal(eventsBytes, &events); err != nil {
				t.Fatalf("decode golden events: %v", err)
			}
			var want domain.State
			if err := json.Unmarshal(stateBytes, &want); err != nil {
				t.Fatalf("decode golden state: %v", err)
			}

			got, err := domain.Reduce(events)
			if err != nil {
				t.Fatalf("Reduce(golden) error = %v", err)
			}

			// Field-by-field comparison (plan §11.5: not just the final Status).
			assertStateEqual(t, got, want)

			// Determinism sanity: reducing again yields the identical state.
			got2, _ := domain.Reduce(events)
			assertStateEqual(t, got2, want)
		})
	}
}

// TestGoldenTraceReplayThroughStore proves the golden log survives a full store
// round-trip: appended to an in-memory store, read back in seq order, and
// reduced to the same golden state. This ties the Golden Trace to the Store
// contract (append preserves order and content), not just to Reduce in isolation.
func TestGoldenTraceReplayThroughStore(t *testing.T) {
	root := repoRootFromTest(t)
	eventsBytes, err := os.ReadFile(filepath.Join(root, "testdata", "golden", "run-success-with-repair.events.json"))
	if err != nil {
		t.Fatalf("read golden events: %v", err)
	}
	stateBytes, err := os.ReadFile(filepath.Join(root, "testdata", "golden", "run-success-with-repair.state.json"))
	if err != nil {
		t.Fatalf("read golden state: %v", err)
	}
	var events []domain.Event
	if err := json.Unmarshal(eventsBytes, &events); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var want domain.State
	if err := json.Unmarshal(stateBytes, &want); err != nil {
		t.Fatalf("decode: %v", err)
	}

	// Strip the pre-assigned seq so the store assigns them (it must reproduce the
	// same 1..N ordering).
	toAppend := make([]domain.Event, len(events))
	copy(toAppend, events)
	for i := range toAppend {
		toAppend[i].Seq = 0
	}

	s := NewInMemory()
	if _, err := s.Append(bg(), "golden-run", toAppend); err != nil {
		t.Fatalf("Append golden: %v", err)
	}
	stored, err := s.ReadRun(bg(), "golden-run")
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	got, err := domain.Reduce(stored)
	if err != nil {
		t.Fatalf("Reduce(stored golden): %v", err)
	}
	assertStateEqual(t, got, want)
}
