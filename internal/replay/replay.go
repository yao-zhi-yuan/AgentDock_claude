// Package replay provides event replay, execution replay, and divergence
// detection (plan §16.2). Two distinct notions (plan §9.3 "Event Replay vs
// Execution Replay"):
//
//   - Event Replay: re-reduce a run's persisted event log into state. This never
//     calls a model or a tool — it is a pure fold over durable facts, and is the
//     mechanism crash recovery already uses. Given the same events it always
//     yields the same state.
//   - Execution Replay: re-run a scenario using recorded model/tool cassettes
//     instead of live providers, so no real model or tool is invoked. Because the
//     cassette is deterministic, the produced event stream should match the
//     original; if it does not, that is a Divergence, which this package detects
//     and localizes.
package replay

import (
	"fmt"

	"github.com/agentdock/agentdock-verify/internal/domain"
)

// EventReplay re-reduces an event log into state — a pure fold, no model/tool
// (plan §16.5 "Replay does not call the real model and real tools"). It is a thin
// wrapper over domain.Reduce that names the operation for callers/telemetry.
func EventReplay(events []domain.Event) (domain.State, error) {
	return domain.Reduce(events)
}

// Divergence describes the first point at which a replayed event stream differs
// from the recorded/expected one (plan §16.5 "replay inconsistency produces a
// clear divergence"). Index is the 0-based position; Field names what differed.
type Divergence struct {
	Index    int
	Field    string
	Expected string
	Actual   string
}

func (d Divergence) String() string {
	return fmt.Sprintf("divergence at event %d: %s expected %q, got %q", d.Index, d.Field, d.Expected, d.Actual)
}

// CompareEventStreams compares an expected (golden/recorded) event sequence with
// a replayed one and returns the FIRST divergence, or nil if they match on the
// replay-relevant fields (type, seq, and the payload fields the reducer reads).
// It deliberately ignores non-deterministic/audit-only fields (created_at,
// worker_id, fencing_token) so a legitimate replay is not falsely flagged.
func CompareEventStreams(expected, actual []domain.Event) *Divergence {
	n := len(expected)
	if len(actual) < n {
		n = len(actual)
	}
	for i := 0; i < n; i++ {
		e, a := expected[i], actual[i]
		if e.Type != a.Type {
			return &Divergence{Index: i, Field: "event_type", Expected: string(e.Type), Actual: string(a.Type)}
		}
		if e.Seq != a.Seq {
			return &Divergence{Index: i, Field: "seq", Expected: itoa(e.Seq), Actual: itoa(a.Seq)}
		}
		if e.Payload.Reason != a.Payload.Reason {
			return &Divergence{Index: i, Field: "payload.reason", Expected: e.Payload.Reason, Actual: a.Payload.Reason}
		}
		if e.Payload.WorkspaceDigest != a.Payload.WorkspaceDigest {
			return &Divergence{Index: i, Field: "payload.workspace_digest", Expected: e.Payload.WorkspaceDigest, Actual: a.Payload.WorkspaceDigest}
		}
	}
	// Length mismatch after the common prefix is itself a divergence.
	if len(expected) != len(actual) {
		return &Divergence{
			Index:    n,
			Field:    "length",
			Expected: itoa(len(expected)),
			Actual:   itoa(len(actual)),
		}
	}
	return nil
}

func itoa(n int) string { return fmt.Sprintf("%d", n) }
