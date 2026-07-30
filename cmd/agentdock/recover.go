package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/agentdock/agentdock-verify/internal/controller"
	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// newDemoRecoverCmd wires `agentdock demo recover`, the phase-2 human demo
// (plan §11.6): create a run, advance it to a mid state, DROP the controller and
// its in-process cache, start a brand-new controller over the SAME PostgreSQL
// database, let the run continue purely from the durable event log, and print
// the log to show the seq is contiguous across the "restart".
//
// It needs a live compose postgres (make compose-up && make migrate). It is
// wired to `make demo-recover`.
func newDemoRecoverCmd() *cobra.Command {
	var usePostgres bool
	cmd := &cobra.Command{
		Use:   "recover",
		Short: "Crash/restart recovery demo over PostgreSQL (plan §11.6)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !usePostgres {
				return fmt.Errorf("demo recover requires --store-postgres (the whole point is durable recovery)")
			}
			return runRecoverDemo(cmd)
		},
	}
	cmd.Flags().BoolVar(&usePostgres, "store-postgres", false, "use the PostgreSQL event store (required)")
	return cmd
}

func runRecoverDemo(cmd *cobra.Command) error {
	w := cmd.OutOrStdout()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dsn := store.DSNFromEnv()
	st, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect postgres (run `make compose-up && make migrate` first): %w", err)
	}
	defer st.Close()

	runID := fmt.Sprintf("demo-recover-%d", time.Now().Unix())

	fmt.Fprintln(w, "== AgentDock Verify :: demo-recover (plan §11.6) ==")
	fmt.Fprintln(w, "PostgreSQL is the only authoritative state; the controller is disposable.")
	fmt.Fprintf(w, "database: %s\n", redactDSN(dsn))
	fmt.Fprintf(w, "run id:   %s\n", runID)
	fmt.Fprintln(w, "------------------------------------------------------------")

	// --- Controller #1: create + advance to a mid state, then discard. ---
	fmt.Fprintln(w, "[1] start controller #1, create run, advance to a mid state")
	c1 := controller.New(st, reasoner.NewFake())
	if _, err := c1.CreateRun(ctx, runID, "demo-scenario", "spec-hash-demo"); err != nil {
		return err
	}
	if _, err := c1.Reconcile(ctx, runID); err != nil { // Queued -> Reasoning
		return err
	}
	mid, err := c1.State(ctx, runID)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "    mid state (in DB): %s\n", stateLine(mid))
	midVersion, _ := st.RunVersion(ctx, runID)
	fmt.Fprintf(w, "    run version in DB: %d\n", midVersion)

	// --- Simulate a crash: drop controller #1 and any in-process cache. ---
	fmt.Fprintln(w, "[2] STOP controller #1 and drop all in-process cache (simulated crash)")
	c1 = nil
	_ = c1

	// --- Controller #2: fresh instance, no memory, rebuilds from PostgreSQL. ---
	fmt.Fprintln(w, "[3] START controller #2 (fresh, empty cache) over the SAME database")
	c2 := controller.New(st, reasoner.NewFake())
	recovered, err := c2.State(ctx, runID)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "    recovered state (rebuilt from event log): %s\n", stateLine(recovered))
	if recovered.Status != domain.StateReasoning {
		return fmt.Errorf("recovery mismatch: got %s, want Reasoning", recovered.Status)
	}

	// --- Continue to completion on the new controller. ---
	fmt.Fprintln(w, "[4] continue the run on controller #2 (same reconcile path, no special resume)")
	if _, err := c2.RunToCompletion(ctx, runID, 50); err != nil {
		return err
	}
	final, err := c2.State(ctx, runID)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "    final state: %s\n", stateLine(final))

	// --- Show the event log: seq must be contiguous across the restart. ---
	fmt.Fprintln(w, "[5] event log from PostgreSQL (seq must be contiguous across the restart)")
	events, err := st.ReadRun(ctx, runID)
	if err != nil {
		return err
	}
	prev := 0
	contiguous := true
	for _, e := range events {
		flag := ""
		if e.Seq != prev+1 {
			flag = "  <-- GAP!"
			contiguous = false
		}
		fmt.Fprintf(w, "    seq %d  %s%s\n", e.Seq, e.Type, flag)
		prev = e.Seq
	}
	fmt.Fprintln(w, "------------------------------------------------------------")
	if !contiguous {
		return fmt.Errorf("event log seq is NOT contiguous")
	}
	if final.Status != domain.StateSucceeded {
		return fmt.Errorf("run did not reach Succeeded: %s", final.Status)
	}
	fmt.Fprintf(w, "seq contiguous: yes (1..%d)   final: %s\n", len(events), final.Status)
	fmt.Fprintln(w, "demo-recover: OK")
	return nil
}

// redactDSN hides the password in a postgres URL for display.
func redactDSN(dsn string) string {
	// postgres://user:PASSWORD@host:port/db -> postgres://user:***@host:port/db
	at := indexByte(dsn, '@')
	if at < 0 {
		return dsn
	}
	colon := -1
	for i := len("postgres://"); i < at; i++ {
		if dsn[i] == ':' {
			colon = i
		}
	}
	if colon < 0 {
		return dsn
	}
	return dsn[:colon+1] + "***" + dsn[at:]
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}
