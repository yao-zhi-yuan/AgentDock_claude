# Phase 0 status — Repository bootstrap & architecture freeze

- Branch: `codex/agentdock-verify`
- Date: 2026-07-30
- Scope: **Phase 0 only** (plan §9). No phase-1+ business code.
- Result: **Gate 0 PASSED** (see §Gate 0 below, checked item by item).

## 1. What was actually done

- Created the Go module `github.com/agentdock/agentdock-verify` (neutral name,
  no internal domain/business name), `go 1.22`, dependencies pinned.
- Created the full target directory tree from plan §5, with `.gitkeep` in the
  24 directories that stay empty in phase 0.
- Implemented `cmd/doctor` — a real environment preflight tool (the only Go code
  in this phase besides the version-pin file). It contains **no business logic**.
- Wrote `README.md` (positioning, problem solved / not solved, Eino boundary,
  consistency semantics, security boundary, MVP-vs-extension, roadmap).
- Wrote the four required design docs: `docs/architecture.md`,
  `docs/state-machine.md`, `docs/event-model.md`, `docs/threat-model.md`.
- Wrote the four ADRs: `0001-event-log.md`, `0002-postgresql.md`,
  `0003-docker-sandbox.md`, `0004-eino-boundary.md`. Together with
  `architecture.md` they substantively answer all 11 frozen questions (§9.3).
- Pinned dependencies (`go.mod` + `go.sum`); `go mod tidy` / `go mod verify`
  pass under the pinned local toolchain.
- Wrote a GNU Make 3.81-compatible `Makefile` with a real `doctor` target plus
  declared placeholder targets for every later phase.
- Wrote `deployments/docker-compose.yml` (PostgreSQL now; otel/jaeger commented
  for phase 7); `docker compose config -q` parses.
- Wrote `.env.example` (no real secrets), `.gitignore`, `LICENSE` (MIT).
- Wrote the `configs/architecture-rules.yaml` minimal placeholder and two
  `examples/scenarios/*.yaml` HarnessSpec examples (§7). No parsing logic.

## 2. Files created / modified

New files (excluding the 24 `.gitkeep` placeholders):

```
.env.example
.gitignore
LICENSE
Makefile
README.md
go.mod
go.sum
tools.go
cmd/doctor/main.go
configs/architecture-rules.yaml
deployments/docker-compose.yml
docs/architecture.md
docs/state-machine.md
docs/event-model.md
docs/threat-model.md
docs/adr/0001-event-log.md
docs/adr/0002-postgresql.md
docs/adr/0003-docker-sandbox.md
docs/adr/0004-eino-boundary.md
docs/status/phase-0.md            (this file)
examples/scenarios/fix-handler-layer-violation.yaml
examples/scenarios/fix-unit-test-happy-path.yaml
```

Directory placeholders: `.gitkeep` in cmd/{agentdock,controller,worker},
internal/{domain,controller,store,lease,reasoner,tools,sandbox,policy,verifier,
repair,fault,replay,telemetry,artifact}, migrations,
examples/buggy-go-service, testdata/{cassettes,golden,policies}, scripts,
docs/acceptance.

Modified: none pre-existing except that the source-of-truth plan
(`AgentDock-Verify-施工计划.md`) was left untouched.

## 3. Acceptance commands — real exit codes and key output (§9.4)

| Command | Exit | Key output |
|---|---|---|
| `go version` | 0 | `go version go1.22.12 darwin/arm64` |
| `docker version` | 0 | Client 29.5.2 / Server (Docker Desktop 4.75.0) Engine 29.5.2, API 1.54 |
| `docker compose version` | 0 | `Docker Compose version v5.1.3` |
| `go mod verify` | 0 | `all modules verified` |
| `make doctor` | 0 | `summary: 5 ok, 2 warn, 0 fail` / `doctor: OK` |
| `git diff --check` | 0 | (no output — no whitespace errors) |

Supplementary (not required by §9.4 but run for hygiene):

| Command | Exit | Key output |
|---|---|---|
| `docker compose -f deployments/docker-compose.yml config -q` | 0 | (parses, no output) |
| `go vet ./...` | 0 | (clean) |
| `gofmt -l .` | 0 | (no files listed — all formatted) |
| `go build ./...` | 0 | (builds) |

### `make doctor` full output

```
AgentDock Verify :: doctor
repo: /Users/bytedance/Documents/trae_projects/Agent_claude
----------------------------------------------------------------
[OK  ] go toolchain     go version go1.22.12 darwin/arm64
[OK  ] docker daemon    server 29.5.2
[OK  ] docker compose   5.1.3
[OK  ] compose config   deployments/docker-compose.yml parses
[WARN] port 5432        in use (listen tcp :5432: bind: address already in use); fine if it is your own postgres, otherwise free it before phase 2
[OK  ] yaml configs     3 file(s) parse
[WARN] runtime params   no .env yet; .env.example declares all required keys (fine for phase 0)
----------------------------------------------------------------
summary: 5 ok, 2 warn, 0 fail
doctor: OK
```

