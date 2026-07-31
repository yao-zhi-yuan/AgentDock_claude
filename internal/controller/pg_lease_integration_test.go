//go:build integration

// Package controller phase-3 integration tests (plan §12.4), backed by live
// PostgreSQL. They prove the durable versions of the lease/fencing guarantees:
// at most one live lease, monotonic tokens, stale-worker append rejection, and
// cross-process takeover converging to an allowed terminal — all persisted, so a
// simulated crash (dropping the in-process controller and rebuilding from the
// DB) resumes correctly. Run with a live compose postgres + migrations, e.g.
// `make test-integration`.
package controller

import (
	"context"
	"testing"
	"time"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/lease"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// Durable equivalent of TestWorkerStaleAppendRejectedAfterTakeover: A holds the
// lease and makes progress; after TTL a NEW controller (fresh process) with a
// new worker takes over; A's stale write is fenced out by the database, and the
// takeover converges. This exercises crash windows 2-6 durably.
func TestPGStaleAppendRejectedAfterTakeover(t *testing.T) {
	ctx := context.Background()
	st := pgStore(t)
	leases := lease.NewPgStore(st.Pool())
	runID := uniqueRun(t)
	ttl := 30 * time.Second

	clk := &fakeClock{t: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)}

	baseA := New(st, reasoner.NewFake())
	if _, err := baseA.CreateRun(ctx, runID, "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	A := NewWorker(st, baseA, leases, "A", ttl, WithNow(clk.now))
	la, err := A.TryAcquire(runID)
	if err != nil {
		t.Fatalf("A acquire: %v", err)
	}
	if _, err := A.ReconcileOnce(ctx, runID, la.FencingToken); err != nil {
		t.Fatalf("A reconcile: %v", err)
	}

	// Simulate A crashing: a brand-new controller/worker (fresh in-process state)
	// takes over after TTL. This is the "rebuild from the DB" recovery path.
	clk.advance(ttl)
	baseB := New(st, reasoner.NewFake())
	B := NewWorker(st, baseB, leases, "B", ttl, WithNow(clk.now))
	lb, err := B.TryAcquire(runID)
	if err != nil {
		t.Fatalf("B takeover: %v", err)
	}
	if lb.FencingToken <= la.FencingToken {
		t.Fatalf("takeover token %d not > %d", lb.FencingToken, la.FencingToken)
	}

	// A wakes up and tries to write with its stale token: fenced out by the DB.
	if _, err := A.ReconcileOnce(ctx, runID, la.FencingToken); err != store.ErrFencedOut {
		t.Fatalf("stale A write: got %v, want ErrFencedOut", err)
	}

	// B converges to Succeeded, purely from the durable log.
	for i := 0; i < 50; i++ {
		out, err := B.ReconcileOnce(ctx, runID, lb.FencingToken)
		if err != nil {
			t.Fatalf("B reconcile: %v", err)
		}
		if !out.Progressed {
			break
		}
	}
	final, err := baseB.State(ctx, runID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if final.Status != domain.StateSucceeded {
		t.Fatalf("final status = %s, want Succeeded", final.Status)
	}

	// The event log's seq is contiguous and the fencing floor reflects B's token.
	events, _ := st.ReadRun(ctx, runID)
	for i, e := range events {
		if e.Seq != i+1 {
			t.Fatalf("event[%d] seq=%d, want %d", i, e.Seq, i+1)
		}
	}
	floor, _ := st.FencingFloor(ctx, runID)
	if floor < lb.FencingToken {
		t.Fatalf("fencing floor %d < takeover token %d", floor, lb.FencingToken)
	}
}

// Durable "at most one valid lease": while A holds a live lease, B is refused.
func TestPGAtMostOneValidLease(t *testing.T) {
	ctx := context.Background()
	st := pgStore(t)
	leases := lease.NewPgStore(st.Pool())
	runID := uniqueRun(t)
	ttl := 30 * time.Second
	clk := &fakeClock{t: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)}

	base := New(st, reasoner.NewFake())
	if _, err := base.CreateRun(ctx, runID, "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	A := NewWorker(st, base, leases, "A", ttl, WithNow(clk.now))
	B := NewWorker(st, New(st, reasoner.NewFake()), leases, "B", ttl, WithNow(clk.now))

	if _, err := A.TryAcquire(runID); err != nil {
		t.Fatalf("A acquire: %v", err)
	}
	if _, err := B.TryAcquire(runID); err != lease.ErrHeld {
		t.Fatalf("B acquire while A holds: got %v, want ErrHeld", err)
	}
}

// Durable monotonic fencing token across repeated takeovers.
func TestPGFencingTokenMonotonic(t *testing.T) {
	st := pgStore(t)
	leases := lease.NewPgStore(st.Pool())
	runID := uniqueRun(t)
	ttl := 30 * time.Second
	clk := &fakeClock{t: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)}

	base := New(st, reasoner.NewFake())
	if _, err := base.CreateRun(context.Background(), runID, "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	prev := int64(0)
	for i := 0; i < 10; i++ {
		w := NewWorker(st, New(st, reasoner.NewFake()), leases, "w", ttl, WithNow(clk.now))
		lz, err := w.TryAcquire(runID)
		if err != nil {
			t.Fatalf("acquire %d: %v", i, err)
		}
		if lz.FencingToken <= prev {
			t.Fatalf("token not strictly increasing: %d after %d", lz.FencingToken, prev)
		}
		prev = lz.FencingToken
		clk.advance(ttl) // expire so the next iteration takes over
	}
}

// TestPGControlEventsCrossProcess proves the operator-authority control plane
// (plan §12.2 "Pause/Resume/Cancel take effect across processes"). Control events
// are written by a control-plane Controller, NOT by a fenced worker: an operator
// pausing or cancelling a run must not need to hold a worker's lease token. The
// boundary (documented in docs/architecture.md) is: workers are fenced on
// *execution*; the operator is authoritative on *desired* state.
//
// This test uses TWO independent Controller instances over the same database
// (simulating two processes / a restart with no shared memory) and asserts:
//   - a Pause written by controller #1 is observed by controller #2;
//   - while paused, a worker in yet another instance makes NO progress
//     (cross-process pause suppression);
//   - a Resume written by #2 lets a worker continue;
//   - a Cancel written by #1 is a durable terminal observed everywhere.
func TestPGControlEventsCrossProcess(t *testing.T) {
	ctx := context.Background()
	st := pgStore(t)
	leases := lease.NewPgStore(st.Pool())
	ttl := 30 * time.Second
	clk := &fakeClock{t: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)}

	// --- Pause/Resume across processes ---
	runID := uniqueRun(t)
	ctl1 := New(st, reasoner.NewFake()) // "process 1" (operator/control plane)
	if _, err := ctl1.CreateRun(ctx, runID, "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	// A worker in "process W" starts the run (one step -> Reasoning).
	wk := NewWorker(st, New(st, reasoner.NewFake()), leases, "W", ttl, WithNow(clk.now))
	lz, err := wk.TryAcquire(runID)
	if err != nil {
		t.Fatalf("worker acquire: %v", err)
	}
	if _, err := wk.ReconcileOnce(ctx, runID, lz.FencingToken); err != nil {
		t.Fatalf("worker first step: %v", err)
	}

	// Operator (process 1) pauses.
	if _, err := ctl1.Pause(ctx, runID); err != nil {
		t.Fatalf("ctl1 Pause: %v", err)
	}
	// A fresh controller (process 2) — no shared memory — observes Paused.
	ctl2 := New(st, reasoner.NewFake())
	st2, err := ctl2.State(ctx, runID)
	if err != nil {
		t.Fatalf("ctl2 State: %v", err)
	}
	if st2.Status != domain.StatePaused {
		t.Fatalf("ctl2 observed status=%s, want Paused (pause not cross-process)", st2.Status)
	}
	// While paused, the worker makes NO progress across processes.
	out, err := wk.ReconcileOnce(ctx, runID, lz.FencingToken)
	if err != nil {
		t.Fatalf("worker reconcile while paused: %v", err)
	}
	if out.Progressed {
		t.Fatalf("worker progressed while paused (cross-process pause not honored)")
	}
	// Operator (process 2) resumes; worker then drives to success.
	if _, err := ctl2.Resume(ctx, runID); err != nil {
		t.Fatalf("ctl2 Resume: %v", err)
	}
	for i := 0; i < 50; i++ {
		o, err := wk.ReconcileOnce(ctx, runID, lz.FencingToken)
		if err != nil {
			t.Fatalf("worker after resume: %v", err)
		}
		if !o.Progressed {
			break
		}
	}
	if final, _ := ctl1.State(ctx, runID); final.Status != domain.StateSucceeded {
		t.Fatalf("after resume final=%s, want Succeeded", final.Status)
	}

	// --- Cancel across processes is a durable terminal ---
	runID2 := uniqueRun(t)
	if _, err := ctl1.CreateRun(ctx, runID2, "demo", "hash"); err != nil {
		t.Fatalf("CreateRun2: %v", err)
	}
	if _, err := ctl1.Cancel(ctx, runID2); err != nil {
		t.Fatalf("ctl1 Cancel: %v", err)
	}
	ctl3 := New(st, reasoner.NewFake()) // another fresh process
	if s, _ := ctl3.State(ctx, runID2); s.Status != domain.StateCancelled {
		t.Fatalf("ctl3 observed status=%s, want Cancelled (cancel not cross-process)", s.Status)
	}
	// A worker cannot resurrect a cancelled run: no work is produced.
	wk2 := NewWorker(st, New(st, reasoner.NewFake()), leases, "W2", ttl, WithNow(clk.now))
	lz2, err := wk2.TryAcquire(runID2)
	if err != nil {
		t.Fatalf("worker acquire cancelled: %v", err)
	}
	o2, err := wk2.ReconcileOnce(ctx, runID2, lz2.FencingToken)
	if err != nil {
		t.Fatalf("worker reconcile cancelled: %v", err)
	}
	if o2.Progressed {
		t.Fatalf("worker progressed on a cancelled run")
	}
}
