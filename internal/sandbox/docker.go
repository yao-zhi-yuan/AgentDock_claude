package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"time"
)

// DockerProvider creates Docker-backed sandboxes. It shells out to the `docker`
// CLI (already a project dependency for compose) rather than embedding the SDK,
// keeping the dependency surface small (plan §4 "no components added for
// architecture's sake").
type DockerProvider struct {
	// Docker is the docker binary path/name (default "docker").
	Docker string
}

// NewDockerProvider returns a provider using the docker CLI on PATH.
func NewDockerProvider() *DockerProvider { return &DockerProvider{Docker: "docker"} }

func (p *DockerProvider) docker() string {
	if p.Docker == "" {
		return "docker"
	}
	return p.Docker
}

// dockerSandbox is one container + its backing worktree.
type dockerSandbox struct {
	provider *DockerProvider
	wt       *worktree
	image    string
	limits   Limits
	env      []string // already-filtered KEY=VALUE list
	name     string   // container name (created lazily per Exec via --rm)
}

// Create builds the worktree and prepares a sandbox spec. The container itself
// is created per-Exec with `docker run --rm` so a crashed test never leaves a
// container behind; Destroy removes the worktree (and any named container).
func (p *DockerProvider) Create(ctx context.Context, spec Spec) (Sandbox, error) {
	if spec.Image == "" {
		return nil, errors.New("sandbox: spec.Image is required")
	}
	lim := spec.Limits
	if lim == (Limits{}) {
		lim = DefaultLimits()
	}
	wt, err := newWorktree(ctx, spec.RepoDir, spec.Revision)
	if err != nil {
		return nil, err
	}
	return &dockerSandbox{
		provider: p,
		wt:       wt,
		image:    spec.Image,
		limits:   lim,
		env:      filterEnv(spec.EnvAllowlist),
		name:     "agentdock-sbx-" + strconv.FormatInt(time.Now().UnixNano(), 36),
	}, nil
}

// WorkspaceDir returns the host path of the private worktree.
func (s *dockerSandbox) WorkspaceDir() string { return s.wt.dir }

// dockerRunArgs builds the hardened `docker run` argument list. This is the
// security boundary (plan §13.2): non-root user, read-only root fs, a writable
// workspace bind mount, network disabled by default, and CPU/memory/PID limits.
// It is a pure function so a unit test can assert the flags without Docker.
func (s *dockerSandbox) dockerRunArgs(argv []string) []string {
	lim := s.limits
	args := []string{
		"run", "--rm",
		"--name", s.name,
		// Non-root: nobody:nogroup (65534). Also drop all Linux capabilities and
		// forbid privilege escalation.
		"--user", "65534:65534",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		// Read-only root filesystem; the workspace bind mount below is the only
		// writable path, plus a small tmpfs for /tmp.
		"--read-only",
		"--tmpfs", "/tmp:rw,size=16m,mode=1777",
		// Mount the private worktree at /workspace (writable) and make it the cwd.
		"-v", s.wt.dir + ":/workspace:rw",
		"-w", "/workspace",
		// Resource limits.
		"--memory", strconv.FormatInt(lim.MemoryBytes, 10),
		"--memory-swap", strconv.FormatInt(lim.MemoryBytes, 10), // no swap beyond memory
		"--cpus", strconv.FormatFloat(lim.CPUs, 'f', -1, 64),
		"--pids-limit", strconv.FormatInt(lim.PIDs, 10),
	}
	// Network is disabled unless explicitly allowed.
	if !lim.Network {
		args = append(args, "--network", "none")
	}
	// Environment allowlist: only the filtered vars are passed.
	for _, kv := range s.env {
		args = append(args, "--env", kv)
	}
	args = append(args, s.image)
	args = append(args, argv...)
	return args
}

// Exec runs argv in a fresh hardened container, capturing bounded output and
// enforcing the command timeout. It never uses a host shell — argv is passed
// directly to `docker run <image> argv...`.
func (s *dockerSandbox) Exec(ctx context.Context, argv []string) (ExecResult, error) {
	lim := s.limits
	runCtx := ctx
	var cancel context.CancelFunc
	if lim.CommandTimeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, lim.CommandTimeout)
		defer cancel()
	}

	cmd := exec.CommandContext(runCtx, s.provider.docker(), s.dockerRunArgs(argv)...)
	var stdout, stderr cappedBuffer
	stdout.cap = lim.MaxOutputBytes
	stderr.cap = lim.MaxOutputBytes
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	dur := time.Since(start)

	res := ExecResult{
		Stdout:    stdout.Bytes(),
		Stderr:    stderr.Bytes(),
		Truncated: stdout.truncated || stderr.truncated,
		Duration:  dur,
	}

	// Timeout: the context deadline fired and the process was killed.
	if runCtx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = -1
		// Best-effort: ensure the container is gone even though --rm should handle it.
		_ = s.kill(context.Background())
		return res, ErrTimeout
	}

	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.ExitCode = ee.ExitCode()
			// A non-zero exit is a normal tool outcome, not a sandbox error.
			if res.Truncated {
				return res, ErrOutputTruncated
			}
			return res, nil
		}
		return res, fmt.Errorf("sandbox: docker run: %w", err)
	}
	if res.Truncated {
		return res, ErrOutputTruncated
	}
	return res, nil
}

// kill force-removes the named container (used on timeout).
func (s *dockerSandbox) kill(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, s.provider.docker(), "rm", "-f", s.name)
	_, _ = cmd.CombinedOutput()
	return nil
}

// Destroy removes any lingering container and the temporary worktree, leaving
// the original repo untouched. Idempotent.
func (s *dockerSandbox) Destroy(ctx context.Context) error {
	_ = s.kill(ctx)
	return s.wt.destroy(ctx)
}

// cappedBuffer is an io.Writer that stops storing after cap bytes and records
// that truncation happened (plan §13.2 stdout/stderr size limit).
type cappedBuffer struct {
	buf       bytes.Buffer
	cap       int64
	written   int64
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.cap <= 0 {
		return c.buf.Write(p)
	}
	remaining := c.cap - c.written
	if remaining <= 0 {
		c.truncated = true
		return len(p), nil // pretend consumed so the process keeps running to exit
	}
	if int64(len(p)) > remaining {
		c.buf.Write(p[:remaining])
		c.written += remaining
		c.truncated = true
		return len(p), nil
	}
	n, err := c.buf.Write(p)
	c.written += int64(n)
	return n, err
}

func (c *cappedBuffer) Bytes() []byte { return c.buf.Bytes() }

// filterEnv keeps only KEY=VALUE pairs whose key is on the allowlist. In the
// MVP we pass the names through as KEY (docker reads the value from the host
// env); to keep it hermetic and avoid leaking host values, we only forward the
// explicit allowlist names, and callers set them intentionally.
func filterEnv(allow []string) []string {
	out := make([]string, 0, len(allow))
	for _, k := range allow {
		out = append(out, k)
	}
	return out
}

var _ Provider = (*DockerProvider)(nil)
var _ Sandbox = (*dockerSandbox)(nil)
