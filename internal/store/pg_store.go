package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

// PostgresStore is the phase-2 authoritative event store (plan §11). It is the
// single source of truth: process-local objects are only caches over it, and a
// restarted process rebuilds all state by replaying this log.
//
// It satisfies FullStore, so it runs the exact same conformance suite as
// InMemoryStore. The two are interchangeable behind the Store interface, which
// is what lets the controller reconcile against PostgreSQL without any special
// "recovery" code path.
//
// Consistency guarantees (plan §11.3), all enforced in SQL:
//   - Append inserts events and bumps runs.version in ONE transaction; a failure
//     rolls the whole batch back, so a half-written event can never exist.
//   - AppendChecked additionally asserts the expected version inside that
//     transaction (optimistic concurrency): a stale writer gets
//     ErrVersionConflict and writes nothing.
//   - (run_id, seq) and (run_id, idempotency_key) are UNIQUE in the schema, so
//     the ordering and idempotency guarantees hold even under concurrency.
//   - timestamps use the database clock (now()), giving one consistent time
//     source and time zone across writers.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgres connects a pool to dsn and returns a PostgresStore. The caller owns
// Close. The schema must already be migrated (see RunMigrations / `make
// migrate`).
func NewPostgres(ctx context.Context, dsn string) (*PostgresStore, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("store: connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: ping postgres: %w", err)
	}
	return &PostgresStore{pool: pool}, nil
}

// NewPostgresFromPool wraps an existing pool (used by tests that share a pool).
func NewPostgresFromPool(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// Close releases the connection pool.
func (s *PostgresStore) Close() { s.pool.Close() }

// Pool exposes the underlying pool (tests use it to simulate a disconnect).
func (s *PostgresStore) Pool() *pgxpool.Pool { return s.pool }

// Append implements Store: idempotent-by-key append with NO version assertion.
// It delegates to the shared transactional writer with AnyVersion.
func (s *PostgresStore) Append(ctx context.Context, runID string, events []domain.Event) ([]domain.Event, error) {
	return s.appendTx(ctx, runID, AnyVersion, events)
}

// AppendChecked implements Store: CAS append. It asserts the run version equals
// expectedVersion inside the transaction, then appends. A mismatch aborts the
// whole transaction and returns ErrVersionConflict — nothing is written.
func (s *PostgresStore) AppendChecked(ctx context.Context, runID string, expectedVersion int64, events []domain.Event) ([]domain.Event, error) {
	return s.appendTx(ctx, runID, expectedVersion, events)
}

// appendTx is the single transactional append path. Event insert(s) and the
// runs.version bump commit together (plan §11.3 "Event and Run version in the
// same transaction; a failed transaction must not leave half an event").
func (s *PostgresStore) appendTx(ctx context.Context, runID string, expectedVersion int64, events []domain.Event) ([]domain.Event, error) {
	return s.appendTxFenced(ctx, runID, expectedVersion, false, 0, "", events)
}

// AppendFenced implements FencedStore (plan §12.2/§12.4): the fencing-token floor
// check, the version CAS, the append, and raising the floor all happen inside ONE
// transaction. A worker whose lease was taken over presents an old token and is
// rejected with ErrFencedOut having written nothing — even under concurrency,
// because the run row is locked FOR UPDATE for the duration.
func (s *PostgresStore) AppendFenced(ctx context.Context, runID string, expectedVersion, fencingToken int64, workerID string, events []domain.Event) ([]domain.Event, error) {
	return s.appendTxFenced(ctx, runID, expectedVersion, true, fencingToken, workerID, events)
}

// FencingFloor implements FencedStore: the run's current fencing floor (0 if the
// run is unknown or no fenced write has happened yet).
func (s *PostgresStore) FencingFloor(ctx context.Context, runID string) (int64, error) {
	var f int64
	err := s.pool.QueryRow(ctx, `SELECT fencing_floor FROM runs WHERE run_id = $1`, runID).Scan(&f)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: fencing floor: %w", err)
	}
	return f, nil
}

