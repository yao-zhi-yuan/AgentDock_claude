package controller

import (
	"context"
	"testing"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// countingObserver records how many times each reconcile-path callback fired, so
// a test can prove the controller actually instruments the REAL run (not a
// demo-only counter).
type countingObserver struct {
	reconciles int
	verifyPass int
	verifyFail int
	repairs    int
	terminals  map[string]int
}

func (c *countingObserver) OnReconcile(string) { c.reconciles++ }
func (c *countingObserver) OnVerification(_ string, ok bool) {
	if ok {
		c.verifyPass++
	} else {
		c.verifyFail++
	}
}
func (c *countingObserver) OnRepairRound(string) { c.repairs++ }
func (c *countingObserver) OnRunState(_ string, s string) {
	if c.terminals == nil {
		c.terminals = map[string]int{}
	}
	c.terminals[s]++
}

// A successful wired run records reconciles, one verification pass, and a
// Succeeded terminal — telemetry reflects the real reconcile path.
func TestObserverInstrumentsSuccessfulRun(t *testing.T) {
	ctx := context.Background()
	obs := &countingObserver{}
	c := New(store.NewInMemory(), reasoner.NewFake(),
		WithVerifier(func(context.Context, domain.State) Verdict { return Verdict{Passed: true, Digest: "d", Version: "v"} }),
		WithObserver(obs),
	)
	_, _ = c.CreateRun(ctx, "r", "demo", "hash")
	if _, err := c.RunToCompletion(ctx, "r", 50); err != nil {
		t.Fatalf("run: %v", err)
	}
	if obs.reconciles == 0 {
		t.Fatalf("expected reconcile callbacks, got 0")
	}
	if obs.verifyPass != 1 {
		t.Fatalf("expected 1 verification pass, got %d", obs.verifyPass)
	}
	if obs.terminals["Succeeded"] != 1 {
		t.Fatalf("expected 1 Succeeded terminal, got %+v", obs.terminals)
	}
}

// A failing verifier records verification failures, repair rounds, and a Failed
// terminal — the harness's real behavior is measured.
func TestObserverInstrumentsRepairAndFailure(t *testing.T) {
	ctx := context.Background()
	obs := &countingObserver{}
	c := New(store.NewInMemory(), reasoner.NewFake(),
		WithVerifier(func(context.Context, domain.State) Verdict { return Verdict{Passed: false, Detail: "arch"} }),
		WithObserver(obs),
	)
	_, _ = c.CreateRun(ctx, "r", "demo", "hash")
	_, _ = c.RunToCompletion(ctx, "r", 100)

	if obs.verifyFail == 0 {
		t.Fatalf("expected verification failures, got 0")
	}
	if obs.repairs == 0 {
		t.Fatalf("expected repair-round callbacks, got 0")
	}
	if obs.terminals["Failed"] != 1 {
		t.Fatalf("expected 1 Failed terminal, got %+v", obs.terminals)
	}
}
