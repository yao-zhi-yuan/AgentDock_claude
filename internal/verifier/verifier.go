// Package verifier turns "the agent says it is done" into "deterministic evidence
// says it is done" (plan §15, §3.5). A Verifier runs a deterministic oracle
// against a workspace and returns structured evidence. Verification is the ONLY
// way a run reaches Succeeded — the reasoner cannot fabricate a pass (the
// integrity rule, §15.3): only a verifier result, bound to the workspace digest
// and verifier version, is trusted.
//
// This package is pure/Docker-independent at the interface level; concrete
// verifiers (go-test runs in the sandbox, architecture/diff-scope are static)
// live in their own files. Evidence and the plan/repair policy are here.
package verifier

import "context"

// Severity classifies a piece of evidence.
type Severity string

const (
	SeverityError   Severity = "error"   // blocking: the run cannot succeed
	SeverityWarning Severity = "warning" // non-blocking: recorded, does not fail
)

// Evidence is one structured finding (plan §15.3). Every field exists so a
// failure is actionable and auditable, and so it can be bound to the exact tree
// and verifier that produced it — a later code/spec change invalidates it.
type Evidence struct {
	Code            string   `json:"code"`
	Severity        Severity `json:"severity"`
	Verifier        string   `json:"verifier"`
	Expected        string   `json:"expected"`
	Actual          string   `json:"actual"`
	Location        string   `json:"location"`
	ArtifactRef     string   `json:"artifact_ref"`
	RemediationHint string   `json:"remediation_hint"`
	WorkspaceDigest string   `json:"workspace_digest"`
	VerifierVersion string   `json:"verifier_version"`
}

// Result is one verifier's outcome: pass/fail plus any evidence. A verifier that
// passes returns Passed=true and (usually) no error-severity evidence. Blocking
// is derived from evidence severity, not from Passed alone, so a verifier cannot
// claim "passed" while emitting error evidence (checked by the hub).
type Result struct {
	Verifier string
	Passed   bool
	Evidence []Evidence
	// Blocking indicates whether a failure of this verifier blocks success. A
	// non-blocking verifier only ever produces warnings.
	Blocking bool
	// Err is set when the verifier itself failed to run (timeout, crash) — a
	// distinct outcome from "ran and found problems" (plan §15.5).
	Err error
}

// HasBlockingFailure reports whether this result should prevent success: either
// it is a blocking verifier that did not pass, or it carries error-severity
// evidence, or the verifier itself errored.
func (r Result) HasBlockingFailure() bool {
	if r.Err != nil {
		return true
	}
	if r.Blocking && !r.Passed {
		return true
	}
	for _, e := range r.Evidence {
		if e.Severity == SeverityError {
			return true
		}
	}
	return false
}

// Input is what a verifier runs against. WorkspaceDir is the sandbox worktree;
// WorkspaceDigest binds the result to that exact tree (plan §3.5). AllowedPaths
// is the run's scope, used by the diff-scope verifier.
type Input struct {
	WorkspaceDir    string
	WorkspaceDigest string
	AllowedPaths    []string
	// BaselineFiles is the set of paths that existed before the agent's patch,
	// used by diff-scope to detect out-of-scope modifications.
	BaselineDigests map[string]string
}

// Verifier is a deterministic oracle. Name and Version identify it; Blocking
// says whether its failure blocks success. Verify runs it against the input.
type Verifier interface {
	Name() string
	Version() string
	Blocking() bool
	Verify(ctx context.Context, in Input) Result
}
