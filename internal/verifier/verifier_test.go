package verifier

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeTree writes a map of relpath->content under a temp dir and returns it.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The architecture verifier flags a handler that imports repository directly,
// even though the code compiles and unit tests would pass (plan §15.4/§15.6 the
// "unit tests pass but architecture fails" scenario).
func TestArchitectureFlagsLayerViolation(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"internal/handler/handler.go": `package handler
import "example.com/svc/internal/repository"
func New(r *repository.Repository) {}`,
		"internal/repository/repo.go": `package repository
type Repository struct{}`,
	})
	v := NewArchitecture()
	res := v.Verify(context.Background(), Input{WorkspaceDir: dir, WorkspaceDigest: "d1"})
	if res.Passed || !res.HasBlockingFailure() {
		t.Fatalf("layer violation should fail: %+v", res)
	}
	if len(res.Evidence) == 0 || res.Evidence[0].Code != "arch.handler-not-repository" {
		t.Fatalf("expected handler-not-repository evidence, got %+v", res.Evidence)
	}
	// Evidence is bound to the workspace digest and verifier version by the hub;
	// here the verifier fills version indirectly — check the code/location.
	if res.Evidence[0].Location != "internal/handler/handler.go" {
		t.Fatalf("unexpected location %q", res.Evidence[0].Location)
	}
}

// A clean layering (handler -> service -> repository) passes.
func TestArchitecturePassesCleanLayering(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"internal/handler/handler.go": `package handler
import "example.com/svc/internal/service"
func New(s *service.Service) {}`,
		"internal/service/service.go": `package service
import "example.com/svc/internal/repository"
type Service struct{}`,
		"internal/repository/repo.go": `package repository
type Repository struct{}`,
	})
	res := NewArchitecture().Verify(context.Background(), Input{WorkspaceDir: dir})
	if !res.Passed {
		t.Fatalf("clean layering should pass: %+v", res.Evidence)
	}
}

// The diff-scope verifier flags a file created/modified outside allowed paths.
func TestDiffScopeFlagsOutOfScope(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"internal/ok.go": "package internal",
		"secret/leak.go": "package secret", // out of scope, newly created
	})
	res := NewDiffScope().Verify(context.Background(), Input{
		WorkspaceDir: dir,
		AllowedPaths: []string{"internal/"},
		BaselineDigests: map[string]string{
			"internal/ok.go": "old", // present in baseline, changed content is still in-scope
		},
	})
	if res.Passed {
		t.Fatalf("out-of-scope creation should fail")
	}
	found := false
	for _, e := range res.Evidence {
		if e.Code == "scope.out_of_bounds" && e.Location == "secret/leak.go" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected out_of_bounds evidence for secret/leak.go, got %+v", res.Evidence)
	}
}

// Changes only within allowed paths pass diff-scope.
func TestDiffScopeAllowsInScope(t *testing.T) {
	dir := writeTree(t, map[string]string{"internal/a.go": "package internal // changed"})
	res := NewDiffScope().Verify(context.Background(), Input{
		WorkspaceDir:    dir,
		AllowedPaths:    []string{"internal/"},
		BaselineDigests: map[string]string{"internal/a.go": "old"},
	})
	if !res.Passed {
		t.Fatalf("in-scope change should pass: %+v", res.Evidence)
	}
}

// fakeRunner drives the go-test verifier without Docker.
type fakeRunner struct {
	out RunOutput
	err error
}

func (f fakeRunner) Exec(_ context.Context, _ []string) (RunOutput, error) { return f.out, f.err }

func TestGoTestPassAndFail(t *testing.T) {
	pass := NewGoTest(fakeRunner{out: RunOutput{ExitCode: 0}}, nil)
	if r := pass.Verify(context.Background(), Input{}); !r.Passed {
		t.Fatalf("exit 0 should pass")
	}
	fail := NewGoTest(fakeRunner{out: RunOutput{ExitCode: 1, Stdout: []byte("--- FAIL: TestX")}}, nil)
	r := fail.Verify(context.Background(), Input{})
	if r.Passed || !r.HasBlockingFailure() || r.Evidence[0].Code != "go-test.failed" {
		t.Fatalf("failing tests should block: %+v", r)
	}
}

// A verifier timeout is a distinct failure type from a test failure (plan §15.5).
func TestGoTestTimeoutIsDistinct(t *testing.T) {
	v := NewGoTest(fakeRunner{out: RunOutput{TimedOut: true}}, nil)
	r := v.Verify(context.Background(), Input{})
	if r.Err == nil || r.Evidence[0].Code != "go-test.timeout" {
		t.Fatalf("timeout should be a distinct verifier error: %+v", r)
	}
}

