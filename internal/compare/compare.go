// Package compare turns two models' trials into a verdict: which tasks
// broke, which changed, what it costs, and whether the swap may ship.
package compare

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"

	"github.com/perevozchiko/modelflip/internal/runner"
	"github.com/perevozchiko/modelflip/internal/suite"
)

// Task statuses, from worst to best.
const (
	Regressed  = "regressed"
	Degraded   = "degraded"
	Changed    = "changed"
	StableFail = "stable_fail"
	Improved   = "improved"
	StablePass = "stable_pass"
)

// StatusOrder sorts tasks for reports, worst first.
var StatusOrder = map[string]int{Regressed: 0, Degraded: 1, Changed: 2, StableFail: 3, Improved: 4, StablePass: 5}

// Verdicts.
const (
	Safe   = "safe"
	Review = "review"
	Block  = "block"
)

// SideStats summarises one model on one task.
type SideStats struct {
	Passes       int            `json:"passes"`
	Trials       int            `json:"trials"`
	PassRate     float64        `json:"pass_rate"`
	Errors       int            `json:"errors"`
	AvgCalls     float64        `json:"avg_calls"`
	AvgTurns     float64        `json:"avg_turns"`
	AvgChars     float64        `json:"avg_chars"`
	AvgCostUSD   float64        `json:"avg_cost_usd"`
	AvgLatencyMs float64        `json:"avg_latency_ms"`
	TopPath      string         `json:"top_path"`
	PathShare    float64        `json:"path_share"`
	Unmatched    int            `json:"unmatched_fixtures"`
	FailedChecks map[string]int `json:"failed_checks,omitempty"`
	Sample       *runner.Trial  `json:"-"`
}

// TaskDiff is the comparison of one task.
type TaskDiff struct {
	ID     string    `json:"id"`
	Tags   []string  `json:"tags,omitempty"`
	Prompt string    `json:"prompt"`
	Status string    `json:"status"`
	Base   SideStats `json:"baseline"`
	Cand   SideStats `json:"candidate"`
	PValue float64   `json:"p_value"`
	Notes  []string  `json:"notes,omitempty"`
}

// TagStats is the per-tag view, so a small task type that broke is not
// hidden by a bigger one that improved.
type TagStats struct {
	Tag       string  `json:"tag"`
	Tasks     int     `json:"tasks"`
	BasePass  float64 `json:"baseline_pass_rate"`
	CandPass  float64 `json:"candidate_pass_rate"`
	Regressed int     `json:"regressed"`
}

// Totals is one model across the whole suite.
type Totals struct {
	Provider     string  `json:"provider"`
	Model        string  `json:"model"`
	Trials       int     `json:"trials"`
	Passes       int     `json:"passes"`
	PassRate     float64 `json:"pass_rate"`
	Errors       int     `json:"errors"`
	CostUSD      float64 `json:"cost_usd"`
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	P50LatencyMs float64 `json:"p50_latency_ms"`
	P95LatencyMs float64 `json:"p95_latency_ms"`
	Reused       string  `json:"reused_from,omitempty"`
	Cached       int     `json:"cached_trials"`
}

// GateCheck is one release threshold and how the run did against it.
type GateCheck struct {
	Name   string `json:"name"`
	Limit  string `json:"limit"`
	Actual string `json:"actual"`
	Pass   bool   `json:"pass"`
}

// Report is the full comparison.
type Report struct {
	Suite      string            `json:"suite"`
	Trials     int               `json:"trials_per_task"`
	Verdict    string            `json:"verdict"`
	Reasons    []string          `json:"reasons"`
	Base       Totals            `json:"baseline"`
	Cand       Totals            `json:"candidate"`
	DeltaPass  float64           `json:"pass_rate_delta"`
	DeltaCILow float64           `json:"pass_rate_delta_ci_low"`
	DeltaCIHi  float64           `json:"pass_rate_delta_ci_high"`
	CostChange *float64          `json:"cost_change,omitempty"`
	LatChange  *float64          `json:"p50_latency_change,omitempty"`
	Counts     map[string]int    `json:"counts"`
	Gate       []GateCheck       `json:"gate"`
	Tags       []TagStats        `json:"tags,omitempty"`
	Tasks      []TaskDiff        `json:"tasks"`
	Run        *runner.Run       `json:"-"`
	Sides      map[string]string `json:"-"`
}

