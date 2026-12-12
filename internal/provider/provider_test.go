package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/perevozchiko/modelflip/internal/suite"
)

func init() { BackoffBase = time.Millisecond }

var tools = []ToolDef{{Name: "get_order", Description: "look up", Parameters: map[string]any{
	"type": "object", "properties": map[string]any{"order_id": map[string]any{"type": "string"}}}}}

// conversation after one tool round trip.
func history() []Message {
	return []Message{
		{Role: "user", Content: "where is A-1?"},
		{Role: "assistant", ToolCalls: []ToolCall{
			{ID: "c1", Name: "get_order", Args: map[string]any{"order_id": "A-1"}},
			{ID: "c2", Name: "get_order", Args: map[string]any{"order_id": "A-2"}},
		}},
		{Role: "tool", ToolCallID: "c1", Content: `{"status":"shipped"}`},
		{Role: "tool", ToolCallID: "c2", Content: `{"error":"not found"}`},
	}
}

func TestOpenAIWireFormat(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("auth %q", r.Header.Get("Authorization"))
		}
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &got)
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[
			{"id":"x1","type":"function","function":{"name":"get_order","arguments":"{\"order_id\":\"A-3\"}"}},
			{"id":"","type":"function","function":{"name":"get_order","arguments":{"order_id":"A-4"}}},
			{"id":"x3","type":"function","function":{"name":"get_order","arguments":"{order_id: A-5"}}]},
			"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":120,"completion_tokens":30}}`)
	}))
	defer srv.Close()
	t.Setenv("MY_KEY", "sk-test")
	p, err := New(&suite.Model{Provider: "openai", Model: "m1", BaseURL: srv.URL + "/v1/", APIKeyEnv: "MY_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	temp := 0.0
	resp, err := p.Chat(context.Background(), Request{Model: "m1", System: "be nice", Messages: history(), Tools: tools, Temperature: &temp, MaxTokens: 500, Meta: Meta{Turn: 1}})
	if err != nil {
		t.Fatal(err)
	}
	// Request shape.
	msgs := got["messages"].([]any)
	if len(msgs) != 5 || msgs[0].(map[string]any)["role"] != "system" {
		t.Fatalf("messages: %v", msgs)
	}
	asst := msgs[2].(map[string]any)
	tc := asst["tool_calls"].([]any)[0].(map[string]any)
	fn := tc["function"].(map[string]any)
	if tc["type"] != "function" || fn["arguments"] != `{"order_id":"A-1"}` {
		t.Fatalf("assistant tool call must carry arguments as a JSON string: %v", tc)
	}
	if _, has := asst["content"]; !has || asst["content"] != nil {
		t.Fatalf("assistant content should be null when only tool calls: %v", asst)
	}
	if msgs[3].(map[string]any)["tool_call_id"] != "c1" || msgs[4].(map[string]any)["role"] != "tool" {
		t.Fatalf("tool messages: %v", msgs[3:])
	}
	if got["max_tokens"] != 500.0 || got["temperature"] != 0.0 {
		t.Fatalf("params: %v %v", got["max_tokens"], got["temperature"])
	}
	tl := got["tools"].([]any)[0].(map[string]any)
	if tl["type"] != "function" || tl["function"].(map[string]any)["name"] != "get_order" {
		t.Fatalf("tools: %v", tl)
	}
	// Response parsing.
	if len(resp.ToolCalls) != 3 || resp.Usage.InputTokens != 120 || resp.Usage.OutputTokens != 30 {
		t.Fatalf("resp: %+v", resp)
	}
	if resp.ToolCalls[0].Args["order_id"] != "A-3" || resp.ToolCalls[1].Args["order_id"] != "A-4" || resp.ToolCalls[1].ID == "" {
		t.Fatalf("args: %+v", resp.ToolCalls)
	}
	if resp.ToolCalls[2].RawArgs == "" {
		t.Fatal("invalid JSON arguments must be kept raw")
	}
}

func TestOpenAINeedsKeyOnlyForOpenAI(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	if _, err := New(&suite.Model{Provider: "openai", Model: "gpt-x"}); err == nil {
		t.Fatal("api.openai.com without a key should fail early")
	}
	if _, err := New(&suite.Model{Provider: "openai", Model: "llama", BaseURL: "http://localhost:11434/v1"}); err != nil {
		t.Fatal("local server needs no key:", err)
	}
}

func TestAnthropicWireFormat(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "ak" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("bad request %s %v", r.URL.Path, r.Header)
		}
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &got)
		io.WriteString(w, `{"content":[{"type":"text","text":"Checking."},{"type":"tool_use","id":"tu1","name":"get_order","input":{"order_id":"A-9"}}],
			"stop_reason":"tool_use","usage":{"input_tokens":50,"output_tokens":12}}`)
	}))
	defer srv.Close()
	t.Setenv("ANTHROPIC_API_KEY", "ak")
	p, err := New(&suite.Model{Provider: "anthropic", Model: "claude-x", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	h := history()
	h[1].ToolCalls[1].Args = nil // tool_use must still carry input: {}
	resp, err := p.Chat(context.Background(), Request{Model: "claude-x", System: "sys", Messages: h, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	if got["system"] != "sys" || got["max_tokens"] != 4096.0 {
		t.Fatalf("top level: %v", got)
	}
	msgs := got["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("tool results must be merged into one user turn, got %d messages: %v", len(msgs), msgs)
	}
	asst := msgs[1].(map[string]any)["content"].([]any)
	if asst[1].(map[string]any)["input"] == nil {
		t.Fatalf("tool_use without input: %v", asst)
	}
	res := msgs[2].(map[string]any)
	blocks := res["content"].([]any)
	if res["role"] != "user" || len(blocks) != 2 || blocks[0].(map[string]any)["type"] != "tool_result" || blocks[1].(map[string]any)["tool_use_id"] != "c2" {
		t.Fatalf("tool results: %v", res)
	}
	tl := got["tools"].([]any)[0].(map[string]any)
	if tl["input_schema"] == nil {
		t.Fatalf("tools: %v", tl)
	}
	if resp.Content != "Checking." || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Args["order_id"] != "A-9" || resp.Usage.InputTokens != 50 {
		t.Fatalf("resp: %+v", resp)
	}
}

func TestRetries(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			w.WriteHeader(429)
		case 2:
			w.WriteHeader(503)
		default:
			io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
		}
	}))
	defer srv.Close()
	p, _ := New(&suite.Model{Provider: "openai", Model: "m", BaseURL: srv.URL})
	resp, err := p.Chat(context.Background(), Request{Model: "m"})
	if err != nil || resp.Content != "ok" || n.Load() != 3 {
		t.Fatalf("resp=%v err=%v calls=%d", resp, err, n.Load())
	}

	var bad atomic.Int32
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bad.Add(1)
		w.WriteHeader(400)
		io.WriteString(w, `{"error":"model does not support tools"}`)
	}))
	defer srv2.Close()
	p2, _ := New(&suite.Model{Provider: "openai", Model: "m", BaseURL: srv2.URL})
	_, err = p2.Chat(context.Background(), Request{Model: "m"})
	if err == nil || !strings.Contains(err.Error(), "does not support tools") || bad.Load() != 1 {
		t.Fatalf("400 must fail once with the body: err=%v calls=%d", err, bad.Load())
	}
}

func TestCache(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		time.Sleep(5 * time.Millisecond)
		io.WriteString(w, `{"choices":[{"message":{"content":"hello"}}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}))
	defer srv.Close()
	inner, _ := New(&suite.Model{Provider: "openai", Model: "m", BaseURL: srv.URL})
	c := &Cached{Inner: inner, Dir: t.TempDir(), Key: "k"}
	req := Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}, Meta: Meta{TaskID: "a", Trial: 0}}
	r1, err := c.Chat(context.Background(), req)
	if err != nil || r1.Cached || r1.LatencyMs < 5 {
		t.Fatalf("first: %+v %v", r1, err)
	}
	r2, _ := c.Chat(context.Background(), req)
	if !r2.Cached || r2.Content != "hello" || r2.LatencyMs != r1.LatencyMs || n.Load() != 1 {
		t.Fatalf("second should be a cache hit with the stored latency: %+v calls=%d", r2, n.Load())
	}
	req.Meta.Trial = 1
	if r3, _ := c.Chat(context.Background(), req); r3.Cached || n.Load() != 2 {
		t.Fatal("another trial must not share the cache entry")
	}
}

