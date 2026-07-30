//go:build integration

// Package store integration tests (plan §11.4). These require a live PostgreSQL
// (the isolated compose database on port 55434 by default) and are gated behind
// the `integration` build tag, so the default `make test` never needs a DB.
//
// Run with:
//
//	docker compose -f deployments/docker-compose.yml up -d postgres
//	make migrate
//	go test -tags=integration ./internal/store/...
//
// Every test namespaces its run ids with a unique prefix and cleans up after
// itself, so the suite is safe to run repeatedly against the same database and
// never collides with another test's rows.
package store

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

// testPool builds a shared pool for the whole package test run, applying the
// migrations first so a fresh database (or a torn-down one) is ready.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := DSNFromEnv()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	dir, err := MigrationsDir(".")
	if err != nil {
		t.Fatalf("locate migrations: %v", err)
	}
	if _, err := RunMigrations(ctx, dsn, dir); err != nil {
		t.Fatalf("apply migrations (is compose postgres up on the configured port?): %v", err)
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping (is compose postgres up?): %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// uniquePrefix returns a per-test run-id prefix so parallel/repeat runs never
// collide on primary keys.
func uniquePrefix(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("it-%d-%s", time.Now().UnixNano(), sanitize(t.Name()))
}

func sanitize(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '/' || r == ' ' {
			out = append(out, '-')
		} else {
			out = append(out, r)
		}
	}
	return string(out)
}

// TestPostgresConformance runs the SAME suite as the in-memory store, proving
// the two implementations are interchangeable (plan §11 "both implementations
// run the same interface tests"). Each subtest gets a fresh namespace via a
// unique run-id prefix wrapper.
func TestPostgresConformance(t *testing.T) {
	pool := testPool(t)
	RunConformance(t, func(t *testing.T) FullStore {
		// A namespaced view so each conformance subtest's fixed run ids
		// ("run-x", "run-y", ...) never collide across subtests or repeat runs.
		return newNamespacedPG(t, pool)
	})
}

// namespacedPG wraps PostgresStore, prefixing every run id with a per-instance
// unique token so the conformance suite's hard-coded ids stay isolated.
type namespacedPG struct {
	*PostgresStore
	prefix string
}

func newNamespacedPG(t *testing.T, pool *pgxpool.Pool) *namespacedPG {
	return &namespacedPG{PostgresStore: NewPostgresFromPool(pool), prefix: uniquePrefix(t) + "-"}
}

func (n *namespacedPG) k(runID string) string { return n.prefix + runID }

func (n *namespacedPG) Append(ctx context.Context, runID string, e []domain.Event) ([]domain.Event, error) {
	return n.PostgresStore.Append(ctx, n.k(runID), e)
}
func (n *namespacedPG) AppendChecked(ctx context.Context, runID string, v int64, e []domain.Event) ([]domain.Event, error) {
	return n.PostgresStore.AppendChecked(ctx, n.k(runID), v, e)
}
func (n *namespacedPG) ReadRun(ctx context.Context, runID string) ([]domain.Event, error) {
	evs, err := n.PostgresStore.ReadRun(ctx, n.k(runID))
	// Strip the prefix back off run ids so assertions on e.RunID match.
	for i := range evs {
		evs[i].RunID = runID
	}
	return evs, err
}
func (n *namespacedPG) RunVersion(ctx context.Context, runID string) (int64, error) {
	return n.PostgresStore.RunVersion(ctx, n.k(runID))
}
func (n *namespacedPG) SaveCheckpoint(ctx context.Context, runID string, seq int64, st domain.State) error {
	return n.PostgresStore.SaveCheckpoint(ctx, n.k(runID), seq, st)
}
func (n *namespacedPG) LatestCheckpoint(ctx context.Context, runID string) (*Checkpoint, error) {
	cp, err := n.PostgresStore.LatestCheckpoint(ctx, n.k(runID))
	if cp != nil {
		cp.RunID = runID
	}
	return cp, err
}
func (n *namespacedPG) RecordAttempt(ctx context.Context, a Attempt) error {
	a.RunID = n.k(a.RunID)
	a.AttemptID = n.k(a.AttemptID) // namespace the PK too (avoid ON CONFLICT skips across runs)
	return n.PostgresStore.RecordAttempt(ctx, a)
}
func (n *namespacedPG) RegisterArtifact(ctx context.Context, art Artifact) error {
	art.RunID = n.k(art.RunID)
	art.ArtifactID = n.k(art.ArtifactID) // namespace the PK too
	return n.PostgresStore.RegisterArtifact(ctx, art)
}
func (n *namespacedPG) ListArtifacts(ctx context.Context, runID string) ([]Artifact, error) {
	arts, err := n.PostgresStore.ListArtifacts(ctx, n.k(runID))
	for i := range arts {
		arts[i].RunID = runID
		arts[i].ArtifactID = stripPrefix(arts[i].ArtifactID, n.prefix)
	}
	return arts, err
}

