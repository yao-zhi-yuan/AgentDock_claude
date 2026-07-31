package tools

import (
	"os"
	"path/filepath"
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

// CheckCallInRoot denies a symlink that escapes the workspace root and audits it
// as a traversal (plan §13.4 "symbolic link escape is rejected"), wiring the
// runtime symlink defense into the enforcement choke point.
func TestGuardCheckCallInRootSymlinkEscapeAudited(t *testing.T) {
	g, sink := newTestGuard(t)
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "internal", "escape")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	_, _, err := g.CheckCallInRoot("repo.read", root, []string{"internal/escape/secret"}, false)
	if err == nil {
		t.Fatalf("symlink escape should be denied")
	}
	if !sink.Has(audit.KindPathTraversal) {
		t.Fatalf("symlink escape not audited as traversal (records=%+v)", sink.Records())
	}
}

// CheckCallInRoot returns resolved host paths for a legitimate in-root file.
func TestGuardCheckCallInRootResolvesInRoot(t *testing.T) {
	g, _ := newTestGuard(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, resolved, err := g.CheckCallInRoot("repo.read", root, []string{"internal/app.go"}, false)
	if err != nil {
		t.Fatalf("in-root path should pass: %v", err)
	}
	if len(resolved) != 1 || !filepath.IsAbs(resolved[0]) {
		t.Fatalf("expected one absolute resolved path, got %v", resolved)
	}
}
