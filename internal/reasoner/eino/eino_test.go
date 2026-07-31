package eino

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/agentdock/agentdock-verify/internal/reasoner"
)

// fakeModel is an in-process BaseChatModel that needs no credentials/network. It
// returns a scripted stream, so the adapter's normalization is tested hermetically.
type fakeModel struct {
	chunks    []*schema.Message
	genMsg    *schema.Message
	streamErr error
}

func (m *fakeModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return m.genMsg, nil
}

func (m *fakeModel) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	if m.streamErr != nil {
		return nil, m.streamErr
	}
	sr, sw := schema.Pipe[*schema.Message](len(m.chunks) + 1)
	go func() {
		for _, c := range m.chunks {
			sw.Send(c, nil)
		}
		sw.Close()
	}()
	return sr, nil
}

// The adapter converts Eino streaming chunks into normalized events: text delta,
// tool call (with JSON arguments), usage, then finish.
func TestEinoStreamNormalization(t *testing.T) {
	idx := 0
	m := &fakeModel{chunks: []*schema.Message{
		{Role: schema.Assistant, Content: "thinking "},
		{Role: schema.Assistant, Content: "done"},
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
			Index: &idx, ID: "c1", Type: "function",
			Function: schema.FunctionCall{Name: "repo.read", Arguments: `{"path":"a.go"}`},
		}}},
		{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{
			PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15,
		}}},
	}}
	r := New(m)
	ch, err := r.StreamReason(context.Background(), reasoner.RichRequest{})
	if err != nil {
		t.Fatalf("StreamReason: %v", err)
	}

	var kinds []reasoner.EventKind
	var text string
	var toolName string
	var usage *reasoner.Usage
	for ev := range ch {
		kinds = append(kinds, ev.Kind)
		switch ev.Kind {
		case reasoner.EventTextDelta:
			text += ev.TextData
		case reasoner.EventToolCall:
			toolName = ev.ToolCall.Name
		case reasoner.EventUsage:
			usage = ev.Usage
		}
	}

	if text != "thinking done" {
		t.Fatalf("text = %q, want %q", text, "thinking done")
	}
	if toolName != "repo.read" {
		t.Fatalf("tool = %q, want repo.read", toolName)
	}
	if usage == nil || usage.TotalTokens != 15 {
		t.Fatalf("usage = %+v, want TotalTokens 15", usage)
	}
	if kinds[len(kinds)-1] != reasoner.EventFinish {
		t.Fatalf("last event = %s, want finish", kinds[len(kinds)-1])
	}
}

// A Stream() setup error is classified (transient) rather than leaking a raw SDK
// error to the runtime.
func TestEinoStreamSetupErrorClassified(t *testing.T) {
	m := &fakeModel{streamErr: errors.New("boom")}
	_, err := New(m).StreamReason(context.Background(), reasoner.RichRequest{})
	if !errors.Is(err, reasoner.ErrProviderTransient) {
		t.Fatalf("setup error: got %v, want ErrProviderTransient", err)
	}
}

// The batch Reason() normalizes a full Generate response including tool calls.
func TestEinoReasonBatch(t *testing.T) {
	m := &fakeModel{genMsg: &schema.Message{
		Role: schema.Assistant, Content: "summary",
		ToolCalls: []schema.ToolCall{{Function: schema.FunctionCall{Name: "repo.test", Arguments: "{}"}}},
	}}
	res, err := New(m).Reason(context.Background(), reasoner.Request{})
	if err != nil {
		t.Fatalf("Reason: %v", err)
	}
	if res.Summary != "summary" || len(res.ToolCalls) != 1 || res.ToolCalls[0].Name != "repo.test" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

// io.EOF from the stream is normal completion, not an error.
func TestClassifyErrorEOFisNil(t *testing.T) {
	if err := classifyError(io.EOF); err != nil {
		t.Fatalf("io.EOF should classify to nil, got %v", err)
	}
	if err := classifyError(nil); err != nil {
		t.Fatalf("nil should classify to nil, got %v", err)
	}
}
