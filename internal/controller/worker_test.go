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

// workerFixture builds a run seeded in the store plus two workers (A, B) sharing
// one lease store and one fenced event store, with a controllable clock. This is
// the substrate for the crash-window and takeover tests (plan §12.3/§12.5).
type workerFixture struct {
	ctx    context.Context
	st     *store.InMemoryStore
	leases *lease.MemStore
	clock  *fakeClock
	A, B   *WorkerController
	runID  string
}

// fakeClock is a mutable injected clock: tests advance it explicitly, so lease
// TTL/expiry is deterministic with no sleeping (plan §10.3 no real time).
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

const wttl = 30 * time.Second

func newWorkerFixture(t *testing.T, mode reasoner.Mode) *workerFixture {
	t.Helper()
	ctx := context.Background()
	st := store.NewInMemory()
	base := New(st, &reasoner.FakeReasoner{Mode: mode})
	leases := lease.NewMemStore()
	clk := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}

	A := NewWorker(st, base, leases, "worker-A", wttl, WithNow(clk.now))
	B := NewWorker(st, New(st, &reasoner.FakeReasoner{Mode: mode}), leases, "worker-B", wttl, WithNow(clk.now))

	f := &workerFixture{ctx: ctx, st: st, leases: leases, clock: clk, A: A, B: B, runID: "run-1"}
	if _, err := base.CreateRun(ctx, f.runID, "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return f
}

// §12.4: at most one valid lease — while A holds it, B cannot acquire.
func TestWorkerAtMostOneValidLease(t *testing.T) {
	f := newWorkerFixture(t, reasoner.ModeSucceed)
	if _, err := f.A.TryAcquire(f.runID); err != nil {
		t.Fatalf("A acquire: %v", err)
	}
	if _, err := f.B.TryAcquire(f.runID); err != lease.ErrHeld {
		t.Fatalf("B acquire while A holds: got %v, want ErrHeld", err)
	}
}

// §12.4: an old worker's Event Append is rejected after takeover. This is the
// central fencing guarantee: A holds the lease, B takes over after TTL, then A
// (stale) tries to write and is fenced out — the log is not polluted.
func TestWorkerStaleAppendRejectedAfterTakeover(t *testing.T) {
	f := newWorkerFixture(t, reasoner.ModeSucceed)

	la, err := f.A.TryAcquire(f.runID)
	if err != nil {
		t.Fatalf("A acquire: %v", err)
	}
	// A makes progress: StartAttempt.
	if _, err := f.A.ReconcileOnce(f.ctx, f.runID, la.FencingToken); err != nil {
		t.Fatalf("A reconcile: %v", err)
	}

	// A "crashes": stops heartbeating. TTL elapses; B takes over.
	f.clock.advance(wttl)
	lb, err := f.B.TryAcquire(f.runID)
	if err != nil {
		t.Fatalf("B takeover: %v", err)
	}
	if lb.FencingToken <= la.FencingToken {
		t.Fatalf("takeover token %d not > %d", lb.FencingToken, la.FencingToken)
	}

	// A wakes up and tries to reconcile with its OLD token: fenced out.
	_, err = f.A.ReconcileOnce(f.ctx, f.runID, la.FencingToken)
	if !IsFatalWrite(err) {
		t.Fatalf("stale A write: got %v, want fenced/conflict", err)
	}
	if err != store.ErrFencedOut {
		t.Fatalf("stale A write: got %v, want ErrFencedOut", err)
	}

	// B, with the new token, still drives the run to success.
	for i := 0; i < 50; i++ {
		out, err := f.B.ReconcileOnce(f.ctx, f.runID, lb.FencingToken)
		if err != nil {
			t.Fatalf("B reconcile: %v", err)
		}
		if !out.Progressed {
			break
		}
	}
	final, _ := f.B.base.State(f.ctx, f.runID)
	if final.Status != domain.StateSucceeded {
		t.Fatalf("final status = %s, want Succeeded", final.Status)
	}
}

// --- Crash windows (plan §12.3). Each simulates a crash at a specific point and
// asserts a fresh worker takes over via the SAME reconcile path and converges. ---

// Window 1: crash BEFORE writing ActionPlanned (here: before any progress).
// Nothing was appended; takeover re-decides the same first action.
func TestCrashWindow1_BeforeAction(t *testing.T) {
	f := newWorkerFixture(t, reasoner.ModeSucceed)
	la, _ := f.A.TryAcquire(f.runID)
	_ = la
	// A crashes immediately, before reconciling anything.
	f.clock.advance(wttl)
	lb, err := f.B.TryAcquire(f.runID)
	if err != nil {
		t.Fatalf("B takeover: %v", err)
	}
	outs, err := driveWith(f, f.B, lb.FencingToken, 50)
	if err != nil {
		t.Fatalf("B drive: %v", err)
	}
	if len(outs) == 0 {
		t.Fatalf("B made no progress after taking over a fresh run")
	}
	assertSucceeded(t, f)
}

