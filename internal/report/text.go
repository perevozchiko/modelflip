// Package report renders a comparison for people and for CI.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/perevozchiko/modelflip/internal/compare"
)

// Labels for task statuses.
var Labels = map[string]string{
	compare.Regressed:  "REGRESSED",
	compare.Degraded:   "DEGRADED",
	compare.Changed:    "CHANGED",
	compare.StableFail: "BOTH FAIL",
	compare.Improved:   "IMPROVED",
	compare.StablePass: "OK",
}

// VerdictText is the one-line meaning of a verdict.
var VerdictText = map[string]string{
	compare.Safe:   "SAFE TO SWITCH",
	compare.Review: "REVIEW BEFORE SWITCHING",
	compare.Block:  "DO NOT SWITCH",
}

type palette struct{ red, yellow, green, dim, bold, reset string }

func colors(on bool) palette {
	if !on {
		return palette{}
	}
	return palette{"\x1b[31m", "\x1b[33m", "\x1b[32m", "\x1b[2m", "\x1b[1m", "\x1b[0m"}
}

// Text writes the terminal summary.
func Text(w io.Writer, r *compare.Report, color bool, verbose bool) {
	p := colors(color)
	statusColor := map[string]string{
		compare.Regressed: p.red, compare.Degraded: p.yellow, compare.Changed: p.yellow,
		compare.StableFail: p.dim, compare.Improved: p.green, compare.StablePass: p.green,
	}
	vc := map[string]string{compare.Safe: p.green, compare.Review: p.yellow, compare.Block: p.red}[r.Verdict]

	fmt.Fprintf(w, "\n%smodelflip%s  %s  ·  %d task(s) × %d trial(s)\n", p.bold, p.reset, r.Suite, len(r.Tasks), r.Trials)
	fmt.Fprintf(w, "  baseline   %s%s\n", modelName(r.Base), reusedNote(r.Base))
	fmt.Fprintf(w, "  candidate  %s%s\n\n", modelName(r.Cand), reusedNote(r.Cand))

	fmt.Fprintf(w, "  %-22s %12s %12s %10s\n", "", "baseline", "candidate", "change")
	fmt.Fprintf(w, "  %-22s %12s %12s %10s\n", "pass rate", pctS(r.Base.PassRate), pctS(r.Cand.PassRate),
		fmt.Sprintf("%+.0f pp", r.DeltaPass*100))
	fmt.Fprintf(w, "  %-22s %12s %12s %10s\n", "cost (whole suite)", money(r.Base.CostUSD), money(r.Cand.CostUSD), optPct(r.CostChange))
	if r.Base.P95LatencyMs > 0 || r.Cand.P95LatencyMs > 0 {
		fmt.Fprintf(w, "  %-22s %12s %12s %10s\n", "p50 latency / task", ms(r.Base.P50LatencyMs), ms(r.Cand.P50LatencyMs), optPct(r.LatChange))
		fmt.Fprintf(w, "  %-22s %12s %12s\n", "p95 latency / task", ms(r.Base.P95LatencyMs), ms(r.Cand.P95LatencyMs))
	}
	fmt.Fprintf(w, "  %-22s %12d %12d\n", "provider errors", r.Base.Errors, r.Cand.Errors)
	fmt.Fprintf(w, "  %s95%% interval for the pass-rate change: %+.0f to %+.0f pp%s\n\n", p.dim, r.DeltaCILow*100, r.DeltaCIHi*100, p.reset)

	for _, t := range r.Tasks {
		if !verbose && t.Status == compare.StablePass {
			continue
		}
		fmt.Fprintf(w, "  %s%-10s%s %-28s %s → %s\n", statusColor[t.Status], Labels[t.Status], p.reset,
			trunc(t.ID, 28), frac(t.Base), frac(t.Cand))
		limit := 3
		if verbose {
			limit = 100
		}
		for i, n := range t.Notes {
			if i == limit {
				fmt.Fprintf(w, "  %s           … %d more%s\n", p.dim, len(t.Notes)-limit, p.reset)
				break
			}
			fmt.Fprintf(w, "  %s           %s%s\n", p.dim, n, p.reset)
		}
	}
	if ok := r.Counts[compare.StablePass]; ok > 0 && !verbose {
		fmt.Fprintf(w, "  %s%d task(s) unchanged and passing (use -v to list)%s\n", p.dim, ok, p.reset)
	}
	if len(r.Tags) > 0 {
		fmt.Fprintf(w, "\n  %-22s %10s %10s %10s\n", "by tag", "baseline", "candidate", "regressed")
		for _, t := range r.Tags {
			c := ""
			if t.Regressed > 0 || t.CandPass < t.BasePass {
				c = p.red
			}
			fmt.Fprintf(w, "  %s%-22s %10s %10s %10d%s\n", c, trunc(t.Tag, 22), pctS(t.BasePass), pctS(t.CandPass), t.Regressed, p.reset)
		}
	}
	if len(r.Gate) > 0 {
		fmt.Fprintf(w, "\n  gate\n")
		for _, g := range r.Gate {
			mark, c := "pass", p.green
			if !g.Pass {
				mark, c = "FAIL", p.red
			}
			fmt.Fprintf(w, "  %s%-5s%s %-22s limit %-6s actual %s\n", c, mark, p.reset, g.Name, g.Limit, g.Actual)
		}
	}
	fmt.Fprintf(w, "\n  %s%s%s%s — %s\n\n", p.bold, vc, VerdictText[r.Verdict], p.reset, strings.Join(r.Reasons, "; "))
}

// JSON writes the machine-readable report.
func JSON(w io.Writer, r *compare.Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func modelName(t compare.Totals) string {
	if t.Provider == "" {
		return t.Model
	}
	return t.Provider + ":" + t.Model
}

func reusedNote(t compare.Totals) string {
	if t.Reused != "" {
		return "  (results reused from " + t.Reused + ")"
	}
	if t.Trials > 0 && t.Cached == t.Trials {
		return "  (all from cache)"
	}
	return ""
}

func frac(s compare.SideStats) string { return fmt.Sprintf("%d/%d", s.Passes, s.Trials) }

func pctS(v float64) string { return fmt.Sprintf("%.0f%%", v*100) }

func optPct(v *float64) string {
	if v == nil {
		return "–"
	}
	return fmt.Sprintf("%+.0f%%", *v*100)
}

func money(v float64) string {
	switch {
	case v == 0:
		return "$0"
	case v < 0.01:
		return fmt.Sprintf("$%.4f", v)
	default:
		return fmt.Sprintf("$%.2f", v)
	}
}

func ms(v float64) string {
	if v == 0 {
		return "–"
	}
	if v >= 10000 {
		return fmt.Sprintf("%.1fs", v/1000)
	}
	return fmt.Sprintf("%.0fms", v)
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
