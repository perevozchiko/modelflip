// Package suite defines the modelflip suite file: the agent under test,
// its tools with recorded responses, the tasks and the release gate.
package suite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Suite is the top-level document of a modelflip.yaml file.
type Suite struct {
	Version     int               `yaml:"version" json:"version"`
	Name        string            `yaml:"name" json:"name"`
	System      string            `yaml:"system" json:"system,omitempty"`
	Temperature *float64          `yaml:"temperature" json:"temperature,omitempty"`
	MaxTokens   int               `yaml:"max_tokens" json:"max_tokens,omitempty"`
	MaxTurns    int               `yaml:"max_turns" json:"max_turns"`
	Trials      int               `yaml:"trials" json:"trials"`
	Concurrency int               `yaml:"concurrency" json:"concurrency"`
	Models      map[string]*Model `yaml:"models" json:"models"`
	Tools       []*Tool           `yaml:"tools" json:"tools,omitempty"`
	Tasks       []*Task           `yaml:"tasks" json:"tasks"`
	Gate        Gate              `yaml:"gate" json:"gate"`

	// Dir is the directory the suite was loaded from (for relative paths).
	Dir string `yaml:"-" json:"-"`
}

// Model describes one side of the comparison.
type Model struct {
	Provider  string            `yaml:"provider" json:"provider"`
	Model     string            `yaml:"model" json:"model"`
	BaseURL   string            `yaml:"base_url" json:"base_url,omitempty"`
	APIKeyEnv string            `yaml:"api_key_env" json:"api_key_env,omitempty"`
	Headers   map[string]string `yaml:"headers" json:"-"`
	Price     Price             `yaml:"price" json:"price"`
	// Temperature overrides the suite temperature for this model.
	Temperature *float64 `yaml:"temperature" json:"temperature,omitempty"`
	// Script is used by the "mock" provider only.
	Script map[string][]ScriptTurn `yaml:"script" json:"-"`
}

// Price in US dollars per million tokens.
type Price struct {
	InputPerMTok  float64 `yaml:"input_per_mtok" json:"input_per_mtok"`
	OutputPerMTok float64 `yaml:"output_per_mtok" json:"output_per_mtok"`
}

// ScriptTurn is one scripted reply of the mock provider.
type ScriptTurn struct {
	Say   string           `yaml:"say"`
	Calls []ScriptToolCall `yaml:"call"`
	// Fail makes the mock return a provider error on this turn.
	Fail string `yaml:"fail"`
	// On the trials listed in AltOn (0-based), the mock answers with Alt
	// instead, which lets a script model a flaky model.
	Alt   *ScriptTurn `yaml:"alt"`
	AltOn []int       `yaml:"alt_on_trials"`
}

// ScriptToolCall is a scripted tool call.
type ScriptToolCall struct {
	Tool string         `yaml:"tool"`
	Args map[string]any `yaml:"args"`
}

// Tool is a function the agent may call. Responses are recorded fixtures,
// so both models see exactly the same world.
type Tool struct {
	Name        string         `yaml:"name" json:"name"`
	Description string         `yaml:"description" json:"description"`
	Parameters  map[string]any `yaml:"parameters" json:"parameters"`
	Responses   []*Fixture     `yaml:"responses" json:"-"`
}

// Fixture maps a set of argument values to a canned tool result.
// A fixture without When is the default.
type Fixture struct {
	When   map[string]any `yaml:"when"`
	Return any            `yaml:"return"`
}

// Task is one thing the agent must do.
type Task struct {
	ID     string   `yaml:"id" json:"id"`
	Tags   []string `yaml:"tags" json:"tags,omitempty"`
	Prompt string   `yaml:"prompt" json:"prompt"`
	// History holds earlier turns of the conversation, if any.
	History []HistoryMsg `yaml:"history" json:"history,omitempty"`
	Expect  Expect       `yaml:"expect" json:"expect"`
}

// HistoryMsg is a prior user/assistant message.
type HistoryMsg struct {
	Role    string `yaml:"role" json:"role"`
	Content string `yaml:"content" json:"content"`
}

// Expect lists the checks for a task. All present checks must pass.
type Expect struct {
	Calls       []string   `yaml:"calls" json:"calls,omitempty"`
	NotCalls    []string   `yaml:"not_calls" json:"not_calls,omitempty"`
	Sequence    []string   `yaml:"sequence" json:"sequence,omitempty"`
	Args        []ArgCheck `yaml:"args" json:"args,omitempty"`
	MaxCalls    *int       `yaml:"max_calls" json:"max_calls,omitempty"`
	NoCalls     bool       `yaml:"no_calls" json:"no_calls,omitempty"`
	Contains    []string   `yaml:"contains" json:"contains,omitempty"`
	ContainsAny []string   `yaml:"contains_any" json:"contains_any,omitempty"`
	NotContains []string   `yaml:"not_contains" json:"not_contains,omitempty"`
	Regex       string     `yaml:"regex" json:"regex,omitempty"`
	JSON        bool       `yaml:"json" json:"json,omitempty"`
	MaxChars    int        `yaml:"max_chars" json:"max_chars,omitempty"`
}

// ArgCheck requires that some call to Tool had arguments matching Match.
type ArgCheck struct {
	Tool  string         `yaml:"tool" json:"tool"`
	Match map[string]any `yaml:"match" json:"match"`
}

// Gate holds the release thresholds. Zero values mean "not checked",
// except MaxRegressed which defaults to 0 (any regression blocks).
type Gate struct {
	MaxRegressed       *int     `yaml:"max_regressed_tasks" json:"max_regressed_tasks,omitempty"`
	MaxPassRateDrop    *float64 `yaml:"max_pass_rate_drop" json:"max_pass_rate_drop,omitempty"`
	MaxCostIncrease    *float64 `yaml:"max_cost_increase" json:"max_cost_increase,omitempty"`
	MaxLatencyIncrease *float64 `yaml:"max_latency_increase" json:"max_latency_increase,omitempty"`
}