func TestMock(t *testing.T) {
	m := &suite.Model{Provider: "mock", Script: map[string][]suite.ScriptTurn{
		"t": {{Say: "a", Alt: &suite.ScriptTurn{Calls: []suite.ScriptToolCall{{Tool: "x", Args: map[string]any{"k": 1}}}}, AltOn: []int{1}}},
		"*": {{Fail: "boom"}},
	}}
	p, _ := New(m)
	r, _ := p.Chat(context.Background(), Request{Meta: Meta{TaskID: "t", Trial: 0}})
	if r.Content != "a" || len(r.ToolCalls) != 0 {
		t.Fatalf("trial 0: %+v", r)
	}
	r, _ = p.Chat(context.Background(), Request{Meta: Meta{TaskID: "t", Trial: 1}})
	if len(r.ToolCalls) != 1 || r.ToolCalls[0].Args["k"] != 1 {
		t.Fatalf("trial 1 alt: %+v", r)
	}
	if _, err := p.Chat(context.Background(), Request{Meta: Meta{TaskID: "other"}}); err == nil {
		t.Fatal("wildcard fail")
	}
	r, _ = p.Chat(context.Background(), Request{Meta: Meta{TaskID: "t", Turn: 5}})
	if !strings.Contains(r.Content, "ended") {
		t.Fatal("past script end")
	}
}
