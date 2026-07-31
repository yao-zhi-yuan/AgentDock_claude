package reasoner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
)

// ReplayReasoner replays a recorded cassette of normalized stream events, so a
// full run can be reproduced with NO model and NO network (plan §14.2/§14.4
// "Fake and Replay modes need no model credentials"; §2.1 "Recorded Mode can
// fully demo without model credentials"). It is deterministic: the same cassette
// always yields the same normalized events, which is what makes execution replay
// and the CI demo reproducible.
//
// A cassette is a list of steps keyed by attempt; each step is the ordered list
// of normalized StreamEvents the model "produced" for that reasoning call. This
// keeps the recorded artifact provider-independent — it stores our normalized
// events, not raw Eino/OpenAI payloads — and therefore cannot leak credentials.
type ReplayReasoner struct {
	cassette Cassette
	// cursor tracks how many Reason calls have happened, so successive attempts
	// replay successive steps deterministically.
	cursor int
}

// Cassette is the recorded, provider-independent script for a run.
type Cassette struct {
	// Name identifies the scenario (for audit/demo only).
	Name string `json:"name"`
	// Steps are replayed in order, one per Reason/StreamReason call.
	Steps []CassetteStep `json:"steps"`
}

// CassetteStep is one reasoning call's worth of normalized events.
type CassetteStep struct {
	Events []RecordedEvent `json:"events"`
}

// RecordedEvent is a JSON-friendly StreamEvent (errors are stored as a code so
// the cassette stays pure data and never embeds a Go error value or secret).
type RecordedEvent struct {
	Kind     EventKind         `json:"kind"`
	Text     string            `json:"text,omitempty"`
	ToolName string            `json:"tool_name,omitempty"`
	ToolArgs map[string]string `json:"tool_args,omitempty"`
	Usage    *Usage            `json:"usage,omitempty"`
	ErrCode  string            `json:"err_code,omitempty"` // maps to a classified error
}

// LoadCassette reads a cassette JSON file. It never contains credentials by
// construction (only normalized events); a scan step in phase 7 asserts this.
func LoadCassette(path string) (Cassette, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Cassette{}, fmt.Errorf("reasoner: read cassette: %w", err)
	}
	var c Cassette
	if err := json.Unmarshal(b, &c); err != nil {
		return Cassette{}, fmt.Errorf("reasoner: parse cassette: %w", err)
	}
	return c, nil
}

// NewReplay builds a ReplayReasoner over a cassette.
func NewReplay(c Cassette) *ReplayReasoner { return &ReplayReasoner{cassette: c} }

// toStreamEvent converts a recorded event to a live normalized event, mapping an
// err_code back to the classified sentinel error.
func (r RecordedEvent) toStreamEvent() StreamEvent {
	switch r.Kind {
	case EventTextDelta:
		return StreamEvent{Kind: EventTextDelta, TextData: r.Text}
	case EventToolCall:
		return StreamEvent{Kind: EventToolCall, ToolCall: &ToolCall{Name: r.ToolName, Args: r.ToolArgs}}
	case EventUsage:
		return StreamEvent{Kind: EventUsage, Usage: r.Usage}
	case EventError:
		return StreamEvent{Kind: EventError, Err: errFromCode(r.ErrCode)}
	default:
		return StreamEvent{Kind: EventFinish}
	}
}

func errFromCode(code string) error {
	switch code {
	case "transient":
		return ErrProviderTransient
	case "invalid":
		return ErrProviderInvalid
	case "interrupted":
		return ErrStreamInterrupted
	default:
		return fmt.Errorf("%w: %s", ErrProviderInvalid, code)
	}
}

// StreamReason replays the next cassette step as a normalized event channel.
func (r *ReplayReasoner) StreamReason(_ context.Context, _ RichRequest) (<-chan StreamEvent, error) {
	if r.cursor >= len(r.cassette.Steps) {
		return nil, fmt.Errorf("%w: cassette %q exhausted at step %d", ErrProviderInvalid, r.cassette.Name, r.cursor)
	}
	step := r.cassette.Steps[r.cursor]
	r.cursor++

	ch := make(chan StreamEvent, len(step.Events)+1)
	for _, re := range step.Events {
		ch <- re.toStreamEvent()
	}
	close(ch)
	return ch, nil
}

// Reason drains the next cassette step into a Result (batch API). Budget is
// applied via CollectStream. A recorded EventError surfaces as a classified
// error, exactly as a live provider error would — so replay exercises the same
// error paths as production.
func (r *ReplayReasoner) Reason(ctx context.Context, req Request) (Result, error) {
	ch, err := r.StreamReason(ctx, RichRequest{Request: req})
	if err != nil {
		return Result{}, err
	}
	res, _, err := CollectStream(ch, Budget{})
	return res, err
}

var (
	_ Reasoner       = (*ReplayReasoner)(nil)
	_ StreamReasoner = (*ReplayReasoner)(nil)
)
