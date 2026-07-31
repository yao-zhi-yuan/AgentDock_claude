package controller

import (
	"context"
	"testing"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// With a real verifier seam injected that FAILS, a run must never reach
// Succeeded — "done is decided by the verifier" on the actual reconcile path
// (plan §15.3), and the bounded-repair budget makes it terminate as Failed
// rather than looping forever (plan §15.2).
func TestReconcileFailingVerifierNeverSucceedsAndTerminates(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemory()
	verifyCalls := 0
	c := New(st, reasoner.NewFake(),
		WithVerifier(func(_ context.Context, s domain.State) Verdict {
			verifyCalls++
			return Verdict{Passed: false, Digest: "wd", Version: "arch/v1", Detail: "architecture violation"}
		}),
	)
	if _, err := c.CreateRun(ctx, "r", "demo", "hash"); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Drive to a settled state; must terminate (not loop) thanks to the bound.
	if _, err := c.RunToCompletion(ctx, "r", 200); err != nil {
		t.Fatalf("run: %v", err)
	}
	final, _ := c.State(ctx, "r")
	if final.Status != domain.StateFailed {
		t.Fatalf("failing verifier: final status = %s, want Failed", final.Status)
	}
	// It must have attempted the bound: initial attempt + MaxRepairRounds repairs.
	if final.CurrentAttempt < domain.MaxRepairRounds {
		t.Fatalf("expected repair attempts up to the bound, got attempt %d", final.CurrentAttempt)
	}
	if verifyCalls == 0 {
		t.Fatalf("verifier was never consulted on the reconcile path")
	}
}

// A passing verifier binds the workspace digest + verifier version onto the
// VerificationPassed event (plan §3.5 evidence binding), and the run succeeds.
func TestReconcilePassingVerifierBindsEvidenceAndSucceeds(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemory()
	c := New(st, reasoner.NewFake(),
		WithVerifier(func(_ context.Context, s domain.State) Verdict {
			return Verdict{Passed: true, Digest: "digest-abc", Version: "arch/v1"}
		}),
	)
	if _, err := c.CreateRun(ctx, "r", "demo", "hash"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := c.RunToCompletion(ctx, "r", 50); err != nil {
		t.Fatalf("run: %v", err)
	}
	final, _ := c.State(ctx, "r")
	if final.Status != domain.StateSucceeded {
		t.Fatalf("passing verifier: final = %s, want Succeeded", final.Status)
	}
	// The VerificationPassed event carries the binding.
	events, _ := st.ReadRun(ctx, "r")
	var bound bool
	for _, e := range events {
		if e.Type == domain.EventVerificationPassed {
			if e.Payload.WorkspaceDigest != "digest-abc" || e.Payload.VerifierVersion != "arch/v1" {
				t.Fatalf("VerificationPassed not bound: %+v", e.Payload)
			}
			bound = true
		}
	}
	if !bound {
		t.Fatalf("no VerificationPassed event found")
	}
}

// The controller consults the verifier ONLY through the injected seam; the
// reasoner cannot cause a VerificationPassed. (Structural: reasoner.Result has no
// path to emit verification events; this test documents the intent by asserting a
// fake reasoner never yields Succeeded when the verifier fails.)
func TestReasonerCannotForceSuccessWhenVerifierFails(t *testing.T) {
	ctx := context.Background()
	st := store.NewInMemory()
	c := New(st, reasoner.NewFake(),
		WithVerifier(func(_ context.Context, _ domain.State) Verdict {
			return Verdict{Passed: false, Detail: "still failing"}
		}),
		WithMaxRepair(1),
	)
	_, _ = c.CreateRun(ctx, "r", "demo", "hash")
	_, _ = c.RunToCompletion(ctx, "r", 50)
	final, _ := c.State(ctx, "r")
	if final.Status == domain.StateSucceeded {
		t.Fatalf("reasoner must not be able to force success past a failing verifier")
	}
}
