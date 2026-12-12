package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/perevozchiko/modelflip/internal/suite"
)

// openAI speaks the Chat Completions API. That covers OpenAI itself and
// every compatible server: Ollama, vLLM, llama.cpp, LM Studio, OpenRouter,
// Groq, Together, DeepSeek, Mistral, Gemini's OpenAI endpoint and others.
type openAI struct {
	m       *suite.Model
	url     string
	headers map[string]string
}

func newOpenAI(m *suite.Model) (*openAI, error) {
	base := strings.TrimRight(m.BaseURL, "/")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	h := map[string]string{}
	key := apiKey(m, "OPENAI_API_KEY")
	if key != "" {
		h["Authorization"] = "Bearer " + key
	} else if strings.Contains(base, "api.openai.com") {
		env := m.APIKeyEnv
		if env == "" {
			env = "OPENAI_API_KEY"
		}
		return nil, fmt.Errorf("model %s: set %s", m.Model, env)
	}
	for k, v := range m.Headers {
		h[k] = v
	}
	return &openAI{m: m, url: base + "/chat/completions", headers: h}, nil
}

func (o *openAI) Name() string { return "openai:" + o.m.Model }

type oaFunction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type oaToolCall struct {
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	Function oaFunction `json:"function"`
}

type oaMessage struct {
	Role       string       `json:"role"`
	Content    *string      `json:"content"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
}

type oaTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description,omitempty"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

type oaRequest struct {
	Model               string      `json:"model"`
	Messages            []oaMessage `json:"messages"`
	Tools               []oaTool    `json:"tools,omitempty"`
	Temperature         *float64    `json:"temperature,omitempty"`
	MaxTokens           int         `json:"max_tokens,omitempty"`
	MaxCompletionTokens int         `json:"max_completion_tokens,omitempty"`
}

type oaResponse struct {
	Choices []struct {
		Message      oaMessage `json:"message"`
		FinishReason string    `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func strp(s string) *string { return &s }

func (o *openAI) Chat(ctx context.Context, req Request) (*Response, error) {
	out := oaRequest{Model: req.Model, Temperature: req.Temperature}
	if req.MaxTokens > 0 {
		if strings.Contains(o.url, "api.openai.com") {
			out.MaxCompletionTokens = req.MaxTokens
		} else {
			out.MaxTokens = req.MaxTokens
		}
	}
	if req.System != "" {
		out.Messages = append(out.Messages, oaMessage{Role: "system", Content: strp(req.System)})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case "tool":
			out.Messages = append(out.Messages, oaMessage{Role: "tool", Content: strp(m.Content), ToolCallID: m.ToolCallID})
		case "assistant":
			am := oaMessage{Role: "assistant"}
			if m.Content != "" || len(m.ToolCalls) == 0 {
				am.Content = strp(m.Content)
			}
			for _, tc := range m.ToolCalls {
				args := tc.RawArgs
				if args == "" {
					b, _ := json.Marshal(tc.Args)
					args = string(b)
				}
				enc, _ := json.Marshal(args)
				am.ToolCalls = append(am.ToolCalls, oaToolCall{ID: tc.ID, Type: "function",
					Function: oaFunction{Name: tc.Name, Arguments: enc}})
			}
			out.Messages = append(out.Messages, am)
		default:
			out.Messages = append(out.Messages, oaMessage{Role: m.Role, Content: strp(m.Content)})
		}
	}
	for _, t := range req.Tools {
		var ot oaTool
		ot.Type = "function"
		ot.Function.Name = t.Name
		ot.Function.Description = t.Description
		ot.Function.Parameters = t.Parameters
		out.Tools = append(out.Tools, ot)
	}
	var resp oaResponse
	if err := postJSON(ctx, o.url, o.headers, out, &resp); err != nil {
		return nil, err
	}
	if len(resp.Choices) == 0 {
		return nil, fmt.Errorf("empty response (no choices)")
	}
	c := resp.Choices[0]
	r := &Response{StopReason: c.FinishReason,
		Usage: Usage{InputTokens: resp.Usage.PromptTokens, OutputTokens: resp.Usage.CompletionTokens}}
	if c.Message.Content != nil {
		r.Content = *c.Message.Content
	}
	for i, tc := range c.Message.ToolCalls {
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("call_%d_%d", req.Meta.Turn, i)
		}
		args, raw := decodeArgs(tc.Function.Arguments)
		r.ToolCalls = append(r.ToolCalls, ToolCall{ID: id, Name: tc.Function.Name, Args: args, RawArgs: raw})
	}
	return r, nil
}

// decodeArgs accepts arguments as a JSON string (the standard) or as an
// object (some compatible servers send that).
func decodeArgs(raw json.RawMessage) (map[string]any, string) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return parseArgs(s)
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil && m != nil {
		return m, ""
	}
	return map[string]any{}, string(raw)
}
