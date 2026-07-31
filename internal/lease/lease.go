// Package lease implements worker leasing, heartbeats, TTL expiry, monotonic
// fencing tokens, and worker registration (plan §12). It is the primitive that
// guarantees a single run is driven by at most one live worker at a time, and
// that a stale worker (whose lease expired and was taken over) can be fenced
// out of the authoritative event store.
//
// Design rules mirroring the rest of the runtime:
//   - No wall clock is read inside this package. Callers inject `now` so lease
//     expiry, takeover, and heartbeat behaviour are fully deterministic and
//     testable without sleeping (plan §3.3, §10.3 "no time inside the logic").
//   - The fencing token is strictly monotonic per run across takeovers and even
//     across voluntary release, so a token can never be reused. This is what
//     makes the "old worker write rejected" guarantee sound (plan §12.4).
//
// The MemStore is the reference implementation exercised by fast unit tests and
// the deterministic chaos harness; PgStore is the durable implementation used by
// the integration/crash-window tests. Both satisfy Store, so the same behaviour
// tests can run against either.
package lease

import (
	"errors"
	"time"
)

// Sentinel errors. Callers branch on these with errors.Is.
var (
	// ErrHeld is returned by Acquire when a different worker holds a lease that
	// has not yet expired: there can be at most one valid lease (plan §12.4).
	ErrHeld = errors.New("lease: run is leased by another worker")

	// ErrLost is returned by Renew/Release when the caller no longer holds the
	// lease it claims — it expired and was taken over, or the fencing token does
	// not match. A worker that sees this must stop touching the run.
	ErrLost = errors.New("lease: not held by this worker (expired or taken over)")

	// ErrNoLease is returned by Get when no lease row exists for a run.
	ErrNoLease = errors.New("lease: no lease for run")

	// ErrFenced is the fencing-check failure: a writer presented a token older
	// than the run's current authoritative token, so its write must be rejected
	// (plan §12.2 "stale worker write rejected", §12.4). Also surfaced by the
	// event store as store.ErrFencedOut.
	ErrFenced = errors.New("lease: stale fencing token (writer has been fenced out)")
)

// Lease is a worker's time-bounded, fenced claim on a run (plan §6.2).
type Lease struct {
	RunID        string
	WorkerID     string
	FencingToken int64
	ExpiresAt    time.Time
	HeartbeatAt  time.Time
}

// Expired reports whether the lease is expired as of now. Expiry is inclusive of
// the boundary: a lease is expired the instant now reaches ExpiresAt, so a
// takeover at exactly the TTL boundary is permitted (crash window 6).
func (l Lease) Expired(now time.Time) bool {
	return !now.Before(l.ExpiresAt)
}

// Store is the lease persistence abstraction. Implementations must guarantee:
//   - at most one non-expired lease per run;
//   - a strictly increasing fencing token on every grant/takeover (never reused,
//     even after Release);
//   - Acquire by the current, non-expired holder is a heartbeat (same token,
//     refreshed expiry), not a takeover.
type Store interface {
	// Acquire grants (or takes over) the lease for runID to workerID as of now.
	//   - free or expired lease            -> granted with a NEW (higher) token;
	//   - held by workerID and not expired -> heartbeat: same token, expiry bumped;
	//   - held by another and not expired  -> ErrHeld, nothing changes.
	Acquire(runID, workerID string, now time.Time, ttl time.Duration) (Lease, error)

	// Renew extends the lease iff (workerID, fencingToken) still matches the
	// current, non-expired holder; otherwise ErrLost. Renew never changes the
	// token — it is a pure heartbeat.
	Renew(runID, workerID string, fencingToken int64, now time.Time, ttl time.Duration) (Lease, error)

	// Release voluntarily drops the lease iff held by (workerID, fencingToken).
	// The token is preserved (not reset), so the next Acquire still increments —
	// monotonicity holds across release. A mismatch is ErrLost.
	Release(runID, workerID string, fencingToken int64) error

	// Get returns the current lease row, or ErrNoLease.
	Get(runID string) (Lease, error)

	// CurrentFencingToken returns the highest token ever granted for the run
	// (0 if none). It is the authority the event store fences writes against.
	CurrentFencingToken(runID string) (int64, error)
}

// FenceCheck is the pure fencing predicate shared by every store: a writer whose
// token is older than the run's current authoritative token is stale and must be
// rejected (plan §12.2). Equal or greater passes (the live holder writes with
// exactly the current token).
func FenceCheck(current, writer int64) error {
	if writer < current {
		return ErrFenced
	}
	return nil
}
