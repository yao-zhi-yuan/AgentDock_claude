package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// RunMigrations applies every *.up.sql file in dir, in lexical order, against the
// database at dsn (plan §11.2/§11.3).
//
// Atomicity (plan §11.3 "migration must run from an empty database and must not
// leave a half-finished schema"): each migration file is itself wrapped in
// BEGIN/COMMIT, so PostgreSQL rolls the whole file back on any error. This
// function applies files one connection at a time and stops at the first
// failure, returning the error — so a broken migration leaves the schema exactly
// as it was before that file, never half-applied.
//
// Re-running is safe: the SQL uses IF NOT EXISTS / ON CONFLICT DO NOTHING and
// records applied versions in schema_migrations, so `make migrate` is idempotent.
func RunMigrations(ctx context.Context, dsn, dir string) ([]string, error) {
	files, err := upMigrations(dir)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("store: no *.up.sql migrations found in %s", dir)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("store: migrate connect: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	var applied []string
	for _, f := range files {
		sqlBytes, err := os.ReadFile(f)
		if err != nil {
			return applied, fmt.Errorf("store: read migration %s: %w", f, err)
		}
		// Each file is a single BEGIN..COMMIT script. Exec sends it as one batch;
		// a failure rolls the whole file back (no half-finished schema).
		if _, err := conn.Exec(ctx, string(sqlBytes)); err != nil {
			return applied, fmt.Errorf("store: apply migration %s: %w", filepath.Base(f), err)
		}
		applied = append(applied, filepath.Base(f))
	}
	return applied, nil
}

// RunDownMigrations applies every *.down.sql file in dir in REVERSE lexical
// order, rolling the schema back. Like the up path, each file is a single
// BEGIN/COMMIT script so a failure is all-or-nothing. Used by `make migrate-down`
// and by integration tests that reset to a clean slate.
func RunDownMigrations(ctx context.Context, dsn, dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("store: read migrations dir %s: %w", dir, err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".down.sql") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	if len(files) == 0 {
		return nil, fmt.Errorf("store: no *.down.sql migrations found in %s", dir)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("store: migrate connect: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	var applied []string
	for _, f := range files {
		sqlBytes, err := os.ReadFile(f)
		if err != nil {
			return applied, fmt.Errorf("store: read migration %s: %w", f, err)
		}
		if _, err := conn.Exec(ctx, string(sqlBytes)); err != nil {
			return applied, fmt.Errorf("store: apply down migration %s: %w", filepath.Base(f), err)
		}
		applied = append(applied, filepath.Base(f))
	}
	return applied, nil
}

// upMigrations returns the sorted list of *.up.sql files in dir.
func upMigrations(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("store: read migrations dir %s: %w", dir, err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".up.sql") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(files)
	return files, nil
}

// MigrationsDir walks up from a starting directory to find the repo's
// migrations/ directory, so callers (cmd/migrate, integration tests) work
// regardless of the working directory. The start path is resolved to an
// absolute path first, so a relative "." correctly ascends parent directories.
func MigrationsDir(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", fmt.Errorf("store: resolve %s: %w", start, err)
	}
	for {
		candidate := filepath.Join(dir, "migrations")
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("store: could not locate migrations/ from %s", start)
		}
		dir = parent
	}
}
