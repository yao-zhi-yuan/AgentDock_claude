package lease

import (
	"sync"
	"time"
)

// MemStore is a goroutine-safe, in-process lease Store. It is the reference
// implementation: the deterministic unit tests and the fast chaos harness run
// against it, and PgStore must match its behaviour.
//
// It tracks, per run, the current lease (if any) and the highest fencing token
// ever granted. The token counter only ever increases — it is never reset by
// Release or expiry — so a token can never be handed out twice (plan §12.2).
type MemStore struct {
	mu     sync.Mutex
	leases map[string]Lease
	// maxToken is the highest token ever granted per run, retained even when the
	// lease is free/expired so the next grant is strictly greater.
	maxToken map[string]int64
}

// NewMemStore returns an empty in-memory lease store.
func NewMemStore() *MemStore {
	return &MemStore{
		leases:   make(map[string]Lease),
		maxToken: make(map[string]int64),
	}
}

// Acquire implements Store.
func (m *MemStore) Acquire(runID, workerID string, now time.Time, ttl time.Duration) (Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, ok := m.leases[runID]
	if ok && !cur.Expired(now) {
		if cur.WorkerID == workerID {
			// Heartbeat via Acquire: same token, refreshed expiry.
			cur.ExpiresAt = now.Add(ttl)
			cur.HeartbeatAt = now
			m.leases[runID] = cur
			return cur, nil
		}
		// A different worker holds a live lease.
		return Lease{}, ErrHeld
	}

	// Free or expired: grant with a strictly higher token (takeover, or first
	// grant). maxToken is monotonic and independent of the current lease row.
	next := m.maxToken[runID] + 1
	m.maxToken[runID] = next
	l := Lease{
		RunID:        runID,
		WorkerID:     workerID,
		FencingToken: next,
		ExpiresAt:    now.Add(ttl),
		HeartbeatAt:  now,
	}
	m.leases[runID] = l
	return l, nil
}

// Renew implements Store.
func (m *MemStore) Renew(runID, workerID string, fencingToken int64, now time.Time, ttl time.Duration) (Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, ok := m.leases[runID]
	if !ok {
		return Lease{}, ErrLost
	}
	// The holder must still match AND the lease must not have expired: a worker
	// that slept past its TTL has lost the lease even if nobody took over yet, so
	// it must re-Acquire (and get fenced if someone else did take over).
	if cur.WorkerID != workerID || cur.FencingToken != fencingToken || cur.Expired(now) {
		return Lease{}, ErrLost
	}
	cur.ExpiresAt = now.Add(ttl)
	cur.HeartbeatAt = now
	m.leases[runID] = cur
	return cur, nil
}

// Release implements Store. The token counter is intentionally NOT rolled back,
// so monotonicity survives a release/re-acquire cycle.
func (m *MemStore) Release(runID, workerID string, fencingToken int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, ok := m.leases[runID]
	if !ok {
		return ErrLost
	}
	if cur.WorkerID != workerID || cur.FencingToken != fencingToken {
		return ErrLost
	}
	delete(m.leases, runID)
	return nil
}

// Get implements Store.
func (m *MemStore) Get(runID string) (Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.leases[runID]
	if !ok {
		return Lease{}, ErrNoLease
	}
	return cur, nil
}

// CurrentFencingToken implements Store.
func (m *MemStore) CurrentFencingToken(runID string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.maxToken[runID], nil
}

var _ Store = (*MemStore)(nil)
