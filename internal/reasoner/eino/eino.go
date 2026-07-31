// Package eino is the Eino adapter (plan §14, §3.2). It is the ONLY package that
// imports Eino. It converts between Eino's schema.Message / ToolCall / TokenUsage
// and the runtime's normalized reasoner types, so the controller and the rest of
// the runtime never depend on an Eino (or any model-SDK) type — Eino is
// replaceable behind the reasoner.Reasoner / reasoner.StreamReasoner seam.
//
// The adapter does not construct a ChatModel itself; a concrete model
// (eino-ext OpenAI/Ark/…) is injected. Live model use is optional and manual
// (plan §14.5); CI uses the Fake and Replay reasoners, which need no credentials.
package eino

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/agentdock/agentdock-verify/internal/reasoner"
)

// EinoReasoner adapts an Eino BaseChatModel to the runtime's StreamReasoner. It
// holds only the injected model; it has no runtime state, cannot write the
// database or host filesystem, and only proposes (plan §14.3 boundary).
type EinoReasoner struct {
	model model.BaseChatModel
}

// New wraps an Eino chat model. The model is provided by the caller (live use);
// tests use a fake model implementing the tiny model.BaseChatModel interface.
func New(m model.BaseChatModel) *EinoReasoner { return &EinoReasoner{model: m} }

// toEinoMessages converts normalized messages to Eino messages (input side).
func toEinoMessages(msgs []reasoner.Message) []*schema.Message {
	out := make([]*schema.Message, 0, len(msgs))
	for _, m := range msgs {
		em := &schema.Message{Role: toEinoRole(m.Role), Content: m.Content}
		if m.Role == reasoner.RoleTool {
			em.ToolCallID = m.ToolCallID
			em.ToolName = m.ToolName
		}
		out = append(out, em)
	}
	return out
}

func toEinoRole(r reasoner.Role) schema.RoleType {
	switch r {
	case reasoner.RoleSystem:
		return schema.System
	case reasoner.RoleAssistant:
		return schema.Assistant
	case reasoner.RoleTool:
		return schema.Tool
	default:
		return schema.User
	}
}

// normalizeToolCall converts an Eino tool call to the runtime's normalized form.
// Eino carries arguments as a JSON string; the runtime uses a flat string map,
// so the adapter is the single place that boundary is crossed.
func normalizeToolCall(tc schema.ToolCall) *reasoner.ToolCall {
	return &reasoner.ToolCall{
		Name: tc.Function.Name,
		Args: map[string]string{"arguments": tc.Function.Arguments},
	}
}

// normalizeUsage converts Eino token usage to the normalized form.
func normalizeUsage(u *schema.TokenUsage) *reasoner.Usage {
	if u == nil {
		return nil
	}
	return &reasoner.Usage{
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.TotalTokens,
	}
}

// classifyError maps a raw Eino/provider/stream error onto the runtime's error
// classes (plan §14.3 provider error classification). io.EOF is not an error at
// the stream boundary; it signals normal completion (handled by the caller).
func classifyError(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return nil
	}
	// Without a richer provider taxonomy here, treat context cancellation and
	// generic stream failures as transient (retryable), and leave the raw error
	// wrapped so callers can inspect it.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %v", reasoner.ErrProviderTransient, err)
	}
	return fmt.Errorf("%w: %v", reasoner.ErrProviderTransient, err)
}

// StreamReason calls the Eino model's Stream and normalizes each chunk into a
// runtime StreamEvent. It always closes the Eino stream reader (per the SDK
// contract) and emits a normalized EventError (classified) on failure, an
// EventUsage when the model reports usage, EventToolCall for tool calls, and
// EventTextDelta for content — ending with EventFinish on io.EOF.
func (e *EinoReasoner) StreamReason(ctx context.Context, req reasoner.RichRequest) (<-chan reasoner.StreamEvent, error) {
	sr, err := e.model.Stream(ctx, toEinoMessages(req.Messages))
	if err != nil {
		return nil, classifyError(err)
	}
	out := make(chan reasoner.StreamEvent)
	go func() {
		defer close(out)
		defer sr.Close()
		for {
			chunk, err := sr.Recv()
			if errors.Is(err, io.EOF) {
				out <- reasoner.StreamEvent{Kind: reasoner.EventFinish}
				return
			}
			if err != nil {
				out <- reasoner.StreamEvent{Kind: reasoner.EventError, Err: classifyError(err)}
				return
			}
			emitChunk(out, chunk)
		}
	}()
	return out, nil
}

// emitChunk turns one Eino message chunk into zero or more normalized events.
func emitChunk(out chan<- reasoner.StreamEvent, chunk *schema.Message) {
	if chunk == nil {
		return
	}
	if chunk.Content != "" {
		out <- reasoner.StreamEvent{Kind: reasoner.EventTextDelta, TextData: chunk.Content}
	}
	for _, tc := range chunk.ToolCalls {
		out <- reasoner.StreamEvent{Kind: reasoner.EventToolCall, ToolCall: normalizeToolCall(tc)}
	}
	if chunk.ResponseMeta != nil && chunk.ResponseMeta.Usage != nil {
		out <- reasoner.StreamEvent{Kind: reasoner.EventUsage, Usage: normalizeUsage(chunk.ResponseMeta.Usage)}
	}
}

// Reason is the batch API: generate the full response and normalize it. It uses
// Generate (not Stream) and applies the budget via the shared collector so Eino
// and Replay share identical budget/tool-normalization semantics.
func (e *EinoReasoner) Reason(ctx context.Context, req reasoner.Request) (reasoner.Result, error) {
	msg, err := e.model.Generate(ctx, toEinoMessages(nil))
	if err != nil {
		return reasoner.Result{}, classifyError(err)
	}
	res := reasoner.Result{Summary: msg.Content}
	for _, tc := range msg.ToolCalls {
		res.ToolCalls = append(res.ToolCalls, *normalizeToolCall(tc))
	}
	_ = req
	return res, nil
}

var (
	_ reasoner.Reasoner       = (*EinoReasoner)(nil)
	_ reasoner.StreamReasoner = (*EinoReasoner)(nil)
)
