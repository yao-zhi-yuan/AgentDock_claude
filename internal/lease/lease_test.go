package lease

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// t0 is a fixed base instant so every test is deterministic (no time.Now).
var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

const ttl = 30 * time.Second

// §12.4: at most one valid lease per run — a second worker is refused while the
// first holds a live lease.
func TestAcquireAtMostOneValidLease(t *testing.T) {
	m := NewMemStore()
	if _, err := m.Acquire("run", "A", t0, ttl); err != nil {
		t.Fatalf("A acquire: %v", err)
	}
	_, err := m.Acquire("run", "B", t0.Add(time.Second), ttl)
	if err != ErrHeld {
		t.Fatalf("B acquire while A holds: got %v, want ErrHeld", err)
	}
}

// Acquire by the current holder is a heartbeat, not a takeover: same token,
// extended expiry.
func TestAcquireByHolderIsHeartbeatNotTakeover(t *testing.T) {
	m := NewMemStore()
	a, _ := m.Acquire("run", "A", t0, ttl)
	a2, err := m.Acquire("run", "A", t0.Add(5*time.Second), ttl)
	if err != nil {
		t.Fatalf("A re-acquire: %v", err)
	}
	if a2.FencingToken != a.FencingToken {
		t.Fatalf("holder re-acquire changed token %d -> %d (should be a heartbeat)", a.FencingToken, a2.FencingToken)
	}
	if !a2.ExpiresAt.After(a.ExpiresAt) {
		t.Fatalf("holder re-acquire did not extend expiry")
	}
}

// §12.4 + crash window 6: takeover is allowed exactly at the TTL boundary, and
// the new holder gets a strictly higher token.
func TestTakeoverAfterExpiryIncrementsToken(t *testing.T) {
	m := NewMemStore()
	a, _ := m.Acquire("run", "A", t0, ttl)

	// Exactly at expiry, B may take over (Expired is boundary-inclusive).
	b, err := m.Acquire("run", "B", t0.Add(ttl), ttl)
	if err != nil {
		t.Fatalf("B takeover at boundary: %v", err)
	}
	if b.FencingToken <= a.FencingToken {
		t.Fatalf("takeover token %d not greater than previous %d", b.FencingToken, a.FencingToken)
	}
}

// §12.4: fencing token is strictly monotonic across many takeovers.
func TestFencingTokenMonotonicAcrossTakeovers(t *testing.T) {
	m := NewMemStore()
	prev := int64(0)
	now := t0
	for i := 0; i < 20; i++ {
		worker := fmt.Sprintf("w%d", i)
		l, err := m.Acquire("run", worker, now, ttl)
		if err != nil {
			t.Fatalf("acquire %d: %v", i, err)
		}
		if l.FencingToken <= prev {
			t.Fatalf("token not strictly increasing: %d after %d", l.FencingToken, prev)
		}
		prev = l.FencingToken
		now = now.Add(ttl) // let it expire so the next worker takes over
	}
}

// Monotonicity must survive a voluntary Release/re-Acquire cycle: the token is
// never rolled back or reused.
func TestReleaseThenAcquireStillIncrements(t *testing.T) {
	m := NewMemStore()
	a, _ := m.Acquire("run", "A", t0, ttl)
	if err := m.Release("run", "A", a.FencingToken); err != nil {
		t.Fatalf("release: %v", err)
	}
	b, err := m.Acquire("run", "A", t0.Add(time.Second), ttl)
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	if b.FencingToken <= a.FencingToken {
		t.Fatalf("token reused/rolled back after release: %d then %d", a.FencingToken, b.FencingToken)
	}
}

