// Command migrate applies the SQL schema migrations for AgentDock Verify
// (plan §11.2). It is the tool behind `make migrate`.
//
// It reads the same DATABASE_URL / POSTGRES_* variables that .env.example
// declares (via store.DSNFromEnv), so it targets the compose database on the
// configured, isolated host port — never the unrelated postgres on 5432.
//
// Usage:
//
//	migrate            apply all up migrations (idempotent)
//	migrate --down     roll everything back (drops all tables)
//
// The migration files are wrapped in BEGIN/COMMIT, so each is all-or-nothing:
// a failure leaves no half-finished schema (plan §11.3).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/agentdock/agentdock-verify/internal/store"
)

func main() {
	down := flag.Bool("down", false, "roll back all migrations (drop tables)")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	dsn := store.DSNFromEnv()
	dir, err := store.MigrationsDir(cwd())
	if err != nil {
		fatal(err)
	}

	if *down {
		applied, err := store.RunDownMigrations(ctx, dsn, dir)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("migrate: rolled back %d migration(s): %v\n", len(applied), applied)
		fmt.Println("migrate: OK")
		return
	}

	applied, err := store.RunMigrations(ctx, dsn, dir)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("migrate: applied %d migration file(s): %v\n", len(applied), applied)
	fmt.Println("migrate: OK")
}

func cwd() string {
	d, err := os.Getwd()
	if err != nil {
		return "."
	}
	return d
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "migrate:", err)
	os.Exit(1)
}
