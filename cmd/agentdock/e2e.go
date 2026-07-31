package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/agentdock/agentdock-verify/internal/controller"
	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/repair"
	"github.com/agentdock/agentdock-verify/internal/store"
	"github.com/agentdock/agentdock-verify/internal/verifier"
)

// newE2ERecordedCmd wires `agentdock e2e recorded`, behind `make e2e-recorded`
// (plan §15.5/§15.6). It demonstrates the full verification-driven closed loop
// deterministically and WITHOUT a model or Docker: an in-memory "coding agent"
// produces patch v1 (which has an architecture violation but passing tests),
// the Verification Hub blocks success and emits structured evidence, the bounded
// repair policy schedules a repair, the agent produces patch v2 (clean), and the
// hub passes -> Succeeded. This is the "tests pass but architecture fails ->
// evidence -> repair -> pass" closed loop, using the real verifier + repair code.
func newE2ERecordedCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "recorded",
		Short: "Verification-driven repair closed loop (no model/docker)",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runE2ERecorded(cmd) },
	}
}

func newE2ECmd() *cobra.Command {
	e2e := &cobra.Command{Use: "e2e", Short: "End-to-end recorded scenarios"}
	e2e.AddCommand(newE2ERecordedCmd())
	e2e.AddCommand(newE2EChaosCmd())
	e2e.AddCommand(newE2EReplayCmd())
	return e2e
}

// fakeGoTest always passes here (the functional bug is out of scope for this
// architecture-focused demo; the go-test verifier's own failure path is unit
// tested). This keeps the demo hermetic (no Docker) while exercising the real
// hub/repair logic and the real static architecture + diff-scope verifiers.
type fakeGoTest struct{}

func (fakeGoTest) Exec(_ context.Context, _ []string) (verifier.RunOutput, error) {
	return verifier.RunOutput{ExitCode: 0}, nil
}

