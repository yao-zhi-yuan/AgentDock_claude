// Package policy holds the static, deterministic security policy for tool
// execution (plan §13.2/§13.3): which paths a tool may touch, whether it may use
// the network, and the path-normalization / traversal defenses that make those
// rules enforceable. Nothing here talks to Docker or the filesystem it protects;
// it is pure predicate logic so the security-critical checks are exhaustively
// unit-testable without a container.
//
// Every denial produces a typed reason (Denial) so the caller can emit an audit
// event (plan §13.6 "every refusal has an audit event").
package policy

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// Sentinel denials. Callers branch with errors.Is and record the matching audit
// code.
var (
	// ErrTraversal is a path that escapes the workspace root (via .., an absolute
	// path, or a normalized form that leaves the allowed subtree).
	ErrTraversal = errors.New("policy: path escapes workspace root")

	// ErrNotAllowed is a path outside the tool's allowed-paths allowlist.
	ErrNotAllowed = errors.New("policy: path not in allowed paths")

	// ErrNetworkDenied is a network request from a tool that is not allowed
	// network access.
	ErrNetworkDenied = errors.New("policy: network access denied")

	// ErrAbsolute is an absolute path where only workspace-relative paths are
	// permitted.
	ErrAbsolute = errors.New("policy: absolute path not permitted")
)

// Decision is the result of a policy check: allowed, or denied with a reason and
// the (normalized) subject for the audit trail.
type Decision struct {
	Allowed bool
	Reason  error  // nil iff Allowed
	Subject string // normalized path or resource the decision concerns
}

// allow / deny build Decisions.
func allow(subject string) Decision { return Decision{Allowed: true, Subject: subject} }
func deny(reason error, subject string) Decision {
	return Decision{Allowed: false, Reason: reason, Subject: subject}
}

// Policy is a tool's static permission set (loaded from YAML, see Load). It is
// immutable after loading; the checks are pure functions of it.
type Policy struct {
	// AllowedPaths are workspace-relative path prefixes a tool may read/write.
	// A prefix like "internal/" permits "internal/foo.go"; "." permits the whole
	// workspace. Empty means no filesystem access.
	AllowedPaths []string `yaml:"allowedPaths"`
	// AllowNetwork gates any network egress (default false — network=none).
	AllowNetwork bool `yaml:"allowNetwork"`
}

// NormalizeRel cleans a workspace-relative path and guarantees it stays inside
// the workspace root. It rejects absolute paths and any path whose cleaned form
// starts with ".." (i.e. escapes the root). The returned path is slash-clean and
// root-relative (never leading "./" or "/").
//
// This is the single choke point for traversal defense; both the policy check
// and the sandbox path resolver call it, so there is one audited definition of
// "safe path" (plan §13.2 path normalization / directory-traversal protection).
func NormalizeRel(p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("%w: empty path", ErrTraversal)
	}
	// Reject absolute paths outright (both unix "/x" and Windows-y "C:\" shapes).
	if path.IsAbs(p) || strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%w: %q", ErrAbsolute, p)
	}
	if len(p) >= 2 && p[1] == ':' { // e.g. C:\ — treat as absolute/hostile
		return "", fmt.Errorf("%w: %q", ErrAbsolute, p)
	}
	// path.Clean collapses ../ and ./ segments. Convert backslashes first so a
	// Windows-style "..\.." cannot slip past the slash-based check.
	cleaned := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: %q normalizes to %q", ErrTraversal, p, cleaned)
	}
	if cleaned == "." {
		return ".", nil
	}
	return cleaned, nil
}

// CheckPath decides whether a tool governed by this policy may access p. It
// normalizes p (traversal defense) and then requires it to fall under at least
// one allowed prefix. Returns a Decision carrying the normalized subject.
func (pol Policy) CheckPath(p string) Decision {
	norm, err := NormalizeRel(p)
	if err != nil {
		return deny(err, p)
	}
	if pol.pathAllowed(norm) {
		return allow(norm)
	}
	return deny(fmt.Errorf("%w: %q not under %v", ErrNotAllowed, norm, pol.AllowedPaths), norm)
}

// pathAllowed reports whether normalized path norm falls under any allowed
// prefix. "." allows everything; a prefix "dir" allows "dir" and "dir/...".
func (pol Policy) pathAllowed(norm string) bool {
	for _, raw := range pol.AllowedPaths {
		pref, err := NormalizeRel(raw)
		if err != nil {
			continue // a bad prefix never grants access
		}
		if pref == "." {
			return true
		}
		if norm == pref || strings.HasPrefix(norm, pref+"/") {
			return true
		}
	}
	return false
}

// CheckNetwork decides whether a network egress is permitted.
func (pol Policy) CheckNetwork() Decision {
	if pol.AllowNetwork {
		return allow("network")
	}
	return deny(ErrNetworkDenied, "network")
}

// ResolveInRoot maps a workspace-relative path to a concrete host path under
// root and guarantees the RESOLVED path (following symlinks) still lives inside
// root. String normalization (NormalizeRel) stops lexical `../` escapes, but a
// symlink is a runtime filesystem escape: a lexically-legal `internal/link`
// could point at `/etc`. This is the defense for plan §13.4 "symbolic link
// escape is rejected" — the one place a tool's file access must go through
// before touching the host filesystem.
//
// It resolves symlinks in the deepest existing ancestor (so a not-yet-created
// file under an allowed dir is fine) and rejects anything whose real location
// leaves the (symlink-resolved) root with ErrTraversal.
func ResolveInRoot(root, rel string) (string, error) {
	norm, err := NormalizeRel(rel)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("%w: resolve root %q: %v", ErrTraversal, root, err)
	}
	joined := filepath.Join(realRoot, filepath.FromSlash(norm))

	// Resolve symlinks on the longest existing prefix of the target, then re-append
	// the not-yet-existing tail. This handles both existing symlinks and paths to
	// files that do not exist yet.
	resolved := resolveExistingPrefix(joined)

	// The resolved path must be the root itself or strictly under it.
	rp := filepath.Clean(resolved)
	rr := filepath.Clean(realRoot)
	if rp != rr && !strings.HasPrefix(rp, rr+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q resolves to %q outside root %q", ErrTraversal, rel, rp, rr)
	}
	return rp, nil
}

// resolveExistingPrefix EvalSymlinks the longest existing ancestor of p and
// re-appends the remaining (non-existent) tail, so symlinks anywhere along the
// existing portion are followed while a path to a new file still resolves.
func resolveExistingPrefix(p string) string {
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	dir, base := filepath.Split(p)
	dir = strings.TrimSuffix(dir, string(filepath.Separator))
	if dir == "" || dir == p {
		return p
	}
	return filepath.Join(resolveExistingPrefix(dir), base)
}
