# Phase 2 status — PostgreSQL Event Store & Reconciliation

- Branch: `codex/agentdock-verify`
- Date: 2026-07-30
- Scope: **Phase 2 only** (plan §11). No phase-3 code (no lease acquisition /
  heartbeat / fencing-token takeover). No Eino, no real model, no Docker sandbox.
- Result: **Gate 2 PASSED** (see §Gate 2, checked item by item).

## 0. Baseline re-run (Gate 0/1 regression, before starting)

| Command | Exit | Key output |
|---|---|---|
| `go mod verify` | 0 | `all modules verified` |
| `make doctor` | 0 | `summary: 5 ok, 2 warn, 0 fail` / `doctor: OK` (pre-change) |
| `go test ./internal/domain/... ./internal/controller/...` | 0 | both `ok` |
| `go test -race ./internal/domain/... ./internal/controller/...` | 0 | both `ok` |
| `git diff --check` | 0 | (no output) |

Baseline intact before phase 2 — no regression.

## 1. Environment facts discovered & the port/DSN decision

**Host port collision (critical constraint).** This machine runs THREE unrelated
postgres instances that must not be touched:

- system postgres on host `:5432` (external, cannot stop);
- container `agentdock-verify-postgres-1` on `:55432`, from
  `/Users/bytedance/Documents/trae_projects/Agent` (compose project
  `agentdock-verify` — name collision, NOT ours);
- container `agent-postgres-1` on `:55433`, from
  `/Users/bytedance/Documents/Agent` (the explicitly forbidden directory).

**Decision — full isolation:**

- **Host port: `55434`** (verified free via `nc`/`netstat`/`lsof` before use).
  Configurable via `POSTGRES_PORT` / `DATABASE_URL`.
- **Compose project name: `agentdock-verify-claude`** (distinct from the sibling
  `agentdock-verify` project, so `up`/`down` never touch another project's
  containers or volumes).
- **Container: `agentdock-verify-claude-postgres`**, **volume:
  `agentdock-verify-claude-pgdata`** (unique names).
- **DSN (single source of truth):**
  `postgres://agentdock:agentdock_local_dev@localhost:55434/agentdock?sslmode=disable`
  read identically by `deployments/docker-compose.yml`, `.env.example`, the
  migrate runner (`store.DSNFromEnv`), the integration tests, the Makefile
  (`DATABASE_URL`) and `make doctor`.

**How "not using the external 5432 library" was confirmed:**

- `docker inspect` proved the two existing containers belong to other projects
  (`.../trae_projects/Agent` and `.../Documents/Agent`), so I never reused them.
- Our container binds `0.0.0.0:55434->5432/tcp` (verified with
  `docker ps` and `nc -z localhost 55434`), a port none of the three external
  instances use.
- The integration tests connect via `DSNFromEnv()` → port 55434 → our container.
  The migration created 7 tables in *our* database only.
- `make doctor` now checks the **configured** port (55434), reads
  `POSTGRES_PORT`, and reports it OK/reachable — it no longer keys off 5432.

## 2. What was actually done (plan §11.2)

- **SQL migration** (`migrations/0001_init.up.sql` / `.down.sql`) — creates
  `runs`, `events`, `attempts`, `artifacts`, `leases`, plus `checkpoints` and
  `schema_migrations`. Wrapped in a single `BEGIN … COMMIT`, so it is
  all-or-nothing (a failure leaves no half-finished schema, plan §11.3). Uses
  `IF NOT EXISTS` / `ON CONFLICT DO NOTHING`, so it is idempotent.
  - `(run_id, seq)` UNIQUE → `events_pk PRIMARY KEY (run_id, seq)`.
  - `(run_id, idempotency_key)` UNIQUE → partial unique index
    `events_run_idem_uidx … WHERE idempotency_key IS NOT NULL` (NULL keys may
    repeat, matching the in-memory store).
  - `attempts_run_number_uniq UNIQUE (run_id, number)`.
  - `artifacts.digest NOT NULL` → an artifact cannot be registered without a
    digest (plan §11.3 enforced at the schema level).
  - `events.worker_id` / `events.fencing_token` and the `leases` table exist for
    **forward compatibility only** (phase 3). Phase 2 never writes a lease and
    never enforces a fencing token.