func runE2ERecorded(cmd *cobra.Command) error {
	w := cmd.OutOrStdout()
	ctx := context.Background()

	fmt.Fprintln(w, "== AgentDock Verify :: e2e recorded (verify -> repair -> verify) ==")
	fmt.Fprintln(w, "No model, no docker: real verifier + repair code drive the loop.")
	fmt.Fprintln(w, "------------------------------------------------------------")

	ws, err := os.MkdirTemp("", "agentdock-e2e-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(ws)

	// Baseline (pre-patch) tree: a service + repository, and a handler stub.
	writeFile(ws, "internal/repository/repo.go", "package repository\ntype Repository struct{}\n")
	writeFile(ws, "internal/service/service.go", "package service\nimport \"ex/internal/repository\"\ntype Service struct{ _ *repository.Repository }\n")
	baseline := fileDigests(ws)

	plan, err := verifier.NewPlan(
		verifier.NewGoTest(fakeGoTest{}, nil),
		verifier.NewArchitecture(),
		verifier.NewDiffScope(),
	)
	if err != nil {
		return err
	}
	pol := repair.DefaultPolicy()
	state := repair.State{}
	allowed := []string{"internal/"}

	// --- Patch v1: handler imports repository DIRECTLY (architecture violation) ---
	fmt.Fprintln(w, "[agent] produced patch v1 (handler -> repository, layering violation)")
	writeFile(ws, "internal/handler/handler.go",
		"package handler\nimport \"ex/internal/repository\"\nfunc New(r *repository.Repository) {}\n")
	v1Digest := digestTree(ws)

	rep := plan.Run(ctx, verifier.Input{WorkspaceDir: ws, WorkspaceDigest: v1Digest, AllowedPaths: allowed, BaselineDigests: baseline})
	printReport(w, "v1", rep)
	if rep.Passed {
		return fmt.Errorf("e2e: v1 must NOT pass (architecture violation)")
	}

	// Bounded repair policy decides what to do next.
	decision, reason := pol.Next(state, v1Digest)
	fmt.Fprintf(w, "[repair] decision: %s — %s\n", decision, reason)
	if decision != repair.DecideRepair {
		return fmt.Errorf("e2e: expected first failure to schedule a repair, got %s", decision)
	}
	state = state.Record(v1Digest)

	// --- Patch v2: handler routes through the SERVICE layer (clean) ---
	fmt.Fprintln(w, "[agent] produced patch v2 (handler -> service, layering fixed)")
	writeFile(ws, "internal/handler/handler.go",
		"package handler\nimport \"ex/internal/service\"\nfunc New(s *service.Service) {}\n")
	v2Digest := digestTree(ws)

	rep2 := plan.Run(ctx, verifier.Input{WorkspaceDir: ws, WorkspaceDigest: v2Digest, AllowedPaths: allowed, BaselineDigests: baseline})
	printReport(w, "v2", rep2)
	if !rep2.Passed {
		return fmt.Errorf("e2e: v2 should pass after the fix; evidence=%v", rep2.AllEvidence())
	}

	// --- Authoritative path: drive a run through the WIRED controller, whose
	// CmdVerify calls the real verification hub (NewHubVerifier). This proves the
	// verdict flows through the state machine — VerificationPassed is emitted by
	// the hub's report, not by the reasoner — over the clean v2 tree. ---
	st := store.NewInMemory()
	hubVerify := controller.NewHubVerifier(plan, func(_ context.Context, _ domain.State) verifier.Input {
		return verifier.Input{WorkspaceDir: ws, WorkspaceDigest: digestTree(ws), AllowedPaths: allowed, BaselineDigests: baseline}
	})
	ctl := controller.New(st, reasoner.NewFake(), controller.WithVerifier(hubVerify))
	if _, err := ctl.CreateRun(ctx, "e2e", "fix-handler-layer-violation", "spec"); err != nil {
		return err
	}
	if _, err := ctl.RunToCompletion(ctx, "e2e", 50); err != nil {
		return err
	}
	final, err := ctl.State(ctx, "e2e")
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "[controller] wired run reached: %s (verifier-decided)\n", final.Status)
	if final.Status != domain.StateSucceeded {
		return fmt.Errorf("e2e: wired controller run = %s, want Succeeded", final.Status)
	}

	// Old evidence is bound to v1's digest; v2's report is bound to v2's digest,
	// so the earlier verification is naturally invalidated by the code change.
	fmt.Fprintln(w, "------------------------------------------------------------")
	fmt.Fprintf(w, "v1 workspace_digest=%s (failed)\n", short12(v1Digest))
	fmt.Fprintf(w, "v2 workspace_digest=%s (passed)\n", short12(v2Digest))
	fmt.Fprintln(w, "run outcome: Succeeded (decided by verifier evidence, not agent self-report)")
	fmt.Fprintln(w, "e2e-recorded: OK")
	return nil
}

func printReport(w interface{ Write([]byte) (int, error) }, tag string, rep verifier.Report) {
	fmt.Fprintf(w, "[verify %s] passed=%t\n", tag, rep.Passed)
	for _, e := range rep.AllEvidence() {
		fmt.Fprintf(w, "   evidence: [%s] %s @ %s (%s) — %s\n",
			e.Severity, e.Code, e.Location, e.Verifier, e.RemediationHint)
	}
}

func writeFile(root, rel, content string) {
	p := filepath.Join(root, rel)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(content), 0o644)
}

func digestTree(root string) string {
	// Reuse the sandbox digest via a light re-implementation to avoid importing
	// docker; a stable content hash of the tree is enough for the demo binding.
	h := newTreeHasher()
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		b, _ := os.ReadFile(p)
		h.add(filepath.ToSlash(rel), b)
		return nil
	})
	return h.sum()
}

// fileDigests returns a per-file content digest map for diff-scope baselining.
func fileDigests(root string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		b, _ := os.ReadFile(p)
		sum := sha256.Sum256(b)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	return out
}

func short12(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
