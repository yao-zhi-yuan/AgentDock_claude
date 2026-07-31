# AgentDock Verify — Makefile
#
# Compatible with GNU Make 3.81 (macOS default). Avoids 3.82+ / 4.x-only
# syntax (.ONESHELL, != shell assignment, $(file ...), grouped targets).
#
# Phase 0 implements `doctor` for real. Every other target is a declared
# placeholder that prints the phase where it becomes real, so the acceptance
# surface exists from day one without pretending to do work it cannot.

# Compose file location (single source of truth for local infra).
COMPOSE := docker compose -f deployments/docker-compose.yml

# Postgres service name inside the compose file.
PG_SERVICE := postgres

# Default host port / DSN for the local dev+test database. This machine already
# runs OTHER, unrelated postgres instances (system postgres on 5432, sibling
# project containers on 55432/55433), so we default to 55434 and keep a
# dedicated compose project (see deployments/docker-compose.yml). Override by
# exporting POSTGRES_PORT / DATABASE_URL, or by sourcing your .env.
POSTGRES_PORT ?= 55434
DATABASE_URL ?= postgres://agentdock:agentdock_local_dev@localhost:$(POSTGRES_PORT)/agentdock?sslmode=disable

# Link flags. On macOS 26+ the Go 1.22 internal linker emits Mach-O binaries
# without an LC_UUID load command, which the current dyld rejects at run time
# ("missing LC_UUID load command", Abort trap: 6). Forcing the external system
# linker produces a well-formed binary. This is a no-op on platforms that are
# already happy with the internal linker. See docs/status/phase-0.md.
GO_LDFLAGS := -ldflags=-linkmode=external

.PHONY: help doctor build fmt vet tidy \
        lint test test-race test-integration test-chaos \
        security-test e2e-recorded e2e-replay e2e-chaos e2e-live \
        migrate migrate-down demo-fake demo-eino-recorded demo-recover \
        test-rebuild-state test-chaos-worker-kill chaos-worker-kill demo-takeover \
        sandbox-security-test demo-sandbox experiment compose-up compose-down clean

# ---------------------------------------------------------------------------
# Help
# ---------------------------------------------------------------------------

help:
	@echo "AgentDock Verify — make targets"
	@echo ""
	@echo "  Implemented now (phase 0-2):"
	@echo "    doctor              run environment preflight checks (exit 0 = pass)"
	@echo "    fmt / vet / tidy    go formatting, vetting, module tidy"
	@echo "    build               build all commands"
	@echo "    lint                gofmt check + go vet"
	@echo "    test / test-race    run the unit tests (race variant)"
	@echo "    demo-fake           deterministic run: create -> Succeeded, then pause/resume"
	@echo "    compose-up/down     start/stop local infra (postgres, isolated port 55434)"
	@echo "    migrate             apply SQL schema to the compose postgres (phase 2)"
	@echo "    migrate-down        drop the schema (phase 2)"
	@echo "    test-integration    postgres event store + reconciliation tests (phase 2)"
	@echo "    test-rebuild-state  rebuild reduced state from the event log (phase 2)"
	@echo "    demo-recover        crash/restart recovery demo over postgres (phase 2)"
	@echo ""
	@echo "  Placeholders (become real in the noted phase):"
	@echo "    test-chaos               [phase 3]"
	@echo "    test-chaos-worker-kill   [phase 3]"
	@echo "    sandbox-security-test    [phase 4]"
	@echo "    demo-eino-recorded       [phase 5]"
	@echo "    e2e-recorded             [phase 6]"
	@echo "    e2e-chaos / e2e-replay   [phase 7]"
	@echo "    security-test            [phase 8]"
	@echo "    e2e-live                 [phase 8, optional, needs model creds]"

# ---------------------------------------------------------------------------
# Phase 0 — real targets
# ---------------------------------------------------------------------------

doctor:
	@go run $(GO_LDFLAGS) ./cmd/doctor

build:
	@go build $(GO_LDFLAGS) ./...

fmt:
	@gofmt -l -w .

vet:
	@go vet ./...

tidy:
	@go mod tidy

compose-up:
	@$(COMPOSE) up -d $(PG_SERVICE)

compose-down:
	@$(COMPOSE) down

clean:
	@go clean
	@rm -rf ./bin

# ---------------------------------------------------------------------------
# Placeholders — print the phase where they become real, then exit 0.
# They must never silently look like a pass; each names its phase.
# ---------------------------------------------------------------------------

# ---------------------------------------------------------------------------
# Phase 1 — real targets (deterministic state machine; no db/eino/docker)
# ---------------------------------------------------------------------------

# lint: single-linter policy for now — gofmt check + go vet. golangci-lint can
# replace this later without changing the target name.
lint:
	@echo "gofmt check..."
	@test -z "$$(gofmt -l . | tee /dev/stderr)" || (echo "gofmt: files need formatting (run 'make fmt')"; exit 1)
	@echo "go vet..."
	@go vet ./...
	@echo "lint: OK"

# test / test-race run the whole module. GO_LDFLAGS (external linkmode) is
# applied so packages that link cgo/CLI deps produce a runnable test binary on
# macOS 26 + Go 1.22 (see docs/status/phase-0.md); it is a no-op elsewhere.
test:
	@go test $(GO_LDFLAGS) ./...