- **PostgreSQL event store** (`internal/store/pg_store.go`) implementing the
  same interface as the in-memory store (`FullStore`), fully interchangeable:
  - `Append` (idempotent-by-key, no CAS) and `AppendChecked` (CAS).
  - Both commit event insert(s) **and** the `runs.version` bump in ONE
    transaction (`appendTx`), with `SELECT … FOR UPDATE` serializing racers.
  - `RunVersion`, `ReadRun` (seq order), `ListRuns`.
  - `SaveCheckpoint` / `LatestCheckpoint` (Checkpointer).
  - `RecordAttempt` / `RegisterArtifact` / `ListArtifacts` (ArtifactRegistry).
- **Run version CAS** — `AppendChecked(expectedVersion)`: a stale version returns
  `ErrVersionConflict` and writes nothing; the version never silently
  overwrites. A concurrent unique-violation (23505) is also surfaced as a
  conflict rather than a raw error.
- **State rebuilt from the event log** — the controller (`internal/controller`)
  reads the log and calls the phase-1 `domain.Reduce`. It holds no authoritative
  state; a fresh controller over the same DB reconstructs everything.
- **Checkpoint snapshot** — reduced `State` persisted as JSONB, round-trips
  field-for-field.
- **Controller reconcile over PostgreSQL / restart recovery** — proven by
  integration tests and the `make demo-recover` human demo.
- **Store interface still has the in-memory impl** — both `InMemoryStore` and
  `PostgresStore` satisfy `FullStore` and run the SAME conformance suite.
- **Migration runner + CLI** — `internal/store/migrate.go` (`RunMigrations` /
  `RunDownMigrations` / `MigrationsDir`) and `cmd/migrate` (behind `make
  migrate` / `make migrate-down`).
- **Makefile** — `migrate`, `migrate-down`, `test-integration`,
  `test-rebuild-state`, `demo-recover` are now real (replaced placeholders); all
  read the isolated `DATABASE_URL`.
- **doctor** — now checks the configured `POSTGRES_PORT` (default 55434) instead
  of hard-coding 5432, keeping it consistent with the rest of the toolchain.

## 3. Files created / modified

New:

```
migrations/0001_init.up.sql
migrations/0001_init.down.sql
internal/store/pg_store.go
internal/store/migrate.go
internal/store/dsn.go
internal/store/conformance_test.go
internal/store/golden_test.go
internal/store/pg_integration_test.go        (//go:build integration)
internal/controller/pg_integration_test.go   (//go:build integration)
cmd/migrate/main.go
cmd/agentdock/recover.go
testdata/golden/run-success-with-repair.events.json
testdata/golden/run-success-with-repair.state.json
docs/status/phase-2.md                         (this file)
```

Modified:

```
internal/store/store.go        (extended Store interface: AppendChecked/RunVersion;
                                added Checkpointer, ArtifactRegistry, FullStore;
                                InMemoryStore now a FullStore)
internal/store/json_store.go   (AppendChecked/RunVersion; appendToLog signature)
cmd/agentdock/demo.go          (register `demo recover`)
cmd/doctor/main.go             (check configured POSTGRES_PORT, not 5432)
deployments/docker-compose.yml (project name, port 55434, isolated container/volume)
.env.example                   (POSTGRES_PORT=55434, matching DSN)
Makefile                       (real migrate/test-integration/test-rebuild-state/
                                demo-recover; DATABASE_URL default)
go.mod                         (pgx/v5 promoted to a direct dependency; puddle,
                                x/sync added as pgx transitive deps)
tools.go                       (dropped the pgx blank import — now a real dep)
```

Removed: `migrations/.gitkeep`, `testdata/golden/.gitkeep` (dirs now have real files).

`go.sum`: **no new hashes needed** — pgx/puddle/x/sync were already pinned in
phase 0. `go mod verify` passes; the `go` directive stays `1.22` with no
`toolchain` line (no drift).

## 4. Automated acceptance — plan §11.4, real exit codes

All run with the isolated `DATABASE_URL` (port 55434). Test binaries that link
pgx need the phase-0 `-ldflags=-linkmode=external` workaround on this host
(macOS 26 + Go 1.22 `missing LC_UUID` dyld abort); the Makefile targets apply it.

