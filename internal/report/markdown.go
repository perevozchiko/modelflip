package report

import (
	"fmt"
	"io"
	"strings"

	"github.com/perevozchiko/modelflip/internal/compare"
)

var verdictEmoji = map[string]string{compare.Safe: "🟢", compare.Review: "🟡", compare.Block: "🔴"}

// Markdown writes a summary sized for a pull-request comment.
func Markdown(w io.Writer, r *compare.Report) {
	fmt.Fprintf(w, "### %s modelflip: %s\n\n", verdictEmoji[r.Verdict], VerdictText[r.Verdict])
	fmt.Fprintf(w, "`%s` → `%s` on **%s** (%d tasks × %d trials)\n\n", modelName(r.Base), modelName(r.Cand), esc(r.Suite), len(r.Tasks), r.Trials)
	fmt.Fprintf(w, "%s\n\n", esc(strings.Join(r.Reasons, "; ")))
	fmt.Fprintf(w, "| | baseline | candidate | change |\n|---|---:|---:|---:|\n")
	fmt.Fprintf(w, "| pass rate | %s | %s | %+.0f pp |\n", pctS(r.Base.PassRate), pctS(r.Cand.PassRate), r.DeltaPass*100)
	fmt.Fprintf(w, "| cost | %s | %s | %s |\n", money(r.Base.CostUSD), money(r.Cand.CostUSD), optPct(r.CostChange))
	fmt.Fprintf(w, "| p50 latency | %s | %s | %s |\n\n", ms(r.Base.P50LatencyMs), ms(r.Cand.P50LatencyMs), optPct(r.LatChange))

	var bad []compare.TaskDiff
	for _, t := range r.Tasks {
		if t.Status != compare.StablePass {
			bad = append(bad, t)
		}
	}
	if len(bad) > 0 {
		fmt.Fprintf(w, "| task | status | baseline | candidate | what changed |\n|---|---|---:|---:|---|\n")
		for _, t := range bad {
			note := ""
			if len(t.Notes) > 0 {
				note = t.Notes[0]
				if len(t.Notes) > 1 {
					note += fmt.Sprintf(" (+%d more)", len(t.Notes)-1)
				}
			}
			fmt.Fprintf(w, "| `%s` | %s | %s | %s | %s |\n", esc(t.ID), Labels[t.Status], frac(t.Base), frac(t.Cand), esc(note))
		}
		fmt.Fprintln(w)
	}
	if n := r.Counts[compare.StablePass]; n > 0 {
		fmt.Fprintf(w, "%d task(s) unchanged and passing.\n", n)
	}
}

func esc(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.ReplaceAll(s, "\n", " ")
}
