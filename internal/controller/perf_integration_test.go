//go:build integration

// Package controller phase-8 performance/concurrency acceptance (plan §17.4).
// Not a large-scale load test — the plan explicitly scopes this to "10 concurrent
// runs, 2 workers", proving lease contention and concurrent reconcile hold over
// the durable store without corruption. Run via `make test-integration` with a
// live compose postgres.
package controller

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/lease"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
)

// Ten concurrent runs, each driven under a lease, all converge to Succeeded with
// contiguous logs — no cross-run corruption, no stuck run (plan §17.4).
func TestPerfTenConcurrentRunsTwoWorkers(t *testing.T) {
	ctx := context.Background()
	st := pgStore(t)
	leases := lease.NewPgStore(st.Pool())
	ttl := 30 * time.Second
	clk := &fakeClock{t: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)}

	const numRuns = 10
	base := New(st, reasoner.NewFake())
	runIDs := make([]string, numRuns)
	for i := 0; i < numRuns; i++ {
		runIDs[i] = fmt.Sprintf("perf-%d-%d", time.Now().UnixNano(), i)
		if _, err := base.CreateRun(ctx, runIDs[i], "perf", "spec"); err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
	}

	// Two worker controllers share the lease + event store, like two processes.
	workers := []*WorkerController{
		NewWorker(st, New(st, reasoner.NewFake()), leases, "w0", ttl, WithNow(clk.now)),
		NewWorker(st, New(st, reasoner.NewFake()), leases, "w1", ttl, WithNow(clk.now)),
	}

	start := time.Now()
	var wg sync.WaitGroup
	wg.Add(numRuns)
	errCh := make(chan error, numRuns)
	for i := 0; i < numRuns; i++ {
		go func(i int) {
			defer wg.Done()
			w := workers[i%len(workers)]
			if _, err := w.DriveToSettle(ctx, runIDs[i], 100); err != nil {
				errCh <- fmt.Errorf("run %s: %w", runIDs[i], err)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent run failed: %v", err)
	}
	elapsed := time.Since(start)

	// Every run reached Succeeded with a contiguous event log.
	for _, id := range runIDs {
		final, err := base.State(ctx, id)
		if err != nil {
			t.Fatalf("state %s: %v", id, err)
		}
		if final.Status != domain.StateSucceeded {
			t.Fatalf("run %s final = %s, want Succeeded", id, final.Status)
		}
		events, _ := st.ReadRun(ctx, id)
		for j, e := range events {
			if e.Seq != j+1 {
				t.Fatalf("run %s non-contiguous seq at %d: %d", id, j, e.Seq)
			}
		}
	}
	t.Logf("perf: %d concurrent runs / 2 workers converged in %s", numRuns, elapsed.Round(time.Millisecond))
}

// Concurrent lease contention on ONE run: many workers race, exactly one drives
// it, and it still converges (no split-brain corruption).
func TestPerfLeaseContentionSingleRun(t *testing.T) {
	ctx := context.Background()
	st := pgStore(t)
	leases := lease.NewPgStore(st.Pool())
	ttl := 30 * time.Second
	clk := &fakeClock{t: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)}

	runID := uniqueRun(t)
	base := New(st, reasoner.NewFake())
	if _, err := base.CreateRun(ctx, runID, "perf", "spec"); err != nil {
		t.Fatalf("create: %v", err)
	}

	const contenders = 5
	var wg sync.WaitGroup
	wg.Add(contenders)
	for i := 0; i < contenders; i++ {
		go func(i int) {
			defer wg.Done()
			w := NewWorker(st, New(st, reasoner.NewFake()), leases, fmt.Sprintf("c%d", i), ttl, WithNow(clk.now))
			// Only one will hold the lease; the rest get ErrHeld and back off. That
			// is expected and not an error for this contention test.
			_, _ = w.DriveToSettle(ctx, runID, 100)
		}(i)
	}
	wg.Wait()

	final, _ := base.State(ctx, runID)
	if final.Status != domain.StateSucceeded {
		t.Fatalf("contended run final = %s, want Succeeded", final.Status)
	}
}