| # | Command | Exit | Key output |
|---|---|---|---|
| 1 | `docker compose -f deployments/docker-compose.yml up -d postgres` | 0 | `Container agentdock-verify-claude-postgres Running` (healthy) |
| 2 | `make migrate` | 0 | `migrate: applied 1 migration file(s): [0001_init.up.sql]` / `migrate: OK` |
| 3 | `go test -tags=integration ./internal/store/... ./internal/controller/...` | 0 | both packages `ok` |
| 4 | `go test -race ./internal/store/... ./internal/controller/...` | 0 | both packages `ok` (race clean) |
| 5 | `make test-rebuild-state` | 0 | golden + in-memory + postgres rebuild all `PASS` |
| 6 | `git diff --check` | 0 | (no output) |

Migration atomicity / empty-database evidence (plan §11.3):

- `make migrate` re-run → `applied 1 migration file(s)` again, no error (idempotent).
- `make migrate-down` → `rolled back 1 migration(s)`; `\dt` → `Did not find any
  relations` (empty DB).
- `make migrate` from that empty DB → `applied 1 migration file(s)` / `OK`
  (proves it runs from an empty database).

Schema verified in-DB (`\d events`):

```
Indexes:
  "events_pk" PRIMARY KEY, btree (run_id, seq)
  "events_run_idem_uidx" UNIQUE, btree (run_id, idempotency_key) WHERE idempotency_key IS NOT NULL
Foreign-key constraints:
  "events_run_id_fkey" FOREIGN KEY (run_id) REFERENCES runs(run_id)
```

### Full-suite regression (all packages)

| Command | Exit | Key output |
|---|---|---|
| `make test` | 0 | 5 pkgs `ok`, `cmd/doctor` + `cmd/migrate` no-test (integration excluded by default) |
| `make test-race` | 0 | all `ok`; benign `ld: warning: malformed LC_DYSYMTAB` (macOS 26 + external linkmode) |
| `make lint` | 0 | `gofmt check… / go vet… / lint: OK` |
| `go build ./...` | 0 | builds |
| `go vet ./...` | 0 | clean |
| `go mod verify` | 0 | `all modules verified` |
| `make doctor` | 0 | `summary: 6 ok, 1 warn, 0 fail` / `doctor: OK` (port 55434 OK) |
| `make demo-fake` | 0 | phase-1 sequence + pause/resume, `demo-fake: OK` (no regression) |
| `gofmt -l .` | 0 | (empty — all formatted) |

Note: plain `go test ./internal/controller/...` (no ldflags) now aborts with the
`missing LC_UUID` dyld error, because `controller_test` transitively links pgx
via the store package. This is the documented phase-0/1 macOS-linker limitation,
NOT a code defect — with `-ldflags=-linkmode=external` (as the Makefile applies)
both packages are `ok` and race-clean.

## 5. Seven consistency tests (§11.4) + Golden Trace (§11.5) — function map

| §11.4 requirement | Test function | File |
|---|---|---|
| 1. 1000 events rebuild to a consistent state | `TestPostgresThousandEventRebuild`; `TestPostgresConformance/ThousandEventRebuildConsistent`; `TestInMemoryConformance/ThousandEventRebuildConsistent` | `internal/store/pg_integration_test.go`, `internal/store/conformance_test.go` |
| 2. Database disconnect then reconnect | `TestPostgresReconnectsAfterDisconnect` | `internal/store/pg_integration_test.go` |
| 3. Failed transaction leaves no half event | `TestPostgresTransactionRollbackLeavesNoHalfEvent` | `internal/store/pg_integration_test.go` |
| 4. Two writers race, only one wins (CAS) | `TestPostgresTwoWritersOnlyOneWins` (20 rounds); `…/AppendCheckedStaleVersionConflict` | `internal/store/pg_integration_test.go`, `internal/store/conformance_test.go` |
| 5. Duplicate idempotency key → no duplicate event | `TestPostgresDuplicateIdempotencyKeyNoDuplicate` (8 concurrent); `…/IdempotencyKeyDedup` | `internal/store/pg_integration_test.go`, `internal/store/conformance_test.go` |
| 6. Checkpoint before/after rebuild field-for-field identical | `TestPostgresCheckpointRoundTripFieldByField`; `…/CheckpointRoundTrips` | `internal/store/pg_integration_test.go`, `internal/store/conformance_test.go` |
| 7. Delete in-process cache, run still completes (restart recovery) | `TestRestartRecoveryFromPostgres`; `TestReconcileIdempotentAcrossRestart` | `internal/controller/pg_integration_test.go` |
| Golden Trace: `Reduce(golden) == golden state`, field by field | `TestGoldenTrace`, `TestGoldenTraceReplayThroughStore` | `internal/store/golden_test.go` |
| Payload has no credentials (§11.3) | `TestPostgresPayloadHasNoCredentials` | `internal/store/pg_integration_test.go` |
| Both impls run the SAME interface tests | `TestInMemoryConformance` + `TestPostgresConformance` share `RunConformance` | `internal/store/conformance_test.go`, `pg_integration_test.go` |

