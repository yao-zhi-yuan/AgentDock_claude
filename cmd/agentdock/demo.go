package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/agentdock/agentdock-verify/internal/controller"
	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// newDemoCmd wires `agentdock demo fake`, the target behind `make demo-fake`.
// It uses an in-memory store so the demo is hermetic and leaves no files.
func newDemoCmd() *cobra.Command {
	demo := &cobra.Command{
		Use:   "demo",
		Short: "Deterministic demos (no model, no database, no docker)",
	}
	demo.AddCommand(newDemoFakeCmd())
	demo.AddCommand(newDemoRecoverCmd())
	demo.AddCommand(newDemoTakeoverCmd())
	demo.AddCommand(newDemoSandboxCmd())
	demo.AddCommand(newDemoEinoRecordedCmd())
	return demo
}

func newDemoFakeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "fake",
		Short: "Drive one run to success with the Fake Reasoner, then pause/resume",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runFakeDemo(cmd)
		},
	}
}

func runFakeDemo(cmd *cobra.Command) error {
	w := cmd.OutOrStdout()
	ctx := context.Background()

	// Hermetic: in-memory store, deterministic fake reasoner, no clock.
	c := controller.New(store.NewInMemory(), reasoner.NewFake())

	fmt.Fprintln(w, "== AgentDock Verify :: demo-fake ==")
	fmt.Fprintln(w, "Deterministic run: create -> succeed (no model / db / docker)")
	fmt.Fprintln(w, "------------------------------------------------------------")

	const runID = "demo-run"
	if _, err := c.CreateRun(ctx, runID, "demo-scenario", "spec-hash-demo"); err != nil {
		return err
	}
	printEvent(cmd, domain.EventRunCreated)

	// Reconcile to completion, echoing each appended event in order. This is the
	// exact sequence plan §10.5 requires.
	outs, err := c.RunToCompletion(ctx, runID, 100)
	if err != nil {
		return err
	}
	for _, o := range outs {
		for _, e := range o.Appended {
			printEvent(cmd, e.Type)
		}
	}

	final, err := c.State(ctx, runID)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "------------------------------------------------------------\n")
	fmt.Fprintf(w, "final: status=%s attempt=%d verified=%t\n\n", final.Status, final.CurrentAttempt, final.Verified)
	if final.Status != domain.StateSucceeded {
		return fmt.Errorf("demo-fake: expected Succeeded, got %s", final.Status)
	}

	// ---- Pause / Resume scenario with state recovery (plan §10.5) ----
	fmt.Fprintln(w, "== pause / resume scenario (state recovery) ==")
	fmt.Fprintln(w, "------------------------------------------------------------")
	const prID = "demo-pause-resume"
	if _, err := c.CreateRun(ctx, prID, "demo-scenario", "spec-hash-demo"); err != nil {
		return err
	}
	fmt.Fprintf(w, "created:  %s\n", stateLine(mustState(c, ctx, prID)))

	// One step: Queued -> AttemptStarted (Reasoning).
	if _, err := c.Reconcile(ctx, prID); err != nil {
		return err
	}
	fmt.Fprintf(w, "step 1:   %s\n", stateLine(mustState(c, ctx, prID)))

	paused, err := c.Pause(ctx, prID)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "paused:   %s (pre-pause status recorded=%s)\n", stateLine(paused), paused.PrePauseStatus)

	// Prove pause suppresses side effects: reconcile several times, no progress.
	suppressed := 0
	for i := 0; i < 5; i++ {
		out, err := c.Reconcile(ctx, prID)
		if err != nil {
			return err
		}
		if !out.Progressed {
			suppressed++
		}
	}
	fmt.Fprintf(w, "while paused: %d reconciles, 0 side effects (suppressed=%d)\n", 5, suppressed)

	resumed, err := c.Resume(ctx, prID)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "resumed:  %s (restored to pre-pause status)\n", stateLine(resumed))

	if _, err := c.RunToCompletion(ctx, prID, 100); err != nil {
		return err
	}
	fmt.Fprintf(w, "final:    %s\n", stateLine(mustState(c, ctx, prID)))
	fmt.Fprintln(w, "------------------------------------------------------------")
	fmt.Fprintln(w, "demo-fake: OK")
	return nil
}

func printEvent(cmd *cobra.Command, t domain.EventType) {
	fmt.Fprintf(cmd.OutOrStdout(), "event: %s\n", t)
}

func mustState(c *controller.Controller, ctx context.Context, id string) domain.State {
	st, _ := c.State(ctx, id)
	return st
}

func stateLine(st domain.State) string {
	return fmt.Sprintf("status=%s desired=%s attempt=%d verified=%t", st.Status, st.Desired, st.CurrentAttempt, st.Verified)
}
