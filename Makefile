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

# Link flags. On macOS 26+ the Go 1.22 internal linker emits Mach-O binaries
# without an LC_UUID load command, which the current dyld rejects at run time
# ("missing LC_UUID load command", Abort trap: 6). Forcing the external system
# linker produces a well-formed binary. This is a no-op on platforms that are
# already happy with the internal linker. See docs/status/phase-0.md.
GO_LDFLAGS := -ldflags=-linkmode=external

.PHONY: help doctor build fmt vet tidy \
        lint test test-race test-integration test-chaos \
        security-test e2e-recorded e2e-replay e2e-chaos e2e-live \
        migrate demo-fake demo-eino-recorded \
        test-rebuild-state test-chaos-worker-kill sandbox-security-test \
        compose-up compose-down clean

# ---------------------------------------------------------------------------
# Help
# ---------------------------------------------------------------------------

help:
	@echo "AgentDock Verify — make targets"
	@echo ""
	@echo "  Implemented now (phase 0):"
	@echo "    doctor              run environment preflight checks (exit 0 = pass)"
	@echo "    fmt / vet / tidy    go formatting, vetting, module tidy"
	@echo "    build               build all commands"
	@echo "    compose-up/down     start/stop local infra (postgres)"
	@echo ""
	@echo "  Placeholders (become real in the noted phase):"
	@echo "    lint                     [phase 1]"
	@echo "    test / test-race         [phase 1]"
	@echo "    demo-fake                [phase 1]"
	@echo "    test-integration         [phase 2]"
	@echo "    migrate                  [phase 2]"
	@echo "    test-rebuild-state       [phase 2]"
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

lint:
	@echo "lint: not implemented in phase 0 (planned: phase 1)"

test:
	@echo "test: not implemented in phase 0 (planned: phase 1)"

test-race:
	@echo "test-race: not implemented in phase 0 (planned: phase 1)"

demo-fake:
	@echo "demo-fake: not implemented in phase 0 (planned: phase 1)"

test-integration:
	@echo "test-integration: not implemented in phase 0 (planned: phase 2)"

migrate:
	@echo "migrate: not implemented in phase 0 (planned: phase 2)"

test-rebuild-state:
	@echo "test-rebuild-state: not implemented in phase 0 (planned: phase 2)"

test-chaos:
	@echo "test-chaos: not implemented in phase 0 (planned: phase 3)"

test-chaos-worker-kill:
	@echo "test-chaos-worker-kill: not implemented in phase 0 (planned: phase 3)"

sandbox-security-test:
	@echo "sandbox-security-test: not implemented in phase 0 (planned: phase 4)"

demo-eino-recorded:
	@echo "demo-eino-recorded: not implemented in phase 0 (planned: phase 5)"

e2e-recorded:
	@echo "e2e-recorded: not implemented in phase 0 (planned: phase 6)"

e2e-chaos:
	@echo "e2e-chaos: not implemented in phase 0 (planned: phase 7)"

e2e-replay:
	@echo "e2e-replay: not implemented in phase 0 (planned: phase 7)"

security-test:
	@echo "security-test: not implemented in phase 0 (planned: phase 8)"

e2e-live:
	@echo "e2e-live: not implemented in phase 0 (planned: phase 8, optional; needs model creds)"
