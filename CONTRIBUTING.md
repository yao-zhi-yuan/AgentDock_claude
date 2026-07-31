# Contributing to AgentDock Verify

Thanks for your interest. This is a portfolio/interview-grade MVP; contributions
that improve correctness, tests, or documentation are welcome.

## Ground rules

- **Evidence over assertions.** Every behavioral claim must be backed by a test.
  The project's whole thesis is "done is decided by deterministic evidence" — hold
  the code to the same standard.
- **No scope creep.** The five-week scope freeze in `AgentDock-Verify-施工计划.md`
  §2 is intentional. New capabilities (multi-agent, web UI, K8s operator, etc.)
  are out of scope.
- **No `exactly-once` claims.** The semantics are at-least-once + idempotent +
  fencing = effectively-once for scoped idempotent actions (§3.4).

## Development

Prerequisites: Go 1.22+, Docker + Docker Compose, Make.

```bash
make doctor          # environment preflight
make test            # unit tests (no DB/model needed)
make lint            # gofmt + go vet
docker compose -f deployments/docker-compose.yml up -d postgres
make migrate
make test-integration   # needs the compose postgres
make sandbox-security-test  # needs docker
```

### macOS note

On macOS 26 + Go 1.22 the internal linker emits binaries without an `LC_UUID`
load command, which dyld rejects. The make targets pass
`-ldflags=-linkmode=external` to work around it; if you run raw `go test` on a
package that links pgx/OTel/cgo deps, add that flag yourself.

## Before opening a PR

1. `make lint` is clean.
2. `make test` and (if you touched the store/lease/verifier/sandbox)
   `make test-integration` / `make sandbox-security-test` pass.
3. `make test-race` is clean.
4. `git diff --check` is clean (no trailing whitespace).
5. New behavior has tests; changed behavior updates tests.
6. No secrets, no internal hostnames, no credentials in code, cassettes, or
   `.env.example`.

## Commit style

Conventional-ish prefixes: `feat:`, `fix:`, `docs:`, `chore:`, `test:`. Keep the
subject under ~70 chars; put the "why" in the body.