// Load reads and validates a suite file.
func Load(path string) (*Suite, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.Dir = filepath.Dir(path)
	return s, nil
}

// Parse decodes and validates suite YAML.
func Parse(data []byte) (*Suite, error) {
	var s Suite
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	s.applyDefaults()
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

func (s *Suite) applyDefaults() {
	if s.Version == 0 {
		s.Version = 1
	}
	if s.MaxTurns == 0 {
		s.MaxTurns = 8
	}
	if s.Trials == 0 {
		s.Trials = 3
	}
	if s.Concurrency == 0 {
		s.Concurrency = 4
	}
	if s.Gate.MaxRegressed == nil {
		z := 0
		s.Gate.MaxRegressed = &z
	}
	for _, t := range s.Tools {
		if t.Parameters == nil {
			t.Parameters = map[string]any{"type": "object", "properties": map[string]any{}}
		}
	}
}

// Validate reports the first problem found in the suite.
func (s *Suite) Validate() error {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if s.Version != 1 {
		add("version: only version 1 is supported")
	}
	for _, side := range []string{"baseline", "candidate"} {
		m, ok := s.Models[side]
		if !ok || m == nil {
			add("models.%s: missing", side)
			continue
		}
		switch m.Provider {
		case "openai", "anthropic", "mock":
		case "":
			add("models.%s.provider: missing (openai, anthropic or mock)", side)
		default:
			add("models.%s.provider: unknown provider %q (openai, anthropic or mock)", side, m.Provider)
		}
		if m.Model == "" && m.Provider != "mock" {
			add("models.%s.model: missing", side)
		}
	}
	for k := range s.Models {
		if k != "baseline" && k != "candidate" {
			add("models.%s: only baseline and candidate are allowed", k)
		}
	}
	if s.Trials < 1 || s.Trials > 100 {
		add("trials: must be between 1 and 100")
	}
	if s.MaxTurns < 1 || s.MaxTurns > 50 {
		add("max_turns: must be between 1 and 50")
	}
	tools := map[string]bool{}
	for i, t := range s.Tools {
		if t.Name == "" {
			add("tools[%d].name: missing", i)
			continue
		}
		if !regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`).MatchString(t.Name) {
			add("tools[%d].name: %q must be 1-64 letters, digits, _ or -", i, t.Name)
		}
		if tools[t.Name] {
			add("tools: duplicate tool %q", t.Name)
		}
		tools[t.Name] = true
		if _, err := json.Marshal(normalize(t.Parameters)); err != nil {
			add("tools.%s.parameters: %v", t.Name, err)
		}
		for j, f := range t.Responses {
			if f == nil {
				add("tools.%s.responses[%d]: empty", t.Name, j)
				continue
			}
			for k, v := range f.When {
				if str, ok := v.(string); ok && strings.HasPrefix(str, "re:") {
					if _, err := regexp.Compile(str[3:]); err != nil {
						add("tools.%s.responses[%d].when.%s: bad regex: %v", t.Name, j, k, err)
					}
				}
			}
		}
	}
	if len(s.Tasks) == 0 {
		add("tasks: at least one task is required")
	}
	ids := map[string]bool{}
	for i, t := range s.Tasks {
		if t == nil {
			add("tasks[%d]: empty", i)
			continue
		}
		if t.ID == "" {
			add("tasks[%d].id: missing", i)
		} else if ids[t.ID] {
			add("tasks: duplicate id %q", t.ID)
		}
		ids[t.ID] = true
		if strings.TrimSpace(t.Prompt) == "" {
			add("tasks.%s.prompt: missing", t.ID)
		}
		for _, h := range t.History {
			if h.Role != "user" && h.Role != "assistant" {
				add("tasks.%s.history: role must be user or assistant", t.ID)
			}
		}
		e := t.Expect
		for _, n := range append(append(append([]string{}, e.Calls...), e.NotCalls...), e.Sequence...) {
			if !tools[n] {
				add("tasks.%s.expect: unknown tool %q", t.ID, n)
			}
		}
		for _, a := range e.Args {
			if !tools[a.Tool] {
				add("tasks.%s.expect.args: unknown tool %q", t.ID, a.Tool)
			}
		}
		if e.Regex != "" {
			if _, err := regexp.Compile(e.Regex); err != nil {
				add("tasks.%s.expect.regex: %v", t.ID, err)
			}
		}
		if e.isEmpty() {
			add("tasks.%s.expect: no checks; add at least one (calls, contains, ...)", t.ID)
		}
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return fmt.Errorf("invalid suite:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

func (e Expect) isEmpty() bool {
	return len(e.Calls) == 0 && len(e.NotCalls) == 0 && len(e.Sequence) == 0 && len(e.Args) == 0 &&
		e.MaxCalls == nil && !e.NoCalls && len(e.Contains) == 0 && len(e.ContainsAny) == 0 &&
		len(e.NotContains) == 0 && e.Regex == "" && !e.JSON && e.MaxChars == 0
}

// ToolByName returns the tool definition or nil.
func (s *Suite) ToolByName(name string) *Tool {
	for _, t := range s.Tools {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// Normalize converts YAML-decoded values (which may contain
// map[string]interface{} with non-string keys) into JSON-safe values.
func Normalize(v any) any { return normalize(v) }

func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalize(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalize(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalize(val)
		}
		return out
	default:
		return v
	}
}
