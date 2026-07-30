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
//   - github.com/jackc/pgx/v5  -> PostgreSQL event store (phase 2 onwards)
//
// gopkg.in/yaml.v3 is already used directly by cmd/doctor and therefore does
// not need to be pinned here.
package tools

import (
	_ "github.com/jackc/pgx/v5"
	_ "github.com/spf13/cobra"
)
