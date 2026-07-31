package audit

import "testing"

func TestMemSinkRecordsAndCounts(t *testing.T) {
	s := NewMemSink()
	if s.Has(KindPolicyDenied) {
		t.Fatalf("empty sink should have no records")
	}
	s.Emit(Record{Kind: KindPathTraversal, RunID: "r", Tool: "repo.read", Subject: "../x"})
	s.Emit(Record{Kind: KindPolicyDenied, RunID: "r", Tool: "repo.read", Subject: "cmd/y"})
	s.Emit(Record{Kind: KindPathTraversal, RunID: "r", Tool: "repo.read", Subject: "/etc"})

	if got := s.Count(KindPathTraversal); got != 2 {
		t.Fatalf("traversal count = %d, want 2", got)
	}
	if !s.Has(KindPolicyDenied) {
		t.Fatalf("should have a policy_denied record")
	}
	recs := s.Records()
	if len(recs) != 3 {
		t.Fatalf("records = %d, want 3", len(recs))
	}
	// Records are returned in emission order.
	if recs[0].Subject != "../x" || recs[2].Subject != "/etc" {
		t.Fatalf("records out of order: %+v", recs)
	}
}

// Records() returns a copy: mutating it must not affect the sink.
func TestMemSinkRecordsIsCopy(t *testing.T) {
	s := NewMemSink()
	s.Emit(Record{Kind: KindToolRejected})
	r := s.Records()
	r[0].Kind = KindNetworkDenied
	if s.Records()[0].Kind != KindToolRejected {
		t.Fatalf("Records() must return a copy, not the backing slice")
	}
}
