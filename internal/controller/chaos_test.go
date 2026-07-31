//go:build chaos

// Package controller chaos tests (build tag `chaos`, plan §12.4). These are
// deterministic despite the name: randomness is driven by an explicit, recorded
// seed and the injected clock, so a failure reproduces exactly. The core
// guarantee under test: no matter when a worker is "killed" (its lease abandoned)
// and taken over, a run always converges to an ALLOWED terminal state and its
// event log stays contiguous and single-writer-consistent.
package controller

import (
	"context"
	"errors"
	"math/rand"
	"testing"
	"time"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/lease"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// chaosSeed is fixed so the 100-iteration kill test is fully reproducible. Change
// it only to explore; record any new seed that surfaces a bug.
const chaosSeed int64 = 0xA9E7D0C

// TestChaosRandomKill100Converges runs 100 independent runs. Each run is driven
// by a pool of workers where, at random reconcile points, the "live" worker is
// killed (abandons its lease) and, after TTL, another worker takes over. The run
// must always reach Succeeded (the fake reasoner always succeeds), with a
// contiguous, singly-owned-per-token event log.
func TestChaosRandomKill100Converges(t *testing.T) {
	rng := rand.New(rand.NewSource(chaosSeed))
	const runs = 100

	for i := 0; i < runs; i++ {
		if err := runOneChaos(t, rng, i); err != nil {
			t.Fatalf("chaos run %d (seed %d): %v", i, chaosSeed, err)
		}
	}
}

func runOneChaos(t *testing.T, rng *rand.Rand, idx int) error {
	t.Helper()
	ctx := context.Background()
	st := store.NewInMemory()
	leases := lease.NewMemStore()
	clk := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	ttl := 30 * time.Second

	runID := "chaos-run"
	base := New(st, reasoner.NewFake())
	if _, err := base.CreateRun(ctx, runID, "chaos", "hash"); err != nil {
		return err
	}

	// A small pool of interchangeable workers.
	newW := func(id string) *WorkerController {
		return NewWorker(st, New(st, reasoner.NewFake()), leases, id, ttl, WithNow(clk.now))
	}
	pool := []*WorkerController{newW("w0"), newW("w1"), newW("w2")}

	// Drive with kills. A bounded step budget guards against a logic bug looping.
	const maxSteps = 200
	var cur *WorkerController
	var token int64
	haveLease := false

	for step := 0; step < maxSteps; step++ {
		// If nobody holds a (live) lease, a random worker takes over.
		if !haveLease {
			cand := pool[rng.Intn(len(pool))]
			lz, err := cand.TryAcquire(runID)
			if err == lease.ErrHeld {
				// Someone else's lease still live; advance clock to let it lapse.
				clk.advance(ttl)
				continue
			}
			if err != nil {
				return err
			}
			cur, token, haveLease = cand, lz.FencingToken, true
		}

		// Randomly kill the current worker BEFORE it writes (abandon lease).
		if rng.Float64() < 0.35 {
			haveLease = false
			clk.advance(ttl) // its lease lapses so another can take over
			continue
		}

		out, err := cur.ReconcileOnce(ctx, runID, token)
		if err != nil {
			if IsFatalWrite(err) {
				// Fenced out by a takeover — expected; drop and let someone re-acquire.
				haveLease = false
				continue
			}
			if errors.Is(err, store.ErrVersionConflict) {
				// Log moved under us; retry under the same lease (not a loss).
				continue
			}
			return err
		}
		if !out.Progressed {
			// Reached terminal/paused.
			break
		}

		// Randomly kill AFTER a successful write too.
		if rng.Float64() < 0.35 {
			haveLease = false
			clk.advance(ttl)
		}
	}

	// Assert convergence to an allowed terminal state.
	final, err := base.State(ctx, runID)
	if err != nil {
		return err
	}
	if final.Status != domain.StateSucceeded {
		t.Fatalf("chaos run %d did not converge: status=%s", idx, final.Status)
	}
	// Assert the middle invariants, not just the final state (plan §12.4):
	//   - seq is contiguous 1..N;
	//   - no action id appears twice (no duplicate side effect);
	//   - the per-event fencing token never decreases along the log (a stale
	//     writer could only have appended with an older token — monotonicity in
	//     the log is direct evidence no stale write landed);
	//   - lifecycle events are single-writer-per-token: for a given token, all
	//     lifecycle writes came from exactly one worker id.
	events, _ := st.ReadRun(ctx, runID)
	seen := map[string]bool{}
	var lastTok int64
	tokenOwner := map[int64]string{}
	for j, e := range events {
		if e.Seq != j+1 {
			t.Fatalf("chaos run %d: non-contiguous seq at %d: %d", idx, j, e.Seq)
		}
		if e.IdempotencyKey != "" {
			if seen[e.IdempotencyKey] {
				t.Fatalf("chaos run %d: duplicate action id %q in log", idx, e.IdempotencyKey)
			}
			seen[e.IdempotencyKey] = true
		}
		// RunCreated is written unfenced (token 0); skip it for the token checks.
		if e.Type == domain.EventRunCreated {
			continue
		}
		if e.FencingToken < lastTok {
			t.Fatalf("chaos run %d: fencing token decreased in log at seq %d: %d after %d",
				idx, e.Seq, e.FencingToken, lastTok)
		}
		lastTok = e.FencingToken
		if owner, ok := tokenOwner[e.FencingToken]; ok {
			if owner != e.WorkerID {
				t.Fatalf("chaos run %d: token %d written by two workers (%s and %s)",
					idx, e.FencingToken, owner, e.WorkerID)
			}
		} else {
			tokenOwner[e.FencingToken] = e.WorkerID
		}
	}
	return nil
}
