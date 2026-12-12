package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/perevozchiko/modelflip/internal/suite"
)

// anthropic speaks the Messages API.
type anthropic struct {
	m       *suite.Model
	url     string
	headers map[string]string
}

func newAnthropic(m *suite.Model) (*anthropic, error) {
	base := strings.TrimRight(m.BaseURL, "/")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	key := apiKey(m, "ANTHROPIC_API_KEY")
	if key == "" && strings.Contains(base, "api.anthropic.com") {
		env := m.APIKeyEnv
		if env == "" {
			env = "ANTHROPIC_API_KEY"
		}
		return nil, fmt.Errorf("model %s: set %s", m.Model, env)
	}
	h := map[string]string{"anthropic-version": "2023-06-01"}
	if key != "" {
		h["x-api-key"] = key
	}
	for k, v := range m.Headers {
		h[k] = v
	}
	return &anthropic{m: m, url: base + "/v1/messages", headers: h}, nil
}

func (a *anthropic) Name() string { return "anthropic:" + a.m.Model }

type anBlock struct {
	Type      string         `json:"type"`
	Text      string         `json:"text,omitempty"`
	ID        string         `json:"id,omitempty"`
	Name      string         `json:"name,omitempty"`
	Input     map[string]any `json:"input,omitempty"`
	ToolUseID string         `json:"tool_use_id,omitempty"`
	Content   string         `json:"content,omitempty"`
}

type anMessage struct {
	Role    string    `json:"role"`
	Content []anBlock `json:"content"`
}

type anTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

type anRequest struct {
	Model       string      `json:"model"`
	MaxTokens   int         `json:"max_tokens"`
	System      string      `json:"system,omitempty"`
	Messages    []anMessage `json:"messages"`
	Tools       []anTool    `json:"tools,omitempty"`
	Temperature *float64    `json:"temperature,omitempty"`
}

type anResponse struct {
	Content    []anBlock `json:"content"`
	StopReason string    `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func (a *anthropic) Chat(ctx context.Context, req Request) (*Response, error) {
	out := anRequest{Model: req.Model, MaxTokens: req.MaxTokens, System: req.System, Temperature: req.Temperature}
	if out.MaxTokens == 0 {
		out.MaxTokens = 4096
	}
	for _, m := range req.Messages {
		switch m.Role {
		case "tool":
			blk := anBlock{Type: "tool_result", ToolUseID: m.ToolCallID, Content: m.Content}
			// Consecutive tool results belong in one user turn.
			if n := len(out.Messages); n > 0 && out.Messages[n-1].Role == "user" &&
				len(out.Messages[n-1].Content) > 0 && out.Messages[n-1].Content[0].Type == "tool_result" {
				out.Messages[n-1].Content = append(out.Messages[n-1].Content, blk)
			} else {
				out.Messages = append(out.Messages, anMessage{Role: "user", Content: []anBlock{blk}})
			}
		case "assistant":
			am := anMessage{Role: "assistant"}
			if m.Content != "" {
				am.Content = append(am.Content, anBlock{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				in := tc.Args
				if in == nil {
					in = map[string]any{}
				}
				am.Content = append(am.Content, anBlock{Type: "tool_use", ID: tc.ID, Name: tc.Name, Input: in})
			}
			if len(am.Content) == 0 {
				am.Content = []anBlock{{Type: "text", Text: "(no content)"}}
			}
			out.Messages = append(out.Messages, am)
		default:
			out.Messages = append(out.Messages, anMessage{Role: "user", Content: []anBlock{{Type: "text", Text: m.Content}}})
		}
	}
	for _, t := range req.Tools {
		out.Tools = append(out.Tools, anTool{Name: t.Name, Description: t.Description, InputSchema: t.Parameters})
	}
	var resp anResponse
	if err := postJSON(ctx, a.url, a.headers, out, &resp); err != nil {
		return nil, err
	}
	r := &Response{StopReason: resp.StopReason,
		Usage: Usage{InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens}}
	var text []string
	for _, b := range resp.Content {
		switch b.Type {
		case "text":
			text = append(text, b.Text)
		case "tool_use":
			args := b.Input
			if args == nil {
				args = map[string]any{}
			}
			r.ToolCalls = append(r.ToolCalls, ToolCall{ID: b.ID, Name: b.Name, Args: args})
		}
	}
	r.Content = strings.Join(text, "\n")
	return r, nil
}

// MarshalJSON keeps "input" present (as {}) on tool_use blocks, which the
// API requires, while omitting it elsewhere.
func (b anBlock) MarshalJSON() ([]byte, error) {
	type plain anBlock
	if b.Type == "tool_use" {
		type withInput struct {
			plain
			Input map[string]any `json:"input"`
		}
		in := b.Input
		if in == nil {
			in = map[string]any{}
		}
		return json.Marshal(withInput{plain(b), in})
	}
	return json.Marshal(plain(b))
}
