package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/agentdock/agentdock-verify/internal/controller"
	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/lease"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// demoClock is a mutable injected clock so the takeover demo is deterministic
// (no sleeping, no real time). Advancing it past the TTL expires a lease.
type demoClock struct{ t time.Time }

func (c *demoClock) now() time.Time          { return c.t }
func (c *demoClock) advance(d time.Duration) { c.t = c.t.Add(d) }

// newDemoTakeoverCmd wires `agentdock demo takeover`, behind `make chaos-worker-kill`'s
// human-demo companion (plan §12.5). It is hermetic: one in-memory event store
// and one in-memory lease store shared by two workers, a controllable clock, and
// the Fake Reasoner. It shows: A acquires -> A progresses -> A is "killed" ->
// TTL elapses -> B takes over with a higher fencing token -> A wakes and is
// FENCED OUT -> B drives the run to convergence.
func newDemoTakeoverCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "takeover",
		Short: "Two-worker lease takeover + fencing demo (no model/db/docker)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTakeoverDemo(cmd)
		},
	}
}

func runTakeoverDemo(cmd *cobra.Command) error {
	w := cmd.OutOrStdout()
	ctx := context.Background()

	st := store.NewInMemory()
	leases := lease.NewMemStore()
	clk := &demoClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	const ttl = 30 * time.Second
	const runID = "demo-takeover"

	base := controller.New(st, reasoner.NewFake())
	A := controller.NewWorker(st, base, leases, "worker-A", ttl, controller.WithNow(clk.now))
	B := controller.NewWorker(st, controller.New(st, reasoner.NewFake()), leases, "worker-B", ttl, controller.WithNow(clk.now))

	fmt.Fprintln(w, "== AgentDock Verify :: demo takeover (lease + fencing) ==")
	fmt.Fprintln(w, "Two workers, one run. Recovery uses the same reconcile path.")
	fmt.Fprintln(w, "------------------------------------------------------------")

	if _, err := base.CreateRun(ctx, runID, "demo", "hash"); err != nil {
		return err
	}
	fmt.Fprintf(w, "[1] run created: %s\n", runID)

	la, err := A.TryAcquire(runID)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "[2] worker-A acquired lease, fencing_token=%d\n", la.FencingToken)

	out, err := A.ReconcileOnce(ctx, runID, la.FencingToken)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "[3] worker-A reconciled one step -> status=%s\n", out.State.Status)

	fmt.Fprintln(w, "[4] worker-A is KILLED (stops heartbeating)")
	clk.advance(ttl)
	fmt.Fprintf(w, "[5] %s elapsed: worker-A's lease has expired\n", ttl)

	lb, err := B.TryAcquire(runID)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "[6] worker-B took over, fencing_token=%d (strictly greater)\n", lb.FencingToken)

	// A wakes up and tries to write with its stale token — must be fenced out.
	_, staleErr := A.ReconcileOnce(ctx, runID, la.FencingToken)
	fmt.Fprintf(w, "[7] worker-A wakes and writes with old token=%d -> %v\n", la.FencingToken, staleErr)
	if staleErr != store.ErrFencedOut {
		return fmt.Errorf("expected worker-A to be fenced out, got %v", staleErr)
	}
	fmt.Fprintln(w, "    (stale worker rejected by the event store — log not polluted)")

	// B converges.
	for i := 0; i < 50; i++ {
		o, err := B.ReconcileOnce(ctx, runID, lb.FencingToken)
		if err != nil {
			return err
		}
		if !o.Progressed {
			break
		}
	}
	final, err := base.State(ctx, runID)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "[8] worker-B drove the run to: status=%s\n", final.Status)

	events, _ := st.ReadRun(ctx, runID)
	fmt.Fprintf(w, "[9] event log (%d events), seq contiguous check:\n", len(events))
	contiguous := true
	for i, e := range events {
		if e.Seq != i+1 {
			contiguous = false
		}
		fmt.Fprintf(w, "    seq %d  %-22s worker=%s token=%d\n", e.Seq, e.Type, e.WorkerID, e.FencingToken)
	}
	fmt.Fprintln(w, "------------------------------------------------------------")
	fmt.Fprintf(w, "seq contiguous: %t   final: %s   fenced stale writer: yes\n", contiguous, final.Status)
	if final.Status != domain.StateSucceeded || !contiguous {
		return fmt.Errorf("demo-takeover: expected Succeeded with contiguous log")
	}
	fmt.Fprintln(w, "demo-takeover: OK")
	return nil
}