// Build compares the two sides of a run under the suite's gate.
func Build(run *runner.Run, gate suite.Gate) *Report {
	b, c := run.Sides["baseline"], run.Sides["candidate"]
	r := &Report{Suite: run.Suite, Trials: run.Trials, Counts: map[string]int{}, Run: run}
	for _, info := range run.Tasks {
		d := TaskDiff{ID: info.ID, Tags: info.Tags, Prompt: info.Prompt}
		d.Base = stats(b.Tasks[info.ID])
		d.Cand = stats(c.Tasks[info.ID])
		d.PValue = fisher(d.Base.Passes, d.Base.Trials-d.Base.Passes, d.Cand.Passes, d.Cand.Trials-d.Cand.Passes)
		classify(&d)
		r.Counts[d.Status]++
		r.Tasks = append(r.Tasks, d)
	}
	sort.SliceStable(r.Tasks, func(i, j int) bool {
		return StatusOrder[r.Tasks[i].Status] < StatusOrder[r.Tasks[j].Status]
	})
	r.Base = totals(b)
	r.Cand = totals(c)
	r.DeltaPass = r.Cand.PassRate - r.Base.PassRate
	r.DeltaCILow, r.DeltaCIHi = bootstrapCI(r.Tasks)
	if r.Base.CostUSD > 0 {
		v := (r.Cand.CostUSD - r.Base.CostUSD) / r.Base.CostUSD
		r.CostChange = &v
	}
	if r.Base.P50LatencyMs > 0 {
		v := (r.Cand.P50LatencyMs - r.Base.P50LatencyMs) / r.Base.P50LatencyMs
		r.LatChange = &v
	}
	r.Tags = tagStats(r.Tasks)
	r.applyGate(gate)
	return r
}

func stats(trials []*runner.Trial) SideStats {
	s := SideStats{FailedChecks: map[string]int{}}
	paths := map[string]int{}
	for _, t := range trials {
		if t == nil {
			continue
		}
		s.Trials++
		if t.Pass {
			s.Passes++
		}
		if t.Error != "" {
			s.Errors++
		}
		s.AvgCalls += float64(len(t.Calls))
		s.AvgTurns += float64(t.Turns)
		s.AvgChars += float64(len([]rune(t.Final)))
		s.AvgCostUSD += t.CostUSD
		s.AvgLatencyMs += float64(t.LatencyMs)
		var names []string
		for _, c := range t.Calls {
			names = append(names, c.Name)
			if c.Fixture == runner.FixtureNone || c.Fixture == runner.FixtureUnknownTool {
				s.Unmatched++
			}
		}
		paths[pathString(names)]++
		for _, ch := range t.Checks {
			if !ch.Pass {
				s.FailedChecks[ch.Name]++
			}
		}
	}
	if s.Trials > 0 {
		n := float64(s.Trials)
		s.PassRate = float64(s.Passes) / n
		s.AvgCalls /= n
		s.AvgTurns /= n
		s.AvgChars /= n
		s.AvgCostUSD /= n
		s.AvgLatencyMs /= n
	}
	best := -1
	keys := make([]string, 0, len(paths))
	for k := range paths {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if paths[k] > best {
			best, s.TopPath = paths[k], k
		}
	}
	if s.Trials > 0 {
		s.PathShare = float64(best) / float64(s.Trials)
	}
	// Keep a representative trial: the first failing one if any, else the first.
	for _, t := range trials {
		if t != nil && !t.Pass {
			s.Sample = t
			break
		}
	}
	if s.Sample == nil && len(trials) > 0 {
		s.Sample = trials[0]
	}
	return s
}

func pathString(names []string) string {
	if len(names) == 0 {
		return "(no tool calls)"
	}
	return strings.Join(names, " → ")
}

