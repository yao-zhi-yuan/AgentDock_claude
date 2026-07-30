package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

func newTestController(t *testing.T, mode reasoner.Mode) *Controller {
	t.Helper()
	return New(store.NewInMemory(), &reasoner.FakeReasoner{Mode: mode})
}

// The Fake Reasoner drives a run from creation all the way to Succeeded through
// the single reconcile path, producing the expected event order (plan §10.5,
// Gate 1 "Fake Reasoner can complete one Run").
func TestReconcileFakeRunToSuccess(t *testing.T) {
	c := newTestController(t, reasoner.ModeSucceed)
	ctx := context.Background()

	if _, err := c.CreateRun(ctx, "run-1", "demo", "hash-abc"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	outcomes, err := c.RunToCompletion(ctx, "run-1", 50)
	if err != nil {
		t.Fatalf("RunToCompletion: %v", err)
	}

	final, err := c.State(ctx, "run-1")
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if final.Status != domain.StateSucceeded {
		t.Fatalf("final status = %s, want Succeeded", final.Status)
	}

	events, err := c.store.ReadRun(ctx, "run-1")
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	wantTypes := []domain.EventType{
		domain.EventRunCreated,
		domain.EventAttemptStarted,
		domain.EventReasoningCompleted,
		domain.EventVerificationPassed,
		domain.EventRunSucceeded,
	}
	if len(events) != len(wantTypes) {
		t.Fatalf("got %d events, want %d: %+v", len(events), len(wantTypes), eventTypes(events))
	}
	for i, want := range wantTypes {
		if events[i].Type != want {
			t.Fatalf("event[%d] = %s, want %s (full: %v)", i, events[i].Type, want, eventTypes(events))
		}
	}
	if len(outcomes) == 0 {
		t.Fatalf("no progressing reconcile cycles recorded")
	}
}

// §10.4.4 — a Fake Reasoner that returns an illegal (disallowed) tool call must
// be converted into a controlled failure: no panic, no silent success. The run
// ends Failed with a descriptive reason.
func TestReconcileIllegalToolCallControlledFailure(t *testing.T) {
	c := newTestController(t, reasoner.ModeIllegalToolCall)
	ctx := context.Background()

	if _, err := c.CreateRun(ctx, "run-bad", "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := c.RunToCompletion(ctx, "run-bad", 50); err != nil {
		t.Fatalf("RunToCompletion: %v", err)
	}
	final, err := c.State(ctx, "run-bad")
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if final.Status != domain.StateFailed {
		t.Fatalf("final status = %s, want Failed (controlled)", final.Status)
	}
	if final.FailureReason == "" {
		t.Fatalf("failed run has empty reason; controlled failure must explain itself")
	}
}

// §10.4.3 — a paused run reconciled 10 times produces no side-effecting command
// and appends nothing.
func TestReconcilePausedTenTimesNoSideEffects(t *testing.T) {
	c := newTestController(t, reasoner.ModeSucceed)
	ctx := context.Background()

	if _, err := c.CreateRun(ctx, "run-p", "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	// Advance one step so we are mid-run, then pause.
	if _, err := c.Reconcile(ctx, "run-p"); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if _, err := c.Pause(ctx, "run-p"); err != nil {
		t.Fatalf("Pause: %v", err)
	}

	before, err := c.store.ReadRun(ctx, "run-p")
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	for i := 0; i < 10; i++ {
		out, err := c.Reconcile(ctx, "run-p")
		if err != nil {
			t.Fatalf("Reconcile #%d: %v", i+1, err)
		}
		if out.Command.Kind != domain.CmdNone {
			t.Fatalf("Reconcile #%d on paused run issued %s, want None", i+1, out.Command.Kind)
		}
		if out.Progressed {
			t.Fatalf("Reconcile #%d on paused run progressed, want no-op", i+1)
		}
	}
	after, err := c.store.ReadRun(ctx, "run-p")
	if err != nil {
		t.Fatalf("ReadRun: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("paused run gained %d events over 10 reconciles, want 0", len(after)-len(before))
	}
}

// Pause then Resume then continue: the run reaches Succeeded, demonstrating
// state recovery on the same reconcile path (plan §10.5).
func TestReconcilePauseResumeCompletes(t *testing.T) {
	c := newTestController(t, reasoner.ModeSucceed)
	ctx := context.Background()

	if _, err := c.CreateRun(ctx, "run-pr", "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := c.Reconcile(ctx, "run-pr"); err != nil { // StartAttempt
		t.Fatalf("Reconcile: %v", err)
	}
	paused, err := c.Pause(ctx, "run-pr")
	if err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if paused.Status != domain.StatePaused {
		t.Fatalf("status after pause = %s, want Paused", paused.Status)
	}

	resumed, err := c.Resume(ctx, "run-pr")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.Status != domain.StateReasoning {
		t.Fatalf("status after resume = %s, want Reasoning (restored)", resumed.Status)
	}

	if _, err := c.RunToCompletion(ctx, "run-pr", 50); err != nil {
		t.Fatalf("RunToCompletion: %v", err)
	}
	final, err := c.State(ctx, "run-pr")
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if final.Status != domain.StateSucceeded {
		t.Fatalf("final status = %s, want Succeeded after resume", final.Status)
	}
}

// Cancel mid-run stops the run at the Cancelled terminal; further reconciles are
// no-ops.
func TestReconcileCancelStops(t *testing.T) {
	c := newTestController(t, reasoner.ModeSucceed)
	ctx := context.Background()

	if _, err := c.CreateRun(ctx, "run-c", "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := c.Reconcile(ctx, "run-c"); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	cancelled, err := c.Cancel(ctx, "run-c")
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if cancelled.Status != domain.StateCancelled {
		t.Fatalf("status = %s, want Cancelled", cancelled.Status)
	}
	out, err := c.Reconcile(ctx, "run-c")
	if err != nil {
		t.Fatalf("Reconcile after cancel: %v", err)
	}
	if out.Command.Kind != domain.CmdNone || out.Progressed {
		t.Fatalf("reconcile after cancel did work: %+v", out)
	}
}

// The controller rejects an illegal direct transition attempt (defense in depth
// beyond Decide): manually appending Succeeded->Acting is refused.
func TestControllerRejectsIllegalDirectTransition(t *testing.T) {
	st := store.NewInMemory()
	c := New(st, reasoner.NewFake())
	ctx := context.Background()

	if _, err := c.CreateRun(ctx, "run-x", "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := c.RunToCompletion(ctx, "run-x", 50); err != nil {
		t.Fatalf("RunToCompletion: %v", err)
	}
	// Now Succeeded. Try to append a ToolCallPlanned (Acting) directly.
	err := c.appendGuarded(ctx, "run-x", domain.Event{RunID: "run-x", Type: domain.EventToolCallPlanned})
	if !errors.Is(err, domain.ErrIllegalTransition) {
		t.Fatalf("appendGuarded illegal = %v, want ErrIllegalTransition", err)
	}
}

// Re-decide idempotency: running an extra Reconcile after the run settles does
// not append duplicate events (the stable action id is the idempotency key).
func TestReconcileIdempotentReDecide(t *testing.T) {
	c := newTestController(t, reasoner.ModeSucceed)
	ctx := context.Background()

	if _, err := c.CreateRun(ctx, "run-i", "demo", "hash"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if _, err := c.RunToCompletion(ctx, "run-i", 50); err != nil {
		t.Fatalf("RunToCompletion: %v", err)
	}
	before, _ := c.store.ReadRun(ctx, "run-i")
	// Extra reconciles must be no-ops (terminal -> CmdNone).
	for i := 0; i < 5; i++ {
		if _, err := c.Reconcile(ctx, "run-i"); err != nil {
			t.Fatalf("extra Reconcile: %v", err)
		}
	}
	after, _ := c.store.ReadRun(ctx, "run-i")
	if len(after) != len(before) {
		t.Fatalf("extra reconciles appended events: before=%d after=%d", len(before), len(after))
	}
}

func eventTypes(events []domain.Event) []domain.EventType {
	out := make([]domain.EventType, len(events))
	for i, e := range events {
		out[i] = e.Type
	}
	return out
}
