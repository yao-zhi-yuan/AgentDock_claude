package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/lease"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// WorkerController is the phase-3, multi-worker reconcile driver (plan §12). It
// wraps the pure decide/execute logic of Controller with a lease: before it may
// append anything it must hold a valid lease on the run, and every append goes
// through the fenced write path under that lease's fencing token. A worker whose
// lease was taken over is fenced out by the store (store.ErrFencedOut) and can
// never pollute the log.
//
// Crucially, recovery and normal execution are the SAME path (plan §3.1/§12.1):
// a fresh worker that takes over a run just acquires the lease and calls
// ReconcileOnce; because the event log is authoritative (plan §3.3), it rebuilds
// state by reducing the log and continues from wherever the crashed worker left
// off. There is no separate "resume" routine.
type WorkerController struct {
	base     *Controller // pure decide/execute + guarded reduction
	fenced   store.FencedStore
	leases   lease.Store
	workerID string
	ttl      time.Duration
	now      func() time.Time // injected clock; deterministic in tests
}

// WorkerOption configures a WorkerController.
type WorkerOption func(*WorkerController)

// WithNow injects the clock used for lease expiry (default time.Now). Tests pass
// a controllable clock so lease/TTL behaviour is deterministic without sleeping.
func WithNow(now func() time.Time) WorkerOption {
	return func(w *WorkerController) { w.now = now }
}

// NewWorker builds a WorkerController. store must be a FencedStore (the in-memory
// and PostgreSQL stores both are). leases is the lease store shared by all
// workers of the same deployment.
func NewWorker(st store.FencedStore, base *Controller, leases lease.Store, workerID string, ttl time.Duration, opts ...WorkerOption) *WorkerController {
	w := &WorkerController{
		base:     base,
		fenced:   st,
		leases:   leases,
		workerID: workerID,
		ttl:      ttl,
		now:      time.Now,
	}
	for _, o := range opts {
		o(w)
	}
	return w
}

// WorkerID returns this worker's id.
func (w *WorkerController) WorkerID() string { return w.workerID }

// TryAcquire attempts to acquire (or take over) the lease for a run as of the
// injected clock. Returns the granted lease, or lease.ErrHeld if another worker
// holds a live lease.
//
// On a successful grant it immediately raises the store's fencing floor to the
// granted token, so a superseded worker is fenced out the instant we take over —
// not only after we make our first write (plan §12.4 "stale worker write
// rejected"). Because the lease store guarantees at most one winner and strictly
// increasing tokens, this floor update is safe under concurrent takeovers.
func (w *WorkerController) TryAcquire(runID string) (lease.Lease, error) {
	lz, err := w.leases.Acquire(runID, w.workerID, w.now(), w.ttl)
	if err != nil {
		return lease.Lease{}, err
	}
	if err := w.fenced.RaiseFencingFloor(context.Background(), runID, lz.FencingToken); err != nil {
		return lease.Lease{}, fmt.Errorf("controller: raise fence on acquire: %w", err)
	}
	return lz, nil
}

// ReconcileOnce performs exactly one fenced reconcile cycle (plan §3.3, §12).
// It requires the caller to already hold a lease (obtained via TryAcquire) and
// pass its fencing token, so the same worker's crash/restart, or a takeover by a
// new worker, both flow through this one function. The steps are:
//
//	load events -> reduce -> decide one action -> execute -> fenced-append result
//
// A paused / terminal / no-work run appends nothing (Progressed=false). If the
// worker has been fenced out (its lease was taken over), the fenced append fails
// with store.ErrFencedOut and this returns that error without mutating the log.
func (w *WorkerController) ReconcileOnce(ctx context.Context, runID string, fencingToken int64) (Outcome, error) {
	st, err := w.base.State(ctx, runID)
	if err != nil {
		return Outcome{}, err
	}
	cmd := domain.Decide(st)
	out := Outcome{Command: cmd, State: st}
	if cmd.Kind == domain.CmdNone {
		return out, nil
	}

	ev, err := w.base.execute(ctx, st, cmd)
	if err != nil {
		return out, err
	}
	ev.RunID = runID
	ev.IdempotencyKey = cmd.ActionID // stable action id -> idempotent re-execution

	// Validate the transition against the CURRENT reduced state before persisting,
	// exactly like the single-process path: state only changes through a legal
	// event (plan §6.1).
	if err := domain.CanApply(st, ev); err != nil {
		return out, fmt.Errorf("controller: rejected %s: %w", ev.Type, err)
	}

	// The expected version is the current log length (LastSeq). The fenced append
	// asserts version (CAS) AND the fencing floor in one transaction, so a stale
	// worker or a concurrent writer is rejected atomically (plan §12.2/§12.4).
	expectedVersion := int64(st.LastSeq)
	appended, err := w.fenced.AppendFenced(ctx, runID, expectedVersion, fencingToken, w.workerID, []domain.Event{ev})
	if err != nil {
		// ErrFencedOut / ErrVersionConflict are surfaced to the caller: this worker
		// must stop. The log is untouched.
		return out, err
	}
	// An idempotent no-op (the action id was already appended by a previous,
	// possibly crashed, attempt) means someone already recorded this step; treat
	// it as progress-neutral but not an error (at-least-once + idempotent, §3.4).
	newState, err := w.base.State(ctx, runID)
	if err != nil {
		return out, err
	}
	out.State = newState
	out.Appended = appended
	out.Progressed = len(appended) > 0
	return out, nil
}

