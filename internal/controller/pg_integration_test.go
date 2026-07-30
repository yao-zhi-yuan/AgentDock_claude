//go:build integration

// Controller integration tests over PostgreSQL (plan §11.4/§11.6). These prove
// the controller reconciles against the durable event store and that a run
// survives a full process-cache wipe and controller restart: PostgreSQL is the
// only authoritative state.
//
// Gated behind the `integration` tag; requires the compose postgres + migrate.
package controller

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

func pgStore(t *testing.T) *store.PostgresStore {
	t.Helper()
	dsn := store.DSNFromEnv()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	dir, err := store.MigrationsDir(".")
	if err != nil {
		t.Fatalf("locate migrations: %v", err)
	}
	if _, err := store.RunMigrations(ctx, dsn, dir); err != nil {
		t.Fatalf("apply migrations (is compose postgres up on the configured port?): %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping (is compose postgres up?): %v", err)
	}
	t.Cleanup(pool.Close)
	return store.NewPostgresFromPool(pool)
}

func uniqueRun(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("run-%d", time.Now().UnixNano())
}

// TestReconcileOverPostgresToSuccess drives a run to Succeeded entirely through
// the PostgreSQL-backed store, then rebuilds the state from the DB and asserts
// the event log is contiguous.
func TestReconcileOverPostgresToSuccess(t *testing.T) {
	st := pgStore(t)
	c := New(st, reasoner.NewFake())
	ctx := context.Background()
	runID := uniqueRun(t)

	if _, err := c.CreateRun(ctx, runID, "demo", "hash-abc"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := c.RunToCompletion(ctx, runID, 50); err != nil {
		t.Fatalf("RunToCompletion: %v", err)
	}
	final, err := c.State(ctx, runID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if final.Status != domain.StateSucceeded {
		t.Fatalf("final status = %s, want Succeeded", final.Status)
	}

	events, err := st.ReadRun(ctx, runID)
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	for i, e := range events {
		if e.Seq != i+1 {
			t.Fatalf("event %d seq = %d, want %d (log not contiguous)", i, e.Seq, i+1)
		}
	}
	wantTypes := []domain.EventType{
		domain.EventRunCreated,
		domain.EventAttemptStarted,
		domain.EventReasoningCompleted,
		domain.EventVerificationPassed,
		domain.EventRunSucceeded,
	}
	if len(events) != len(wantTypes) {
		t.Fatalf("got %d events, want %d", len(events), len(wantTypes))
	}
	for i, want := range wantTypes {
		if events[i].Type != want {
			t.Fatalf("event[%d] = %s, want %s", i, events[i].Type, want)
		}
	}
}

// §11.4.7 / §11.6 — restart recovery. Advance a run to a mid state with one
// controller, then DISCARD that controller (its in-process cache is gone),
// build a brand-new controller over the SAME database, and finish the run. The
// run completes because all state is rebuilt from PostgreSQL, and the event log
// seq stays contiguous across the "restart".
func TestRestartRecoveryFromPostgres(t *testing.T) {
	st := pgStore(t)
	ctx := context.Background()
	runID := uniqueRun(t)

	// --- Controller instance #1: create and advance to a mid state, then drop. ---
	c1 := New(st, reasoner.NewFake())
	if _, err := c1.CreateRun(ctx, runID, "demo", "hash-abc"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	// One reconcile: Queued -> AttemptStarted (Reasoning).
	if _, err := c1.Reconcile(ctx, runID); err != nil {
		t.Fatalf("Reconcile #1: %v", err)
	}
	mid, err := c1.State(ctx, runID)
	if err != nil {
		t.Fatalf("State mid: %v", err)
	}
	if mid.Status != domain.StateReasoning {
		t.Fatalf("mid status = %s, want Reasoning", mid.Status)
	}
	midVersion, _ := st.RunVersion(ctx, runID)
	if midVersion != 2 { // RunCreated + AttemptStarted
		t.Fatalf("mid version = %d, want 2", midVersion)
	}
	c1 = nil // simulate controller process exit: the in-process object is gone.

	// --- Controller instance #2: a fresh controller over the same DB. ---
	c2 := New(st, reasoner.NewFake())
	// It has NO memory of the run; it must rebuild everything from PostgreSQL.
	recovered, err := c2.State(ctx, runID)
	if err != nil {
		t.Fatalf("recovered State: %v", err)
	}
	if recovered.Status != domain.StateReasoning || recovered.CurrentAttempt != 1 {
		t.Fatalf("recovered state = %+v, want Reasoning attempt 1 (rebuilt from DB)", recovered)
	}

	// Finish the run on the new controller — recovery uses the same reconcile path.
	if _, err := c2.RunToCompletion(ctx, runID, 50); err != nil {
		t.Fatalf("RunToCompletion after restart: %v", err)
	}
	final, err := c2.State(ctx, runID)
	if err != nil {
		t.Fatalf("final State: %v", err)
	}
	if final.Status != domain.StateSucceeded {
		t.Fatalf("final status after restart = %s, want Succeeded", final.Status)
	}

	// The event log must be a single contiguous sequence across the restart.
	events, _ := st.ReadRun(ctx, runID)
	for i, e := range events {
		if e.Seq != i+1 {
			t.Fatalf("post-restart event %d seq = %d, want %d (seq broke across restart)", i, e.Seq, i+1)
		}
	}
	if events[0].Type != domain.EventRunCreated || events[len(events)-1].Type != domain.EventRunSucceeded {
		t.Fatalf("log endpoints = %s..%s, want RunCreated..RunSucceeded", events[0].Type, events[len(events)-1].Type)
	}
}

// TestReconcileIdempotentAcrossRestart proves re-running reconcile after a
// "restart" does not duplicate events: the stable action id is the idempotency
// key, so a crash that loses the in-flight decision is absorbed by the DB.
func TestReconcileIdempotentAcrossRestart(t *testing.T) {
	st := pgStore(t)
	ctx := context.Background()
	runID := uniqueRun(t)

	c1 := New(st, reasoner.NewFake())
	if _, err := c1.CreateRun(ctx, runID, "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := c1.RunToCompletion(ctx, runID, 50); err != nil {
		t.Fatalf("RunToCompletion: %v", err)
	}
	before, _ := st.ReadRun(ctx, runID)

	// A fresh controller re-reconciles the already-terminal run several times.
	c2 := New(st, reasoner.NewFake())
	for i := 0; i < 5; i++ {
		if _, err := c2.Reconcile(ctx, runID); err != nil {
			t.Fatalf("extra Reconcile: %v", err)
		}
	}
	after, _ := st.ReadRun(ctx, runID)
	if len(after) != len(before) {
		t.Fatalf("extra reconciles appended events across restart: before=%d after=%d", len(before), len(after))
	}
}
