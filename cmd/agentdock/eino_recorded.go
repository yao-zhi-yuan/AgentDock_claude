package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/agentdock/agentdock-verify/internal/reasoner"
)

// newDemoEinoRecordedCmd wires `agentdock demo eino-recorded`, behind
// `make demo-eino-recorded` (plan §14.6). It replays a recorded cassette through
// the ReplayReasoner — NO model, NO network, NO credentials — and prints the
// normalized reasoning events, proving Recorded Mode reproduces a run and that
// the runtime switches Fake/Eino/Replay without changing the controller.
func newDemoEinoRecordedCmd() *cobra.Command {
	var cassettePath string
	cmd := &cobra.Command{
		Use:   "eino-recorded",
		Short: "Replay a recorded reasoner cassette (no model/credentials)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runEinoRecordedDemo(cmd, cassettePath)
		},
	}
	cmd.Flags().StringVar(&cassettePath, "cassette",
		"testdata/cassettes/fix-handler-layer-violation.json", "path to the reasoner cassette")
	return cmd
}

func runEinoRecordedDemo(cmd *cobra.Command, cassettePath string) error {
	w := cmd.OutOrStdout()
	ctx := context.Background()

	fmt.Fprintln(w, "== AgentDock Verify :: demo eino-recorded ==")
	fmt.Fprintln(w, "Replaying a recorded cassette — no model, no network, no credentials.")
	fmt.Fprintln(w, "------------------------------------------------------------")

	c, err := reasoner.LoadCassette(cassettePath)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "cassette: %s (%d step(s))\n", c.Name, len(c.Steps))

	r := reasoner.NewReplay(c)
	for step := 1; step <= len(c.Steps); step++ {
		ch, err := r.StreamReason(ctx, reasoner.RichRequest{})
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "-- reasoning step %d --\n", step)
		for ev := range ch {
			switch ev.Kind {
			case reasoner.EventTextDelta:
				fmt.Fprintf(w, "   text : %s\n", ev.TextData)
			case reasoner.EventToolCall:
				fmt.Fprintf(w, "   tool : %s %v\n", ev.ToolCall.Name, ev.ToolCall.Args)
			case reasoner.EventUsage:
				fmt.Fprintf(w, "   usage: total_tokens=%d\n", ev.Usage.TotalTokens)
			case reasoner.EventFinish:
				fmt.Fprintln(w, "   finish")
			case reasoner.EventError:
				fmt.Fprintf(w, "   error: %v\n", ev.Err)
			}
		}
	}
	fmt.Fprintln(w, "------------------------------------------------------------")
	fmt.Fprintln(w, "demo-eino-recorded: OK")
	return nil
}
