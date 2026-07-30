# ADR 0002: PostgreSQL as the event store

- Status: Accepted (phase 0)
- Date: 2026-07-30
- Deciders: AgentDock Verify authors
- Related: ADR 0001, [event-model.md](../event-model.md)

## Context

ADR 0001 makes the event log authoritative. That log needs a backing store with
very specific properties, and the project explicitly forbids adding infra "for
architecture flavor" (plan §4: no Kafka, Redis, Temporal, K8s, OPA, service
registry, or separate message queue).

## Required properties

1. **Atomic append + run-version CAS in one transaction** — an event and the
   run's new `version` must commit together or not at all.
2. **Per-run ordering + gap detection** — `(run_id, seq)` unique.
3. **Idempotent append** — `(run_id, idempotency_key)` unique, so duplicate
   sends collapse to one event.
4. **Fencing enforcement** — reject appends whose `fencing_token` is below the
   run's current max.
5. **Operable and ubiquitous** — trivial local dev via one container; well
   understood recovery semantics.

## Decision

**Use PostgreSQL (via `jackc/pgx`) as the event store.** All five properties map
directly onto ordinary ACID transactions and unique constraints:

- Append event + `UPDATE runs SET version = version+1 WHERE version = $expected`
  in one transaction gives CAS; zero rows updated ⇒ explicit conflict, no silent
  overwrite.
- `UNIQUE (run_id, seq)` and `UNIQUE (run_id, idempotency_key)` are plain
  constraints.
- Fencing is a `WHERE fencing_token >= (SELECT max ...)` guard inside the same
  transaction.
- One `postgres:16-alpine` container in `deployments/docker-compose.yml`; `make
  doctor` checks the daemon, compose parse, and port 5432.

`pgx` is pinned at `v5.6.0` (a version the environment verified as pullable).

## Consequences

Positive:

- Correctness for the #1 project risk (recovery) rests on well-understood ACID
  semantics, not bespoke coordination code.
- No extra broker/coordinator; the whole stack is "Postgres + our binaries."
- Golden Trace and CAS-conflict tests are straightforward to write (phase 2).

Negative / costs:

- A single Postgres is a scaling ceiling and a single point of failure — fine
  for a single-tenant demonstration MVP, explicitly not a production HA claim.
- Very high event volume would eventually need partitioning/archival (out of
  scope).

## Why not the alternatives

- **Kafka:** no transaction with our `runs` row; needs outbox/dual-write; adds a
  broker. Wrong tool for a per-run, transactional, low-volume log (see ADR 0001).
- **Redis:** not the durable, transactional, constraint-enforcing store we need;
  also on the forbidden list.
- **SQLite:** great single-node, but concurrent multi-worker writers with row
  locking and a shared store across processes is exactly PostgreSQL's comfort
  zone; we want to demonstrate real multi-worker contention.
- **A bespoke file/WAL store:** reinventing durability and constraints; strictly
  worse than Postgres.

## Notes

Timestamps use database time in a single timezone. Migrations must run from an
empty database and must not leave a half-applied schema (enforced in phase 2).
Event payloads never store secrets.
