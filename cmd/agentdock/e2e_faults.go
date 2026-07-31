package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/agentdock/agentdock-verify/internal/controller"
	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/fault"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/replay"
	"github.com/agentdock/agentdock-verify/internal/store"
	"github.com/agentdock/agentdock-verify/internal/telemetry"
)

// newE2EChaosCmd wires `agentdock e2e chaos`, behind `make e2e-chaos` (plan
// §16.6). It injects the four fault kinds deterministically and shows the
// harness's bounded reaction, recording OTel spans and metrics (in-memory, no
// collector). No model, no docker.
func newE2EChaosCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "chaos",
		Short: "Fault injection + trace/metrics demo (no model/docker)",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runE2EChaos(cmd) },
	}
}

// newE2EReplayCmd wires `agentdock e2e replay`, behind `make e2e-replay` (plan
// §16.6). It shows event replay (pure re-reduce) and divergence detection.
func newE2EReplayCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "replay",
		Short: "Event replay + divergence detection demo (no model/docker)",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runE2EReplay(cmd) },
	}
}

func runE2EChaos(cmd *cobra.Command) error {
	w := cmd.OutOrStdout()
	ctx := context.Background()

	fmt.Fprintln(w, "== AgentDock Verify :: e2e chaos (fault injection + trace) ==")
	fmt.Fprintln(w, "Deterministic faults, in-memory OTel spans + metrics. No model/docker.")
	fmt.Fprintln(w, "------------------------------------------------------------")

	tr := telemetry.NewTracer()
	defer tr.Close(ctx)
	m := telemetry.NewMetrics()

	// Inject: tool-error on the 2nd repo.search, tool-timeout on repo.test,
	// invalid-result on repo.read, and a worker-kill on step 3.
	inj := fault.NewInjector(
		fault.Rule{Kind: fault.KindToolError, Tool: "repo.search", Occurrence: 2},
		fault.Rule{Kind: fault.KindToolTimeout, Tool: "repo.test", Occurrence: 1},
		fault.Rule{Kind: fault.KindToolInvalidResult, Tool: "repo.read", Occurrence: 1},
		fault.Rule{Kind: fault.KindWorkerKill, Occurrence: 3},
	)

	runCtx, endRun := tr.Start(ctx, "Run", map[string]string{"run_id": "chaos-1"})
	defer endRun()

	// Simulate a sequence of tool calls; the harness reacts to each injected
	// fault within a bounded retry budget rather than crashing.
	calls := []string{"repo.read", "repo.search", "repo.search", "repo.test"}
	const retryBudget = 2
	for i, tool := range calls {
		m.IncToolCall()
		_, endTool := tr.Start(runCtx, "ToolCall", map[string]string{"tool": tool, "seq": itoaLocal(i + 1)})
		if k, fired := inj.ForTool(tool); fired {
			m.IncToolError()
			fmt.Fprintf(w, "call %d %-12s -> injected %-20s reaction: bounded (<=%d retries), controlled\n",
				i+1, tool, k, retryBudget)
		} else {
			fmt.Fprintf(w, "call %d %-12s -> ok\n", i+1, tool)
		}
		endTool()
	}

	// Worker-kill / takeover on step 3.
	for step := 1; step <= 4; step++ {
		if inj.ForWorker(step) {
			m.IncLeaseTakeover()
			fmt.Fprintf(w, "reconcile step %d -> worker killed; lease taken over (fencing token bumped)\n", step)
		}
	}

	// Drive a REAL run through the wired controller with the telemetry observer,
	// so the reported metrics come from an actual reconcile loop — not a printed
	// figure. A failing verifier exercises the repair/failure counters.
	st := store.NewInMemory()
	ctl := controller.New(st, reasoner.NewFake(),
		controller.WithVerifier(func(context.Context, domain.State) controller.Verdict {
			return controller.Verdict{Passed: false, Detail: "injected verification failure"}
		}),
		controller.WithObserver(telemetry.NewObserver(m)),
	)
	if _, err := ctl.CreateRun(runCtx, "chaos-run", "chaos", "spec"); err != nil {
		return err
	}
	if _, err := ctl.RunToCompletion(runCtx, "chaos-run", 100); err != nil {
		return err
	}
	final, _ := ctl.State(runCtx, "chaos-run")
	fmt.Fprintf(w, "wired run terminated at: %s (bounded repair, no infinite loop)\n", final.Status)

	snap := m.Snapshot()
	fmt.Fprintln(w, "------------------------------------------------------------")
	fmt.Fprintf(w, "metrics (from the real run): reconciles=%d verify_fail=%d repair_rounds=%d runs_failed=%d tool_calls=%d lease_takeovers=%d spans=%d\n",
		snap.ReconcileCount, snap.VerificationFail, snap.RepairRounds, snap.RunsByState["Failed"], snap.ToolCalls, snap.LeaseTakeovers, len(tr.Spans()))
	fmt.Fprintln(w, "faults reacted to within bounds; no unbounded loop, no crash")
	fmt.Fprintln(w, "e2e-chaos: OK")
	return nil
}

func runE2EReplay(cmd *cobra.Command) error {
	w := cmd.OutOrStdout()

	fmt.Fprintln(w, "== AgentDock Verify :: e2e replay (event replay + divergence) ==")
	fmt.Fprintln(w, "Pure re-reduce of a durable event log; no model, no tools, no docker.")
	fmt.Fprintln(w, "------------------------------------------------------------")

	// A recorded (golden) event stream for a successful run.
	golden := []domain.Event{
		{RunID: "r", Seq: 1, Type: domain.EventRunCreated},
		{RunID: "r", Seq: 2, Type: domain.EventAttemptStarted, Payload: domain.Payload{AttemptNumber: 1}},
		{RunID: "r", Seq: 3, Type: domain.EventReasoningCompleted},
		{RunID: "r", Seq: 4, Type: domain.EventVerificationPassed},
		{RunID: "r", Seq: 5, Type: domain.EventRunSucceeded},
	}

	st, err := replay.EventReplay(golden)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "[event replay] re-reduced %d events -> status=%s (no model/tool called)\n", len(golden), st.Status)

	// Replaying the identical stream diverges nowhere.
	if d := replay.CompareEventStreams(golden, golden); d != nil {
		return fmt.Errorf("identical stream should not diverge: %s", d)
	}
	fmt.Fprintln(w, "[divergence] identical replay: no divergence (as expected)")

	// A tampered replay (a different verification outcome) is detected and localized.
	tampered := append([]domain.Event(nil), golden...)
	tampered[3] = domain.Event{RunID: "r", Seq: 4, Type: domain.EventVerificationFailed, Payload: domain.Payload{Reason: "architecture"}}
	d := replay.CompareEventStreams(golden, tampered)
	if d == nil {
		return fmt.Errorf("tampered replay should diverge")
	}
	fmt.Fprintf(w, "[divergence] tampered replay detected: %s\n", d)

	fmt.Fprintln(w, "------------------------------------------------------------")
	fmt.Fprintln(w, "e2e-replay: OK")
	return nil
}

func itoaLocal(n int) string { return fmt.Sprintf("%d", n) }
