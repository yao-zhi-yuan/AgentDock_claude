-- AgentDock Verify — down migration 0002 (phase 3). Reverses 0002_fencing.
-- All-or-nothing (single transaction), so a failure leaves no half-finished
-- schema. Down migrations run in reverse lexical order, so this undoes 0002
-- before 0001 drops the tables.

BEGIN;

DROP INDEX IF EXISTS events_worker_idx;

ALTER TABLE runs
    DROP COLUMN IF EXISTS fencing_floor;

DELETE FROM schema_migrations WHERE version = '0002_fencing';

COMMIT;