Golden Trace data: `testdata/golden/run-success-with-repair.events.json` (8-event
log: create → attempt 1 → reason → verify-fail → attempt 2 → reason → verify-pass
→ succeed) and `…state.json` (the expected reduced `State`). The assertion
(`assertStateEqual`) compares **all 11 fields** of `State`, not just `Status`.

## 6. Restart-recovery demo (§11.6) — real output

`make demo-recover` (against the compose postgres):

```
== AgentDock Verify :: demo-recover (plan §11.6) ==
PostgreSQL is the only authoritative state; the controller is disposable.
database: postgres://agentdock:***@localhost:55434/agentdock?sslmode=disable
run id:   demo-recover-1785415216
------------------------------------------------------------
[1] start controller #1, create run, advance to a mid state
    mid state (in DB): status=Reasoning desired=Running attempt=1 verified=false
    run version in DB: 2
[2] STOP controller #1 and drop all in-process cache (simulated crash)
[3] START controller #2 (fresh, empty cache) over the SAME database
    recovered state (rebuilt from event log): status=Reasoning desired=Running attempt=1 verified=false
[4] continue the run on controller #2 (same reconcile path, no special resume)
    final state: status=Succeeded desired=Running attempt=1 verified=true
[5] event log from PostgreSQL (seq must be contiguous across the restart)
    seq 1  RunCreated
    seq 2  AttemptStarted
    seq 3  ReasoningCompleted
    seq 4  VerificationPassed
    seq 5  RunSucceeded
------------------------------------------------------------
seq contiguous: yes (1..5)   final: Succeeded
demo-recover: OK
```

This is the plan §11.6 sequence: create → mid state → stop controller → drop
cache → restart → run continues → event-log seq contiguous. The mid state and
the recovered state are identical (`Reasoning`, attempt 1), proving the recovery
came from PostgreSQL, not memory.

## 7. Data-consistency requirements (§11.3) — how each is met

| §11.3 requirement | Mechanism | Evidence |
|---|---|---|
| Event and run version in one transaction | `appendTx` inserts events + `UPDATE runs SET version` in one `BeginTx`/`Commit` | `TestPostgresTransactionRollbackLeavesNoHalfEvent` |
| Append checks expected version | `AppendChecked` asserts version under `FOR UPDATE` | `TestPostgresTwoWritersOnlyOneWins`, `…/AppendCheckedStaleVersionConflict` |
| Stale version → explicit conflict, never silent overwrite | returns `ErrVersionConflict`, writes nothing; `UPDATE … WHERE version=$old` guarded by `RowsAffected()==1` | same as above |
| Artifact registered only after digest computed | `RegisterArtifact` rejects empty digest; `artifacts.digest NOT NULL` | `…/ArtifactRequiresDigest` |
| Event payload has no model keys / env credentials | `Payload` type has no credential field; JSONB scanned for credential-shaped keys | `TestPostgresPayloadHasNoCredentials` |
| One time zone / DB time | all timestamps default to `now()` (TIMESTAMPTZ); reducer never reads time for control flow | schema; `store.go` doc |
| Migration runs from empty DB | single `BEGIN…COMMIT`; verified down→empty→up | §4 empty-database evidence |
| Migration failure leaves no half schema | whole file in one transaction (Postgres rolls back on error) | migration structure |

## 8. Known limitations (honest)