// RaiseFencingFloor implements FencedStore: monotonically raise the floor at
// lease-acquire/takeover time so a superseded worker is fenced out immediately
// (plan §12.4). The WHERE guard keeps it monotonic under concurrency.
func (s *PostgresStore) RaiseFencingFloor(ctx context.Context, runID string, token int64) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE runs SET fencing_floor = $2 WHERE run_id = $1 AND fencing_floor < $2`,
		runID, token)
	if err != nil {
		return fmt.Errorf("store: raise fencing floor: %w", err)
	}
	return nil
}

// appendTxFenced is the unified transactional writer. When fenced is false it is
// a plain (or CAS) append; when fenced is true it additionally enforces the
// fencing-token floor and raises it. Keeping one routine guarantees fenced and
// unfenced writes share identical seq/idempotency/version semantics.
func (s *PostgresStore) appendTxFenced(ctx context.Context, runID string, expectedVersion int64, fenced bool, fencingToken int64, workerID string, events []domain.Event) ([]domain.Event, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("store: begin tx: %w", err)
	}
	// Roll back on any early return; a no-op after a successful Commit.
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the run row (or learn it does not exist yet) so a concurrent appender
	// serializes behind us. FOR UPDATE means the second racer blocks here until
	// we commit, then sees our new version and (for CAS) conflicts.
	var curVersion int64
	err = tx.QueryRow(ctx, `SELECT version FROM runs WHERE run_id = $1 FOR UPDATE`, runID).Scan(&curVersion)
	runExists := true
	if errors.Is(err, pgx.ErrNoRows) {
		runExists = false
		curVersion = 0
	} else if err != nil {
		return nil, fmt.Errorf("store: read run version: %w", err)
	}

	// Optimistic-concurrency check (plan §11.2/§11.3). AnyVersion skips it.
	if expectedVersion != AnyVersion && expectedVersion != curVersion {
		return nil, ErrVersionConflict
	}

	// Fencing check (plan §12.2/§12.4): read the run's current floor under the
	// same row lock and reject a stale token. Skipped for unfenced writes (run
	// creation, control events use the CAS path). A new run has floor 0.
	if fenced && runExists {
		var floor int64
		if err := tx.QueryRow(ctx, `SELECT fencing_floor FROM runs WHERE run_id = $1`, runID).Scan(&floor); err != nil {
			return nil, fmt.Errorf("store: read fencing floor: %w", err)
		}
		if fencingToken < floor {
			return nil, ErrFencedOut
		}
	}

	// Filter idempotency-key duplicates already present in the log, and within
	// this batch, so the returned "appended" set matches the in-memory store.
	seen, err := s.existingKeys(ctx, tx, runID)
	if err != nil {
		return nil, err
	}

	nextSeq := curVersion + 1
	appended := make([]domain.Event, 0, len(events))
	for _, e := range events {
		if e.IdempotencyKey != "" {
			if _, dup := seen[e.IdempotencyKey]; dup {
				continue
			}
			seen[e.IdempotencyKey] = struct{}{}
		}

		// Ensure the run row exists before inserting its first event (RunCreated).
		if !runExists {
			if e.Type != domain.EventRunCreated {
				return nil, fmt.Errorf("store: first event for new run %s is %s, want RunCreated", runID, e.Type)
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO runs (run_id, scenario_id, spec_hash, version) VALUES ($1, $2, $3, 0)`,
				runID, e.Payload.ScenarioID, e.Payload.SpecHash,
			); err != nil {
				return nil, fmt.Errorf("store: insert run: %w", err)
			}
			runExists = true
		}

		e.RunID = runID
		e.Seq = int(nextSeq)
		// Stamp the writing worker/token for audit on fenced writes (plan §12.2).
		if fenced {
			e.WorkerID = workerID
			e.FencingToken = fencingToken
		}

		payload, err := json.Marshal(e.Payload)
		if err != nil {
			return nil, fmt.Errorf("store: marshal payload: %w", err)
		}
		var idem any
		if e.IdempotencyKey != "" {
			idem = e.IdempotencyKey
		} // else leave NULL so the partial unique index permits repeats

		// created_at defaults to the database clock (now()) unless the event
		// carries an explicit RFC3339 timestamp (audit/replay); the reducer never
		// reads it for control flow.
		if e.CreatedAt != "" {
			_, err = tx.Exec(ctx,
				`INSERT INTO events (run_id, seq, event_type, payload, idempotency_key,
				    causation_id, correlation_id, worker_id, fencing_token, created_at)
				 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
				runID, e.Seq, string(e.Type), payload, idem,
				e.CausationID, e.CorrelationID, e.WorkerID, e.FencingToken, e.CreatedAt)
		} else {
			_, err = tx.Exec(ctx,
				`INSERT INTO events (run_id, seq, event_type, payload, idempotency_key,
				    causation_id, correlation_id, worker_id, fencing_token)
				 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
				runID, e.Seq, string(e.Type), payload, idem,
				e.CausationID, e.CorrelationID, e.WorkerID, e.FencingToken)
		}
		if err != nil {
			// A unique-violation here (concurrent seq/idempotency race that beat the
			// row lock) is surfaced as a version conflict rather than a raw error.
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return nil, ErrVersionConflict
			}
			return nil, fmt.Errorf("store: insert event seq %d: %w", e.Seq, err)
		}

		appended = append(appended, e)
		nextSeq++
	}

	// Bump the run version by the number of events actually appended, and stamp
	// updated_at from the database clock. This is the same transaction as the
	// inserts, so version and log length can never disagree.
	if len(appended) > 0 {
		newVersion := curVersion + int64(len(appended))
		ct, err := tx.Exec(ctx,
			`UPDATE runs SET version = $2, updated_at = now() WHERE run_id = $1 AND version = $3`,
			runID, newVersion, curVersion)
		if err != nil {
			return nil, fmt.Errorf("store: bump version: %w", err)
		}
		if ct.RowsAffected() != 1 {
			// Someone changed version between our lock and update — treat as conflict.
			return nil, ErrVersionConflict
		}
	}

	// Raise the fencing floor to this writer's token on a successful fenced write
	// (only upward). Same transaction, so the floor and the events it fences move
	// together (plan §12.2).
	if fenced && len(appended) > 0 {
		if _, err := tx.Exec(ctx,
			`UPDATE runs SET fencing_floor = $2 WHERE run_id = $1 AND fencing_floor < $2`,
			runID, fencingToken); err != nil {
			return nil, fmt.Errorf("store: raise fencing floor: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("store: commit: %w", err)
	}
	return appended, nil
}

// existingKeys returns the set of non-null idempotency keys already in a run's
// log, used to dedupe within appendTx before insertion.
func (s *PostgresStore) existingKeys(ctx context.Context, tx pgx.Tx, runID string) (map[string]struct{}, error) {
	rows, err := tx.Query(ctx,
		`SELECT idempotency_key FROM events WHERE run_id = $1 AND idempotency_key IS NOT NULL`, runID)
	if err != nil {
		return nil, fmt.Errorf("store: read keys: %w", err)
	}
	defer rows.Close()
	seen := make(map[string]struct{})
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("store: scan key: %w", err)
		}
		seen[k] = struct{}{}
	}
	return seen, rows.Err()
}

