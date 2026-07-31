package lease

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PgStore is the durable, transactional lease Store backed by PostgreSQL (plan
// §12). It uses the `leases` table (created in migration 0001) for the current
// holder and a monotonic token counter kept in `runs.fencing_floor`-adjacent
// bookkeeping. To guarantee tokens never repeat even after a lease row is
// deleted (Release) or expires, the "highest token ever granted" is derived from
// GREATEST(existing lease token, runs.fencing_floor) and always incremented.
//
// Every mutation runs in a transaction that locks the run row FOR UPDATE, so two
// workers racing Acquire/takeover are serialized and exactly one wins.
//
// It matches MemStore's behaviour and is exercised by the same integration
// conformance assertions.
type PgStore struct {
	pool *pgxpool.Pool
}

// NewPgStore wraps a pool. The schema must already be migrated.
func NewPgStore(pool *pgxpool.Pool) *PgStore { return &PgStore{pool: pool} }

// Acquire implements Store transactionally.
func (s *PgStore) Acquire(runID, workerID string, now time.Time, ttl time.Duration) (Lease, error) {
	ctx := context.Background()
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Lease{}, fmt.Errorf("lease: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the run row so concurrent acquirers serialize (and to read the floor).
	var floor int64
	if err := tx.QueryRow(ctx, `SELECT fencing_floor FROM runs WHERE run_id = $1 FOR UPDATE`, runID).Scan(&floor); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Lease{}, fmt.Errorf("lease: unknown run %s", runID)
		}
		return Lease{}, fmt.Errorf("lease: lock run: %w", err)
	}

	// Read the current lease row, if any.
	var (
		curWorker string
		curToken  int64
		curExp    time.Time
		haveLease = true
	)
	err = tx.QueryRow(ctx,
		`SELECT worker_id, fencing_token, expires_at FROM leases WHERE run_id = $1`, runID).
		Scan(&curWorker, &curToken, &curExp)
	if errors.Is(err, pgx.ErrNoRows) {
		haveLease = false
	} else if err != nil {
		return Lease{}, fmt.Errorf("lease: read lease: %w", err)
	}

	if haveLease && now.Before(curExp) {
		if curWorker == workerID {
			// Heartbeat via Acquire: same token, extend expiry.
			newExp := now.Add(ttl)
			if _, err := tx.Exec(ctx,
				`UPDATE leases SET expires_at = $2, heartbeat_at = $3 WHERE run_id = $1`,
				runID, newExp, now); err != nil {
				return Lease{}, fmt.Errorf("lease: heartbeat: %w", err)
			}
			if err := tx.Commit(ctx); err != nil {
				return Lease{}, err
			}
			return Lease{RunID: runID, WorkerID: workerID, FencingToken: curToken, ExpiresAt: newExp, HeartbeatAt: now}, nil
		}
		return Lease{}, ErrHeld
	}

	// Free or expired: grant a strictly higher token than anything ever seen.
	prevMax := floor
	if haveLease && curToken > prevMax {
		prevMax = curToken
	}
	next := prevMax + 1
	newExp := now.Add(ttl)

	if _, err := tx.Exec(ctx,
		`INSERT INTO leases (run_id, worker_id, fencing_token, expires_at, heartbeat_at)
		 VALUES ($1,$2,$3,$4,$5)
		 ON CONFLICT (run_id) DO UPDATE SET
		     worker_id = EXCLUDED.worker_id,
		     fencing_token = EXCLUDED.fencing_token,
		     expires_at = EXCLUDED.expires_at,
		     heartbeat_at = EXCLUDED.heartbeat_at`,
		runID, workerID, next, newExp, now); err != nil {
		return Lease{}, fmt.Errorf("lease: grant: %w", err)
	}
	// Persist the granted token as the run's fencing floor in the SAME
	// transaction, so monotonicity holds even across Release (which deletes the
	// lease row): the floor is the durable "highest token ever granted" and only
	// ever rises. The event store also raises this floor on write; both use the
	// monotonic guard, so they never disagree.
	if _, err := tx.Exec(ctx,
		`UPDATE runs SET fencing_floor = $2 WHERE run_id = $1 AND fencing_floor < $2`,
		runID, next); err != nil {
		return Lease{}, fmt.Errorf("lease: raise floor on grant: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Lease{}, err
	}
	return Lease{RunID: runID, WorkerID: workerID, FencingToken: next, ExpiresAt: newExp, HeartbeatAt: now}, nil
}

// Renew implements Store.
func (s *PgStore) Renew(runID, workerID string, fencingToken int64, now time.Time, ttl time.Duration) (Lease, error) {
	ctx := context.Background()
	newExp := now.Add(ttl)
	ct, err := s.pool.Exec(ctx,
		`UPDATE leases SET expires_at = $4, heartbeat_at = $5
		   WHERE run_id = $1 AND worker_id = $2 AND fencing_token = $3 AND expires_at > $5`,
		runID, workerID, fencingToken, newExp, now)
	if err != nil {
		return Lease{}, fmt.Errorf("lease: renew: %w", err)
	}
	if ct.RowsAffected() != 1 {
		return Lease{}, ErrLost
	}
	return Lease{RunID: runID, WorkerID: workerID, FencingToken: fencingToken, ExpiresAt: newExp, HeartbeatAt: now}, nil
}

// Release implements Store. The token counter is preserved via runs.fencing_floor
// (the store raises it on write) and the lease token itself; deleting the row
// does not roll back monotonicity because Acquire uses GREATEST(floor, ...)+1.
func (s *PgStore) Release(runID, workerID string, fencingToken int64) error {
	ctx := context.Background()
	ct, err := s.pool.Exec(ctx,
		`DELETE FROM leases WHERE run_id = $1 AND worker_id = $2 AND fencing_token = $3`,
		runID, workerID, fencingToken)
	if err != nil {
		return fmt.Errorf("lease: release: %w", err)
	}
	if ct.RowsAffected() != 1 {
		return ErrLost
	}
	return nil
}

// Get implements Store.
func (s *PgStore) Get(runID string) (Lease, error) {
	ctx := context.Background()
	var l Lease
	l.RunID = runID
	err := s.pool.QueryRow(ctx,
		`SELECT worker_id, fencing_token, expires_at, heartbeat_at FROM leases WHERE run_id = $1`, runID).
		Scan(&l.WorkerID, &l.FencingToken, &l.ExpiresAt, &l.HeartbeatAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Lease{}, ErrNoLease
	}
	if err != nil {
		return Lease{}, fmt.Errorf("lease: get: %w", err)
	}
	return l, nil
}

// CurrentFencingToken implements Store: the highest token ever granted, derived
// from the persisted floor and any current lease row.
func (s *PgStore) CurrentFencingToken(runID string) (int64, error) {
	ctx := context.Background()
	var floor int64
	err := s.pool.QueryRow(ctx, `SELECT fencing_floor FROM runs WHERE run_id = $1`, runID).Scan(&floor)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("lease: current token: %w", err)
	}
	var leaseTok int64
	err = s.pool.QueryRow(ctx, `SELECT fencing_token FROM leases WHERE run_id = $1`, runID).Scan(&leaseTok)
	if err == nil && leaseTok > floor {
		floor = leaseTok
	}
	return floor, nil
}

var _ Store = (*PgStore)(nil)
