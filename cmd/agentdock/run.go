package main

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/agentdock/agentdock-verify/internal/controller"
	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// defaultStoreDir keeps CLI state under the repo-local ./tmp (git-ignored) so a
// run persists across invocations without touching a database.
func defaultStoreDir() string {
	return filepath.Join("tmp", "agentdock-store")
}

// controllerFor builds a controller over the JSON store at the --store dir.
func controllerFor(cmd *cobra.Command) (*controller.Controller, error) {
	dir, err := cmd.Flags().GetString("store")
	if err != nil {
		return nil, err
	}
	st, err := store.NewJSON(dir)
	if err != nil {
		return nil, err
	}
	return controller.New(st, reasoner.NewFake()), nil
}

func newRunCmd() *cobra.Command {
	run := &cobra.Command{
		Use:   "run",
		Short: "Manage runs (create/get/step/pause/resume/cancel)",
	}
	run.AddCommand(
		newRunCreateCmd(),
		newRunGetCmd(),
		newRunStepCmd(),
		newRunPauseCmd(),
		newRunResumeCmd(),
		newRunCancelCmd(),
	)
	return run
}

func newRunCreateCmd() *cobra.Command {
	var scenario, specHash string
	cmd := &cobra.Command{
		Use:   "create <run-id>",
		Short: "Create a new run (appends RunCreated)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := controllerFor(cmd)
			if err != nil {
				return err
			}
			st, err := c.CreateRun(context.Background(), args[0], scenario, specHash)
			if err != nil {
				return err
			}
			printState(cmd, args[0], st)
			return nil
		},
	}
	cmd.Flags().StringVar(&scenario, "scenario", "demo", "scenario id")
	cmd.Flags().StringVar(&specHash, "spec-hash", "hash-demo", "spec hash")
	return cmd
}

func newRunGetCmd() *cobra.Command {
	var withEvents bool
	cmd := &cobra.Command{
		Use:   "get <run-id>",
		Short: "Show a run's reduced state",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := controllerFor(cmd)
			if err != nil {
				return err
			}
			st, err := c.State(context.Background(), args[0])
			if err != nil {
				return err
			}
			if !st.Exists {
				return fmt.Errorf("run %q not found", args[0])
			}
			printState(cmd, args[0], st)
			if withEvents {
				events, err := c.EventsOf(context.Background(), args[0])
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), "events:")
				for _, e := range events {
					fmt.Fprintf(cmd.OutOrStdout(), "  %d  %s\n", e.Seq, e.Type)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&withEvents, "events", false, "also print the event log")
	return cmd
}

func newRunStepCmd() *cobra.Command {
	var toCompletion bool
	cmd := &cobra.Command{
		Use:   "step <run-id>",
		Short: "Advance a run by one reconcile cycle (or --all to completion)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := controllerFor(cmd)
			if err != nil {
				return err
			}
			ctx := context.Background()
			if toCompletion {
				outs, err := c.RunToCompletion(ctx, args[0], 100)
				if err != nil {
					return err
				}
				for _, o := range outs {
					for _, e := range o.Appended {
						fmt.Fprintf(cmd.OutOrStdout(), "step: %-14s -> %s\n", o.Command.Kind, e.Type)
					}
				}
			} else {
				out, err := c.Reconcile(ctx, args[0])
				if err != nil {
					return err
				}
				if !out.Progressed {
					fmt.Fprintf(cmd.OutOrStdout(), "step: no-op (command=%s)\n", out.Command.Kind)
				} else {
					for _, e := range out.Appended {
						fmt.Fprintf(cmd.OutOrStdout(), "step: %-14s -> %s\n", out.Command.Kind, e.Type)
					}
				}
			}
			st, err := c.State(ctx, args[0])
			if err != nil {
				return err
			}
			printState(cmd, args[0], st)
			return nil
		},
	}
	cmd.Flags().BoolVar(&toCompletion, "all", false, "reconcile until the run settles")
	return cmd
}

func newRunPauseCmd() *cobra.Command {
	return controlCmd("pause", "Pause a run (durable, no further side effects)",
		func(c *controller.Controller, ctx context.Context, id string) (domain.State, error) {
			return c.Pause(ctx, id)
		})
}

func newRunResumeCmd() *cobra.Command {
	return controlCmd("resume", "Resume a paused run on the same path",
		func(c *controller.Controller, ctx context.Context, id string) (domain.State, error) {
			return c.Resume(ctx, id)
		})
}

func newRunCancelCmd() *cobra.Command {
	return controlCmd("cancel", "Cancel a run (moves toward Cancelled terminal)",
		func(c *controller.Controller, ctx context.Context, id string) (domain.State, error) {
			return c.Cancel(ctx, id)
		})
}

func controlCmd(use, short string, fn func(*controller.Controller, context.Context, string) (domain.State, error)) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <run-id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := controllerFor(cmd)
			if err != nil {
				return err
			}
			st, err := fn(c, context.Background(), args[0])
			if err != nil {
				return err
			}
			printState(cmd, args[0], st)
			return nil
		},
	}
}

func printState(cmd *cobra.Command, runID string, st domain.State) {
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "run %s: status=%s desired=%s attempt=%d verified=%t seq=%d",
		runID, statusOrNone(st.Status), st.Desired, st.CurrentAttempt, st.Verified, st.LastSeq)
	if st.FailureReason != "" {
		fmt.Fprintf(w, " reason=%q", st.FailureReason)
	}
	fmt.Fprintln(w)
}

func statusOrNone(s domain.Status) string {
	if s == domain.StateNone {
		return "None"
	}
	return string(s)
}