// ReadRun implements Store: all events for a run in seq order.
func (s *PostgresStore) ReadRun(ctx context.Context, runID string) ([]domain.Event, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT run_id, seq, event_type, payload, COALESCE(idempotency_key, ''),
		        causation_id, correlation_id, worker_id, fencing_token,
		        to_char(created_at, 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
		   FROM events WHERE run_id = $1 ORDER BY seq ASC`, runID)
	if err != nil {
		return nil, fmt.Errorf("store: query events: %w", err)
	}
	defer rows.Close()

	var out []domain.Event
	for rows.Next() {
		var (
			e         domain.Event
			etype     string
			payload   []byte
			createdAt string
		)
		if err := rows.Scan(&e.RunID, &e.Seq, &etype, &payload, &e.IdempotencyKey,
			&e.CausationID, &e.CorrelationID, &e.WorkerID, &e.FencingToken, &createdAt); err != nil {
			return nil, fmt.Errorf("store: scan event: %w", err)
		}
		e.Type = domain.EventType(etype)
		e.CreatedAt = createdAt
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &e.Payload); err != nil {
				return nil, fmt.Errorf("store: unmarshal payload seq %d: %w", e.Seq, err)
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// RunVersion implements Store: the run's current version (0 if unknown).
func (s *PostgresStore) RunVersion(ctx context.Context, runID string) (int64, error) {
	var v int64
	err := s.pool.QueryRow(ctx, `SELECT version FROM runs WHERE run_id = $1`, runID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: run version: %w", err)
	}
	return v, nil
}

// ListRuns implements Store: known run ids, sorted deterministically by the DB.
func (s *PostgresStore) ListRuns(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT run_id FROM runs ORDER BY run_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("store: list runs: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: scan run id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SaveCheckpoint implements Checkpointer: upsert the reduced state at a seq.
func (s *PostgresStore) SaveCheckpoint(ctx context.Context, runID string, seq int64, state domain.State) error {
	b, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("store: marshal checkpoint: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO checkpoints (run_id, seq, state) VALUES ($1, $2, $3)
		 ON CONFLICT (run_id, seq) DO UPDATE SET state = EXCLUDED.state, created_at = now()`,
		runID, seq, b)
	if err != nil {
		return fmt.Errorf("store: save checkpoint: %w", err)
	}
	return nil
}

