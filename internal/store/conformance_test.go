package store

import (
	"context"
	"testing"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

// conformance_test.go holds the store conformance suite: one set of assertions
// that every FullStore must satisfy (plan §11 "both implementations run the
// same interface tests"). It lives in a _test.go file with NO build tag, so it
// never enters a production build but is visible to both:
//   - the plain unit test that runs it against InMemoryStore (below,
//     TestInMemoryConformance);
//   - the `integration`-tagged test that runs it against PostgresStore
//     (pg_integration_test.go).

// TestInMemoryConformance runs the full suite against the in-memory store. This
// is the reference implementation; PostgresStore must match it byte for byte
// under `go test -tags=integration`.
func TestInMemoryConformance(t *testing.T) {
	RunConformance(t, func(t *testing.T) FullStore { return NewInMemory() })
}

// RunConformance runs every FullStore assertion against a freshly-provided store.
// newStore must return an EMPTY (clean-namespace) store on each call.
func RunConformance(t *testing.T, newStore func(t *testing.T) FullStore) {
	t.Helper()

	t.Run("AppendAssignsGaplessSeq", func(t *testing.T) {
		s := newStore(t)
		in := []domain.Event{
			{Type: domain.EventRunCreated, IdempotencyKey: "r/create"},
			{Type: domain.EventAttemptStarted},
			{Type: domain.EventReasoningCompleted},
		}
		appended, err := s.Append(bg(), "run-x", in)
		if err != nil {
			t.Fatalf("Append: %v", err)
		}
		if len(appended) != 3 {
			t.Fatalf("appended %d, want 3", len(appended))
		}
		got, err := s.ReadRun(bg(), "run-x")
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
		if _, err := domain.Reduce(got); err != nil {
			t.Fatalf("Reduce(stored) = %v, want nil", err)
		}
	})

	t.Run("RunVersionTracksEventCount", func(t *testing.T) {
		s := newStore(t)
		if v, _ := s.RunVersion(bg(), "run-v"); v != 0 {
			t.Fatalf("unknown run version = %d, want 0", v)
		}
		mustAppend(t, s, "run-v", domain.Event{Type: domain.EventRunCreated, IdempotencyKey: "c"})
		mustAppend(t, s, "run-v", domain.Event{Type: domain.EventAttemptStarted})
		v, err := s.RunVersion(bg(), "run-v")
		if err != nil {
			t.Fatalf("RunVersion: %v", err)
		}
		if v != 2 {
			t.Fatalf("version = %d, want 2", v)
		}
	})

	// §11.4 — duplicate idempotency key does not produce a duplicate event.
	t.Run("IdempotencyKeyDedup", func(t *testing.T) {
		s := newStore(t)
		ev := domain.Event{Type: domain.EventRunCreated, IdempotencyKey: "k1"}
		first, err := s.Append(bg(), "run-y", []domain.Event{ev})
		if err != nil || len(first) != 1 {
			t.Fatalf("Append#1 = %v, appended %d (want 1)", err, len(first))
		}
		second, err := s.Append(bg(), "run-y", []domain.Event{ev})
		if err != nil {
			t.Fatalf("Append#2: %v", err)
		}
		if len(second) != 0 {
			t.Fatalf("Append#2 appended %d, want 0 (deduped)", len(second))
		}
		got, _ := s.ReadRun(bg(), "run-y")
		if len(got) != 1 {
			t.Fatalf("log has %d events, want exactly 1 after dedup", len(got))
		}
		if v, _ := s.RunVersion(bg(), "run-y"); v != 1 {
			t.Fatalf("version after dedup = %d, want 1", v)
		}
	})

	t.Run("IdempotencyKeyDedupWithinBatch", func(t *testing.T) {
		s := newStore(t)
		batch := []domain.Event{
			{Type: domain.EventRunCreated, IdempotencyKey: "a"},
			{Type: domain.EventAttemptStarted, IdempotencyKey: "b"},
			{Type: domain.EventReasoningPlanned, IdempotencyKey: "a"}, // dup of first
		}
		appended, err := s.Append(bg(), "run-z", batch)
		if err != nil {
			t.Fatalf("Append: %v", err)
		}
		if len(appended) != 2 {
			t.Fatalf("appended %d, want 2 (one deduped in-batch)", len(appended))
		}
	})

	t.Run("ReadUnknownRunIsEmpty", func(t *testing.T) {
		s := newStore(t)
		got, err := s.ReadRun(bg(), "nope")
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

	// CAS: AppendChecked with the right version succeeds and bumps the version.
	t.Run("AppendCheckedHappyPath", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.AppendChecked(bg(), "run-cas", 0, []domain.Event{
			{Type: domain.EventRunCreated, IdempotencyKey: "c"},
		}); err != nil {
			t.Fatalf("AppendChecked@0: %v", err)
		}
		if _, err := s.AppendChecked(bg(), "run-cas", 1, []domain.Event{
			{Type: domain.EventAttemptStarted},
		}); err != nil {
			t.Fatalf("AppendChecked@1: %v", err)
		}
		if v, _ := s.RunVersion(bg(), "run-cas"); v != 2 {
			t.Fatalf("version = %d, want 2", v)
		}
	})

	// §11.4 — CAS conflict: a stale expected version is rejected, nothing written.
	t.Run("AppendCheckedStaleVersionConflict", func(t *testing.T) {
		s := newStore(t)
		mustAppendChecked(t, s, "run-conf", 0, domain.Event{Type: domain.EventRunCreated, IdempotencyKey: "c"})
		mustAppendChecked(t, s, "run-conf", 1, domain.Event{Type: domain.EventAttemptStarted})
		// Version is now 2. A writer that still thinks it is 1 must be rejected.
		_, err := s.AppendChecked(bg(), "run-conf", 1, []domain.Event{
			{Type: domain.EventReasoningCompleted},
		})
		if err != ErrVersionConflict {
			t.Fatalf("stale AppendChecked = %v, want ErrVersionConflict", err)
		}
		if v, _ := s.RunVersion(bg(), "run-conf"); v != 2 {
			t.Fatalf("version after rejected write = %d, want 2 (unchanged)", v)
		}
		got, _ := s.ReadRun(bg(), "run-conf")
		if len(got) != 2 {
			t.Fatalf("log grew to %d after rejected write, want 2", len(got))
		}
	})

	// §11.4 — checkpoint before/after rebuild is field-for-field identical.
	t.Run("CheckpointRoundTrips", func(t *testing.T) {
		s := newStore(t)
		seedHappyPath(t, s, "run-cp")
		events, _ := s.ReadRun(bg(), "run-cp")
		state, err := domain.Reduce(events)
		if err != nil {
			t.Fatalf("Reduce: %v", err)
		}
		if err := s.SaveCheckpoint(bg(), "run-cp", int64(len(events)), state); err != nil {
			t.Fatalf("SaveCheckpoint: %v", err)
		}
		cp, err := s.LatestCheckpoint(bg(), "run-cp")
		if err != nil {
			t.Fatalf("LatestCheckpoint: %v", err)
		}
		if cp == nil {
			t.Fatal("LatestCheckpoint = nil, want a checkpoint")
		}
		if cp.Seq != int64(len(events)) {
			t.Fatalf("checkpoint seq = %d, want %d", cp.Seq, len(events))
		}
		assertStateEqual(t, cp.State, state)
	})

	t.Run("LatestCheckpointNilWhenNone", func(t *testing.T) {
		s := newStore(t)
		seedHappyPath(t, s, "run-nocp")
		cp, err := s.LatestCheckpoint(bg(), "run-nocp")
		if err != nil {
			t.Fatalf("LatestCheckpoint: %v", err)
		}
		if cp != nil {
			t.Fatalf("LatestCheckpoint = %+v, want nil (none saved)", cp)
		}
	})

	// Artifact registration requires a digest (plan §11.3).
	t.Run("ArtifactRequiresDigest", func(t *testing.T) {
		s := newStore(t)
		seedHappyPath(t, s, "run-art")
		err := s.RegisterArtifact(bg(), Artifact{ArtifactID: "a1", RunID: "run-art", Type: "patch"})
		if err != ErrArtifactNoDigest {
			t.Fatalf("RegisterArtifact(no digest) = %v, want ErrArtifactNoDigest", err)
		}
		if err := s.RegisterArtifact(bg(), Artifact{
			ArtifactID: "a1", RunID: "run-art", Type: "patch", Digest: "sha256:abc", Size: 12,
		}); err != nil {
			t.Fatalf("RegisterArtifact(with digest): %v", err)
		}
		arts, err := s.ListArtifacts(bg(), "run-art")
		if err != nil {
			t.Fatalf("ListArtifacts: %v", err)
		}
		if len(arts) != 1 || arts[0].Digest != "sha256:abc" {
			t.Fatalf("artifacts = %+v, want one with digest sha256:abc", arts)
		}
	})

	t.Run("RecordAttempt", func(t *testing.T) {
		s := newStore(t)
		seedHappyPath(t, s, "run-att")
		if err := s.RecordAttempt(bg(), Attempt{
			AttemptID: "run-att/1", RunID: "run-att", Number: 1, Reason: "initial",
		}); err != nil {
			t.Fatalf("RecordAttempt: %v", err)
		}
		// Idempotent: recording the same attempt id again is a no-op, not an error.
		if err := s.RecordAttempt(bg(), Attempt{
			AttemptID: "run-att/1", RunID: "run-att", Number: 1, Reason: "initial",
		}); err != nil {
			t.Fatalf("RecordAttempt#2: %v", err)
		}
	})

	// §11.4 — 1000-event rebuild is consistent (state stable, log gapless).
	t.Run("ThousandEventRebuildConsistent", func(t *testing.T) {
		s := newStore(t)
		runID := "run-1k"
		total := seedLongRun(t, s, runID, 1000)
		events, err := s.ReadRun(bg(), runID)
		if err != nil {
			t.Fatalf("ReadRun: %v", err)
		}
		if len(events) != total {
			t.Fatalf("read %d events, want %d", len(events), total)
		}
		for i, e := range events {
			if e.Seq != i+1 {
				t.Fatalf("event %d seq = %d, want %d (gap)", i, e.Seq, i+1)
			}
		}
		st1, err := domain.Reduce(events)
		if err != nil {
			t.Fatalf("Reduce#1: %v", err)
		}
		st2, _ := domain.Reduce(events)
		assertStateEqual(t, st1, st2)
		if v, _ := s.RunVersion(bg(), runID); v != int64(total) {
			t.Fatalf("version = %d, want %d", v, total)
		}
	})
}

// --- helpers shared by unit and integration variants ---

func bg() context.Context { return context.Background() }

func mustAppend(t *testing.T, s Store, runID string, ev domain.Event) {
	t.Helper()
	if _, err := s.Append(bg(), runID, []domain.Event{ev}); err != nil {
		t.Fatalf("Append %s: %v", ev.Type, err)
	}
}

func mustAppendChecked(t *testing.T, s Store, runID string, version int64, ev domain.Event) {
	t.Helper()
	if _, err := s.AppendChecked(bg(), runID, version, []domain.Event{ev}); err != nil {
		t.Fatalf("AppendChecked %s @%d: %v", ev.Type, version, err)
	}
}

// seedHappyPath appends the canonical create->succeeded log (plan §10.5).
func seedHappyPath(t *testing.T, s Store, runID string) {
	t.Helper()
	events := []domain.Event{
		{Type: domain.EventRunCreated, IdempotencyKey: runID + "/create", Payload: domain.Payload{ScenarioID: "demo", SpecHash: "hash-abc"}},
		{Type: domain.EventAttemptStarted, Payload: domain.Payload{AttemptNumber: 1}},
		{Type: domain.EventReasoningCompleted, Payload: domain.Payload{ReasoningSummary: "ok"}},
		{Type: domain.EventVerificationPassed},
		{Type: domain.EventRunSucceeded},
	}
	if _, err := s.Append(bg(), runID, events); err != nil {
		t.Fatalf("seedHappyPath: %v", err)
	}
}

// seedLongRun builds a legal log with at least `min` events by looping
// verify-fail -> repair -> new attempt -> reason, then finishing successfully.
// Returns the exact number of events written.
func seedLongRun(t *testing.T, s Store, runID string, min int) int {
	t.Helper()
	events := []domain.Event{
		{Type: domain.EventRunCreated, IdempotencyKey: runID + "/create", Payload: domain.Payload{ScenarioID: "demo", SpecHash: "h"}},
		{Type: domain.EventAttemptStarted, Payload: domain.Payload{AttemptNumber: 1}},
		{Type: domain.EventReasoningCompleted},
	}
	// Each repair cycle adds 3 events: VerificationFailed, AttemptStarted,
	// ReasoningCompleted. We stop shy of `min` then finish with
	// VerificationPassed + RunSucceeded (2 events).
	attempt := 1
	for len(events) < min-2 {
		attempt++
		events = append(events,
			domain.Event{Type: domain.EventVerificationFailed, Payload: domain.Payload{Reason: "still failing"}},
			domain.Event{Type: domain.EventAttemptStarted, Payload: domain.Payload{AttemptNumber: attempt}},
			domain.Event{Type: domain.EventReasoningCompleted},
		)
	}
	events = append(events,
		domain.Event{Type: domain.EventVerificationPassed},
		domain.Event{Type: domain.EventRunSucceeded},
	)
	if _, err := s.Append(bg(), runID, events); err != nil {
		t.Fatalf("seedLongRun: %v", err)
	}
	return len(events)
}

// assertStateEqual compares two reduced states field by field (plan §11.5
// "compare field by field, not just the final Status").
func assertStateEqual(t *testing.T, got, want domain.State) {
	t.Helper()
	if got.Exists != want.Exists {
		t.Errorf("Exists = %v, want %v", got.Exists, want.Exists)
	}
	if got.RunID != want.RunID {
		t.Errorf("RunID = %q, want %q", got.RunID, want.RunID)
	}
	if got.ScenarioID != want.ScenarioID {
		t.Errorf("ScenarioID = %q, want %q", got.ScenarioID, want.ScenarioID)
	}
	if got.SpecHash != want.SpecHash {
		t.Errorf("SpecHash = %q, want %q", got.SpecHash, want.SpecHash)
	}
	if got.Status != want.Status {
		t.Errorf("Status = %q, want %q", got.Status, want.Status)
	}
	if got.Desired != want.Desired {
		t.Errorf("Desired = %q, want %q", got.Desired, want.Desired)
	}
	if got.PrePauseStatus != want.PrePauseStatus {
		t.Errorf("PrePauseStatus = %q, want %q", got.PrePauseStatus, want.PrePauseStatus)
	}
	if got.CurrentAttempt != want.CurrentAttempt {
		t.Errorf("CurrentAttempt = %d, want %d", got.CurrentAttempt, want.CurrentAttempt)
	}
	if got.Verified != want.Verified {
		t.Errorf("Verified = %v, want %v", got.Verified, want.Verified)
	}
	if got.LastSeq != want.LastSeq {
		t.Errorf("LastSeq = %d, want %d", got.LastSeq, want.LastSeq)
	}
	if got.FailureReason != want.FailureReason {
		t.Errorf("FailureReason = %q, want %q", got.FailureReason, want.FailureReason)
	}
}
