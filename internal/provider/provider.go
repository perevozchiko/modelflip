// Package provider talks to model APIs with one small, common shape.
package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/perevozchiko/modelflip/internal/suite"
)

// Message is one entry of the conversation.
type Message struct {
	Role       string     `json:"role"` // user, assistant, tool
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolName   string     `json:"tool_name,omitempty"`
}

// ToolCall is a model's request to run a tool.
type ToolCall struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
	// RawArgs keeps the arguments as sent when they were not valid JSON.
	RawArgs string `json:"raw_args,omitempty"`
}

// ToolDef is a tool offered to the model.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Request is a provider-neutral chat request.
type Request struct {
	Model       string    `json:"model"`
	System      string    `json:"system,omitempty"`
	Messages    []Message `json:"messages"`
	Tools       []ToolDef `json:"tools,omitempty"`
	Temperature *float64  `json:"temperature,omitempty"`
	MaxTokens   int       `json:"max_tokens,omitempty"`

	// Meta is not sent to the API. The mock provider uses it, and the
	// cache key includes Trial so trials stay independent.
	Meta Meta `json:"meta"`
}

// Meta identifies where in the run a request comes from.
type Meta struct {
	TaskID string `json:"task_id"`
	Trial  int    `json:"trial"`
	Turn   int    `json:"turn"`
}

// Usage counts tokens.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// Response is a provider-neutral chat response.
type Response struct {
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	Usage      Usage      `json:"usage"`
	StopReason string     `json:"stop_reason,omitempty"`
	// LatencyMs is the time the live call took; kept in the cache so a
	// re-run still reports real latency.
	LatencyMs int64 `json:"latency_ms,omitempty"`
	// Cached is true when the response came from the local cache.
	Cached bool `json:"-"`
}

// Provider sends one chat turn.
type Provider interface {
	Chat(ctx context.Context, req Request) (*Response, error)
	Name() string
}

// New builds the provider for one side of the comparison.
func New(m *suite.Model) (Provider, error) {
	switch m.Provider {
	case "openai":
		return newOpenAI(m)
	case "anthropic":
		return newAnthropic(m)
	case "mock":
		return newMock(m), nil
	default:
		return nil, fmt.Errorf("unknown provider %q", m.Provider)
	}
}

// APIError is a non-2xx answer from a provider.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	b := e.Body
	if len(b) > 300 {
		b = b[:300] + "..."
	}
	return fmt.Sprintf("HTTP %d: %s", e.Status, b)
}

func retryable(err error) bool {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status == 429 || ae.Status == 408 || ae.Status >= 500
	}
	// Network errors are retryable; context cancellation is not.
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// httpClient is shared; tests may replace it.
var httpClient = &http.Client{Timeout: 180 * time.Second}

// MaxAttempts is the number of tries for a retryable error.
var MaxAttempts = 4

// BackoffBase is the first retry delay; tests set it low.
var BackoffBase = 1500 * time.Millisecond

func postJSON(ctx context.Context, url string, headers map[string]string, body any, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < MaxAttempts; attempt++ {
		if attempt > 0 {
			d := BackoffBase * time.Duration(1<<(attempt-1))
			d += time.Duration(rand.Int63n(int64(d/4) + 1))
			if ae, ok := lastErr.(*APIError); ok && ae.Status == 429 {
				d *= 2
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			lastErr = err
			if !retryable(err) {
				return err
			}
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if rerr != nil {
			lastErr = rerr
			continue
		}
		if resp.StatusCode/100 != 2 {
			lastErr = &APIError{Status: resp.StatusCode, Body: string(data)}
			if !retryable(lastErr) {
				return lastErr
			}
			continue
		}
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		return nil
	}
	return lastErr
}

func apiKey(m *suite.Model, fallbackEnv string) string {
	env := m.APIKeyEnv
	if env == "" {
		env = fallbackEnv
	}
	return os.Getenv(env)
}

// Cached wraps a provider with an on-disk cache so re-runs cost nothing.
type Cached struct {
	Inner Provider
	Dir   string
	// Key distinguishes providers that share a model name (base URL etc).
	Key string
}

func (c *Cached) Name() string { return c.Inner.Name() }

func (c *Cached) Chat(ctx context.Context, req Request) (*Response, error) {
	b, _ := json.Marshal(struct {
		K string
		R Request
	}{c.Key, req})
	sum := sha256.Sum256(b)
	h := hex.EncodeToString(sum[:])
	path := filepath.Join(c.Dir, h[:2], h+".json")
	if data, err := os.ReadFile(path); err == nil {
		var r Response
		if json.Unmarshal(data, &r) == nil {
			r.Cached = true
			return &r, nil
		}
	}
	start := time.Now()
	r, err := c.Inner.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	if r.LatencyMs == 0 {
		r.LatencyMs = time.Since(start).Milliseconds()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		data, _ := json.Marshal(r)
		tmp := path + ".tmp" + strconv.Itoa(rand.Int())
		if os.WriteFile(tmp, data, 0o644) == nil {
			_ = os.Rename(tmp, path)
		}
	}
	return r, nil
}

// parseArgs turns a JSON argument string into a map, keeping the raw text
// when it does not parse (a real failure mode of weaker models).
func parseArgs(s string) (map[string]any, string) {
	if s == "" {
		return map[string]any{}, ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil || m == nil {
		return map[string]any{}, s
	}
	return m, ""
}
