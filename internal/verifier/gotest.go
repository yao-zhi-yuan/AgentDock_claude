package verifier

import (
	"context"
	"strings"
	"time"
)

// CommandRunner runs a bounded command in an isolated workspace and returns its
// result. The Docker sandbox satisfies this (its Exec has the same shape); tests
// use a fake so the go-test verifier's parsing logic is exercised without Docker.
type CommandRunner interface {
	Exec(ctx context.Context, argv []string) (RunOutput, error)
}

// RunOutput is the bounded result of a command (mirrors sandbox.ExecResult, but
// declared here so the verifier package does not import the sandbox package —
// the sandbox adapts to it).
type RunOutput struct {
	ExitCode int
	Stdout   []byte
	Stderr   []byte
	TimedOut bool
	Duration time.Duration
}

// GoTestVerifier runs the project's tests in a sandbox and passes iff they pass
// (plan §15.2, priority-1 oracle §3.5). A verifier-level timeout/crash is a
// distinct failure type from "tests ran and failed" (plan §15.5).
type GoTestVerifier struct {
	version string
	runner  CommandRunner
	argv    []string
}

// NewGoTest builds the verifier over a command runner and the test command.
func NewGoTest(runner CommandRunner, argv []string) *GoTestVerifier {
	if len(argv) == 0 {
		argv = []string{"go", "test", "./..."}
	}
	return &GoTestVerifier{version: "go-test/v1", runner: runner, argv: argv}
}

func (g *GoTestVerifier) Name() string    { return "go-test" }
func (g *GoTestVerifier) Version() string { return g.version }
func (g *GoTestVerifier) Blocking() bool  { return true }

// Verify runs the tests and classifies the outcome.
func (g *GoTestVerifier) Verify(ctx context.Context, in Input) Result {
	res := Result{Verifier: g.Name(), Blocking: true}
	out, err := g.runner.Exec(ctx, g.argv)
	if err != nil && !out.TimedOut {
		// The verifier itself failed to run (not a test failure) — distinct type.
		res.Err = err
		res.Evidence = append(res.Evidence, Evidence{
			Code: "go-test.runner_error", Severity: SeverityError,
			Actual: err.Error(), RemediationHint: "verifier could not execute the test command",
		})
		return res
	}
	if out.TimedOut {
		res.Err = context.DeadlineExceeded
		res.Evidence = append(res.Evidence, Evidence{
			Code: "go-test.timeout", Severity: SeverityError,
			Actual: "test command exceeded its timeout", RemediationHint: "tests hung or are too slow",
		})
		return res
	}
	if out.ExitCode == 0 {
		res.Passed = true
		return res
	}
	// Tests ran and failed: capture a bounded snippet as evidence.
	res.Passed = false
	res.Evidence = append(res.Evidence, Evidence{
		Code:            "go-test.failed",
		Severity:        SeverityError,
		Expected:        "go test exits 0",
		Actual:          "exit " + itoa(out.ExitCode) + ": " + firstFailLine(out.Stdout, out.Stderr),
		RemediationHint: "make the failing tests pass",
	})
	return res
}

// firstFailLine returns the first "--- FAIL" or error-ish line for a compact hint.
func firstFailLine(stdout, stderr []byte) string {
	for _, blob := range [][]byte{stdout, stderr} {
		for _, ln := range strings.Split(string(blob), "\n") {
			if strings.Contains(ln, "--- FAIL") || strings.Contains(ln, "FAIL") || strings.Contains(ln, "cannot") {
				return strings.TrimSpace(ln)
			}
		}
	}
	return "tests failed"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

var _ Verifier = (*GoTestVerifier)(nil)