1. **macOS 26 + Go 1.22 linker workaround now also affects the controller
   tests.** Because `internal/controller`'s test binary transitively links pgx
   (via `internal/store`), plain `go test ./internal/controller/...` aborts with
   `missing LC_UUID`. Use the Makefile targets (or `-ldflags=-linkmode=external`)
   on this host. `make test-race` still prints a benign `malformed LC_DYSYMTAB`
   warning; all packages report `ok`. Local toolchain/OS interaction, not a code
   defect.
2. **CAS is optimistic, coarse-grained (whole-run version).** `AppendChecked`
   serializes writers per run via `SELECT … FOR UPDATE`. This is correct but not
   high-throughput; fine for the MVP's single-controller model. It is NOT the
   phase-3 lease/fencing mechanism.
3. **No lease / heartbeat / fencing-token takeover (by design — phase 3).** The
   `leases` table and `events.worker_id`/`fencing_token` columns exist for
   forward compatibility but are never written or enforced in phase 2. Two
   concurrent writers are arbitrated purely by version CAS, not by leases.
4. **`test-integration` / `test-rebuild-state` / `demo-recover` require a live
   compose postgres.** They are gated behind the `integration` build tag (except
   `demo-recover`, a CLI command). Default `make test` needs no database.
5. **Checkpoint is an unused optimization so far.** The store persists and
   round-trips checkpoints, and tests assert field-for-field equality, but the
   reconcile loop does not yet *load from* a checkpoint to skip replay (it always
   replays the full log, which is correct and fast enough for MVP logs). Wiring
   checkpoint-accelerated rebuild is a later optimization.
6. **The `demo-recover` mid-state is `Reasoning` (attempt 1).** The fake loop
   reaches a terminal quickly, so the demo advances exactly one reconcile before
   the simulated crash; the recovery guarantee is independent of how far the run
   progressed (also covered by `TestRestartRecoveryFromPostgres`).

## 9. Not done (intentionally out of phase-2 scope)

Worker registration, run lease, heartbeat, lease TTL, fencing token, lease-expiry
takeover, stale-worker write rejection, `ActionPlanned/Completed/Failed`, action
receipts, worker-kill chaos, cross-process pause/resume/cancel (phase 3). Docker
sandbox, Git worktree, policy, tool contracts (phase 4). Eino adapter, real
model, replay cassettes (phase 5+). Real evidence-backed verifiers (phase 6).

## 10. No real model / Eino / Docker-sandbox dependency (evidence)

- `go list -deps ./...` → no `eino`, `docker`, `sandbox`, `openai`, `anthropic`.
- `internal/store` third-party deps are only `github.com/jackc/pgx/v5` (+ its
  transitive `pgpassfile`, `pgservicefile`, `puddle/v2`).
- No lease acquisition / heartbeat / renew / takeover code exists (grep clean;
  the only `heartbeat` hit is the forward-compat `leases.heartbeat_at` column).
- Fake/Recorded modes need no credentials; phase 2 uses only `FakeReasoner`.

## 11. Gate 2 checklist (§11.7) — item by item

| Gate 2 item | Status | Evidence |
|---|---|---|
| PostgreSQL is the only authoritative state | PASS | controller holds no state; `TestRestartRecoveryFromPostgres` + `make demo-recover` rebuild everything from the DB; in-memory and PG stores run the same conformance suite |
| Process restart recovery passes | PASS | `TestRestartRecoveryFromPostgres`, `TestReconcileIdempotentAcrossRestart`, `make demo-recover` (seq contiguous 1..5, Succeeded) |
| Golden Trace passes | PASS | `TestGoldenTrace` + `TestGoldenTraceReplayThroughStore`, field-by-field over all 11 `State` fields |
| CAS conflict test passes | PASS | `TestPostgresTwoWritersOnlyOneWins` (20 rounds: exactly 1 win / 1 conflict each), `…/AppendCheckedStaleVersionConflict` |
| No dependency on a real model | PASS | §10 dependency evidence; only `FakeReasoner`; no eino/docker/model imports |

Additional: `git diff --check` exit 0; migration is atomic and runs from an empty
DB; both store implementations interchangeable; no phase-3 lease logic; port/DSN
fully isolated from the three unrelated external postgres instances.

**Gate 2: PASSED.** Phase 3 is NOT started (per instruction).
