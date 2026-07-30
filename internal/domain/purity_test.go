package domain

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// §10.3.10 — the reducer has no time, randomness, or network (nondeterministic)
// inputs. This is proven structurally: we parse every non-test .go file in this
// package and assert none of them import a forbidden nondeterministic source.
// Behavioral determinism is also checked (TestReduceIsDeterministic), but this
// makes the guarantee impossible to regress silently.
func TestDomainHasNoNondeterministicImports(t *testing.T) {
	forbidden := map[string]string{
		"time":         "wall-clock time",
		"math/rand":    "randomness",
		"crypto/rand":  "randomness",
		"net":          "network",
		"net/http":     "network",
		"os":           "I/O / environment",
		"os/exec":      "process execution",
		"database/sql": "database I/O",
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	scanned := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Clean(name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		scanned++
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("bad import literal in %s: %v", name, err)
			}
			if reason, bad := forbidden[path]; bad {
				t.Errorf("%s imports %q (%s): the reducer must be pure and deterministic", name, path, reason)
			}
		}
	}
	if scanned == 0 {
		t.Fatal("no non-test source files scanned; purity check is vacuous")
	}
}
