-- AgentDock Verify — schema migration 0001 (phase 2, plan §11).
--
-- The event log is the authoritative state (plan §3.3). This migration creates
-- the five core tables (runs, events, attempts, artifacts, leases) plus the
-- constraints that make the log trustworthy:
--
--   * events(run_id, seq)             UNIQUE  -> gapless per-run ordering
--   * events(run_id, idempotency_key) UNIQUE  -> at-least-once + idempotent
--   * runs.version                            -> optimistic-concurrency CAS
--
-- IMPORTANT — atomic, all-or-nothing install (plan §11.3 "migration must run
-- from an empty database and must not leave a half-finished schema"). The whole
-- file runs inside ONE transaction: BEGIN ... COMMIT. If any statement fails,
-- PostgreSQL rolls the entire migration back and no partial schema remains.
--
-- The leases table and the events.fencing_token / events.worker_id columns are
-- created now for FORWARD COMPATIBILITY only. Phase 2 does NOT implement lease
-- acquisition, heartbeat, or fencing-token takeover — that is phase 3 (plan
-- §12). Nothing in phase 2 writes a lease or enforces a fencing token.

BEGIN;

-- schema_migrations records which migrations have been applied, so the runner
-- is idempotent (re-running an applied migration is a no-op, not an error).
CREATE TABLE IF NOT EXISTS schema_migrations (
    version     TEXT PRIMARY KEY,
    applied_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- runs: one row per managed run. version is the optimistic-concurrency counter
-- (plan §11.2 "Run version CAS"): every event batch bumps it by exactly the
-- number of events appended, and appenders assert the expected version so a
-- stale writer is rejected instead of silently overwriting.
CREATE TABLE IF NOT EXISTS runs (
    run_id       TEXT PRIMARY KEY,
    scenario_id  TEXT NOT NULL DEFAULT '',
    spec_hash    TEXT NOT NULL DEFAULT '',
    version      BIGINT NOT NULL DEFAULT 0,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- events: the authoritative append-only log. seq is a per-run gapless sequence
-- starting at 1. payload is JSONB (structured, queryable) and MUST NOT contain
-- model keys or environment credentials (plan §11.3). fencing_token / worker_id
-- are forward-compat columns for phase 3.
CREATE TABLE IF NOT EXISTS events (
    run_id          TEXT NOT NULL REFERENCES runs(run_id),
    seq             BIGINT NOT NULL,
    event_type      TEXT NOT NULL,
    payload         JSONB NOT NULL DEFAULT '{}'::jsonb,
    idempotency_key TEXT,
    causation_id    TEXT NOT NULL DEFAULT '',
    correlation_id  TEXT NOT NULL DEFAULT '',
    worker_id       TEXT NOT NULL DEFAULT '',   -- forward-compat (phase 3)
    fencing_token   BIGINT NOT NULL DEFAULT 0,  -- forward-compat (phase 3)
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT events_pk PRIMARY KEY (run_id, seq)
);

-- (run_id, idempotency_key) UNIQUE: appending the same idempotency key twice is
-- a no-op for the second append (plan §11.2). NULL keys are allowed to repeat
-- (a partial unique index only constrains non-null keys), matching the in-memory
-- store's "empty key is never deduped" behavior.
CREATE UNIQUE INDEX IF NOT EXISTS events_run_idem_uidx
    ON events (run_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;

-- attempts: one row per attempt of a run (plan §6.2). workspace_digest binds a
-- verification to the exact tree it ran against (used from phase 4/6).
CREATE TABLE IF NOT EXISTS attempts (
    attempt_id       TEXT PRIMARY KEY,
    run_id           TEXT NOT NULL REFERENCES runs(run_id),
    number           INT NOT NULL,
    workspace_digest TEXT NOT NULL DEFAULT '',
    reason           TEXT NOT NULL DEFAULT '',
    started_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at      TIMESTAMPTZ,
    CONSTRAINT attempts_run_number_uniq UNIQUE (run_id, number)
);

-- artifacts: registered ONLY after content is fully written and its digest
-- computed (plan §11.3). The digest column is NOT NULL, enforcing that rule at
-- the schema level — you cannot register an artifact without a digest.
CREATE TABLE IF NOT EXISTS artifacts (
    artifact_id  TEXT PRIMARY KEY,
    run_id       TEXT NOT NULL REFERENCES runs(run_id),
    attempt_id   TEXT NOT NULL DEFAULT '',
    type         TEXT NOT NULL DEFAULT '',
    digest       TEXT NOT NULL,
    path         TEXT NOT NULL DEFAULT '',
    size         BIGINT NOT NULL DEFAULT 0,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- leases: forward-compatibility for phase 3 (worker lease / fencing / takeover).
-- Phase 2 creates the table but never writes to it and never enforces it.
CREATE TABLE IF NOT EXISTS leases (
    run_id        TEXT PRIMARY KEY REFERENCES runs(run_id),
    worker_id     TEXT NOT NULL,
    fencing_token BIGINT NOT NULL,
    expires_at    TIMESTAMPTZ NOT NULL,
    heartbeat_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- checkpoints: snapshot of the reduced state at a given seq (plan §11.2). A
-- snapshot is an optimization over replaying the whole log; correctness never
-- depends on it (rebuilding from events must equal snapshot + tail).
CREATE TABLE IF NOT EXISTS checkpoints (
    run_id       TEXT NOT NULL REFERENCES runs(run_id),
    seq          BIGINT NOT NULL,
    state        JSONB NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT checkpoints_pk PRIMARY KEY (run_id, seq)
);

-- Helpful read indexes (ordering / lookups). Not correctness-critical.
CREATE INDEX IF NOT EXISTS events_run_seq_idx ON events (run_id, seq);
CREATE INDEX IF NOT EXISTS attempts_run_idx   ON attempts (run_id);
CREATE INDEX IF NOT EXISTS artifacts_run_idx  ON artifacts (run_id);

INSERT INTO schema_migrations (version)
    VALUES ('0001_init')
    ON CONFLICT (version) DO NOTHING;

COMMIT;
