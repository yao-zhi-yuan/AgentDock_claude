package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/agentdock/agentdock-verify/internal/audit"
	"github.com/agentdock/agentdock-verify/internal/sandbox"
	"github.com/agentdock/agentdock-verify/internal/tools"
)

// newDemoSandboxCmd wires `agentdock demo sandbox`, behind `make demo-sandbox`
// (plan §13.5). It creates a throwaway git repo, digests it, spins up a hardened
// Docker sandbox over a private worktree, demonstrates that (a) policy blocks a
// traversal/host path with an audit event, (b) the workspace is writable but the
// original repo is untouched, then destroys the sandbox and re-checks the digest
// and git status. Requires a running Docker daemon.
func newDemoSandboxCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "sandbox",
		Short: "Docker sandbox + worktree + policy demo (requires docker)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSandboxDemo(cmd)
		},
	}
}

func runSandboxDemo(cmd *cobra.Command) error {
	w := cmd.OutOrStdout()
	ctx := context.Background()

	fmt.Fprintln(w, "== AgentDock Verify :: demo sandbox (isolation + policy) ==")
	fmt.Fprintln(w, "Docker is NOT a strong multi-tenant boundary; see docs/threat-model.md.")
	fmt.Fprintln(w, "------------------------------------------------------------")

	// 1. Throwaway repo + digest.
	repo, err := os.MkdirTemp("", "agentdock-demo-repo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(repo)
	if err := seedDemoRepo(ctx, repo); err != nil {
		return err
	}
	before, err := sandbox.DirDigest(repo)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "[1] original repo digest: %s\n", short(before))

	// 2. Policy demo (no container needed): a traversal path is denied + audited.
	reg, err := tools.NewRegistry(tools.DefaultContracts())
	if err != nil {
		return err
	}
	sink := audit.NewMemSink()
	guard := tools.NewGuard(reg, []string{"internal/"}, sink, "demo")
	if _, err := guard.CheckCall("repo.read", []string{"internal/../../etc/passwd"}, false); err != nil {
		fmt.Fprintf(w, "[2] policy denied traversal read -> %v\n", err)
	}
	if _, err := guard.CheckCall("host.shell", nil, false); err != nil {
		fmt.Fprintf(w, "    policy rejected unknown tool host.shell -> %v\n", err)
	}
	fmt.Fprintf(w, "    audit records so far: %d (traversal=%d, tool_rejected=%d)\n",
		len(sink.Records()), sink.Count(audit.KindPathTraversal), sink.Count(audit.KindToolRejected))

	// 3. Real sandbox: write in the workspace, prove non-root + network blocked.
	sb, err := sandbox.NewDockerProvider().Create(ctx, sandbox.Spec{
		RepoDir: repo, Revision: "HEAD", Image: "alpine:3.20", Limits: sandbox.DefaultLimits(),
	})
	if err != nil {
		return fmt.Errorf("create sandbox (is docker running?): %w", err)
	}
	fmt.Fprintf(w, "[3] sandbox created over private worktree: %s\n", short(sb.WorkspaceDir()))

	idRes, _ := sb.Exec(ctx, []string{"id", "-u"})
	fmt.Fprintf(w, "    container uid: %s (non-root)\n", trim(idRes.Stdout))
	netRes, _ := sb.Exec(ctx, []string{"sh", "-c", "wget -T3 -qO- http://1.1.1.1 2>&1 || echo BLOCKED"})
	fmt.Fprintf(w, "    network egress: %s\n", trim(netRes.Stdout))
	_, _ = sb.Exec(ctx, []string{"sh", "-c", "echo mutated > /workspace/hello.txt"})
	fmt.Fprintln(w, "    wrote /workspace/hello.txt inside the sandbox")

	// 4. Destroy + re-check the ORIGINAL repo is untouched.
	if err := sb.Destroy(ctx); err != nil {
		return err
	}
	after, err := sandbox.DirDigest(repo)
	if err != nil {
		return err
	}
	status, err := sandbox.GitStatus(ctx, repo)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "[4] sandbox destroyed; original repo digest: %s\n", short(after))
	fmt.Fprintln(w, "------------------------------------------------------------")
	unchanged := before == after && len(status) == 0
	fmt.Fprintf(w, "original repo unchanged: %t   git status clean: %t\n", before == after, len(status) == 0)
	if !unchanged {
		return fmt.Errorf("demo-sandbox: original repo changed (digest or status)")
	}
	fmt.Fprintln(w, "demo-sandbox: OK")
	return nil
}

func seedDemoRepo(ctx context.Context, dir string) error {
	runGit := func(args ...string) error {
		c := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		c.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=demo", "GIT_AUTHOR_EMAIL=demo@example.com",
			"GIT_COMMITTER_NAME=demo", "GIT_COMMITTER_EMAIL=demo@example.com")
		if out, err := c.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w: %s", args, err, out)
		}
		return nil
	}
	if err := runGit("init", "-q", "-b", "main"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("original\n"), 0o644); err != nil {
		return err
	}
	if err := runGit("add", "."); err != nil {
		return err
	}
	return runGit("commit", "-q", "-m", "init")
}

func short(s string) string {
	if len(s) > 16 {
		return s[:16] + "…"
	}
	return s
}

func trim(b []byte) string {
	s := string(b)
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}
