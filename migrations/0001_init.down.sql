-- AgentDock Verify — down migration 0001 (phase 2, plan §11).
--
-- Drops everything 0001_init.up.sql created, in reverse dependency order, inside
-- one transaction so a rollback is also all-or-nothing. Used by
-- `make migrate-down` and by integration tests that want a clean slate.

BEGIN;

DROP TABLE IF EXISTS checkpoints;
DROP TABLE IF EXISTS leases;
DROP TABLE IF EXISTS artifacts;
DROP TABLE IF EXISTS attempts;
DROP TABLE IF EXISTS events;
DROP TABLE IF EXISTS runs;
DROP TABLE IF EXISTS schema_migrations;

COMMIT;
