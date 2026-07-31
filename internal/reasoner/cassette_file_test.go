package reasoner

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The committed cassette drives a full reasoning script and, replayed twice,
// yields byte-identical normalized events (plan §14.4 "same cassette replay
// produces the same normalized events").
func TestCommittedCassetteDeterministic(t *testing.T) {
	const path = "../../testdata/cassettes/fix-handler-layer-violation.json"
	c, err := LoadCassette(path)
	if err != nil {
		t.Fatalf("load cassette: %v", err)
	}
	if len(c.Steps) == 0 {
		t.Fatalf("cassette has no steps")
	}
	a := drainAll(t, NewReplay(c))
	b := drainAll(t, NewReplay(c))
	if len(a) != len(b) {
		t.Fatalf("replay event count differs: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i].Kind != b[i].Kind || a[i].TextData != b[i].TextData {
			t.Fatalf("event %d differs between replays", i)
		}
	}
}

// The cassette is provider-independent normalized data and must contain no
// credential-shaped strings (plan §14.5 "confirm the cassette has no credentials",
// §7 fault/replay hygiene preview). This scans the raw file.
func TestCommittedCassetteHasNoCredentials(t *testing.T) {
	const path = "../../testdata/cassettes/fix-handler-layer-violation.json"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cassette: %v", err)
	}
	text := string(b)
	// Common credential markers that must never appear in a committed cassette.
	forbidden := []string{"sk-", "api_key", "apikey", "authorization", "bearer", "secret", "password", "token="}
	low := strings.ToLower(text)
	for _, f := range forbidden {
		if strings.Contains(low, f) {
			t.Fatalf("cassette contains a credential-shaped marker %q", f)
		}
	}
	// No long base64/hex blobs that look like keys.
	if regexp.MustCompile(`[A-Za-z0-9_\-]{40,}`).MatchString(text) {
		t.Fatalf("cassette contains a long token-like blob")
	}
}

func drainAll(t *testing.T, r *ReplayReasoner) []StreamEvent {
	t.Helper()
	var out []StreamEvent
	for {
		ch, err := r.StreamReason(nil, RichRequest{})
		if err != nil {
			break // cassette exhausted
		}
		for ev := range ch {
			out = append(out, ev)
		}
	}
	return out
}
