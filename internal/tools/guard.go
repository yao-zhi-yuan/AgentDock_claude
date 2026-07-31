package tools

import (
	"errors"
	"fmt"

	"github.com/agentdock/agentdock-verify/internal/audit"
	"github.com/agentdock/agentdock-verify/internal/policy"
	"github.com/agentdock/agentdock-verify/internal/sandbox"
)

// Guard enforces a tool's contract and policy before any sandbox action, and
// audits every denial (plan §13.6). It is the single choke point between "a
// reasoner asked to run a tool" and "the sandbox does something": an unknown
// tool, a path outside the allowlist, a traversal attempt, or a network request
// from a non-network tool are all refused here with an audit record — the
// sandbox is never even invoked for a denied call.
type Guard struct {
	registry    *Registry
	runDefaults []string // run-level allowed paths (from the HarnessSpec)
	audit       audit.Sink
	runID       string
}

// NewGuard builds a Guard over a registry, the run's default allowed paths, and
// an audit sink.
func NewGuard(reg *Registry, runDefaults []string, sink audit.Sink, runID string) *Guard {
	return &Guard{registry: reg, runDefaults: runDefaults, audit: sink, runID: runID}
}

// CheckCall validates a tool invocation: the tool must be registered, and every
// path argument must pass the tool's policy. Returns the resolved Contract on
// success, or an error (already audited) on denial.
func (g *Guard) CheckCall(tool string, paths []string, wantsNetwork bool) (Contract, error) {
	c, ok := g.registry.Lookup(tool)
	if !ok {
		g.emit(audit.KindToolRejected, tool, tool, "unknown tool")
		return Contract{}, fmt.Errorf("tools: unknown tool %q", tool)
	}
	pol := c.PolicyFor(g.runDefaults)

	for _, p := range paths {
		d := pol.CheckPath(p)
		if !d.Allowed {
			kind := audit.KindPolicyDenied
			switch {
			case isTraversal(d.Reason):
				kind = audit.KindPathTraversal
			}
			g.emit(kind, tool, d.Subject, d.Reason.Error())
			return Contract{}, fmt.Errorf("tools: %s denied path %q: %w", tool, p, d.Reason)
		}
	}

	if wantsNetwork {
		if d := pol.CheckNetwork(); !d.Allowed {
			g.emit(audit.KindNetworkDenied, tool, "network", d.Reason.Error())
			return Contract{}, fmt.Errorf("tools: %s denied network: %w", tool, d.Reason)
		}
	}
	return c, nil
}

// AuditExecResult records truncation/timeout audit events from a sandbox result
// so oversized output or a killed command always leaves a trail (plan §13.4).
func (g *Guard) AuditExecResult(tool string, res sandbox.ExecResult) {
	if res.Truncated {
		g.emit(audit.KindOutputTruncated, tool, tool, "stdout/stderr truncated at cap")
	}
	if res.TimedOut {
		g.emit(audit.KindCommandTimeout, tool, tool, "command exceeded timeout and was killed")
	}
}

func (g *Guard) emit(k audit.Kind, tool, subject, detail string) {
	if g.audit == nil {
		return
	}
	g.audit.Emit(audit.Record{Kind: k, RunID: g.runID, Tool: tool, Subject: subject, Detail: detail})
}

// isTraversal reports whether an error is a path-traversal / absolute-path
// denial (as opposed to a plain not-allowed), for finer-grained auditing.
func isTraversal(err error) bool {
	return errors.Is(err, policy.ErrTraversal) || errors.Is(err, policy.ErrAbsolute)
}