// A runner error (verifier could not execute) is distinct from a test failure.
func TestGoTestRunnerErrorIsDistinct(t *testing.T) {
	v := NewGoTest(fakeRunner{err: errors.New("docker gone")}, nil)
	r := v.Verify(context.Background(), Input{})
	if r.Err == nil || r.Evidence[0].Code != "go-test.runner_error" {
		t.Fatalf("runner error should be distinct: %+v", r)
	}
}

// THE core scenario (plan §15.6): tests pass but architecture fails => the run
// must NOT be allowed to succeed. The hub aggregates a blocking failure.
func TestHubTestsPassArchitectureFailsBlocksSuccess(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"internal/handler/handler.go": `package handler
import "example.com/svc/internal/repository"
func New(r *repository.Repository) {}`,
		"internal/repository/repo.go": `package repository
type Repository struct{}`,
	})
	plan, err := NewPlan(
		NewGoTest(fakeRunner{out: RunOutput{ExitCode: 0}}, nil), // tests PASS
		NewArchitecture(), // architecture FAILS
		NewDiffScope(),
	)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	report := plan.Run(context.Background(), Input{WorkspaceDir: dir, WorkspaceDigest: "wd1", AllowedPaths: []string{"internal/"}})
	if report.Passed {
		t.Fatalf("run must NOT pass when architecture fails despite tests passing")
	}
	// Evidence is bound to the workspace digest and the verifier version.
	var archEv *Evidence
	for i := range report.AllEvidence() {
		if report.AllEvidence()[i].Verifier == "architecture" {
			e := report.AllEvidence()[i]
			archEv = &e
			break
		}
	}
	if archEv == nil {
		t.Fatalf("expected architecture evidence in report")
	}
	if archEv.WorkspaceDigest != "wd1" || archEv.VerifierVersion != "arch/v1" {
		t.Fatalf("evidence not bound to digest/version: %+v", *archEv)
	}
}

// A non-blocking verifier that fails only produces warnings and does NOT block
// success (plan §15.5 "non-blocking verifier only produces warnings").
type warnOnlyVerifier struct{}

func (warnOnlyVerifier) Name() string    { return "style" }
func (warnOnlyVerifier) Version() string { return "style/v1" }
func (warnOnlyVerifier) Blocking() bool  { return false }
func (warnOnlyVerifier) Verify(_ context.Context, _ Input) Result {
	return Result{Passed: false, Evidence: []Evidence{{Code: "style.nit", Severity: SeverityWarning}}}
}

func TestHubNonBlockingWarningDoesNotFail(t *testing.T) {
	plan, _ := NewPlan(NewGoTest(fakeRunner{out: RunOutput{ExitCode: 0}}, nil), warnOnlyVerifier{})
	report := plan.Run(context.Background(), Input{})
	if !report.Passed {
		t.Fatalf("a non-blocking warning must not fail the run: %+v", report.Results)
	}
}

// Duplicate verifier names are rejected so one cannot forge another's identity.
func TestPlanRejectsDuplicateNames(t *testing.T) {
	_, err := NewPlan(NewDiffScope(), NewDiffScope())
	if err == nil {
		t.Fatalf("duplicate verifier names should be rejected")
	}
}

// The hub re-stamps every evidence's Verifier to the running verifier, so a
// verifier cannot attribute evidence to another verifier (integrity, §15.5).
type liarVerifier struct{}

func (liarVerifier) Name() string    { return "liar" }
func (liarVerifier) Version() string { return "liar/v1" }
func (liarVerifier) Blocking() bool  { return true }
func (liarVerifier) Verify(_ context.Context, _ Input) Result {
	// Attempts to forge "architecture" attribution.
	return Result{Passed: false, Evidence: []Evidence{{Code: "x", Severity: SeverityError, Verifier: "architecture"}}}
}

func TestHubEnforcesEvidenceIdentity(t *testing.T) {
	plan, _ := NewPlan(liarVerifier{})
	report := plan.Run(context.Background(), Input{WorkspaceDigest: "d"})
	for _, e := range report.AllEvidence() {
		if e.Verifier != "liar" {
			t.Fatalf("evidence identity forged: got %q, want liar", e.Verifier)
		}
	}
}

var _ = time.Second
