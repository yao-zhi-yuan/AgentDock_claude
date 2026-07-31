-- AgentDock Verify — schema migration 0002 (phase 3, plan §12).
--
-- Adds the durable fencing-token floor to each run. A worker appends events
-- under a fencing token (granted by the lease); the store rejects any token
-- below runs.fencing_floor with store.ErrFencedOut and raises the floor to the
-- token of a successful fenced write, all inside the append transaction. This is
-- what stops an old worker whose lease was taken over from ever writing to the
-- log (plan §12.2/§12.4 "stale worker write rejected").
--
-- Forward-compatible and idempotent: ADD COLUMN IF NOT EXISTS defaults existing
-- rows to 0 (no fencing yet), and the whole file is one transaction so a failure
-- leaves no half-finished schema (plan §11.3).

BEGIN;

ALTER TABLE runs
    ADD COLUMN IF NOT EXISTS fencing_floor BIGINT NOT NULL DEFAULT 0;

-- Audit lookups by worker (recovery-matrix / demos inspect who wrote what).
CREATE INDEX IF NOT EXISTS events_worker_idx ON events (run_id, worker_id);

INSERT INTO schema_migrations (version)
    VALUES ('0002_fencing')
    ON CONFLICT (version) DO NOTHING;

COMMIT;
