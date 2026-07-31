package policy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// NormalizeRel must reject every traversal / absolute shape and accept only
// paths that stay inside the workspace root (plan §13.4 negative cases).
func TestNormalizeRelRejectsTraversalAndAbsolute(t *testing.T) {
	bad := []struct {
		in   string
		want error
	}{
		{"../etc/passwd", ErrTraversal},
		{"..", ErrTraversal},
		{"a/../../b", ErrTraversal},
		{"foo/../../bar", ErrTraversal},
		{"/etc/passwd", ErrAbsolute},
		{"/", ErrAbsolute},
		{`C:\Windows`, ErrAbsolute},
		{`..\..\secret`, ErrTraversal}, // backslash traversal normalized
		{"", ErrTraversal},
	}
	for _, tc := range bad {
		_, err := NormalizeRel(tc.in)
		if err == nil {
			t.Fatalf("NormalizeRel(%q) = nil, want error %v", tc.in, tc.want)
		}
		if !errors.Is(err, tc.want) {
			t.Fatalf("NormalizeRel(%q) error = %v, want %v", tc.in, err, tc.want)
		}
	}
}

func TestNormalizeRelAcceptsSafePaths(t *testing.T) {
	ok := map[string]string{
		"internal/foo.go": "internal/foo.go",
		"./internal/x":    "internal/x",
		"a/b/../c":        "a/c", // internal ..-that-stays-inside is fine
		".":               ".",
		"dir/":            "dir",
		"a/./b":           "a/b",
	}
	for in, want := range ok {
		got, err := NormalizeRel(in)
		if err != nil {
			t.Fatalf("NormalizeRel(%q) unexpected error %v", in, err)
		}
		if got != want {
			t.Fatalf("NormalizeRel(%q) = %q, want %q", in, got, want)
		}
	}
}

// CheckPath enforces the allowlist on top of normalization.
func TestCheckPathAllowlist(t *testing.T) {
	pol := Policy{AllowedPaths: []string{"internal/", "tests/"}}

	if d := pol.CheckPath("internal/app/main.go"); !d.Allowed {
		t.Fatalf("internal path should be allowed: %v", d.Reason)
	}
	if d := pol.CheckPath("tests"); !d.Allowed {
		t.Fatalf("exact prefix dir should be allowed: %v", d.Reason)
	}
	// Outside the allowlist -> ErrNotAllowed (but a legal path).
	d := pol.CheckPath("cmd/agentdock/main.go")
	if d.Allowed || !errors.Is(d.Reason, ErrNotAllowed) {
		t.Fatalf("cmd path: allowed=%v reason=%v, want denied ErrNotAllowed", d.Allowed, d.Reason)
	}
	// Traversal is denied even if it would resolve under an allowed prefix.
	d = pol.CheckPath("internal/../../etc/passwd")
	if d.Allowed || !errors.Is(d.Reason, ErrTraversal) {
		t.Fatalf("traversal: allowed=%v reason=%v, want denied ErrTraversal", d.Allowed, d.Reason)
	}
	// A prefix that is a name-prefix but not a path-prefix must NOT match:
	// "internalX" is not under "internal/".
	d = pol.CheckPath("internalX/secret")
	if d.Allowed {
		t.Fatalf("internalX should not match prefix internal/")
	}
}

// "." as an allowed path permits the whole workspace but still blocks escapes.
func TestCheckPathDotAllowsAllButNotEscape(t *testing.T) {
	pol := Policy{AllowedPaths: []string{"."}}
	if d := pol.CheckPath("anything/deep/file"); !d.Allowed {
		t.Fatalf(`"." should allow in-tree paths: %v`, d.Reason)
	}
	if d := pol.CheckPath("../escape"); d.Allowed {
		t.Fatalf(`"." must still block traversal`)
	}
}

func TestCheckNetwork(t *testing.T) {
	if d := (Policy{}).CheckNetwork(); d.Allowed {
		t.Fatalf("default policy must deny network")
	}
	if d := (Policy{AllowNetwork: true}).CheckNetwork(); !d.Allowed {
		t.Fatalf("AllowNetwork=true should permit network")
	}
}

// Empty allowlist denies everything (no filesystem access).
func TestEmptyAllowlistDeniesAll(t *testing.T) {
	pol := Policy{}
	if d := pol.CheckPath("internal/x"); d.Allowed {
		t.Fatalf("empty allowlist must deny all paths")
	}
}

// ResolveInRoot must reject a SYMLINK escape (plan §13.4 "symbolic link escape is
// rejected"). Lexical normalization alone cannot catch this — the path is
// lexically legal but the symlink points outside the root at runtime.
func TestResolveInRootRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir() // a sibling the symlink will point to

	// A legal in-root subdir, and a symlink inside root -> outside.
	if err := os.MkdirAll(filepath.Join(root, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "internal", "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	// Reaching a file THROUGH the escaping symlink must be rejected.
	_, err := ResolveInRoot(root, "internal/escape/secret.txt")
	if err == nil || !errors.Is(err, ErrTraversal) {
		t.Fatalf("symlink escape: got err=%v, want ErrTraversal", err)
	}
}

// ResolveInRoot accepts a legitimate in-root path (existing and not-yet-existing).
func TestResolveInRootAcceptsInRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	// existing dir
	if _, err := ResolveInRoot(root, "internal"); err != nil {
		t.Fatalf("in-root existing dir rejected: %v", err)
	}
	// not-yet-existing file under an allowed dir
	got, err := ResolveInRoot(root, "internal/new.go")
	if err != nil {
		t.Fatalf("in-root new file rejected: %v", err)
	}
	// The resolved path is under the (symlink-resolved) root.
	realRoot, _ := filepath.EvalSymlinks(root)
	if want := filepath.Join(realRoot, "internal", "new.go"); got != want {
		t.Fatalf("resolved = %q, want %q", got, want)
	}
}

// ResolveInRoot still rejects lexical traversal and absolute paths (delegates to
// NormalizeRel before touching the filesystem).
func TestResolveInRootRejectsLexicalEscape(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"../etc/passwd", "/etc/passwd", "a/../../b"} {
		if _, err := ResolveInRoot(root, bad); err == nil {
			t.Fatalf("ResolveInRoot(%q) should be rejected", bad)
		}
	}
}
