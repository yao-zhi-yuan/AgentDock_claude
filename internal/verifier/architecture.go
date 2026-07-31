package verifier

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// ArchitectureVerifier enforces layering rules by scanning Go import statements
// (plan §15.2). It is a static, deterministic oracle: no build, no execution. The
// default rule set forbids a handler package from importing a repository package
// directly (the example service's architecture bug) — a unit test alone would
// not catch this, which is the whole point (§15.4).
type ArchitectureVerifier struct {
	version string
	rules   []LayerRule
}

// LayerRule forbids any file whose import path contains FromContains from
// importing a package whose path contains ToContains.
type LayerRule struct {
	Name         string
	FromContains string // e.g. "/handler"
	ToContains   string // e.g. "/repository"
	Hint         string
}

// DefaultLayerRules is the frozen rule set for the example service.
func DefaultLayerRules() []LayerRule {
	return []LayerRule{{
		Name:         "handler-not-repository",
		FromContains: "/handler",
		ToContains:   "/repository",
		Hint:         "route through the service layer; handlers must not import repository directly",
	}}
}

// NewArchitecture builds the verifier with the default (or provided) rules.
func NewArchitecture(rules ...LayerRule) *ArchitectureVerifier {
	if len(rules) == 0 {
		rules = DefaultLayerRules()
	}
	return &ArchitectureVerifier{version: "arch/v1", rules: rules}
}

func (a *ArchitectureVerifier) Name() string    { return "architecture" }
func (a *ArchitectureVerifier) Version() string { return a.version }
func (a *ArchitectureVerifier) Blocking() bool  { return true }

// Verify walks the workspace's .go files and flags any import that violates a
// layer rule. It is deterministic (files sorted, no clock/rand).
func (a *ArchitectureVerifier) Verify(_ context.Context, in Input) Result {
	res := Result{Verifier: a.Name(), Blocking: true, Passed: true}

	var goFiles []string
	walkErr := filepath.WalkDir(in.WorkspaceDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			goFiles = append(goFiles, p)
		}
		return nil
	})
	if walkErr != nil {
		// The verifier could not inspect the tree: this is a verifier ERROR, not a
		// pass (plan §15.5). Never silently judge a tree we could not read as clean.
		res.Passed = false
		res.Err = walkErr
		res.Evidence = append(res.Evidence, Evidence{
			Code: "arch.walk_error", Severity: SeverityError,
			Actual: walkErr.Error(), RemediationHint: "workspace could not be scanned",
		})
		return res
	}

	fset := token.NewFileSet()
	for _, f := range goFiles {
		rel, _ := filepath.Rel(in.WorkspaceDir, f)
		rel = filepath.ToSlash(rel)
		// The rule keys off the file's own package path; approximate it by the
		// file's directory relative to the workspace.
		fromPath := "/" + filepath.ToSlash(filepath.Dir(rel))

		astFile, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			res.Evidence = append(res.Evidence, Evidence{
				Code: "arch.parse_error", Severity: SeverityError, Location: rel,
				Actual: err.Error(), RemediationHint: "file must parse",
			})
			res.Passed = false
			continue
		}
		for _, imp := range astFile.Imports {
			ipath := strings.Trim(imp.Path.Value, `"`)
			for _, rule := range a.rules {
				if pathHasSegment(fromPath, rule.FromContains) && pathHasSegment(ipath, rule.ToContains) {
					res.Passed = false
					res.Evidence = append(res.Evidence, Evidence{
						Code:            "arch." + rule.Name,
						Severity:        SeverityError,
						Expected:        fmt.Sprintf("%s must not import %s", rule.FromContains, rule.ToContains),
						Actual:          fmt.Sprintf("%s imports %q", rel, ipath),
						Location:        rel,
						RemediationHint: rule.Hint,
					})
				}
			}
		}
	}
	return res
}

var _ Verifier = (*ArchitectureVerifier)(nil)

// pathHasSegment reports whether a slash path contains the rule token as a WHOLE
// path segment, so a rule token "/repository" matches ".../internal/repository"
// and ".../repository/x" but NOT ".../repository-utils" or ".../myrepository"
// (which raw substring matching would wrongly flag). The leading slash in a rule
// token is stripped; matching is on segment equality.
func pathHasSegment(path, token string) bool {
	seg := strings.Trim(token, "/")
	if seg == "" {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == seg {
			return true
		}
	}
	return false
}
