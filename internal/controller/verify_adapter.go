package controller

import (
	"context"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/verifier"
)

// VerifyProvider supplies the verifier Input for a run's current attempt: the
// workspace directory to check, its digest, the allowed paths, and the baseline
// file digests for diff-scope. A real deployment builds this from the sandbox
// worktree; the e2e demo builds it from an on-disk tree. Keeping it a small
// function means the controller does not import the sandbox package.
type VerifyProvider func(ctx context.Context, st domain.State) verifier.Input

// NewHubVerifier adapts a verifier.Plan into a controller.VerifyFn: it runs the
// real verification hub for the run's current attempt and collapses the report
// into a Verdict (passed + digest + a compact reason from the first blocking
// evidence). This is the wiring that makes "done is decided by the verifier" true
// on the authoritative reconcile path — the controller emits VerificationPassed/
// Failed strictly from this hub's report, never from the reasoner.
func NewHubVerifier(plan *verifier.Plan, provider VerifyProvider) VerifyFn {
	return func(ctx context.Context, st domain.State) Verdict {
		in := provider(ctx, st)
		report := plan.Run(ctx, in)
		v := Verdict{Passed: report.Passed, Digest: report.WorkspaceDigest}
		// Summarize: version + reason from the first blocking evidence, if any.
		for _, res := range report.Results {
			for _, e := range res.Evidence {
				if e.Severity == verifier.SeverityError {
					v.Version = e.VerifierVersion
					v.Detail = e.Code + ": " + e.Actual
					return v
				}
			}
		}
		// Passed (or only warnings): record a representative verifier version.
		if len(report.Results) > 0 {
			for _, res := range report.Results {
				if len(res.Evidence) > 0 {
					v.Version = res.Evidence[0].VerifierVersion
					break
				}
			}
		}
		return v
	}
}