test-race:
	@go test $(GO_LDFLAGS) -race ./...

# demo-fake drives one run create->Succeeded with the Fake Reasoner, printing
# the plan §10.5 event sequence, then demonstrates pause/resume state recovery.
demo-fake:
	@go run $(GO_LDFLAGS) ./cmd/agentdock demo fake

test-integration:
	@echo "test-integration: postgres event store + reconciliation + lease/fencing (phase 2-3)"
	@echo "using DATABASE_URL=$(DATABASE_URL)"
	@DATABASE_URL="$(DATABASE_URL)" go test $(GO_LDFLAGS) -tags=integration ./internal/store/... ./internal/controller/... ./internal/lease/...

# migrate applies the SQL schema (phase 2). Idempotent: safe to run repeatedly.
# It targets the DATABASE_URL above (the isolated compose postgres), NOT 5432.
migrate:
	@DATABASE_URL="$(DATABASE_URL)" go run $(GO_LDFLAGS) ./cmd/migrate

migrate-down:
	@DATABASE_URL="$(DATABASE_URL)" go run $(GO_LDFLAGS) ./cmd/migrate --down

# test-rebuild-state proves the reduced state is rebuilt purely from the event
# log — both from the golden trace (no DB needed) and, with a live compose
# postgres, from a round-tripped 1000-event log (integration tag).
test-rebuild-state:
	@echo "test-rebuild-state: golden-trace + event-log rebuild (phase 2)"
	@go test $(GO_LDFLAGS) ./internal/store/... -run 'TestGoldenTrace|TestInMemoryConformance/ThousandEventRebuildConsistent' -v
	@echo "test-rebuild-state (integration, needs compose postgres):"
	@DATABASE_URL="$(DATABASE_URL)" go test $(GO_LDFLAGS) -tags=integration ./internal/store/... -run 'TestPostgres.*Rebuild|TestPostgresConformance/Thousand' -v

# demo-recover is the phase-2 human demo (plan §11.6): create a run, advance to a
# mid state, drop the in-process controller/cache, restart, resume from the DB,
# and show the event-log seq is contiguous. Needs a live compose postgres.
demo-recover:
	@DATABASE_URL="$(DATABASE_URL)" go run $(GO_LDFLAGS) ./cmd/agentdock demo recover --store-postgres

# ---------------------------------------------------------------------------
# Phase 3 — real targets (worker lease / fencing / crash recovery)
# ---------------------------------------------------------------------------

# test-chaos runs the deterministic (seeded) chaos suite: 100 randomized
# kill/takeover runs must all converge to an allowed terminal with a contiguous,
# single-writer-per-token log (plan §12.4). No DB needed (in-memory stores).
test-chaos:
	@echo "test-chaos: deterministic worker-kill chaos (phase 3, seeded)"
	@go test $(GO_LDFLAGS) -tags=chaos ./internal/controller/... -run 'Chaos'

# test-chaos-worker-kill is the focused 100x random-kill convergence test.
test-chaos-worker-kill:
	@echo "test-chaos-worker-kill: 100x random kill -> converge (phase 3)"
	@go test $(GO_LDFLAGS) -tags=chaos ./internal/controller/... -run 'TestChaosRandomKill100' -v

# chaos-worker-kill is the human demo companion (plan §12.5): a two-worker lease
# takeover with a stale worker fenced out, driven deterministically (no sleeping).
chaos-worker-kill:
	@go run $(GO_LDFLAGS) ./cmd/agentdock demo takeover

demo-takeover:
	@go run $(GO_LDFLAGS) ./cmd/agentdock demo takeover

sandbox-security-test:
	@echo "sandbox-security-test: docker sandbox isolation + policy (phase 4)"
	@echo "requires a running docker daemon; uses alpine:3.20"
	@go test $(GO_LDFLAGS) ./internal/policy/... ./internal/tools/...
	@go test $(GO_LDFLAGS) -tags=integration ./internal/sandbox/...

demo-sandbox:
	@go run $(GO_LDFLAGS) ./cmd/agentdock demo sandbox

demo-eino-recorded:
	@go run $(GO_LDFLAGS) ./cmd/agentdock demo eino-recorded

e2e-recorded:
	@go run $(GO_LDFLAGS) ./cmd/agentdock e2e recorded

e2e-chaos:
	@go run $(GO_LDFLAGS) ./cmd/agentdock e2e chaos

e2e-replay:
	@go run $(GO_LDFLAGS) ./cmd/agentdock e2e replay

security-test:
	@echo "security-test: policy/traversal + redaction + sandbox isolation (phase 8)"
	@go test $(GO_LDFLAGS) ./internal/policy/... ./internal/telemetry/...
	@go test $(GO_LDFLAGS) -run 'Redact|Traversal|Symlink|Fenced|NoCredentials' ./internal/...
	@echo "security-test: (sandbox isolation is under sandbox-security-test, needs docker)"
	@echo "security-test: OK"

experiment:
	@go run $(GO_LDFLAGS) ./cmd/agentdock experiment ab

e2e-live:
	@echo "e2e-live: not implemented in phase 0 (planned: phase 8, optional; needs model creds)"