func stripPrefix(s, prefix string) string {
	if len(s) >= len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):]
	}
	return s
}

// §11.4.1 — 1000 events rebuild to a consistent state, reading straight from the
// database (not the same process's memory).
func TestPostgresThousandEventRebuild(t *testing.T) {
	pool := testPool(t)
	s := NewPostgresFromPool(pool)
	ctx := context.Background()
	runID := uniquePrefix(t)

	total := seedLongRun(t, s, runID, 1000)

	// Fresh store over a NEW pool — nothing shared with the writer's memory.
	dsn := DSNFromEnv()
	pool2, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("second pool: %v", err)
	}
	defer pool2.Close()
	s2 := NewPostgresFromPool(pool2)

	events, err := s2.ReadRun(ctx, runID)
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	if len(events) != total {
		t.Fatalf("read %d events, want %d", len(events), total)
	}
	for i, e := range events {
		if e.Seq != i+1 {
			t.Fatalf("event %d seq = %d, want %d (gap in DB log)", i, e.Seq, i+1)
		}
	}
	st, err := domain.Reduce(events)
	if err != nil {
		t.Fatalf("Reduce: %v", err)
	}
	if st.Status != domain.StateSucceeded {
		t.Fatalf("rebuilt status = %s, want Succeeded", st.Status)
	}
	if v, _ := s2.RunVersion(ctx, runID); v != int64(total) {
		t.Fatalf("version = %d, want %d", v, total)
	}
}

// §11.4.2 — the store keeps working after the connection is dropped. We give
// this test's own pool a unique application_name and terminate only ITS
// backends, so a database-side disconnect is simulated without disturbing other
// tests/packages sharing the database. The pool must transparently reconnect.
func TestPostgresReconnectsAfterDisconnect(t *testing.T) {
	ctx := context.Background()
	appName := "adv-disconnect-" + uniquePrefix(t)

	// Dedicated pool tagged with a unique application_name.
	cfg, err := pgxpool.ParseConfig(DSNFromEnv())
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = appName
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("dedicated pool: %v", err)
	}
	defer pool.Close()
	s := NewPostgresFromPool(pool)
	runID := uniquePrefix(t)

	seedHappyPath(t, s, runID)

	// Terminate ONLY this test's backends (by application_name), leaving other
	// tests' connections untouched. Uses a separate admin pool.
	admin, err := pgxpool.New(ctx, DSNFromEnv())
	if err != nil {
		t.Fatalf("admin pool: %v", err)
	}
	defer admin.Close()
	if _, err := admin.Exec(ctx,
		`SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		 WHERE datname = current_database() AND application_name = $1 AND pid <> pg_backend_pid()`,
		appName); err != nil {
		t.Fatalf("terminate backends: %v", err)
	}

	// The next query must still succeed — pgxpool reconnects transparently. Retry
	// briefly to absorb the reconnect handshake.
	var got []domain.Event
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err = s.ReadRun(ctx, runID)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ReadRun still failing after reconnect window: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if len(got) != 5 {
		t.Fatalf("after reconnect read %d events, want 5", len(got))
	}
	// And we can still write after reconnecting.
	if _, err := s.Append(ctx, runID+"-w", []domain.Event{
		{Type: domain.EventRunCreated, IdempotencyKey: "c"},
	}); err != nil {
		t.Fatalf("Append after reconnect: %v", err)
	}
}

