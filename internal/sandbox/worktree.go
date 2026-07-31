package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// worktree is a temporary git worktree created from the user's original repo.
// It gives the sandbox a private, disposable checkout so edits and test runs
// never touch the original working tree (plan §13.1). Destroy removes both the
// worktree registration and its directory.
type worktree struct {
	repoDir string // original repository (never mutated)
	dir     string // temporary worktree directory (mounted into the container)
}

// newWorktree creates a detached worktree of revision from repoDir under a fresh
// temp directory. It uses `git worktree add --detach` so the original branch and
// working tree are untouched.
func newWorktree(ctx context.Context, repoDir, revision string) (*worktree, error) {
	if revision == "" {
		revision = "HEAD"
	}
	tmp, err := os.MkdirTemp("", "agentdock-ws-")
	if err != nil {
		return nil, fmt.Errorf("sandbox: mk worktree tmp: %w", err)
	}
	// git worktree add --detach <tmp> <revision>
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "worktree", "add", "--detach", tmp, revision)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, fmt.Errorf("sandbox: git worktree add: %w: %s", err, string(out))
	}
	return &worktree{repoDir: repoDir, dir: tmp}, nil
}

// destroy removes the worktree. It runs `git worktree remove --force` then
// deletes any residual directory; both steps are best-effort and idempotent.
func (w *worktree) destroy(ctx context.Context) error {
	if w == nil || w.dir == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", w.repoDir, "worktree", "remove", "--force", w.dir)
	_, _ = cmd.CombinedOutput() // best effort; fall through to RemoveAll
	err := os.RemoveAll(w.dir)
	w.dir = ""
	return err
}

// DirDigest computes a stable content digest of a directory tree, excluding the
// .git metadata. It is used to prove the original repo is byte-for-byte unchanged
// across a sandbox lifecycle (plan §13.4 "the user's original repo and git
// status are unchanged"). The digest folds in each file's relative path, mode,
// and content hash, in sorted path order, so it is deterministic.
func DirDigest(root string) (string, error) {
	type entry struct {
		rel  string
		mode os.FileMode
		sum  string
	}
	var entries []entry
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		// Exclude VCS metadata: worktree bookkeeping legitimately changes .git,
		// but the tracked content is what must stay identical.
		if rel == ".git" || strings.HasPrefix(rel, ".git"+string(filepath.Separator)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		content, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		h := sha256.Sum256(content)
		entries = append(entries, entry{rel: rel, mode: info.Mode(), sum: hex.EncodeToString(h[:])})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("sandbox: digest %s: %w", root, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	acc := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(acc, "%s\x00%o\x00%s\n", e.rel, e.mode, e.sum)
	}
	return hex.EncodeToString(acc.Sum(nil)), nil
}

// GitStatus returns `git status --porcelain` for a repo, used to assert the
// original repo's working tree is clean/unchanged after a sandbox run.
func GitStatus(ctx context.Context, repoDir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "status", "--porcelain")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("sandbox: git status: %w: %s", err, string(out))
	}
	return string(out), nil
}