func classify(d *TaskDiff) {
	b, c := d.Base, d.Cand
	drop := b.PassRate - c.PassRate
	switch {
	case drop >= 0.5-1e-9 || (b.PassRate == 1 && c.PassRate == 0):
		d.Status = Regressed
	case drop > 1e-9:
		d.Status = Degraded
	case -drop >= 0.5-1e-9:
		d.Status = Improved
	case b.PassRate == 0 && c.PassRate == 0:
		d.Status = StableFail
	}
	// Behaviour notes, useful whatever the status.
	if b.TopPath != c.TopPath {
		d.Notes = append(d.Notes, fmt.Sprintf("tool path changed: %s ⇒ %s", b.TopPath, c.TopPath))
	}
	if math.Abs(c.AvgCalls-b.AvgCalls) >= 1 {
		d.Notes = append(d.Notes, fmt.Sprintf("tool calls per run %.1f ⇒ %.1f", b.AvgCalls, c.AvgCalls))
	}
	if math.Abs(c.AvgTurns-b.AvgTurns) >= 1 {
		d.Notes = append(d.Notes, fmt.Sprintf("turns %.1f ⇒ %.1f", b.AvgTurns, c.AvgTurns))
	}
	if b.AvgChars >= 40 || c.AvgChars >= 40 {
		ratio := (c.AvgChars + 1) / (b.AvgChars + 1)
		if (ratio >= 1.5 || ratio <= 0.67) && math.Abs(c.AvgChars-b.AvgChars) >= 80 {
			d.Notes = append(d.Notes, fmt.Sprintf("answer length %.0f ⇒ %.0f chars", b.AvgChars, c.AvgChars))
		}
	}
	if c.Unmatched > b.Unmatched {
		d.Notes = append(d.Notes, fmt.Sprintf("%d tool call(s) with arguments no fixture covers", c.Unmatched))
	}
	if c.Errors > 0 {
		d.Notes = append(d.Notes, fmt.Sprintf("%d provider error(s) on candidate", c.Errors))
	}
	for name, n := range c.FailedChecks {
		if b.FailedChecks[name] < n && name != "finished" {
			d.Notes = append(d.Notes, fmt.Sprintf("now fails: %s (%d/%d)", name, n, c.Trials))
		}
	}
	sort.SliceStable(d.Notes, func(i, j int) bool {
		return strings.HasPrefix(d.Notes[i], "now fails") && !strings.HasPrefix(d.Notes[j], "now fails")
	})
	if d.Status == "" {
		if len(d.Notes) > 0 {
			d.Status = Changed
		} else {
			d.Status = StablePass
		}
	}
}

func totals(s *runner.SideResult) Totals {
	t := Totals{Provider: s.Provider, Model: s.Model, Reused: s.Reused}
	var lat []float64
	for _, trials := range s.Tasks {
		for _, tr := range trials {
			if tr == nil {
				continue
			}
			t.Trials++
			if tr.Pass {
				t.Passes++
			}
			if tr.Error != "" {
				t.Errors++
			}
			if tr.Cached {
				t.Cached++
			}
			t.CostUSD += tr.CostUSD
			t.InputTokens += tr.Usage.InputTokens
			t.OutputTokens += tr.Usage.OutputTokens
			if tr.Error == "" {
				lat = append(lat, float64(tr.LatencyMs))
			}
		}
	}
	if t.Trials > 0 {
		t.PassRate = float64(t.Passes) / float64(t.Trials)
	}
	t.P50LatencyMs = percentile(lat, 0.5)
	t.P95LatencyMs = percentile(lat, 0.95)
	return t
}

