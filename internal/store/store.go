// Package store defines the event-store abstraction and its implementations.
//
// The event log is the authoritative state (plan §3.3). Phase 1 shipped the
// in-memory and JSON-file stores behind a small interface; phase 2 (plan §11)
// adds the PostgreSQL store and the guarantees a durable authoritative log
// needs:
//
//   - optimistic-concurrency CAS on append (AppendChecked + RunVersion): a
//     stale writer is rejected with ErrVersionConflict, never silently
//     overwritten;
//   - a checkpoint snapshot of the reduced state (Checkpointer);
//   - attempt and artifact registration (ArtifactRegistry), with artifacts
//     registered only after a digest is known (plan §11.3).
//
// InMemoryStore and PostgresStore implement ALL of these, so the conformance
// suite runs identically against both (plan §11 "both implementations run the
// same interface tests"). JSONStore stays a lightweight EventStore for the CLI.
package store

import (
	"context"
	"errors"
	"sort"
	"sync"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

var (
	// ErrRunNotFound is returned when a run id is unknown to an operation that
	// requires the run to exist.
	ErrRunNotFound = errors.New("store: run not found")

	// ErrVersionConflict is the optimistic-concurrency (CAS) failure: the run's
	// current version did not match the expected version an AppendChecked caller
	// asserted (plan §11.2/§11.3 "stale version returns an explicit conflict, it
	// is never silently overwritten"). Nothing is written when this is returned.
	ErrVersionConflict = errors.New("store: run version conflict (stale write rejected)")

	// ErrFencedOut is the fencing failure (plan §12.2/§12.4): a writer presented
	// a fencing token older than the run's current authoritative token, so its
	// append is rejected and nothing is written. This is how an old worker whose
	// lease was taken over is prevented from ever polluting the log — even if it
	// wakes up mid-action and tries to write a result. The token floor is stored
	// per run and only ever increases.
	ErrFencedOut = errors.New("store: writer fenced out (stale fencing token)")
)

// AnyVersion, passed as the expected version, disables the CAS check. It is not
// used by AppendChecked (which is CAS by definition) but documents the intent of
// the plain Append path, which is idempotent-by-key rather than version-checked.
const AnyVersion int64 = -1

// Store is the event-log persistence abstraction (plan §11.2 "Store interface
// compatible with the in-memory implementation"). Implementations must:
//   - assign a gapless, 1-based per-run seq on append;
//   - de-duplicate by (run_id, idempotency_key): re-appending an existing key is
//     a no-op for that event;
//   - return events in seq order from ReadRun;
//   - expose the run's current version (== event count == last seq) so callers
//     can do optimistic concurrency via AppendChecked.
type Store interface {
	// Append appends events with idempotency-key de-duplication and NO version
	// assertion. It is the idempotent path used for run creation and durable
	// control events (pause/resume/cancel), which are made safe by their keys
	// rather than by CAS. Returns the events actually appended (deduped omitted).
	Append(ctx context.Context, runID string, events []domain.Event) ([]domain.Event, error)

	// AppendChecked is the optimistic-concurrency (CAS) append (plan §11.2):
	// it asserts the run's current version equals expectedVersion, then appends
	// atomically. If the version does not match it returns ErrVersionConflict and
	// writes nothing — two writers racing the same run means exactly one wins.
	// Event insert and version bump commit in ONE transaction (plan §11.3).
	AppendChecked(ctx context.Context, runID string, expectedVersion int64, events []domain.Event) ([]domain.Event, error)

	// ReadRun returns all events for runID ordered by seq. Unknown run -> empty
	// slice, nil error (an empty log reduces to the initial state).
	ReadRun(ctx context.Context, runID string) ([]domain.Event, error)

	// RunVersion returns the run's current version: the number of events in its
	// log, which equals its last seq. Unknown run -> 0, nil.
	RunVersion(ctx context.Context, runID string) (int64, error)

	// ListRuns returns known run ids in a deterministic (sorted) order.
	ListRuns(ctx context.Context) ([]string, error)
}

// FencedStore is the phase-3 fencing capability (plan §12.2/§12.4). A worker
// appends under a fencing token; the store rejects any token below the run's
// current floor with ErrFencedOut and raises the floor to the token used by a
// successful write. This is enforced in the SAME transaction as the append and
// the version CAS, so a stale worker can never interleave a write between the
// fence check and the insert. InMemoryStore and PostgresStore implement it.
type FencedStore interface {
	// AppendFenced is AppendChecked plus a fencing-token floor check. It:
	//   - rejects fencingToken < current floor with ErrFencedOut (writes nothing);
	//   - asserts the run version == expectedVersion (ErrVersionConflict if not);
	//   - appends atomically and raises the floor to fencingToken.
	// The events are stamped with workerID/fencingToken for audit.
	AppendFenced(ctx context.Context, runID string, expectedVersion int64, fencingToken int64, workerID string, events []domain.Event) ([]domain.Event, error)

	// FencingFloor returns the run's current fencing-token floor (0 if none).
	FencingFloor(ctx context.Context, runID string) (int64, error)

	// RaiseFencingFloor raises the run's floor to token if token is higher
	// (idempotent, never lowers it). A worker calls this the moment it acquires or
	// takes over a lease, so a superseded worker is fenced out IMMEDIATELY — not
	// only once the new holder makes its first write (plan §12.4 "stale worker
	// write rejected"). Racing takeovers are harmless: only the lease winner calls
	// this, and the update is monotonic.
	RaiseFencingFloor(ctx context.Context, runID string, token int64) error
}

// Checkpoint is a snapshot of a run's reduced state at a given seq (plan §11.2).
// It is a pure optimization: correctness never depends on it — rebuilding from
// the event log must always equal the checkpointed state.
type Checkpoint struct {
	RunID string
	Seq   int64
	State domain.State
}

// Checkpointer is the optional checkpoint-snapshot capability. InMemoryStore and
// PostgresStore implement it; JSONStore does not (the CLI never checkpoints).
type Checkpointer interface {
	// SaveCheckpoint records the reduced state at seq. Re-saving the same
	// (run, seq) overwrites — a checkpoint is idempotent by position.
	SaveCheckpoint(ctx context.Context, runID string, seq int64, state domain.State) error
	// LatestCheckpoint returns the highest-seq checkpoint for a run, or nil if
	// none exists.
	LatestCheckpoint(ctx context.Context, runID string) (*Checkpoint, error)
}

// Attempt mirrors the attempts table row (plan §6.2).
type Attempt struct {
	AttemptID       string
	RunID           string
	Number          int
	WorkspaceDigest string
	Reason          string
}

// Artifact mirrors the artifacts table row (plan §6.2). Digest MUST be non-empty
// at registration: an artifact is registered only after its content is fully
// written and its digest computed (plan §11.3).
type Artifact struct {
	ArtifactID string
	RunID      string
	AttemptID  string
	Type       string
	Digest     string
	Path       string
	Size       int64
}

// ErrArtifactNoDigest is returned by RegisterArtifact when Digest is empty. This
// enforces plan §11.3 "an artifact is registered only after its digest is
// computed" at the store boundary.
var ErrArtifactNoDigest = errors.New("store: artifact digest is required before registration")

// ArtifactRegistry is the optional attempt/artifact capability. InMemoryStore
// and PostgresStore implement it.
type ArtifactRegistry interface {
	RecordAttempt(ctx context.Context, a Attempt) error
	RegisterArtifact(ctx context.Context, art Artifact) error
	ListArtifacts(ctx context.Context, runID string) ([]Artifact, error)
}

// FullStore is the union every phase-2 real store satisfies. The conformance
// suite is written against it so the same tests exercise memory and PostgreSQL.
type FullStore interface {
	Store
	Checkpointer
	ArtifactRegistry
}

// appendToLog is the single pure append routine shared by the in-process
// implementations. It never reads a clock or randomness; seq is derived purely
// from the existing log length, so given the same existing log and incoming
// events it always returns the same result — which is what keeps replay
// deterministic. Idempotency-key de-duplication (plan §11.2) drops events whose
// key already exists in the run (or earlier in the same batch).
func appendToLog(existing []domain.Event, runID string, incoming []domain.Event) (merged, appended []domain.Event) {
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
	return merged, appended
}

// InMemoryStore is a goroutine-safe, in-process FullStore. It is the
// authoritative store for unit tests and the fake demo, and the reference
// implementation the PostgreSQL store must match under the conformance suite.
type InMemoryStore struct {
	mu          sync.Mutex
	runs        map[string][]domain.Event
	checkpoints map[string]Checkpoint // latest per run
	attempts    map[string][]Attempt
	artifacts   map[string][]Artifact
	// fenceFloor is the per-run fencing-token floor: a write with a lower token is
	// rejected (plan §12.2). It only ever increases.
	fenceFloor map[string]int64
}

// NewInMemory returns an empty in-memory store.
func NewInMemory() *InMemoryStore {
	return &InMemoryStore{
		runs:        make(map[string][]domain.Event),
		checkpoints: make(map[string]Checkpoint),
		attempts:    make(map[string][]Attempt),
		artifacts:   make(map[string][]Artifact),
		fenceFloor:  make(map[string]int64),
	}
}

// Append implements Store (idempotent, no CAS).
func (s *InMemoryStore) Append(_ context.Context, runID string, events []domain.Event) ([]domain.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	merged, appended := appendToLog(s.runs[runID], runID, events)
	s.runs[runID] = merged
	return appended, nil
}

// AppendChecked implements Store (CAS). It asserts the current version equals
// expectedVersion before appending; a mismatch returns ErrVersionConflict and
// mutates nothing.
func (s *InMemoryStore) AppendChecked(_ context.Context, runID string, expectedVersion int64, events []domain.Event) ([]domain.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cur := int64(len(s.runs[runID]))
	if expectedVersion != AnyVersion && expectedVersion != cur {
		return nil, ErrVersionConflict
	}
	merged, appended := appendToLog(s.runs[runID], runID, events)
	s.runs[runID] = merged
	return appended, nil
}

// AppendFenced implements FencedStore. It performs the fencing-token floor check,
// the version CAS, and the append atomically under the store lock — the same
// all-or-nothing guarantee the PostgreSQL implementation gets from a transaction.
func (s *InMemoryStore) AppendFenced(_ context.Context, runID string, expectedVersion, fencingToken int64, workerID string, events []domain.Event) ([]domain.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Fence first: a stale token is rejected before anything else (plan §12.2).
	if fencingToken < s.fenceFloor[runID] {
		return nil, ErrFencedOut
	}
	cur := int64(len(s.runs[runID]))
	if expectedVersion != AnyVersion && expectedVersion != cur {
		return nil, ErrVersionConflict
	}

	// Stamp worker/token onto each event for audit before appending.
	stamped := make([]domain.Event, len(events))
	for i, e := range events {
		e.WorkerID = workerID
		e.FencingToken = fencingToken
		stamped[i] = e
	}
	merged, appended := appendToLog(s.runs[runID], runID, stamped)
	s.runs[runID] = merged
	// Raise the floor to this token on a successful write.
	if fencingToken > s.fenceFloor[runID] {
		s.fenceFloor[runID] = fencingToken
	}
	return appended, nil
}

// FencingFloor implements FencedStore.
func (s *InMemoryStore) FencingFloor(_ context.Context, runID string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fenceFloor[runID], nil
}

// RaiseFencingFloor implements FencedStore: monotonically raise the floor.
func (s *InMemoryStore) RaiseFencingFloor(_ context.Context, runID string, token int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if token > s.fenceFloor[runID] {
		s.fenceFloor[runID] = token
	}
	return nil
}
func (s *InMemoryStore) ReadRun(_ context.Context, runID string) ([]domain.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	src := s.runs[runID]
	out := make([]domain.Event, len(src))
	copy(out, src)
	return out, nil
}

// RunVersion implements Store.
func (s *InMemoryStore) RunVersion(_ context.Context, runID string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(len(s.runs[runID])), nil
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

// SaveCheckpoint implements Checkpointer.
func (s *InMemoryStore) SaveCheckpoint(_ context.Context, runID string, seq int64, state domain.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkpoints[runID] = Checkpoint{RunID: runID, Seq: seq, State: state}
	return nil
}

// LatestCheckpoint implements Checkpointer.
func (s *InMemoryStore) LatestCheckpoint(_ context.Context, runID string) (*Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp, ok := s.checkpoints[runID]
	if !ok {
		return nil, nil
	}
	out := cp
	return &out, nil
}

// RecordAttempt implements ArtifactRegistry.
func (s *InMemoryStore) RecordAttempt(_ context.Context, a Attempt) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts[a.RunID] = append(s.attempts[a.RunID], a)
	return nil
}

// RegisterArtifact implements ArtifactRegistry. Rejects a missing digest so an
// artifact can only be registered after its content digest is computed.
func (s *InMemoryStore) RegisterArtifact(_ context.Context, art Artifact) error {
	if art.Digest == "" {
		return ErrArtifactNoDigest
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.artifacts[art.RunID] = append(s.artifacts[art.RunID], art)
	return nil
}

// ListArtifacts implements ArtifactRegistry.
func (s *InMemoryStore) ListArtifacts(_ context.Context, runID string) ([]Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.artifacts[runID]
	out := make([]Artifact, len(src))
	copy(out, src)
	return out, nil
}

// compile-time checks.
var (
	_ Store            = (*InMemoryStore)(nil)
	_ FullStore        = (*InMemoryStore)(nil)
	_ Checkpointer     = (*InMemoryStore)(nil)
	_ ArtifactRegistry = (*InMemoryStore)(nil)
	_ FencedStore      = (*InMemoryStore)(nil)
)