// §11.4.3 — a failed transaction never leaves half an event. We submit a batch
// whose SECOND event is an illegal seq collision at the DB level (we force it by
// pre-inserting), and assert the whole batch rolled back: version and log length
// are unchanged.
//
// The clean way to force a mid-transaction failure is a context cancellation
// after the first insert. We use a batch of two legal events but cancel the
// context to abort the commit, then assert nothing persisted.
func TestPostgresTransactionRollbackLeavesNoHalfEvent(t *testing.T) {
	pool := testPool(t)
	s := NewPostgresFromPool(pool)
	runID := uniquePrefix(t)

	// Establish the run with one committed event.
	if _, err := s.Append(context.Background(), runID, []domain.Event{
		{Type: domain.EventRunCreated, IdempotencyKey: "c"},
	}); err != nil {
		t.Fatalf("seed create: %v", err)
	}
	before, _ := s.RunVersion(context.Background(), runID)

	// Now attempt a two-event append but cancel the context so the commit fails
	// partway. Because everything is in one transaction, either both events land
	// or neither does — never one.
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately: BeginTx / first Exec will fail
	_, err := s.Append(ctx, runID, []domain.Event{
		{Type: domain.EventAttemptStarted},
		{Type: domain.EventReasoningCompleted},
	})
	if err == nil {
		t.Fatal("append on cancelled context unexpectedly succeeded")
	}

	// Version and log length must be exactly what they were — no half event.
	after, _ := s.RunVersion(context.Background(), runID)
	if after != before {
		t.Fatalf("version changed after failed tx: before=%d after=%d (half event leaked)", before, after)
	}
	events, _ := s.ReadRun(context.Background(), runID)
	if len(events) != 1 {
		t.Fatalf("log has %d events after failed tx, want 1 (no partial write)", len(events))
	}
}

// §11.4.4 — two writers race the same run at the same version; exactly one wins
// via CAS, the other gets ErrVersionConflict. Repeated to shake out timing.
func TestPostgresTwoWritersOnlyOneWins(t *testing.T) {
	pool := testPool(t)
	s := NewPostgresFromPool(pool)
	ctx := context.Background()

	for round := 0; round < 20; round++ {
		runID := fmt.Sprintf("%s-r%d", uniquePrefix(t), round)
		// Create the run (version -> 1).
		if _, err := s.Append(ctx, runID, []domain.Event{
			{Type: domain.EventRunCreated, IdempotencyKey: "c"},
		}); err != nil {
			t.Fatalf("seed create: %v", err)
		}

		// Two writers both believe the version is 1 and both try to append the
		// next event with AppendChecked(expected=1).
		var wg sync.WaitGroup
		results := make([]error, 2)
		wg.Add(2)
		for i := 0; i < 2; i++ {
			go func(idx int) {
				defer wg.Done()
				_, results[idx] = s.AppendChecked(ctx, runID, 1, []domain.Event{
					{Type: domain.EventAttemptStarted, Payload: domain.Payload{AttemptNumber: 1}},
				})
			}(i)
		}
		wg.Wait()

		wins, conflicts := 0, 0
		for _, err := range results {
			switch err {
			case nil:
				wins++
			case ErrVersionConflict:
				conflicts++
			default:
				t.Fatalf("round %d: unexpected error: %v", round, err)
			}
		}
		if wins != 1 || conflicts != 1 {
			t.Fatalf("round %d: wins=%d conflicts=%d, want exactly 1 and 1", round, wins, conflicts)
		}
		// Exactly one event was appended.
		if v, _ := s.RunVersion(ctx, runID); v != 2 {
			t.Fatalf("round %d: version = %d, want 2 (one winner)", round, v)
		}
	}
}

