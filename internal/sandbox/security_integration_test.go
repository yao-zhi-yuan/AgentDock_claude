//go:build integration

// Package sandbox integration/security tests (plan §13.4). These require a live
// Docker daemon and are gated behind the `integration` tag. They exercise the
// real container security boundary: non-root, read-only rootfs, writable
// workspace, network disabled, CPU/mem/PID/time limits, output truncation, and
// that the original repository is byte-for-byte unchanged after a full sandbox
// lifecycle. Run via `make sandbox-security-test`.
package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testImage = "alpine:3.20"

// makeRepo creates a throwaway git repo with one committed file and returns its
// path. The digest of this repo must be identical before and after a sandbox run.
//
// It uses a manually-managed temp dir (not t.TempDir) because Go's TempDir does a
// strict RemoveAll at cleanup that races with git's worktree bookkeeping and any
// background writer under .git on this platform; we prune worktrees and remove
// best-effort instead, which is correct for a disposable fixture.
func makeRepo(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "agentdock-repo-")
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal", "app.txt"), []byte("app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-q", "-m", "init")
	t.Cleanup(func() {
		// Prune worktree bookkeeping, then best-effort remove. Ignore errors: this
		// is a disposable fixture and .git may be touched by background processes.
		prune := exec.Command("git", "-C", dir, "worktree", "prune")
		_, _ = prune.CombinedOutput()
		_ = os.RemoveAll(dir)
	})
	return dir
}

func newSandbox(t *testing.T, repo string, lim Limits) Sandbox {
	t.Helper()
	sb, err := NewDockerProvider().Create(context.Background(), Spec{
		RepoDir: repo, Revision: "HEAD", Image: testImage, Limits: lim,
	})
	if err != nil {
		t.Fatalf("create sandbox (is docker running?): %v", err)
	}
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	return sb
}

// Container runs as non-root (uid 65534), not root.
func TestSandboxRunsNonRoot(t *testing.T) {
	sb := newSandbox(t, makeRepo(t), DefaultLimits())
	res, err := sb.Exec(context.Background(), []string{"id", "-u"})
	if err != nil {
		t.Fatalf("exec id: %v", err)
	}
	if got := strings.TrimSpace(string(res.Stdout)); got != "65534" {
		t.Fatalf("uid = %q, want 65534 (non-root)", got)
	}
}

// Root filesystem is read-only; the workspace is writable.
func TestSandboxReadOnlyRootWritableWorkspace(t *testing.T) {
	sb := newSandbox(t, makeRepo(t), DefaultLimits())
	// Writing to the rootfs fails.
	res, _ := sb.Exec(context.Background(), []string{"sh", "-c", "touch /nope 2>&1 || echo RO_OK"})
	if !strings.Contains(string(res.Stdout)+string(res.Stderr), "RO_OK") {
		t.Fatalf("rootfs should be read-only; out=%q err=%q", res.Stdout, res.Stderr)
	}
	// Writing to the workspace succeeds.
	res, err := sb.Exec(context.Background(), []string{"sh", "-c", "echo hi > /workspace/scratch && cat /workspace/scratch"})
	if err != nil {
		t.Fatalf("workspace write: %v", err)
	}
	if !strings.Contains(string(res.Stdout), "hi") {
		t.Fatalf("workspace should be writable; out=%q", res.Stdout)
	}
}

// Network is disabled by default: an egress attempt fails.
func TestSandboxNetworkDenied(t *testing.T) {
	sb := newSandbox(t, makeRepo(t), DefaultLimits())
	res, _ := sb.Exec(context.Background(), []string{"sh", "-c",
		"wget -T 3 -q -O- http://1.1.1.1 2>&1 || echo NET_BLOCKED"})
	combined := string(res.Stdout) + string(res.Stderr)
	if !strings.Contains(combined, "NET_BLOCKED") {
		t.Fatalf("network should be blocked; out=%q", combined)
	}
}

