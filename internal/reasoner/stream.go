package reasoner

import (
	"context"
	"errors"
)

// This file extends the phase-1 Reasoner seam for phase 5 (plan §14.3) without
// breaking the existing minimal shape. It adds the richer request inputs (chat
// messages, failure evidence, token budget) and a normalized streaming-output
// event model, plus a StreamReasoner interface and the errors a provider maps
// onto. The concrete EinoReasoner lives in a SEPARATE adapter package
// (internal/reasoner/eino) so the controller never imports Eino types.

// Role classifies a chat message in the normalized (Eino-independent) form.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is the normalized chat message the runtime speaks. An adapter converts
// provider (Eino) messages to/from this so nothing above the adapter depends on
// a model SDK (plan §3.2, §14.3).
type Message struct {
	Role       Role
	Content    string
	ToolCallID string // for RoleTool: which tool call this responds to
	ToolName   string
}

// Evidence is one structured failure fact fed back to the reasoner for repair
// (plan §14.3 "current failure evidence"). It is the same shape the verifier
// emits in phase 6; here it is an input to reasoning.
type Evidence struct {
	Code            string
	Severity        string
	Verifier        string
	Expected        string
	Actual          string
	Location        string
	RemediationHint string
}

// Budget bounds a reasoning step (plan §14.3). Zero means "unbounded for this
// field" only where explicitly documented; MaxTokens<=0 disables the check.
type Budget struct {
	MaxTokens int
}

// RichRequest carries the full phase-5 inputs. It embeds the phase-1 Request so
// existing callers keep working; new callers set Messages/Evidence/Budget.
type RichRequest struct {
	Request
	Messages        []Message
	FailureEvidence []Evidence
	Budget          Budget
	ToolContracts   []ToolContract // available tools (name + whether it needs args)
}

// ToolContract is the minimal contract shape the reasoner is told about (the
// full contract lives in internal/tools; this is the reasoner-facing view).
type ToolContract struct {
	Name        string
	Description string
}

// Usage is normalized token accounting extracted from a provider response.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// EventKind classifies a normalized streaming output event (plan §14.3 output
// stream: text delta, tool call, usage, finish, error).
type EventKind string

const (
	EventTextDelta EventKind = "text_delta"
	EventToolCall  EventKind = "tool_call"
	EventUsage     EventKind = "usage"
	EventFinish    EventKind = "finish"
	EventError     EventKind = "error"
)

// StreamEvent is one normalized chunk of a reasoning stream. Exactly one of the
// payload fields is meaningful per Kind.
type StreamEvent struct {
	Kind     EventKind
	TextData string    // EventTextDelta
	ToolCall *ToolCall // EventToolCall
	Usage    *Usage    // EventUsage
	Err      error     // EventError
}

// Provider error classification (plan §14.3 "provider error classification").
// Adapters map raw SDK/network errors onto these so the runtime reacts
// uniformly (retry vs fail vs stop).
var (
	// ErrProviderTransient is a retryable provider/network hiccup (e.g. 503,
	// stream interrupted). The runtime may retry within budget.
	ErrProviderTransient = errors.New("reasoner: transient provider error")

	// ErrProviderInvalid is a non-retryable bad request (e.g. malformed tool
	// call, schema violation). The runtime converts it to a controlled failure.
	ErrProviderInvalid = errors.New("reasoner: invalid provider result")

	// ErrBudgetExceeded means the token budget was exhausted; the run stops
	// reasoning (plan §14.4 "token budget exceeded stops").
	ErrBudgetExceeded = errors.New("reasoner: token budget exceeded")

	// ErrStreamInterrupted is a mid-stream break that is recoverable (mapped to
	// transient by the runtime).
	ErrStreamInterrupted = errors.New("reasoner: stream interrupted")
)

// StreamReasoner is the phase-5 streaming interface. Reason (from the phase-1
// Reasoner) stays the simple batch API; StreamReason yields normalized events.
// Both must never write the database or the host filesystem (plan §14.3): they
// only propose.
type StreamReasoner interface {
	Reasoner
	StreamReason(ctx context.Context, req RichRequest) (<-chan StreamEvent, error)
}

// CollectStream drains a normalized event stream into a Result plus Usage,
// applying the token budget. It is the shared reducer both the Replay and Eino
// reasoners' batch Reason() can use, so budget enforcement and tool-call
// normalization live in one place. A mid-stream EventError is returned as the
// error (already classified by the adapter).
func CollectStream(ch <-chan StreamEvent, budget Budget) (Result, Usage, error) {
	var res Result
	var usage Usage
	for ev := range ch {
		switch ev.Kind {
		case EventTextDelta:
			res.Summary += ev.TextData
		case EventToolCall:
			if ev.ToolCall != nil {
				res.ToolCalls = append(res.ToolCalls, *ev.ToolCall)
			}
		case EventUsage:
			if ev.Usage != nil {
				usage = *ev.Usage
			}
		case EventError:
			return res, usage, ev.Err
		case EventFinish:
			// stream done
		}
		if budget.MaxTokens > 0 && usage.TotalTokens > budget.MaxTokens {
			return res, usage, ErrBudgetExceeded
		}
	}
	return res, usage, nil
}