// LatestCheckpoint implements Checkpointer: the highest-seq checkpoint, or nil.
func (s *PostgresStore) LatestCheckpoint(ctx context.Context, runID string) (*Checkpoint, error) {
	var (
		seq int64
		b   []byte
	)
	err := s.pool.QueryRow(ctx,
		`SELECT seq, state FROM checkpoints WHERE run_id = $1 ORDER BY seq DESC LIMIT 1`, runID).
		Scan(&seq, &b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: latest checkpoint: %w", err)
	}
	var st domain.State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("store: unmarshal checkpoint: %w", err)
	}
	return &Checkpoint{RunID: runID, Seq: seq, State: st}, nil
}

// RecordAttempt implements ArtifactRegistry.
func (s *PostgresStore) RecordAttempt(ctx context.Context, a Attempt) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO attempts (attempt_id, run_id, number, workspace_digest, reason)
		 VALUES ($1,$2,$3,$4,$5)
		 ON CONFLICT (attempt_id) DO NOTHING`,
		a.AttemptID, a.RunID, a.Number, a.WorkspaceDigest, a.Reason)
	if err != nil {
		return fmt.Errorf("store: record attempt: %w", err)
	}
	return nil
}

// RegisterArtifact implements ArtifactRegistry. Rejects a missing digest so an
// artifact is only registered after its content digest is computed (plan §11.3).
func (s *PostgresStore) RegisterArtifact(ctx context.Context, art Artifact) error {
	if art.Digest == "" {
		return ErrArtifactNoDigest
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO artifacts (artifact_id, run_id, attempt_id, type, digest, path, size)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)
		 ON CONFLICT (artifact_id) DO NOTHING`,
		art.ArtifactID, art.RunID, art.AttemptID, art.Type, art.Digest, art.Path, art.Size)
	if err != nil {
		return fmt.Errorf("store: register artifact: %w", err)
	}
	return nil
}

// ListArtifacts implements ArtifactRegistry.
func (s *PostgresStore) ListArtifacts(ctx context.Context, runID string) ([]Artifact, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT artifact_id, run_id, attempt_id, type, digest, path, size
		   FROM artifacts WHERE run_id = $1 ORDER BY created_at ASC, artifact_id ASC`, runID)
	if err != nil {
		return nil, fmt.Errorf("store: list artifacts: %w", err)
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		var a Artifact
		if err := rows.Scan(&a.ArtifactID, &a.RunID, &a.AttemptID, &a.Type, &a.Digest, &a.Path, &a.Size); err != nil {
			return nil, fmt.Errorf("store: scan artifact: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// compile-time checks: PostgresStore is a full, interchangeable store.
var (
	_ Store            = (*PostgresStore)(nil)
	_ FullStore        = (*PostgresStore)(nil)
	_ Checkpointer     = (*PostgresStore)(nil)
	_ ArtifactRegistry = (*PostgresStore)(nil)
	_ FencedStore      = (*PostgresStore)(nil)
)
