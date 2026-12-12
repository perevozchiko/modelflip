package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/perevozchiko/modelflip/internal/suite"
)

// mock answers from a script in the suite file. It costs nothing and is
// fully deterministic, which makes it right for demos and for testing
// suites before spending money on real models.
type mock struct{ m *suite.Model }

func newMock(m *suite.Model) *mock { return &mock{m: m} }

func (k *mock) Name() string { return "mock:" + k.m.Model }

func (k *mock) Chat(ctx context.Context, req Request) (*Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	turns, ok := k.m.Script[req.Meta.TaskID]
	if !ok {
		turns = k.m.Script["*"]
	}
	in := estimateTokens(req)
	if req.Meta.Turn >= len(turns) {
		return &Response{Content: "(mock script ended)", StopReason: "stop",
			Usage: Usage{InputTokens: in, OutputTokens: 4}}, nil
	}
	t := turns[req.Meta.Turn]
	if t.Alt != nil && slices.Contains(t.AltOn, req.Meta.Trial) {
		t = *t.Alt
	}
	if t.Fail != "" {
		return nil, errors.New(t.Fail)
	}
	r := &Response{Content: t.Say, StopReason: "stop"}
	for i, c := range t.Calls {
		args := map[string]any{}
		if c.Args != nil {
			args = suite.Normalize(c.Args).(map[string]any)
		}
		r.ToolCalls = append(r.ToolCalls, ToolCall{ID: fmt.Sprintf("mock_%d_%d", req.Meta.Turn, i), Name: c.Tool, Args: args})
		r.StopReason = "tool_calls"
	}
	out := len(t.Say)/4 + 1
	for _, c := range r.ToolCalls {
		b, _ := json.Marshal(c.Args)
		out += len(b)/4 + 5
	}
	r.Usage = Usage{InputTokens: in, OutputTokens: out}
	return r, nil
}

func estimateTokens(req Request) int {
	b, _ := json.Marshal(req.Messages)
	t, _ := json.Marshal(req.Tools)
	return (len(req.System)+len(b)+len(t))/4 + 1
}
