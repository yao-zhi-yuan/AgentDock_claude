// Package store defines the event-store abstraction and phase-1 implementations.
//
// The Store interface is the seam that phase 2 will implement against
// PostgreSQL (plan §11). Phase 1 ships two implementations behind it:
//
//   - InMemoryStore: the authoritative store for tests and `make demo-fake`.
//   - JSONStore: a file-backed decorator so the CLI can persist a run across
//     separate process invocations (a database is out of scope until phase 2).
//
// Both share one pure append routine (appendToLog) so idempotency-key
// de-duplication and gapless per-run seq assignment behave identically.
package store

import (
	"context"
	"errors"
	"sort"
	"sync"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

// ErrRunNotFound is returned by ReadRun for an unknown run id.
var ErrRunNotFound = errors.New("store: run not found")

// Store is the event-log persistence abstraction. Implementations must:
//   - assign a gapless, 1-based per-run seq on Append;
//   - de-duplicate by (run_id, idempotency_key): appending an event whose
//     idempotency key already exists for the run is a no-op for that event;
//   - return events in seq order from ReadRun.
//
// Phase 2 replaces the phase-1 implementations with a PostgreSQL-backed Store
// that adds transactional version CAS and fencing (plan §11); the interface is
// intentionally small so that swap is mechanical.
type Store interface {
	// Append appends the incoming events to runID's log, assigning seq and
	// de-duplicating by idempotency key. It returns the events that were
	// actually appended (with their assigned seq); deduped events are omitted.
	Append(ctx context.Context, runID string, events []domain.Event) ([]domain.Event, error)

	// ReadRun returns all events for runID ordered by seq. Unknown run -> empty
	// slice, nil error (an empty log reduces to the initial state).
	ReadRun(ctx context.Context, runID string) ([]domain.Event, error)

	// ListRuns returns known run ids in a deterministic (sorted) order.
	ListRuns(ctx context.Context) ([]string, error)
}

// appendToLog is the single pure append routine shared by every implementation.
// It never reads a clock or randomness; seq is derived purely from the existing
// log length. Given the same existing log and incoming events it always returns
// the same result — which is what keeps the store side of replay deterministic.
func appendToLog(existing []domain.Event, runID string, incoming []domain.Event) (merged, appended []domain.Event, err error) {
	merged = make([]domain.Event, len(existing))
	copy(merged, existing)

	seen := make(map[string]struct{}, len(existing))
	for _, e := range existing {
		if e.IdempotencyKey != "" {
			seen[e.IdempotencyKey] = struct{}{}
		}
	}

	nextSeq := len(existing) + 1
	for _, e := range incoming {
		// Idempotency-key de-duplication (plan §10.4: appending the same
		// idempotency key twice keeps exactly one event).
		if e.IdempotencyKey != "" {
			if _, dup := seen[e.IdempotencyKey]; dup {
				continue
			}
			seen[e.IdempotencyKey] = struct{}{}
		}
		e.RunID = runID
		e.Seq = nextSeq
		nextSeq++
		merged = append(merged, e)
		appended = append(appended, e)
	}
	return merged, appended, nil
}

// InMemoryStore is a goroutine-safe, in-process Store. It is the phase-1
// authoritative store for tests and the fake demo.
type InMemoryStore struct {
	mu   sync.Mutex
	runs map[string][]domain.Event
}

// NewInMemory returns an empty in-memory store.
func NewInMemory() *InMemoryStore {
	return &InMemoryStore{runs: make(map[string][]domain.Event)}
}

// Append implements Store.
func (s *InMemoryStore) Append(_ context.Context, runID string, events []domain.Event) ([]domain.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	merged, appended, err := appendToLog(s.runs[runID], runID, events)
	if err != nil {
		return nil, err
	}
	s.runs[runID] = merged
	return appended, nil
}

// ReadRun implements Store. It returns a copy so callers cannot mutate the log.
func (s *InMemoryStore) ReadRun(_ context.Context, runID string) ([]domain.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	src := s.runs[runID]
	out := make([]domain.Event, len(src))
	copy(out, src)
	return out, nil
}

// ListRuns implements Store.
func (s *InMemoryStore) ListRuns(_ context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ids := make([]string, 0, len(s.runs))
	for id := range s.runs {
		ids = append(ids, id)
	}
	sort.Strings(ids) // deterministic order — never rely on map iteration order
	return ids, nil
}
