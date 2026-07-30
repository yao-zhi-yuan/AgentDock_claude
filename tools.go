//go:build tools

// Package tools pins module versions that later phases will use, so that
// phase 0 can freeze go.mod / go.sum up front.
//
// This file is never compiled into any binary: the "tools" build tag is never
// enabled during normal builds or tests. It contains no logic. The blank
// imports exist only to stop `go mod tidy` from dropping dependencies before
// their first real use:
//
//   - github.com/spf13/cobra   -> CLI (phase 1 onwards)
//
// As of phase 2, github.com/jackc/pgx/v5 is a REAL dependency (imported by
// internal/store for the PostgreSQL event store), so it no longer needs a blank
// import here. gopkg.in/yaml.v3 is used directly by cmd/doctor. Only cobra still
// needs pinning ahead of heavier CLI use.
package tools

import (
	_ "github.com/spf13/cobra"
)