// A command exceeding its timeout is killed and reported as timed out.
func TestSandboxCommandTimeout(t *testing.T) {
	lim := DefaultLimits()
	lim.CommandTimeout = 2 * time.Second
	sb := newSandbox(t, makeRepo(t), lim)
	start := time.Now()
	res, err := sb.Exec(context.Background(), []string{"sleep", "30"})
	if err != ErrTimeout {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if !res.TimedOut {
		t.Fatalf("result should be marked TimedOut")
	}
	if time.Since(start) > 15*time.Second {
		t.Fatalf("timeout did not kill promptly (took %s)", time.Since(start))
	}
}

// A fork bomb is contained by the PID limit (the container does not take down
// the host; the command fails or is capped).
func TestSandboxForkBombContainedByPIDLimit(t *testing.T) {
	lim := DefaultLimits()
	lim.PIDs = 32
	lim.CommandTimeout = 10 * time.Second
	sb := newSandbox(t, makeRepo(t), lim)
	// Bounded fork attempt: spawn many short sleepers; with pids-limit the shell
	// hits "can't fork". We cap attempts so the test itself terminates.
	res, _ := sb.Exec(context.Background(), []string{"sh", "-c",
		"i=0; while [ $i -lt 200 ]; do sleep 5 & i=$((i+1)); done; echo DONE"})
	combined := string(res.Stdout) + string(res.Stderr)
	// Either the shell reported it could not fork, or it timed out — both mean the
	// PID cap engaged rather than the host being exhausted.
	if !strings.Contains(combined, "fork") && !res.TimedOut && res.ExitCode == 0 && strings.Contains(combined, "DONE") {
		t.Fatalf("fork bomb was not contained by PID limit; out=%q timedOut=%v exit=%d", combined, res.TimedOut, res.ExitCode)
	}
}

// Oversized output is truncated at the cap and flagged (audit happens in the
// tools.Guard layer; here we assert the sandbox reports truncation).
func TestSandboxOutputTruncated(t *testing.T) {
	lim := DefaultLimits()
	lim.MaxOutputBytes = 1024 // 1 KiB
	sb := newSandbox(t, makeRepo(t), lim)
	res, err := sb.Exec(context.Background(), []string{"sh", "-c", "yes X | head -c 100000"})
	if err != ErrOutputTruncated {
		t.Fatalf("expected ErrOutputTruncated, got %v (len=%d)", err, len(res.Stdout))
	}
	if !res.Truncated || int64(len(res.Stdout)) > lim.MaxOutputBytes {
		t.Fatalf("output not truncated at cap: len=%d cap=%d truncated=%v", len(res.Stdout), lim.MaxOutputBytes, res.Truncated)
	}
}

// The original repo is byte-for-byte unchanged and its git status stays clean
// after a full sandbox lifecycle that WRITES in the workspace (plan §13.4/§13.5).
func TestOriginalRepoUnchangedAfterSandbox(t *testing.T) {
	repo := makeRepo(t)
	before, err := DirDigest(repo)
	if err != nil {
		t.Fatalf("digest before: %v", err)
	}

	sb := newSandbox(t, repo, DefaultLimits())
	// Mutate inside the worktree/container.
	if _, err := sb.Exec(context.Background(), []string{"sh", "-c", "echo changed > /workspace/hello.txt && rm -f /workspace/internal/app.txt"}); err != nil {
		t.Fatalf("workspace mutate: %v", err)
	}
	// Destroy the sandbox (removes worktree + container).
	if err := sb.Destroy(context.Background()); err != nil {
		t.Fatalf("destroy: %v", err)
	}

	after, err := DirDigest(repo)
	if err != nil {
		t.Fatalf("digest after: %v", err)
	}
	if before != after {
		t.Fatalf("original repo changed!\n before=%s\n after =%s", before, after)
	}
	status, err := GitStatus(context.Background(), repo)
	if err != nil {
		t.Fatalf("git status: %v", err)
	}
	if strings.TrimSpace(status) != "" {
		t.Fatalf("original repo git status not clean:\n%s", status)
	}
}

// Destroy removes the worktree directory from disk.
func TestDestroyCleansWorktree(t *testing.T) {
	sb := newSandbox(t, makeRepo(t), DefaultLimits())
	ws := sb.WorkspaceDir()
	if _, err := os.Stat(ws); err != nil {
		t.Fatalf("workspace should exist before destroy: %v", err)
	}
	if err := sb.Destroy(context.Background()); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatalf("workspace dir should be gone after destroy, stat err=%v", err)
	}
}