// Windows 2-5: crash AFTER some events are durably appended, at increasing
// depth. Because the event log is authoritative, takeover reduces the log and
// continues — the specific "window" is just how many events exist at takeover.
func TestCrashWindow2to5_MidRunResumesFromLog(t *testing.T) {
	for _, steps := range []int{1, 2, 3, 4} { // after StartAttempt, Reason, Verify, ...
		f := newWorkerFixture(t, reasoner.ModeSucceed)
		la, _ := f.A.TryAcquire(f.runID)
		// A durably appends `steps` events, then crashes.
		for i := 0; i < steps; i++ {
			out, err := f.A.ReconcileOnce(f.ctx, f.runID, la.FencingToken)
			if err != nil {
				t.Fatalf("steps=%d A reconcile %d: %v", steps, i, err)
			}
			if !out.Progressed {
				break
			}
		}
		beforeEvents, _ := f.st.ReadRun(f.ctx, f.runID)

		f.clock.advance(wttl)
		lb, err := f.B.TryAcquire(f.runID)
		if err != nil {
			t.Fatalf("steps=%d B takeover: %v", steps, err)
		}
		if _, err := driveWith(f, f.B, lb.FencingToken, 50); err != nil {
			t.Fatalf("steps=%d B drive: %v", steps, err)
		}
		afterEvents, _ := f.st.ReadRun(f.ctx, f.runID)
		if len(afterEvents) < len(beforeEvents) {
			t.Fatalf("steps=%d: takeover lost events %d -> %d", steps, len(beforeEvents), len(afterEvents))
		}
		assertSucceeded(t, f)
		assertSeqContiguous(t, afterEvents)
	}
}

// Window 4 specifically: "action done but Completed not yet written" is modelled
// by idempotent re-execution. If A executed an action and crashed before we knew
// it committed, re-deciding produces the SAME action id; re-appending is a no-op,
// so the action is not duplicated (at-least-once + idempotent, plan §3.4).
func TestCrashWindow4_IdempotentReplayNoDuplicate(t *testing.T) {
	f := newWorkerFixture(t, reasoner.ModeSucceed)
	la, _ := f.A.TryAcquire(f.runID)

	// A appends StartAttempt.
	if _, err := f.A.ReconcileOnce(f.ctx, f.runID, la.FencingToken); err != nil {
		t.Fatalf("A reconcile: %v", err)
	}
	eventsAfterOne, _ := f.st.ReadRun(f.ctx, f.runID)

	// Simulate "we are unsure the write landed": re-run the SAME reconcile. The
	// state has advanced (StartAttempt is durable), so the next decision differs;
	// but to prove idempotency we directly re-append the same action id.
	st1, _ := f.A.base.State(f.ctx, f.runID)
	_ = st1
	// Re-append StartAttempt's action id explicitly — must dedupe to a no-op.
	dup := domain.Event{
		RunID:          f.runID,
		Type:           domain.EventAttemptStarted,
		IdempotencyKey: domain.ActionID(f.runID, 1, domain.CmdStartAttempt),
		Payload:        domain.Payload{AttemptNumber: 1},
	}
	appended, err := f.st.AppendFenced(f.ctx, f.runID, int64(len(eventsAfterOne)), la.FencingToken, "worker-A", []domain.Event{dup})
	if err != nil {
		t.Fatalf("idempotent re-append: %v", err)
	}
	if len(appended) != 0 {
		t.Fatalf("duplicate action id was appended (%d events), want 0 (deduped)", len(appended))
	}
}

// Window 6: lease expires and the SAME worker A wakes up and tries to continue.
// Without re-acquiring it must be fenced (someone may have taken over); after B
// took over, A's old token is stale.
func TestCrashWindow6_ExpiredWorkerResume(t *testing.T) {
	f := newWorkerFixture(t, reasoner.ModeSucceed)
	la, _ := f.A.TryAcquire(f.runID)
	if _, err := f.A.ReconcileOnce(f.ctx, f.runID, la.FencingToken); err != nil {
		t.Fatalf("A reconcile: %v", err)
	}
	// TTL passes, B takes over.
	f.clock.advance(wttl)
	lb, _ := f.B.TryAcquire(f.runID)

	// A (expired) tries to renew: lost.
	if _, err := f.A.Renew(f.runID, la.FencingToken); err != lease.ErrLost {
		t.Fatalf("expired A renew: got %v, want ErrLost", err)
	}
	// A tries to write anyway: fenced.
	if _, err := f.A.ReconcileOnce(f.ctx, f.runID, la.FencingToken); err != store.ErrFencedOut {
		t.Fatalf("expired A write: got %v, want ErrFencedOut", err)
	}
	// B converges.
	if _, err := driveWith(f, f.B, lb.FencingToken, 50); err != nil {
		t.Fatalf("B drive: %v", err)
	}
	assertSucceeded(t, f)
}

