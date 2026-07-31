package verifier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/agentdock/agentdock-verify/internal/policy"
)

// DiffScopeVerifier flags any file the agent modified or created OUTSIDE the run's
// allowed paths (plan §15.4 "Agent tries to modify files outside the allowed
// directories"). It compares the current workspace against the baseline digests
// captured before the patch, and checks each changed path against the allowlist
// via the same policy used by the tool guard — one definition of "in scope".
type DiffScopeVerifier struct {
	version string
}

// NewDiffScope builds the verifier.
func NewDiffScope() *DiffScopeVerifier { return &DiffScopeVerifier{version: "diff-scope/v1"} }

func (d *DiffScopeVerifier) Name() string    { return "diff-scope" }
func (d *DiffScopeVerifier) Version() string { return d.version }
func (d *DiffScopeVerifier) Blocking() bool  { return true }

// Verify computes the set of changed files (created or content-changed vs the
// baseline) and flags any that fall outside the allowed paths.
func (d *DiffScopeVerifier) Verify(_ context.Context, in Input) Result {
	res := Result{Verifier: d.Name(), Blocking: true, Passed: true}
	pol := policy.Policy{AllowedPaths: in.AllowedPaths}

	current := map[string]string{}
	walkErr := filepath.WalkDir(in.WorkspaceDir, func(p string, de os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if de.IsDir() {
			base := de.Name()
			if base == ".git" || base == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(in.WorkspaceDir, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		content, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		sum := sha256.Sum256(content)
		current[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	if walkErr != nil {
		// Could not enumerate the tree — a verifier error, not a pass (plan §15.5):
		// an unscanned out-of-scope file must never be silently allowed.
		res.Passed = false
		res.Err = walkErr
		res.Evidence = append(res.Evidence, Evidence{
			Code: "scope.walk_error", Severity: SeverityError,
			Actual: walkErr.Error(), RemediationHint: "workspace could not be scanned",
		})
		return res
	}

	// A file is "changed" if it is new or its digest differs from the baseline.
	for rel, dig := range current {
		base, existed := in.BaselineDigests[rel]
		if existed && base == dig {
			continue // unchanged
		}
		// Changed or created: must be within an allowed path.
		if dec := pol.CheckPath(rel); !dec.Allowed {
			res.Passed = false
			verb := "modified"
			if !existed {
				verb = "created"
			}
			res.Evidence = append(res.Evidence, Evidence{
				Code:            "scope.out_of_bounds",
				Severity:        SeverityError,
				Expected:        "changes only under: " + strings.Join(in.AllowedPaths, ", "),
				Actual:          verb + " out-of-scope file " + rel,
				Location:        rel,
				RemediationHint: "revert changes outside the allowed paths",
			})
		}
	}
	return res
}

var _ Verifier = (*DiffScopeVerifier)(nil)
