// Package controller implements the single-process reconcile loop (plan §3.3):
//
//	Load events -> Reduce state -> Decide one action -> Execute -> Persist result
//
// The controller is the ONLY component that turns a decision into appended
// events, and it always does so through a validated transition
// (domain.CanApply) — state is never written directly (plan §6.1). Recovery and
// normal execution share this one path: there is no separate "resume" code.
//
// Determinism: the controller reads no clock and no randomness of its own. Any
// timestamp is supplied by an injected Clock (nil by default), keeping the demo
// and tests reproducible while letting the CLI attach real times if it wants.
package controller

import (
	"context"
	"fmt"
	"sort"

	"github.com/agentdock/agentdock-verify/internal/domain"
	"github.com/agentdock/agentdock-verify/internal/reasoner"
	"github.com/agentdock/agentdock-verify/internal/store"
)

// DefaultAllowedTools is the phase-1 tool allowlist (names only; contracts and
// sandboxing arrive in phase 4, plan §13.3). Anything a reasoner proposes that
// is not here is converted into a controlled failure.
var DefaultAllowedTools = []string{
	"repo.list", "repo.read", "repo.search", "repo.apply_patch", "repo.test",
}

// Clock returns a deterministic-or-real timestamp string to stamp on events.
// The controller never calls time.Now itself; callers inject this (plan §10.3:
// time must be injected, not read inside the runtime's pure path).
type Clock func() string

// Controller drives runs. It holds no authoritative state of its own — the
// event store is the truth (plan §3.3); the Controller is a disposable
// projection over it.
type Controller struct {
	store        store.Store
	reasoner     reasoner.Reasoner
	allowedTools map[string]struct{}
	clock        Clock
	verify       VerifyFn
	maxRepair    int
	obs          Observer
}

// Observer receives reconcile-path telemetry callbacks so the controller can be
// instrumented (metrics/traces) WITHOUT importing the telemetry package — the
// caller wires concrete implementations. All methods are optional (nil-safe via
// the noopObserver default), so the pure state-machine demos need no telemetry.
type Observer interface {
	OnReconcile(runID string)
	OnVerification(runID string, passed bool)
	OnRepairRound(runID string)
	OnRunState(runID string, state string)
}

// noopObserver is the default when none is injected.
type noopObserver struct{}

func (noopObserver) OnReconcile(string)          {}
func (noopObserver) OnVerification(string, bool) {}
func (noopObserver) OnRepairRound(string)        {}
func (noopObserver) OnRunState(string, string)   {}

// Verdict is the outcome of running the verification hub for a run/attempt. It is
// the seam between the controller and internal/verifier, so the controller does
// not hard-depend on the verifier package's concrete types (and tests can inject
// a fake). Passed is the aggregate result; Digest/Version bind the verdict to the
// exact tree and verifier set that produced it (plan §3.5); Detail is a compact
// reason recorded on the event.
type Verdict struct {
	Passed  bool
	Digest  string
	Version string
	Detail  string
}

// VerifyFn runs the real verification hub for a run's current attempt and returns
// a Verdict. It is injected via WithVerifier; when nil, the controller falls back
// to the phase-1 always-pass stub (used by the pure state-machine demos that have
// no workspace). Only this function's result — never the reasoner — can produce a
// VerificationPassed/Failed event, which is how "done is decided by the verifier"
// is enforced on the real path (plan §15.3).
type VerifyFn func(ctx context.Context, st domain.State) Verdict

// Option configures a Controller.
type Option func(*Controller)

// WithClock injects a timestamp source (default: none, events carry no time).
func WithClock(c Clock) Option { return func(ct *Controller) { ct.clock = c } }

// WithVerifier injects the real verification hub seam. Without it, CmdVerify uses
// the deterministic pass stub (state-machine demos with no workspace).
func WithVerifier(fn VerifyFn) Option { return func(ct *Controller) { ct.verify = fn } }

// WithObserver injects a telemetry observer for the reconcile path (metrics /
// traces). Optional; defaults to a no-op.
func WithObserver(o Observer) Option { return func(ct *Controller) { ct.obs = o } }

// WithMaxRepair sets the bounded-repair cap enforced on the reconcile path
// (plan §15.2 default 3). Zero keeps the default.
func WithMaxRepair(n int) Option {
	return func(ct *Controller) {
		if n > 0 {
			ct.maxRepair = n
		}
	}
}

// WithAllowedTools overrides the default tool allowlist.
func WithAllowedTools(tools []string) Option {
	return func(ct *Controller) {
		ct.allowedTools = toSet(tools)
	}
}