// Renew heartbeats the lease. A worker calls this periodically; if it returns
// lease.ErrLost the worker has lost the run (expired or taken over) and must
// stop reconciling it.
func (w *WorkerController) Renew(runID string, fencingToken int64) (lease.Lease, error) {
	return w.leases.Renew(runID, w.workerID, fencingToken, w.now(), w.ttl)
}

// Release voluntarily drops the lease (clean shutdown). The fencing token is not
// reused (lease.Store guarantees monotonicity across release).
func (w *WorkerController) Release(runID string, fencingToken int64) error {
	return w.leases.Release(runID, w.workerID, fencingToken)
}

// DriveToSettle acquires the lease then reconciles under it until the run
// produces no more work (terminal/paused) or maxSteps is hit. It is the
// worker-loop convenience used by the demo and by tests that drive a full run;
// recovery uses this exact routine. A lease it cannot acquire yields lease.ErrHeld.
//
// A version conflict (ErrVersionConflict) is NOT fatal: it means the log moved
// under us (e.g. an operator wrote a control event, or a benign race), so we
// simply re-read state and retry the cycle under the same still-valid lease.
// Only being fenced out (ErrFencedOut) ends the loop, because that means another
// worker legitimately took the run over.
func (w *WorkerController) DriveToSettle(ctx context.Context, runID string, maxSteps int) ([]Outcome, error) {
	lz, err := w.TryAcquire(runID)
	if err != nil {
		return nil, err
	}
	var outcomes []Outcome
	for i := 0; i < maxSteps; i++ {
		out, err := w.ReconcileOnce(ctx, runID, lz.FencingToken)
		if err != nil {
			if errors.Is(err, store.ErrVersionConflict) {
				continue // log moved; re-read and retry under the same lease
			}
			return outcomes, err
		}
		if !out.Progressed {
			return outcomes, nil
		}
		outcomes = append(outcomes, out)
	}
	return outcomes, fmt.Errorf("controller: run %s did not settle within %d steps", runID, maxSteps)
}

// RunWithHeartbeat drives a run to settle while renewing (heartbeating) the lease
// every renewInterval of injected-clock time between cycles. This is the loop a
// long-running worker process uses: it keeps the lease alive so a healthy worker
// is not spuriously taken over, and it stops immediately if a renew reports
// lease.ErrLost (it was taken over) — the same reconcile path as recovery.
//
// The clock is injected (WithNow), so tests drive heartbeats deterministically
// without sleeping. A real worker binds WithNow to time.Now and calls this on a
// ticker; the renew cadence is expressed by advancing that clock.
func (w *WorkerController) RunWithHeartbeat(ctx context.Context, runID string, maxSteps int, beat func()) ([]Outcome, error) {
	lz, err := w.TryAcquire(runID)
	if err != nil {
		return nil, err
	}
	token := lz.FencingToken
	var outcomes []Outcome
	for i := 0; i < maxSteps; i++ {
		// Heartbeat before each cycle: prove we still hold the lease. If we lost
		// it, stop — another worker legitimately owns the run now.
		if _, err := w.Renew(runID, token); err != nil {
			return outcomes, err
		}
		out, err := w.ReconcileOnce(ctx, runID, token)
		if err != nil {
			if errors.Is(err, store.ErrVersionConflict) {
				if beat != nil {
					beat()
				}
				continue
			}
			return outcomes, err
		}
		if !out.Progressed {
			return outcomes, nil
		}
		outcomes = append(outcomes, out)
		if beat != nil {
			beat() // hook for tests to advance the clock a sub-TTL tick
		}
	}
	return outcomes, fmt.Errorf("controller: run %s did not settle within %d steps", runID, maxSteps)
}

// IsFatalWrite reports whether an error from ReconcileOnce means "this worker
// lost the run" and must stop. Only ErrFencedOut qualifies: another worker took
// over, so any further write by this worker is illegitimate. ErrVersionConflict
// is deliberately excluded — it is a retryable "the log moved, re-read" signal,
// not a loss of the lease (see DriveToSettle).
func IsFatalWrite(err error) bool {
	return errors.Is(err, store.ErrFencedOut)
}
