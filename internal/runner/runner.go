// Package runner plays every task through the agent loop on both models.
package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/perevozchiko/modelflip/internal/provider"
	"github.com/perevozchiko/modelflip/internal/suite"
)

// Sides in the order they are reported.
var Sides = []string{"baseline", "candidate"}

// Run is everything one comparison produced. It is saved as JSON so a
// report can be rebuilt, and so a baseline can be reused later.
type Run struct {
	Tool       string                 `json:"tool"`
	Version    string                 `json:"version"`
	StartedAt  time.Time              `json:"started_at"`
	FinishedAt time.Time              `json:"finished_at"`
	Suite      string                 `json:"suite"`
	SuiteHash  string                 `json:"suite_hash"`
	Trials     int                    `json:"trials"`
	Tasks      []TaskInfo             `json:"tasks"`
	Sides      map[string]*SideResult `json:"sides"`
}

// TaskInfo describes a task in the run.
type TaskInfo struct {
	ID     string       `json:"id"`
	Tags   []string     `json:"tags,omitempty"`
	Prompt string       `json:"prompt"`
	Expect suite.Expect `json:"expect"`
}

// SideResult holds one model's trials.
type SideResult struct {
	Provider string              `json:"provider"`
	Model    string              `json:"model"`
	Price    suite.Price         `json:"price"`
	Reused   string              `json:"reused_from,omitempty"`
	Tasks    map[string][]*Trial `json:"tasks"`
}

// Trial is one play-through of one task.
type Trial struct {
	Index     int            `json:"index"`
	Pass      bool           `json:"pass"`
	Finished  bool           `json:"finished"`
	Error     string         `json:"error,omitempty"`
	Turns     int            `json:"turns"`
	Calls     []CallRecord   `json:"calls"`
	Final     string         `json:"final"`
	Checks    []CheckResult  `json:"checks"`
	Usage     provider.Usage `json:"usage"`
	CostUSD   float64        `json:"cost_usd"`
	LatencyMs int64          `json:"latency_ms"`
	Cached    bool           `json:"cached,omitempty"`
}

// CallRecord is one tool call the model made.
type CallRecord struct {
	Turn    int            `json:"turn"`
	Name    string         `json:"name"`
	Args    map[string]any `json:"args"`
	RawArgs string         `json:"raw_args,omitempty"`
	Result  string         `json:"result"`
	Fixture string         `json:"fixture"`
}

// Options control a run.
type Options struct {
	CacheDir string // empty disables the cache
	Version  string
	// Only runs these sides; the others come from Reuse.
	Only []string
	// Reuse supplies results for sides that are not run.
	Reuse *Run
	// Progress is called after every finished trial.
	Progress func(done, total int)
	// Providers overrides provider construction (tests).
	Providers map[string]provider.Provider
}