// §12.4: concurrent contenders for a free run — exactly one wins, and no two
// callers ever observe the same fencing token (the race detector guards the
// store internals; the assertion guards the invariant).
func TestConcurrentAcquireExactlyOneWinsUniqueTokens(t *testing.T) {
	m := NewMemStore()
	const n = 50
	var wg sync.WaitGroup
	wg.Add(n)

	var mu sync.Mutex
	wins := 0
	tokens := make(map[int64]int)

	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			l, err := m.Acquire("run", fmt.Sprintf("w%d", i), t0, ttl)
			if err == nil {
				mu.Lock()
				wins++
				tokens[l.FencingToken]++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()

	if wins != 1 {
		t.Fatalf("concurrent acquire on a free run: %d winners, want exactly 1", wins)
	}
	for tok, c := range tokens {
		if c != 1 {
			t.Fatalf("fencing token %d handed out %d times", tok, c)
		}
	}
}

// Renew succeeds for the live holder and fails once the lease has expired
// (the worker must re-Acquire, not silently keep going).
func TestRenewHolderThenLostAfterExpiry(t *testing.T) {
	m := NewMemStore()
	a, _ := m.Acquire("run", "A", t0, ttl)

	if _, err := m.Renew("run", "A", a.FencingToken, t0.Add(10*time.Second), ttl); err != nil {
		t.Fatalf("renew by live holder: %v", err)
	}
	// Now let it lapse well past the renewed expiry.
	if _, err := m.Renew("run", "A", a.FencingToken, t0.Add(10*time.Second).Add(2*ttl), ttl); err != ErrLost {
		t.Fatalf("renew after expiry: got %v, want ErrLost", err)
	}
}

// A stale worker (old token) that tries to renew after takeover is rejected.
func TestRenewByStaleWorkerIsLost(t *testing.T) {
	m := NewMemStore()
	a, _ := m.Acquire("run", "A", t0, ttl)
	// B takes over after expiry.
	if _, err := m.Acquire("run", "B", t0.Add(ttl), ttl); err != nil {
		t.Fatalf("B takeover: %v", err)
	}
	// A wakes up and tries to renew with its old token.
	if _, err := m.Renew("run", "A", a.FencingToken, t0.Add(ttl).Add(time.Second), ttl); err != ErrLost {
		t.Fatalf("stale renew: got %v, want ErrLost", err)
	}
}

// FenceCheck is the pure predicate the event store uses: a writer older than the
// current authoritative token is fenced out; equal or newer passes.
func TestFenceCheck(t *testing.T) {
	if err := FenceCheck(5, 4); err != ErrFenced {
		t.Fatalf("older writer: got %v, want ErrFenced", err)
	}
	if err := FenceCheck(5, 5); err != nil {
		t.Fatalf("equal writer should pass: %v", err)
	}
	if err := FenceCheck(5, 6); err != nil {
		t.Fatalf("newer writer should pass: %v", err)
	}
}

// Release by a non-holder (wrong worker or stale token) is rejected with
// ErrLost and does not drop the real holder's lease.
func TestReleaseByNonHolderIsLost(t *testing.T) {
	m := NewMemStore()
	a, _ := m.Acquire("run", "A", t0, ttl)

	if err := m.Release("run", "B", a.FencingToken); err != ErrLost {
		t.Fatalf("release by wrong worker: got %v, want ErrLost", err)
	}
	if err := m.Release("run", "A", a.FencingToken+99); err != ErrLost {
		t.Fatalf("release with stale token: got %v, want ErrLost", err)
	}
	// The real holder still holds it.
	if _, err := m.Get("run"); err != nil {
		t.Fatalf("holder lost lease after a rejected release: %v", err)
	}
	// Releasing an unknown run is ErrLost, not a panic.
	if err := m.Release("nope", "A", 1); err != ErrLost {
		t.Fatalf("release unknown run: got %v, want ErrLost", err)
	}
}

func TestCurrentFencingTokenPersistsAfterRelease(t *testing.T) {
	m := NewMemStore()
	a, _ := m.Acquire("run", "A", t0, ttl)
	_ = m.Release("run", "A", a.FencingToken)
	got, _ := m.CurrentFencingToken("run")
	if got != a.FencingToken {
		t.Fatalf("current token after release = %d, want %d", got, a.FencingToken)
	}
}
