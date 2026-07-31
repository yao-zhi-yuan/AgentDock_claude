package verifier

import (
	"context"
	"testing"
)

// A non-existent workspace must NOT silently pass: the architecture and
// diff-scope verifiers report a verifier error (plan §15.5), never a false clean.
func TestArchitectureWalkErrorIsNotPass(t *testing.T) {
	res := NewArchitecture().Verify(context.Background(), Input{WorkspaceDir: "/no/such/dir/xyz"})
	if res.Passed || res.Err == nil {
		t.Fatalf("missing workspace should be a verifier error, got passed=%v err=%v", res.Passed, res.Err)
	}
	if res.Evidence[0].Code != "arch.walk_error" {
		t.Fatalf("expected arch.walk_error, got %s", res.Evidence[0].Code)
	}
}

func TestDiffScopeWalkErrorIsNotPass(t *testing.T) {
	res := NewDiffScope().Verify(context.Background(), Input{WorkspaceDir: "/no/such/dir/xyz", AllowedPaths: []string{"internal/"}})
	if res.Passed || res.Err == nil {
		t.Fatalf("missing workspace should be a verifier error, got passed=%v err=%v", res.Passed, res.Err)
	}
	if res.Evidence[0].Code != "scope.walk_error" {
		t.Fatalf("expected scope.walk_error, got %s", res.Evidence[0].Code)
	}
}

// A package whose path merely CONTAINS the rule token as a substring (but not as
// a whole segment) must NOT be flagged: "/repository-utils" is not "/repository".
func TestArchitectureNoSubstringFalsePositive(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"internal/handler/handler.go": `package handler
import "example.com/svc/internal/repository-utils"
func New() {}`,
		"internal/repository-utils/u.go": `package repositoryutils`,
	})
	res := NewArchitecture().Verify(context.Background(), Input{WorkspaceDir: dir})
	if !res.Passed {
		t.Fatalf("repository-utils must not match the /repository rule: %+v", res.Evidence)
	}
}

// pathHasSegment matches whole segments only.
func TestPathHasSegment(t *testing.T) {
	cases := []struct {
		path, token string
		want        bool
	}{
		{"/internal/repository", "/repository", true},
		{"/internal/repository/x", "/repository", true},
		{"/internal/repository-utils", "/repository", false},
		{"/internal/myrepository", "/repository", false},
		{"/internal/handler", "/handler", true},
		{"/internal/handler_v2", "/handler", false},
	}
	for _, c := range cases {
		if got := pathHasSegment(c.path, c.token); got != c.want {
			t.Fatalf("pathHasSegment(%q,%q) = %v, want %v", c.path, c.token, got, c.want)
		}
	}
}