func percentile(v []float64, p float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	idx := p * float64(len(s)-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	return s[lo] + (s[hi]-s[lo])*(idx-float64(lo))
}

// bootstrapCI resamples tasks (paired) for a 95% interval on the change in
// pass rate. Fixed seed so the same run always prints the same interval.
func bootstrapCI(tasks []TaskDiff) (float64, float64) {
	n := len(tasks)
	if n == 0 {
		return 0, 0
	}
	deltas := make([]float64, n)
	for i, t := range tasks {
		deltas[i] = t.Cand.PassRate - t.Base.PassRate
	}
	rng := rand.New(rand.NewSource(42))
	const B = 4000
	means := make([]float64, B)
	for b := 0; b < B; b++ {
		sum := 0.0
		for i := 0; i < n; i++ {
			sum += deltas[rng.Intn(n)]
		}
		means[b] = sum / float64(n)
	}
	sort.Float64s(means)
	return means[int(0.025*B)], means[int(0.975*B)-1]
}

func tagStats(tasks []TaskDiff) []TagStats {
	m := map[string]*TagStats{}
	for _, t := range tasks {
		for _, tag := range t.Tags {
			ts := m[tag]
			if ts == nil {
				ts = &TagStats{Tag: tag}
				m[tag] = ts
			}
			ts.Tasks++
			ts.BasePass += t.Base.PassRate
			ts.CandPass += t.Cand.PassRate
			if t.Status == Regressed {
				ts.Regressed++
			}
		}
	}
	var out []TagStats
	for _, ts := range m {
		ts.BasePass /= float64(ts.Tasks)
		ts.CandPass /= float64(ts.Tasks)
		out = append(out, *ts)
	}
	sort.Slice(out, func(i, j int) bool {
		di, dj := out[i].CandPass-out[i].BasePass, out[j].CandPass-out[j].BasePass
		if di != dj {
			return di < dj
		}
		return out[i].Tag < out[j].Tag
	})
	return out
}

func (r *Report) applyGate(g suite.Gate) {
	block := false
	if g.MaxRegressed != nil {
		n := r.Counts[Regressed]
		ok := n <= *g.MaxRegressed
		r.Gate = append(r.Gate, GateCheck{"regressed tasks", fmt.Sprintf("≤ %d", *g.MaxRegressed), fmt.Sprint(n), ok})
		if !ok {
			block = true
			r.Reasons = append(r.Reasons, fmt.Sprintf("%d task(s) regressed (limit %d)", n, *g.MaxRegressed))
		}
	}
	if g.MaxPassRateDrop != nil {
		drop := -r.DeltaPass
		ok := drop <= *g.MaxPassRateDrop+1e-9
		r.Gate = append(r.Gate, GateCheck{"pass rate drop", pts(*g.MaxPassRateDrop), pts(math.Max(drop, 0)), ok})
		if !ok {
			block = true
			r.Reasons = append(r.Reasons, fmt.Sprintf("pass rate fell %s (limit %s)", pts(drop), pts(*g.MaxPassRateDrop)))
		}
	}
	if g.MaxCostIncrease != nil && r.CostChange != nil {
		ok := *r.CostChange <= *g.MaxCostIncrease+1e-9
		r.Gate = append(r.Gate, GateCheck{"cost increase", pct(*g.MaxCostIncrease), signedPct(*r.CostChange), ok})
		if !ok {
			block = true
			r.Reasons = append(r.Reasons, fmt.Sprintf("cost up %s (limit %s)", pct(*r.CostChange), pct(*g.MaxCostIncrease)))
		}
	}
	if g.MaxLatencyIncrease != nil && r.LatChange != nil {
		ok := *r.LatChange <= *g.MaxLatencyIncrease+1e-9
		r.Gate = append(r.Gate, GateCheck{"p50 latency increase", pct(*g.MaxLatencyIncrease), signedPct(*r.LatChange), ok})
		if !ok {
			block = true
			r.Reasons = append(r.Reasons, fmt.Sprintf("p50 latency up %s (limit %s)", pct(*r.LatChange), pct(*g.MaxLatencyIncrease)))
		}
	}
	switch {
	case block:
		r.Verdict = Block
	case r.Counts[Regressed] > 0 || r.Counts[Degraded] > 0 || r.Counts[Changed] > 0 || r.Cand.Errors > 0:
		r.Verdict = Review
		if n := r.Counts[Regressed]; n > 0 {
			r.Reasons = append(r.Reasons, fmt.Sprintf("%d task(s) regressed (allowed by the gate)", n))
		}
		if n := r.Counts[Degraded]; n > 0 {
			r.Reasons = append(r.Reasons, fmt.Sprintf("%d task(s) pass less often", n))
		}
		if n := r.Counts[Changed]; n > 0 {
			r.Reasons = append(r.Reasons, fmt.Sprintf("%d task(s) still pass but behave differently", n))
		}
		if r.Cand.Errors > 0 {
			r.Reasons = append(r.Reasons, fmt.Sprintf("%d candidate call(s) failed with provider errors", r.Cand.Errors))
		}
	default:
		r.Verdict = Safe
		r.Reasons = append(r.Reasons, "no task got worse and every gate passed")
	}
}

func pts(v float64) string { return fmt.Sprintf("%.0f pp", v*100) }

func pct(v float64) string { return fmt.Sprintf("%.0f%%", v*100) }

func signedPct(v float64) string { return fmt.Sprintf("%+.0f%%", v*100) }

// fisher is the two-sided Fisher exact test p-value for a 2×2 table.
func fisher(a, b, c, d int) float64 {
	n := a + b + c + d
	if n == 0 {
		return 1
	}
	r1, c1 := a+b, a+c
	lf := func(k int) float64 { v, _ := math.Lgamma(float64(k + 1)); return v }
	prob := func(x int) float64 {
		return math.Exp(lf(r1) + lf(n-r1) + lf(c1) + lf(n-c1) - lf(n) - lf(x) - lf(r1-x) - lf(c1-x) - lf(n-r1-c1+x))
	}
	pObs := prob(a)
	lo := max(0, r1+c1-n)
	hi := min(r1, c1)
	p := 0.0
	for x := lo; x <= hi; x++ {
		if px := prob(x); px <= pObs*(1+1e-7) {
			p += px
		}
	}
	return math.Min(1, p)
}