// Window 7: two workers try to take over at the same instant after expiry —
// exactly one wins the lease; the loser is refused and does not write.
func TestCrashWindow7_ConcurrentTakeoverOneWins(t *testing.T) {
	f := newWorkerFixture(t, reasoner.ModeSucceed)
	la, _ := f.A.TryAcquire(f.runID)
	_ = la
	f.clock.advance(wttl)

	// Both B and a third worker C contend at the same clock instant.
	C := NewWorker(f.st, New(f.st, reasoner.NewFake()), f.leases, "worker-C", wttl, WithNow(f.clock.now))
	lb, errB := f.B.TryAcquire(f.runID)
	lc, errC := C.TryAcquire(f.runID)

	wins := 0
	var winnerToken int64
	if errB == nil {
		wins++
		winnerToken = lb.FencingToken
	}
	if errC == nil {
		wins++
		winnerToken = lc.FencingToken
	}
	if wins != 1 {
		t.Fatalf("concurrent takeover: %d winners, want exactly 1 (errB=%v errC=%v)", wins, errB, errC)
	}
	// Winner converges.
	winner := f.B
	if errC == nil {
		winner = C
	}
	if _, err := driveWith(f, winner, winnerToken, 50); err != nil {
		t.Fatalf("winner drive: %v", err)
	}
	assertSucceeded(t, f)
}

// §12.4: Fake Reasoner illegal tool call -> controlled failure, NOT a fake
// success, even on the fenced worker path.
func TestWorkerIllegalToolCallControlledFailure(t *testing.T) {
	f := newWorkerFixture(t, reasoner.ModeIllegalToolCall)
	la, _ := f.A.TryAcquire(f.runID)
	if _, err := driveWith(f, f.A, la.FencingToken, 50); err != nil {
		t.Fatalf("A drive: %v", err)
	}
	final, _ := f.A.base.State(f.ctx, f.runID)
	if final.Status != domain.StateFailed {
		t.Fatalf("illegal tool call final status = %s, want Failed", final.Status)
	}
}

// The heartbeat loop keeps a healthy worker's lease alive: renewing every
// sub-TTL tick, a would-be taker-over cannot acquire, and the run completes
// under the original worker/token (plan §12.2 Heartbeat deliverable, wired to a
// real run loop — not just an interface).
func TestWorkerHeartbeatKeepsLeaseAndCompletes(t *testing.T) {
	f := newWorkerFixture(t, reasoner.ModeSucceed)

	// Each cycle advances the clock by less than the TTL, then renews — so the
	// lease never lapses despite time passing across several steps.
	beat := func() { f.clock.advance(wttl / 3) }
	outs, err := f.A.RunWithHeartbeat(f.ctx, f.runID, 50, beat)
	if err != nil {
		t.Fatalf("A RunWithHeartbeat: %v", err)
	}
	if len(outs) == 0 {
		t.Fatalf("heartbeat loop made no progress")
	}
	// Because A kept heartbeating, B could never take over during the run.
	if _, err := f.B.leases.Acquire(f.runID, "worker-B", f.clock.now(), wttl); err != lease.ErrHeld {
		// After completion the lease may still be held by A (not released); a live
		// hold is the expected evidence the heartbeat kept it.
		if err == nil {
			t.Fatalf("B acquired the lease — A's heartbeat failed to keep it")
		}
	}
	assertSucceeded(t, f)
}

// If the worker has been taken over, the heartbeat loop detects the loss on its
// next Renew and stops with lease.ErrLost (it does not keep writing).
func TestWorkerHeartbeatStopsWhenLost(t *testing.T) {
	f := newWorkerFixture(t, reasoner.ModeSucceed)
	// A acquires but we simulate a takeover before A's loop renews: advance past
	// TTL and let B take over, then A's heartbeat must fail.
	la, err := f.A.TryAcquire(f.runID)
	if err != nil {
		t.Fatalf("A acquire: %v", err)
	}
	_ = la
	f.clock.advance(wttl)
	if _, err := f.B.TryAcquire(f.runID); err != nil {
		t.Fatalf("B takeover: %v", err)
	}
	// A's heartbeat loop now starts a fresh acquire attempt; it must be refused
	// because B holds a live lease.
	if _, err := f.A.RunWithHeartbeat(f.ctx, f.runID, 50, nil); err != lease.ErrHeld {
		t.Fatalf("A heartbeat loop after takeover: got %v, want ErrHeld", err)
	}
}

// --- helpers ---

func driveWith(f *workerFixture, w *WorkerController, token int64, maxSteps int) ([]Outcome, error) {
	var outs []Outcome
	for i := 0; i < maxSteps; i++ {
		out, err := w.ReconcileOnce(f.ctx, f.runID, token)
		if err != nil {
			return outs, err
		}
		if !out.Progressed {
			return outs, nil
		}
		outs = append(outs, out)
	}
	return outs, nil
}

func assertSucceeded(t *testing.T, f *workerFixture) {
	t.Helper()
	st, err := f.A.base.State(f.ctx, f.runID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if st.Status != domain.StateSucceeded {
		t.Fatalf("final status = %s, want Succeeded", st.Status)
	}
}

func assertSeqContiguous(t *testing.T, events []domain.Event) {
	t.Helper()
	for i, e := range events {
		if e.Seq != i+1 {
			t.Fatalf("event[%d] seq = %d, want %d (not contiguous)", i, e.Seq, i+1)
		}
	}
}