// Execute runs the suite.
func Execute(ctx context.Context, s *suite.Suite, opt Options) (*Run, error) {
	run := &Run{Tool: "modelflip", Version: opt.Version, StartedAt: time.Now().UTC(),
		Suite: s.Name, SuiteHash: Hash(s), Trials: s.Trials, Sides: map[string]*SideResult{}}
	for _, t := range s.Tasks {
		run.Tasks = append(run.Tasks, TaskInfo{ID: t.ID, Tags: t.Tags, Prompt: t.Prompt, Expect: t.Expect})
	}
	sides := Sides
	if len(opt.Only) > 0 {
		sides = opt.Only
	}
	type job struct {
		side string
		p    provider.Provider
		task *suite.Task
		n    int
	}
	var jobs []job
	for _, side := range sides {
		m := s.Models[side]
		var p provider.Provider
		if opt.Providers != nil && opt.Providers[side] != nil {
			p = opt.Providers[side]
		} else {
			var err error
			p, err = provider.New(m)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", side, err)
			}
		}
		if opt.CacheDir != "" {
			p = &provider.Cached{Inner: p, Dir: opt.CacheDir, Key: modelKey(m)}
		}
		sr := &SideResult{Provider: m.Provider, Model: m.Model, Price: m.Price, Tasks: map[string][]*Trial{}}
		run.Sides[side] = sr
		for _, t := range s.Tasks {
			sr.Tasks[t.ID] = make([]*Trial, s.Trials)
			for n := 0; n < s.Trials; n++ {
				jobs = append(jobs, job{side, p, t, n})
			}
		}
	}
	if opt.Reuse != nil {
		for _, side := range Sides {
			if _, ok := run.Sides[side]; ok {
				continue
			}
			prev, ok := opt.Reuse.Sides[side]
			if !ok {
				return nil, fmt.Errorf("saved run has no %s results", side)
			}
			cp := *prev
			cp.Reused = opt.Reuse.StartedAt.Format(time.RFC3339)
			run.Sides[side] = &cp
		}
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		done atomic.Int64
	)
	ch := make(chan job)
	workers := s.Concurrency
	if workers < 1 {
		workers = 1
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				tr := playTrial(ctx, s, s.Models[j.side], j.p, j.task, j.n)
				mu.Lock()
				run.Sides[j.side].Tasks[j.task.ID][j.n] = tr
				mu.Unlock()
				d := done.Add(1)
				if opt.Progress != nil {
					opt.Progress(int(d), len(jobs))
				}
			}
		}()
	}
	for _, j := range jobs {
		select {
		case ch <- j:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(ch)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	run.FinishedAt = time.Now().UTC()
	return run, nil
}

func playTrial(ctx context.Context, s *suite.Suite, m *suite.Model, p provider.Provider, t *suite.Task, n int) *Trial {
	tr := &Trial{Index: n}
	var msgs []provider.Message
	for _, h := range t.History {
		msgs = append(msgs, provider.Message{Role: h.Role, Content: h.Content})
	}
	msgs = append(msgs, provider.Message{Role: "user", Content: t.Prompt})
	var tools []provider.ToolDef
	for _, tl := range s.Tools {
		tools = append(tools, provider.ToolDef{Name: tl.Name, Description: tl.Description,
			Parameters: suite.Normalize(tl.Parameters).(map[string]any)})
	}
	temp := s.Temperature
	if m.Temperature != nil {
		temp = m.Temperature
	}
	allCached := true
	for turn := 0; turn < s.MaxTurns; turn++ {
		req := provider.Request{Model: m.Model, System: s.System, Messages: msgs, Tools: tools,
			Temperature: temp, MaxTokens: s.MaxTokens,
			Meta: provider.Meta{TaskID: t.ID, Trial: n, Turn: turn}}
		start := time.Now()
		resp, err := p.Chat(ctx, req)
		elapsed := time.Since(start).Milliseconds()
		tr.Turns = turn + 1
		if err != nil {
			tr.Error = err.Error()
			allCached = false
			break
		}
		if resp.LatencyMs > 0 {
			elapsed = resp.LatencyMs
		}
		if !resp.Cached {
			allCached = false
		}
		tr.LatencyMs += elapsed
		tr.Usage.InputTokens += resp.Usage.InputTokens
		tr.Usage.OutputTokens += resp.Usage.OutputTokens
		msgs = append(msgs, provider.Message{Role: "assistant", Content: resp.Content, ToolCalls: resp.ToolCalls})
		if len(resp.ToolCalls) == 0 {
			tr.Final = resp.Content
			tr.Finished = true
			break
		}
		for _, c := range resp.ToolCalls {
			result, fx := resolveFixture(s, c.Name, c.Args)
			if c.RawArgs != "" {
				result = jsonString(map[string]any{"error": "arguments were not valid JSON"})
				fx = FixtureNone
			}
			tr.Calls = append(tr.Calls, CallRecord{Turn: turn, Name: c.Name, Args: c.Args, RawArgs: c.RawArgs, Result: result, Fixture: fx})
			msgs = append(msgs, provider.Message{Role: "tool", Content: result, ToolCallID: c.ID, ToolName: c.Name})
		}
	}
	tr.Cached = allCached && tr.Error == ""
	tr.CostUSD = float64(tr.Usage.InputTokens)/1e6*m.Price.InputPerMTok + float64(tr.Usage.OutputTokens)/1e6*m.Price.OutputPerMTok
	tr.Checks = Evaluate(t.Expect, tr)
	tr.Pass = tr.Error == "" && tr.Finished
	for _, c := range tr.Checks {
		if !c.Pass {
			tr.Pass = false
		}
	}
	return tr
}

// Hash fingerprints the parts of a suite that change results, so a saved
// baseline is only reused against the same tasks and tools.
func Hash(s *suite.Suite) string {
	b, _ := json.Marshal(struct {
		System string
		Tools  []*suite.Tool
		Fx     [][]*suite.Fixture
		Tasks  []*suite.Task
		Turns  int
		Temp   *float64
	}{s.System, s.Tools, fixtures(s), s.Tasks, s.MaxTurns, s.Temperature})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func fixtures(s *suite.Suite) [][]*suite.Fixture {
	var out [][]*suite.Fixture
	for _, t := range s.Tools {
		var fs []*suite.Fixture
		for _, f := range t.Responses {
			fs = append(fs, &suite.Fixture{When: suite.Normalize(f.When).(map[string]any), Return: suite.Normalize(f.Return)})
		}
		out = append(out, fs)
	}
	return out
}

// Save writes the run as JSON.
func (r *Run) Save(path string) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// LoadRun reads a saved run.
func LoadRun(path string) (*Run, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Run
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if r.Tool != "modelflip" || r.Sides == nil {
		return nil, fmt.Errorf("%s: not a modelflip run file", path)
	}
	return &r, nil
}

// modelKey identifies a model configuration for the cache: two sides
// share cached answers only when they would send identical requests to
// the same endpoint with the same settings.
func modelKey(m *suite.Model) string {
	b, _ := json.Marshal(struct {
		P, U, M string
		H       map[string]string
		S       any
	}{m.Provider, m.BaseURL, m.Model, m.Headers, suite.Normalize(scriptAny(m))})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func scriptAny(m *suite.Model) any {
	if m.Script == nil {
		return nil
	}
	b, _ := json.Marshal(m.Script)
	return string(b)
}