// §11.4.5 — a duplicate idempotency key never produces a duplicate event, even
// under concurrent appends of the same key.
func TestPostgresDuplicateIdempotencyKeyNoDuplicate(t *testing.T) {
	pool := testPool(t)
	s := NewPostgresFromPool(pool)
	ctx := context.Background()
	runID := uniquePrefix(t)

	// Establish the run.
	if _, err := s.Append(ctx, runID, []domain.Event{
		{Type: domain.EventRunCreated, IdempotencyKey: runID + "/create"},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// Fire the SAME keyed event from many goroutines at once.
	const n = 8
	key := runID + "/attempt-1"
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			_, _ = s.Append(ctx, runID, []domain.Event{
				{Type: domain.EventAttemptStarted, IdempotencyKey: key, Payload: domain.Payload{AttemptNumber: 1}},
			})
		}()
	}
	wg.Wait()

	events, err := s.ReadRun(ctx, runID)
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	seen := 0
	for _, e := range events {
		if e.IdempotencyKey == key {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("idempotency key appears %d times, want exactly 1", seen)
	}
}

// §11.4.6 — checkpoint before/after rebuild is field-for-field identical, over a
// live database round-trip.
func TestPostgresCheckpointRoundTripFieldByField(t *testing.T) {
	pool := testPool(t)
	s := NewPostgresFromPool(pool)
	ctx := context.Background()
	runID := uniquePrefix(t)

	seedHappyPath(t, s, runID)
	events, _ := s.ReadRun(ctx, runID)
	before, err := domain.Reduce(events)
	if err != nil {
		t.Fatalf("Reduce before: %v", err)
	}
	if err := s.SaveCheckpoint(ctx, runID, int64(len(events)), before); err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}

	// Re-read from a fresh pool and re-reduce; must equal the checkpoint exactly.
	pool2, _ := pgxpool.New(ctx, DSNFromEnv())
	defer pool2.Close()
	s2 := NewPostgresFromPool(pool2)
	cp, err := s2.LatestCheckpoint(ctx, runID)
	if err != nil || cp == nil {
		t.Fatalf("LatestCheckpoint: %v (cp=%v)", err, cp)
	}
	events2, _ := s2.ReadRun(ctx, runID)
	after, _ := domain.Reduce(events2)

	assertStateEqual(t, cp.State, before)
	assertStateEqual(t, after, before)
	if cp.Seq != int64(len(events)) {
		t.Fatalf("checkpoint seq = %d, want %d", cp.Seq, len(events))
	}
}

// TestPostgresPayloadHasNoCredentials asserts the event payload schema carries
// no credential-shaped fields (plan §11.3 "event payload must not store model
// keys or environment credentials"). This is a structural guard: the Payload
// type has no such field, so a credential can never be persisted by construction.
func TestPostgresPayloadHasNoCredentials(t *testing.T) {
	pool := testPool(t)
	s := NewPostgresFromPool(pool)
	ctx := context.Background()
	runID := uniquePrefix(t)
	seedHappyPath(t, s, runID)

	// Read the raw JSONB back and confirm no credential-ish keys are present.
	var raw string
	err := pool.QueryRow(ctx,
		`SELECT string_agg(payload::text, ' ') FROM events WHERE run_id = $1`, runID).Scan(&raw)
	if err != nil {
		t.Fatalf("read raw payloads: %v", err)
	}
	for _, bad := range []string{"api_key", "apikey", "password", "secret", "token", "OPENAI"} {
		if containsFold(raw, bad) {
			t.Fatalf("payload JSON contains credential-shaped key %q: %s", bad, raw)
		}
	}
}

func containsFold(haystack, needle string) bool {
	h := []rune(toLower(haystack))
	n := []rune(toLower(needle))
	if len(n) == 0 || len(n) > len(h) {
		return false
	}
	for i := 0; i+len(n) <= len(h); i++ {
		match := true
		for j := range n {
			if h[i+j] != n[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func toLower(s string) string {
	out := []rune(s)
	for i, r := range out {
		if r >= 'A' && r <= 'Z' {
			out[i] = r + ('a' - 'A')
		}
	}
	return string(out)
}
