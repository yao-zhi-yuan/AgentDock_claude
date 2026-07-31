//go:build integration

// Package lease integration tests (plan §12), backed by live PostgreSQL. They
// prove PgStore matches MemStore's behaviour durably: at most one live lease,
// monotonic fencing tokens across takeover AND release, and stale-holder renew
// rejection. Run with a live compose postgres + migrations (`make migrate`).
package lease

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentdock/agentdock-verify/internal/store"
)

// seedRun inserts a runs row so the lease store (which locks runs FOR UPDATE)
// has something to attach to. Uses the store's own append path for a RunCreated.
func pgLeasePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := store.DSNFromEnv()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dir, err := store.MigrationsDir(".")
	if err != nil {
		t.Fatalf("locate migrations: %v", err)
	}
	if _, err := store.RunMigrations(ctx, dsn, dir); err != nil {
		t.Fatalf("apply migrations (compose postgres up on configured port?): %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func seedRun(t *testing.T, pool *pgxpool.Pool, runID string) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`INSERT INTO runs (run_id, version, fencing_floor) VALUES ($1, 0, 0)
		 ON CONFLICT (run_id) DO NOTHING`, runID)
	if err != nil {
		t.Fatalf("seed run: %v", err)
	}
}

func TestPgLeaseMonotonicAcrossReleaseAndTakeover(t *testing.T) {
	pool := pgLeasePool(t)
	s := NewPgStore(pool)
	runID := "lease-it-" + time.Now().Format("150405.000000000")
	seedRun(t, pool, runID)

	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	ttl := 30 * time.Second

	// Grant, release, re-grant: token must strictly increase (never reused).
	a, err := s.Acquire(runID, "A", t0, ttl)
	if err != nil {
		t.Fatalf("A acquire: %v", err)
	}
	if err := s.Release(runID, "A", a.FencingToken); err != nil {
		t.Fatalf("release: %v", err)
	}
	b, err := s.Acquire(runID, "A", t0.Add(time.Second), ttl)
	if err != nil {
		t.Fatalf("re-acquire: %v", err)
	}
	if b.FencingToken <= a.FencingToken {
		t.Fatalf("token reused after release: %d then %d", a.FencingToken, b.FencingToken)
	}

	// Live holder blocks a second worker.
	if _, err := s.Acquire(runID, "C", t0.Add(2*time.Second), ttl); err != ErrHeld {
		t.Fatalf("C acquire while B holds: got %v, want ErrHeld", err)
	}

	// After expiry, takeover increments again.
	c, err := s.Acquire(runID, "C", t0.Add(time.Second).Add(ttl), ttl)
	if err != nil {
		t.Fatalf("C takeover: %v", err)
	}
	if c.FencingToken <= b.FencingToken {
		t.Fatalf("takeover token %d not > %d", c.FencingToken, b.FencingToken)
	}

	// Stale B renew is rejected.
	if _, err := s.Renew(runID, "B", b.FencingToken, t0.Add(time.Second).Add(ttl).Add(time.Second), ttl); err != ErrLost {
		t.Fatalf("stale B renew: got %v, want ErrLost", err)
	}
}
