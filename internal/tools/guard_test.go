package tools

import (
	"testing"

	"github.com/agentdock/agentdock-verify/internal/audit"
)

func newTestGuard(t *testing.T) (*Guard, *audit.MemSink) {
	t.Helper()
	reg, err := NewRegistry(DefaultContracts())
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	sink := audit.NewMemSink()
	return NewGuard(reg, []string{"internal/", "tests/"}, sink, "run-1"), sink
}

// An unknown tool is rejected and audited.
func TestGuardUnknownToolAudited(t *testing.T) {
	g, sink := newTestGuard(t)
	if _, err := g.CheckCall("host.shell", nil, false); err == nil {
		t.Fatalf("host.shell should be rejected")
	}
	if !sink.Has(audit.KindToolRejected) {
		t.Fatalf("unknown tool rejection not audited")
	}
}

// A path outside the allowlist is denied and audited as policy_denied.
func TestGuardPathNotAllowedAudited(t *testing.T) {
	g, sink := newTestGuard(t)
	if _, err := g.CheckCall("repo.read", []string{"cmd/agentdock/main.go"}, false); err == nil {
		t.Fatalf("out-of-allowlist path should be denied")
	}
	if !sink.Has(audit.KindPolicyDenied) {
		t.Fatalf("policy denial not audited")
	}
}

// A traversal attempt is denied and audited specifically as path_traversal.
func TestGuardTraversalAudited(t *testing.T) {
	g, sink := newTestGuard(t)
	if _, err := g.CheckCall("repo.read", []string{"internal/../../etc/passwd"}, false); err == nil {
		t.Fatalf("traversal should be denied")
	}
	if !sink.Has(audit.KindPathTraversal) {
		t.Fatalf("traversal not audited as path_traversal (records=%+v)", sink.Records())
	}
}

// An absolute path is denied and audited as traversal.
func TestGuardAbsolutePathAudited(t *testing.T) {
	g, sink := newTestGuard(t)
	if _, err := g.CheckCall("repo.read", []string{"/etc/shadow"}, false); err == nil {
		t.Fatalf("absolute path should be denied")
	}
	if !sink.Has(audit.KindPathTraversal) {
		t.Fatalf("absolute path not audited")
	}
}

// A network request from a non-network tool is denied and audited.
func TestGuardNetworkDeniedAudited(t *testing.T) {
	g, sink := newTestGuard(t)
	if _, err := g.CheckCall("repo.test", []string{"internal/x"}, true /*wantsNetwork*/); err == nil {
		t.Fatalf("network should be denied for a non-network tool")
	}
	if !sink.Has(audit.KindNetworkDenied) {
		t.Fatalf("network denial not audited")
	}
}

// An allowed call passes and is NOT audited as a denial.
func TestGuardAllowedCallNoDenial(t *testing.T) {
	g, sink := newTestGuard(t)
	c, err := g.CheckCall("repo.read", []string{"internal/app/main.go"}, false)
	if err != nil {
		t.Fatalf("allowed call should pass: %v", err)
	}
	if c.Name != "repo.read" {
		t.Fatalf("got contract %s", c.Name)
	}
	if len(sink.Records()) != 0 {
		t.Fatalf("allowed call should not emit audit records, got %+v", sink.Records())
	}
}
