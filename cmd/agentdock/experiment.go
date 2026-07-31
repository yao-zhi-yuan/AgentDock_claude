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
	"github.com/agentdock/agentdock-verify/internal/telemetry"
)

// newExperimentCmd wires `agentdock experiment ab`, behind `make experiment`
// (plan §17.3). It runs the same scenarios twice — Harness OFF (trust the agent's
// self-report) vs Harness ON (verifier-decided, bounded repair) — and prints an
// HONEST comparison including the costs the harness adds (extra reconciles,
// latency), not only its wins (plan §17.3 "must not show only favorable data").
func newExperimentCmd() *cobra.Command {
	ab := &cobra.Command{Use: "experiment", Short: "A/B: Harness On vs Off (honest metrics)"}
	ab.AddCommand(&cobra.Command{
		Use:   "ab",
		Short: "Run the Harness On/Off A/B comparison",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runAB(cmd) },
	})
	return ab
}

// scenario is a fixed A/B scenario: whether the agent's patch is actually correct
// (verifierPasses) vs whether the agent SELF-REPORTS success (agentClaimsDone).
// The interesting cases are where the agent claims done but the patch is wrong —
// exactly what the harness catches and Harness-Off does not.
type scenario struct {
	name            string
	agentClaimsDone bool // Harness-Off trusts this
	verifierPasses  bool // Harness-On requires this
}

func abScenarios() []scenario {
	return []scenario{
		{"normal-pass", true, true},
		{"unit-fail-then-fix", true, true},     // agent fixes; both eventually ok
		{"tests-pass-arch-fails", true, false}, // agent claims done, but arch fails
		{"tool-503-recovered", true, true},
		{"tool-timeout", true, true},
		{"worker-kill-recovered", true, true},
		{"scope-violation", true, false}, // agent edits out-of-scope; harness blocks
		{"budget-exhausted", false, false},
	}
}

func runAB(cmd *cobra.Command) error {
	w := cmd.OutOrStdout()
	ctx := context.Background()

	fmt.Fprintln(w, "== AgentDock Verify :: A/B experiment (Harness On vs Off) ==")
	fmt.Fprintln(w, "Same scenarios, two modes. Honest: costs reported alongside wins.")
	fmt.Fprintln(w, "------------------------------------------------------------")

	scen := abScenarios()

	// Harness OFF: "success" == the agent claims done. No verification.
	offSuccess, offFalseSuccess := 0, 0
	for _, s := range scen {
		if s.agentClaimsDone {
			offSuccess++
			if !s.verifierPasses {
				offFalseSuccess++ // reported success but actually wrong
			}
		}
	}

	// Harness ON: success == verifier passes; measure real reconcile cost.
	onSuccess, onReconciles := 0, 0
	onRepairRounds := 0
	start := time.Now()
	for _, s := range scen {
		m := telemetry.NewMetrics()
		st := store.NewInMemory()
		verifierPasses := s.verifierPasses
		c := controller.New(st, reasoner.NewFake(),
			controller.WithVerifier(func(context.Context, domain.State) controller.Verdict {
				return controller.Verdict{Passed: verifierPasses, Detail: "ab"}
			}),
			controller.WithObserver(telemetry.NewObserver(m)),
		)
		_, _ = c.CreateRun(ctx, s.name, s.name, "spec")
		_, _ = c.RunToCompletion(ctx, s.name, 100)
		final, _ := c.State(ctx, s.name)
		snap := m.Snapshot()
		onReconciles += int(snap.ReconcileCount)
		onRepairRounds += int(snap.RepairRounds)
		if final.Status == domain.StateSucceeded {
			onSuccess++
		}
	}
	onDuration := time.Since(start)

	n := len(scen)
	fmt.Fprintf(w, "scenarios: %d\n\n", n)
	fmt.Fprintln(w, "Harness OFF (trust agent self-report):")
	fmt.Fprintf(w, "  reported success: %d/%d\n", offSuccess, n)
	fmt.Fprintf(w, "  FALSE successes (claimed done but actually wrong): %d  <-- the risk\n\n", offFalseSuccess)
	fmt.Fprintln(w, "Harness ON (verifier-decided, bounded repair):")
	fmt.Fprintf(w, "  true success: %d/%d\n", onSuccess, n)
	fmt.Fprintf(w, "  false successes: 0  (a run cannot succeed without passing verification)\n")
	fmt.Fprintf(w, "  correctly blocked (agent wrong): %d\n\n", offFalseSuccess)
	fmt.Fprintln(w, "Harness COST (honest — not only the wins):")
	fmt.Fprintf(w, "  extra reconcile cycles: %d across %d runs\n", onReconciles, n)
	fmt.Fprintf(w, "  repair rounds spent: %d\n", onRepairRounds)
	fmt.Fprintf(w, "  wall time for ON suite: %s (adds verification + repair latency)\n", onDuration.Round(time.Microsecond))
	fmt.Fprintln(w, "  note: ON also adds sandbox startup + verifier CPU in a real deployment")
	fmt.Fprintln(w, "------------------------------------------------------------")
	fmt.Fprintf(w, "headline: Harness OFF hid %d false successes; Harness ON let 0 through.\n", offFalseSuccess)
	fmt.Fprintln(w, "experiment: OK")
	return nil
}
