// Command agentdock is the phase-1 CLI for AgentDock Verify.
//
// It exposes the minimal run lifecycle required by plan §10.2:
//
//	run create / run get / run step / run pause / run resume / run cancel
//
// plus `demo fake`, which drives one run from creation to Succeeded and then
// demonstrates pause/resume state recovery (plan §10.5, wired to `make
// demo-fake`).
//
// Persistence in phase 1 is a JSON file store (no database until phase 2), so a
// run created in one invocation is visible to the next. The CLI is a thin shell
// over internal/controller; it holds no authoritative state of its own.
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "agentdock:", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "agentdock",
		Short:         "AgentDock Verify — managed agent runtime (phase 1 CLI)",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().String("store", defaultStoreDir(),
		"directory for the phase-1 JSON event store")

	root.AddCommand(newRunCmd())
	root.AddCommand(newDemoCmd())
	root.AddCommand(newE2ECmd())
	root.AddCommand(newExperimentCmd())
	return root
}
