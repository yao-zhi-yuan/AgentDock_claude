// Package sandbox provides disposable, isolated execution workspaces (plan §13).
// All code reading/editing/testing happens inside a one-shot sandbox so the
// user's original repository is never touched: a git worktree gives a private
// checkout, and a Docker container runs commands as a non-root user, with a
// read-only root filesystem, a writable workspace, network disabled by default,
// and CPU/memory/PID/time/output limits.
//
// The Sandbox interface is small and Docker-independent so tests can substitute
// a fake; the Docker implementation lives in docker.go and is exercised by the
// integration/security suite (build tag `integration`).
package sandbox

import (
	"context"
	"errors"
	"time"
)

// Sentinel errors surfaced to callers / audit.
var (
	// ErrOutputTruncated indicates stdout+stderr hit the configured cap and was
	// truncated; the ExecResult still returns what was captured (plan §13.4
	// "oversized output is truncated and produces an audit record").
	ErrOutputTruncated = errors.New("sandbox: command output truncated at cap")

	// ErrTimeout indicates the command exceeded its deadline and was killed.
	ErrTimeout = errors.New("sandbox: command timed out and was terminated")
)

// Limits are the resource caps applied to a sandbox (plan §13.2). Zero values
// mean "use the sandbox default", never "unlimited".
type Limits struct {
	CPUs           float64       // fractional CPUs (e.g. 1.0)
	MemoryBytes    int64         // hard memory cap
	PIDs           int64         // max processes (fork-bomb defense)
	CommandTimeout time.Duration // per-command wall clock
	MaxOutputBytes int64         // stdout+stderr cap before truncation
	Network        bool          // false => --network=none (default)
}

// DefaultLimits mirror the HarnessSpec sandbox defaults (plan §7).
func DefaultLimits() Limits {
	return Limits{
		CPUs:           1.0,
		MemoryBytes:    512 << 20, // 512 MiB
		PIDs:           128,
		CommandTimeout: 60 * time.Second,
		MaxOutputBytes: 1 << 20, // 1 MiB
		Network:        false,
	}
}

// ExecResult is the bounded outcome of running a command in the sandbox.
type ExecResult struct {
	ExitCode  int
	Stdout    []byte
	Stderr    []byte
	Truncated bool // output hit the cap
	TimedOut  bool // killed by the deadline
	Duration  time.Duration
}

// Spec describes a sandbox to create.
type Spec struct {
	// RepoDir is the user's original repository (never mutated). A worktree is
	// created from it for the sandbox to mount.
	RepoDir string
	// Revision is the git revision to check out into the worktree (e.g. "HEAD").
	Revision string
	// Image is the container image (e.g. "golang:1.22-alpine").
	Image string
	// Limits are the resource caps.
	Limits Limits
	// EnvAllowlist is the set of environment variable names permitted into the
	// container. Anything not listed is dropped (plan §13.2 env allowlist).
	EnvAllowlist []string
}

// Sandbox is one disposable isolated workspace. Exec runs a bounded command
// inside it; Destroy tears down the container AND the temporary worktree,
// leaving the original repo untouched.
type Sandbox interface {
	// WorkspaceDir is the host path of the private worktree (for digesting).
	WorkspaceDir() string
	// Exec runs argv inside the sandbox with the spec's limits. It never invokes
	// a host shell: argv is executed directly in the container.
	Exec(ctx context.Context, argv []string) (ExecResult, error)
	// Destroy removes the container and the temporary worktree. Idempotent.
	Destroy(ctx context.Context) error
}

// Provider creates sandboxes from a Spec. The Docker provider is the only real
// one in the MVP (plan §2.1); tests use a fake provider.
type Provider interface {
	Create(ctx context.Context, spec Spec) (Sandbox, error)
}
