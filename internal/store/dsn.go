package store

import (
	"fmt"
	"os"
	"strings"
)

// DSNFromEnv builds the PostgreSQL DSN the phase-2 store connects with, reading
// the SAME variables that .env.example declares and `make doctor` checks, so the
// migrate runner, the integration tests and the compose database all agree on
// one endpoint (plan §11 host-port isolation).
//
// Preference order:
//  1. DATABASE_URL, if set (the canonical, fully-formed DSN);
//  2. otherwise assembled from POSTGRES_HOST/PORT/USER/PASSWORD/DB, defaulting
//     the host port to 55434 — NOT 5432 — because this machine already runs
//     unrelated postgres instances on 5432/55432/55433 (see docker-compose.yml).
func DSNFromEnv() string {
	if v := strings.TrimSpace(os.Getenv("DATABASE_URL")); v != "" {
		return v
	}
	host := envOr("POSTGRES_HOST", "localhost")
	port := envOr("POSTGRES_PORT", "55434")
	user := envOr("POSTGRES_USER", "agentdock")
	pass := envOr("POSTGRES_PASSWORD", "agentdock_local_dev")
	db := envOr("POSTGRES_DB", "agentdock")
	return fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=disable", user, pass, host, port, db)
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