// New builds a Controller over a store and reasoner.
func New(st store.Store, rs reasoner.Reasoner, opts ...Option) *Controller {
	c := &Controller{
		store:        st,
		reasoner:     rs,
		allowedTools: toSet(DefaultAllowedTools),
		maxRepair:    3,
		obs:          noopObserver{},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

func toSet(xs []string) map[string]struct{} {
	m := make(map[string]struct{}, len(xs))
	for _, x := range xs {
		m[x] = struct{}{}
	}
	return m
}

// State loads and reduces a run's log into its current state.
func (c *Controller) State(ctx context.Context, runID string) (domain.State, error) {
	events, err := c.store.ReadRun(ctx, runID)
	if err != nil {
		return domain.State{}, err
	}
	return domain.Reduce(events)
}

// EventsOf returns a run's raw event log in seq order (for `run get --events`).
func (c *Controller) EventsOf(ctx context.Context, runID string) ([]domain.Event, error) {
	return c.store.ReadRun(ctx, runID)
}

// CreateRun appends the RunCreated event for a new run. The idempotency key is
// stable (derived from the run id) so creating the same run twice is a no-op.
func (c *Controller) CreateRun(ctx context.Context, runID, scenarioID, specHash string) (domain.State, error) {
	ev := domain.Event{
		RunID:          runID,
		Type:           domain.EventRunCreated,
		IdempotencyKey: fmt.Sprintf("%s/create", runID),
		Payload:        domain.Payload{ScenarioID: scenarioID, SpecHash: specHash},
	}
	if err := c.appendGuarded(ctx, runID, ev); err != nil {
		return domain.State{}, err
	}
	return c.State(ctx, runID)
}

// Pause / Resume / Cancel record durable control events (plan §10.5). Their
// idempotency keys embed the current LastSeq so a later pause/resume is not
// wrongly deduped against an earlier one, while remaining fully deterministic.

// Pause requests the run stop producing side effects.
func (c *Controller) Pause(ctx context.Context, runID string) (domain.State, error) {
	return c.changeDesired(ctx, runID, domain.DesiredPaused)
}

// Resume restores the run to its pre-pause status.
func (c *Controller) Resume(ctx context.Context, runID string) (domain.State, error) {
	return c.changeDesired(ctx, runID, domain.DesiredRunning)
}

func (c *Controller) changeDesired(ctx context.Context, runID string, desired domain.DesiredState) (domain.State, error) {
	st, err := c.State(ctx, runID)
	if err != nil {
		return domain.State{}, err
	}
	ev := domain.Event{
		RunID:          runID,
		Type:           domain.EventRunDesiredStateChanged,
		IdempotencyKey: fmt.Sprintf("%s/desired/%s/after-seq-%d", runID, desired, st.LastSeq),
		Payload:        domain.Payload{Desired: desired},
	}
	if err := c.appendGuarded(ctx, runID, ev); err != nil {
		return domain.State{}, err
	}
	return c.State(ctx, runID)
}

// Cancel moves the run toward the Cancelled terminal state.
func (c *Controller) Cancel(ctx context.Context, runID string) (domain.State, error) {
	st, err := c.State(ctx, runID)
	if err != nil {
		return domain.State{}, err
	}
	ev := domain.Event{
		RunID:          runID,
		Type:           domain.EventRunCancelled,
		IdempotencyKey: fmt.Sprintf("%s/cancel/after-seq-%d", runID, st.LastSeq),
	}
	if err := c.appendGuarded(ctx, runID, ev); err != nil {
		return domain.State{}, err
	}
	return c.State(ctx, runID)
}

// Outcome describes what one Reconcile did, for observability and tests.
type Outcome struct {
	Command  domain.Command
	Appended []domain.Event
	State    domain.State
	// Progressed is true if the cycle appended at least one event.
	Progressed bool
}

// Reconcile performs exactly one cycle for a run (plan §3.3): load, reduce,
// decide one action, execute it, persist the result. A paused, terminal, or
// non-existent run yields CmdNone and appends nothing — the no-side-effect
// invariant (plan §10.4).
func (c *Controller) Reconcile(ctx context.Context, runID string) (Outcome, error) {
	st, err := c.State(ctx, runID)
	if err != nil {
		return Outcome{}, err
	}
	cmd := domain.Decide(st)
	out := Outcome{Command: cmd, State: st}
	if cmd.Kind == domain.CmdNone {
		return out, nil
	}

	ev, err := c.execute(ctx, st, cmd)
	if err != nil {
		return out, err
	}
	// Stamp the stable action id as the idempotency key so re-running the same
	// decision after a crash is absorbed, not duplicated (at-least-once +
	// idempotent, plan §3.4).
	ev.RunID = runID
	ev.IdempotencyKey = cmd.ActionID
	if c.clock != nil {
		ev.CreatedAt = c.clock()
	}

	if err := c.appendGuarded(ctx, runID, ev); err != nil {
		return out, err
	}
	newState, err := c.State(ctx, runID)
	if err != nil {
		return out, err
	}
	out.State = newState
	out.Appended = []domain.Event{ev}
	out.Progressed = true

	// Telemetry (no-op unless an observer is injected): record the reconcile, the
	// verification verdict, repair rounds, and terminal state transitions, so the
	// metrics/traces reflect the REAL reconcile path (not a demo-only counter).
	c.obs.OnReconcile(runID)
	switch ev.Type {
	case domain.EventVerificationPassed:
		c.obs.OnVerification(runID, true)
	case domain.EventVerificationFailed:
		c.obs.OnVerification(runID, false)
	case domain.EventAttemptStarted:
		if st.Status == domain.StateRepairing {
			c.obs.OnRepairRound(runID)
		}
	}
	if newState.Status.IsTerminal() {
		c.obs.OnRunState(runID, string(newState.Status))
	}
	return out, nil
}

// execute turns a command into the single event it should append. This is where
// the reasoner is consulted and where an illegal tool call is converted into a
// controlled failure instead of a panic or a fake success (plan §10.4.4).
func (c *Controller) execute(ctx context.Context, st domain.State, cmd domain.Command) (domain.Event, error) {
	switch cmd.Kind {
	case domain.CmdStartAttempt:
		return domain.Event{
			Type:    domain.EventAttemptStarted,
			Payload: domain.Payload{AttemptNumber: cmd.Attempt},
		}, nil

	case domain.CmdReason:
		res, err := c.reasoner.Reason(ctx, reasoner.Request{
			RunID:        cmd.RunID,
			Attempt:      cmd.Attempt,
			TaskSummary:  st.ScenarioID,
			AllowedTools: keys(c.allowedTools),
		})
		if err != nil {
			// A reasoner *error* is a controlled failure, not a crash.
			return domain.Event{
				Type:    domain.EventRunFailed,
				Payload: domain.Payload{Reason: "reasoner error: " + err.Error()},
			}, nil
		}
		if bad, ok := c.firstDisallowedTool(res); ok {
			// Illegal tool call -> controlled failure (plan §10.4.4).
			return domain.Event{
				Type:    domain.EventRunFailed,
				Payload: domain.Payload{Reason: "illegal tool call: " + bad},
			}, nil
		}
		return domain.Event{
			Type:    domain.EventReasoningCompleted,
			Payload: domain.Payload{ReasoningSummary: res.Summary},
		}, nil

	case domain.CmdVerify:
		// "Done is decided by the verifier" (plan §15.3): if a real verification
		// hub is injected, its verdict — not the reasoner — decides pass/fail, and
		// the emitted event is bound to the workspace digest and verifier version
		// (plan §3.5). Without an injected verifier (pure state-machine demos with
		// no workspace) we fall back to the deterministic pass stub.
		if c.verify != nil {
			v := c.verify(ctx, st)
			if v.Passed {
				return domain.Event{
					Type:    domain.EventVerificationPassed,
					Payload: domain.Payload{WorkspaceDigest: v.Digest, VerifierVersion: v.Version},
				}, nil
			}
			return domain.Event{
				Type: domain.EventVerificationFailed,
				Payload: domain.Payload{
					Reason:          v.Detail,
					WorkspaceDigest: v.Digest,
					VerifierVersion: v.Version,
				},
			}, nil
		}
		return domain.Event{Type: domain.EventVerificationPassed}, nil

	case domain.CmdComplete:
		return domain.Event{Type: domain.EventRunSucceeded}, nil

	case domain.CmdFail:
		// Bounded-repair budget exhausted (plan §15.2/§15.5): the run terminates
		// as Failed rather than repairing forever.
		return domain.Event{
			Type:    domain.EventRunFailed,
			Payload: domain.Payload{Reason: "bounded repair exhausted after maximum rounds"},
		}, nil

	default:
		return domain.Event{}, fmt.Errorf("controller: no executor for command %s", cmd.Kind)
	}
}

// firstDisallowedTool returns the name of the first proposed tool that is not on
// the allowlist.
func (c *Controller) firstDisallowedTool(res reasoner.Result) (string, bool) {
	for _, tc := range res.ToolCalls {
		if _, ok := c.allowedTools[tc.Name]; !ok {
			return tc.Name, true
		}
	}
	return "", false
}

// appendGuarded validates the transition against the current reduced state
// (domain.CanApply) BEFORE persisting, so no illegal event can ever enter the
// log. State only changes through a validated event (plan §6.1).
func (c *Controller) appendGuarded(ctx context.Context, runID string, ev domain.Event) error {
	st, err := c.State(ctx, runID)
	if err != nil {
		return err
	}
	if err := domain.CanApply(st, ev); err != nil {
		return fmt.Errorf("controller: rejected %s: %w", ev.Type, err)
	}
	_, err = c.store.Append(ctx, runID, []domain.Event{ev})
	return err
}

// RunToCompletion reconciles repeatedly until the run reaches a state that
// produces no command (terminal or paused), or until maxSteps is hit (a guard
// against a logic bug producing an infinite loop). It returns the outcomes of
// each progressing cycle. Recovery uses this exact path.
func (c *Controller) RunToCompletion(ctx context.Context, runID string, maxSteps int) ([]Outcome, error) {
	var outcomes []Outcome
	for i := 0; i < maxSteps; i++ {
		out, err := c.Reconcile(ctx, runID)
		if err != nil {
			return outcomes, err
		}
		if !out.Progressed {
			return outcomes, nil // reached a no-command state (terminal/paused)
		}
		outcomes = append(outcomes, out)
	}
	return outcomes, fmt.Errorf("controller: run %s did not settle within %d steps", runID, maxSteps)
}

func keys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out) // deterministic order — never leak map iteration order
	return out
}