doctor exits 0 because there are zero FAIL results. WARNs are non-blocking by
design.

## 4. What `make doctor` checks (§9.4)

- Go toolchain available (`go version`).
- Docker daemon reachable (`docker info` server version).
- `docker compose` available.
- `deployments/docker-compose.yml` parses (`docker compose config -q`).
- Required port 5432 free (Go `net.Listen`; WARN if in use, not FAIL).
- YAML config + scenario files parse (`configs/architecture-rules.yaml` and
  `examples/scenarios/*.yaml`).
- No required-but-missing runtime parameters: `.env.example` must declare all
  required keys (POSTGRES_HOST/PORT/USER/PASSWORD/DB, DATABASE_URL); if a `.env`
  exists, its required keys must be non-empty.

## 5. Known limitations

1. **macOS 26 + Go 1.22 linker / dyld.** On this host (macOS 26.5.2), a binary
   linked by Go 1.22's internal linker aborts at run time with
   `dyld: missing LC_UUID load command` (Abort trap: 6). This affects plain
   `go run ./cmd/doctor` and `go build` output. **Workaround applied:** the
   `Makefile` uses `GO_LDFLAGS := -ldflags=-linkmode=external` for `doctor` and
   `build`, which produces a well-formed Mach-O and runs cleanly (verified exit
   0). This is a local toolchain/OS interaction, not a code bug; it is a no-op on
   platforms happy with the internal linker. Later phases should keep using the
   Make targets (or the same ldflags) on this machine.
2. **Port 5432 currently in use on this host.** `netstat` shows `*.5432 LISTEN`
   (tcp4/tcp6) owned by another user, so unprivileged `lsof` cannot attribute
   it; **this phase did not start it** (no agentdock/postgres container is
   running). doctor correctly reports it as a non-blocking WARN. It must be freed
   (or `POSTGRES_PORT` remapped) before phase 2 starts its own PostgreSQL.
3. **`go mod tidy` toolchain drift, resolved.** A naive `go mod tidy` pulled
   `rogpeppe/go-internal v1.15.0` (a yaml.v3 test-transitive) which requires
   `go >= 1.25` and auto-bumped the `go` directive to 1.25, triggering a
   toolchain download. Pinned `go-internal` to `v1.12.0` (needs only go1.20,
   still provides the `fmtsort` package) and set the `go` directive to `1.22`.
   `go mod verify` now passes on the pinned go1.22.12 with **no** `toolchain`
   directive and no auto-upgrade.
4. No `.env` is committed (by design). doctor WARNs about this; it is expected in
   phase 0.

## 6. Not done (intentionally out of phase-0 scope)

- No domain model, reducer, decider, reconcile loop, event store, lease, sandbox,
  reasoner, verifier, repair, fault, replay, telemetry, or artifact code. All
  `internal/*` packages are empty (`.gitkeep` only) — verified `0` Go files under
  `internal/`.
- No Eino, Docker sandbox, multi-agent, UI, or Kubernetes.
- No parsing of `architecture-rules.yaml` or HarnessSpec (shape frozen only).
- Placeholder `make` targets print `not implemented in phase N`; they do no work.

## 7. Gate 0 checklist (§9.6) — item by item

| Gate 0 item | Status | Evidence |
|---|---|---|
| All documents exist | PASS | architecture/state-machine/event-model/threat-model + 4 ADRs + README all written |
| Scope-freeze list exists | PASS | README "MVP vs extension" + architecture §11 + threat-model limits |
| `make doctor` passes | PASS | exit 0, `summary: 5 ok, 2 warn, 0 fail`, `doctor: OK` |
| No business code | PASS | only `cmd/doctor/main.go` (operator tool) + `tools.go` (version pin); `find internal -name '*.go'` = 0 |
| No premature multi-agent / UI / K8s | PASS | none created; not referenced except as explicit non-goals |

Additional evidence:
- `git diff --check` exit 0 (no whitespace/conflict markers).
- No internal identifiers leaked (`grep -rniE 'byted...'` = none; no goproxy in
  files; module path is neutral).
- 11 frozen architecture questions (§9.3) all answered: indexed in
  architecture.md §"The eleven frozen architecture questions" with cross-links
  to the owning ADR/doc.

**Gate 0: PASSED.** Phase 1 is NOT started (per instruction).
