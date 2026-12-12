package report

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"sort"
	"time"

	"github.com/perevozchiko/modelflip/internal/compare"
	"github.com/perevozchiko/modelflip/internal/runner"
)

// HTML writes a single self-contained report page.
func HTML(w io.Writer, r *compare.Report, version string) error {
	return htmlTpl.Execute(w, htmlData{R: r, Version: version, Generated: time.Now().UTC().Format("2006-01-02 15:04 UTC")})
}

type htmlData struct {
	R         *compare.Report
	Version   string
	Generated string
}

var htmlTpl = template.Must(template.New("r").Funcs(template.FuncMap{
	"label":   func(s string) string { return Labels[s] },
	"verdict": func(s string) string { return VerdictText[s] },
	"pct":     pctS,
	"optpct":  optPct,
	"money":   money,
	"ms":      ms,
	"frac":    frac,
	"model":   modelName,
	"pp":      func(v float64) string { return fmt.Sprintf("%+.0f pp", v*100) },
	"width":   func(v float64) string { return fmt.Sprintf("%.0f%%", v*100) },
	"args": func(m map[string]any) string {
		b, _ := json.Marshal(m)
		return string(b)
	},
	"short": func(s string, n int) string { return trunc(s, n) },
	"checks": func(m map[string]int) []kv {
		var out []kv
		for k, v := range m {
			out = append(out, kv{k, v})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].K < out[j].K })
		return out
	},
	"failed": func(t *runner.Trial) []runner.CheckResult {
		var out []runner.CheckResult
		if t == nil {
			return out
		}
		for _, c := range t.Checks {
			if !c.Pass {
				out = append(out, c)
			}
		}
		return out
	},
	"open": func(s string) bool { return s == compare.Regressed },
	"dict": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[fmt.Sprint(kv[i])] = kv[i+1]
		}
		return m
	},
}).Parse(htmlSrc))

type kv struct {
	K string
	V int
}

const htmlSrc = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>modelflip · {{.R.Suite}}</title>
<style>
:root{--bg:#fbfbf9;--fg:#1d1d1b;--mut:#6b6b66;--line:#e4e3dc;--card:#fff;--red:#c4372c;--amber:#b7791f;--green:#2f7d4f;--blue:#2f5fb3;--redbg:#fbeceb;--amberbg:#fdf4e3;--greenbg:#e9f5ee}
@media (prefers-color-scheme:dark){:root{--bg:#141413;--fg:#ecebe6;--mut:#9b9a93;--line:#2c2c29;--card:#1c1c1a;--redbg:#3a1d1b;--amberbg:#3a2e16;--greenbg:#16301f}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Inter,sans-serif}
main{max-width:1080px;margin:0 auto;padding:32px 24px 64px}
h1{font-size:15px;font-weight:600;margin:0 0 4px;letter-spacing:.02em}h2{font-size:13px;text-transform:uppercase;letter-spacing:.08em;color:var(--mut);margin:36px 0 12px}
.sub{color:var(--mut);font-size:13px}.mono{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12.5px}
.verdict{margin:20px 0 8px;padding:20px 22px;border-radius:12px;border:1px solid var(--line)}
.verdict b{font-size:26px;letter-spacing:-.01em;display:block}
.v-block{background:var(--redbg);border-color:var(--red)}.v-block b{color:var(--red)}
.v-review{background:var(--amberbg);border-color:var(--amber)}.v-review b{color:var(--amber)}
.v-safe{background:var(--greenbg);border-color:var(--green)}.v-safe b{color:var(--green)}
.grid{display:grid;grid-template-columns:repeat(4,1fr);gap:12px}@media(max-width:760px){.grid{grid-template-columns:repeat(2,1fr)}}
.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:14px 16px}
.card .k{font-size:12px;color:var(--mut)}.card .v{font-size:22px;font-weight:600;margin-top:2px}.card .d{font-size:12.5px;color:var(--mut)}
table{width:100%;border-collapse:collapse;background:var(--card);border:1px solid var(--line);border-radius:10px;overflow:hidden}
th,td{text-align:left;padding:9px 12px;border-bottom:1px solid var(--line);vertical-align:top;font-size:14px}th{font-size:12px;color:var(--mut);font-weight:500}
tr:last-child td{border-bottom:0}.num{text-align:right;font-variant-numeric:tabular-nums}
.badge{display:inline-block;font-size:11px;font-weight:700;letter-spacing:.05em;padding:2px 8px;border-radius:99px;white-space:nowrap}
.s-regressed{background:var(--redbg);color:var(--red)}.s-degraded,.s-changed{background:var(--amberbg);color:var(--amber)}
.s-improved,.s-stable_pass{background:var(--greenbg);color:var(--green)}.s-stable_fail{background:var(--line);color:var(--mut)}
.bar{height:6px;border-radius:3px;background:var(--line);position:relative;margin-top:6px}.bar i{position:absolute;left:0;top:0;bottom:0;border-radius:3px}
details{background:var(--card);border:1px solid var(--line);border-radius:10px;margin-bottom:8px}
summary{cursor:pointer;padding:11px 14px;display:flex;gap:12px;align-items:center;list-style:none}summary::-webkit-details-marker{display:none}
summary .id{font-weight:600}summary .fr{margin-left:auto;color:var(--mut);font-variant-numeric:tabular-nums;font-size:13px}
.body{padding:0 14px 14px}.notes{margin:0 0 12px;padding-left:18px;color:var(--fg)}
.cols{display:grid;grid-template-columns:1fr 1fr;gap:12px}@media(max-width:760px){.cols{grid-template-columns:1fr}}
.side{border:1px solid var(--line);border-radius:8px;padding:10px 12px}.side h3{margin:0 0 6px;font-size:13px}
.trace{margin:6px 0;padding:0;list-style:none}.trace li{padding:4px 0;border-top:1px dashed var(--line)}
.fx-no_fixture,.fx-unknown_tool{color:var(--red)}.final{white-space:pre-wrap;background:var(--bg);border-radius:6px;padding:8px;margin-top:6px;font-size:13px;max-height:220px;overflow:auto}
.fail{color:var(--red);font-size:13px}.prompt{color:var(--mut);font-size:13px;margin:0 0 10px}
footer{margin-top:40px;color:var(--mut);font-size:12px}
</style></head><body><main>
<h1>modelflip · {{.R.Suite}}</h1>
<div class="sub mono">{{model .R.Base}} → {{model .R.Cand}} · {{len .R.Tasks}} tasks × {{.R.Trials}} trials</div>
<div class="verdict v-{{.R.Verdict}}"><b>{{verdict .R.Verdict}}</b>{{range .R.Reasons}}<div>{{.}}</div>{{end}}</div>

<div class="grid">
<div class="card"><div class="k">Pass rate</div><div class="v">{{pct .R.Cand.PassRate}}</div><div class="d">was {{pct .R.Base.PassRate}} · {{pp .R.DeltaPass}}</div><div class="d">95% interval {{pp .R.DeltaCILow}} to {{pp .R.DeltaCIHi}}</div></div>
<div class="card"><div class="k">Regressed tasks</div><div class="v">{{index .R.Counts "regressed"}}</div><div class="d">{{index .R.Counts "degraded"}} degraded · {{index .R.Counts "changed"}} changed · {{index .R.Counts "improved"}} improved</div></div>
<div class="card"><div class="k">Cost, whole suite</div><div class="v">{{money .R.Cand.CostUSD}}</div><div class="d">was {{money .R.Base.CostUSD}} · {{optpct .R.CostChange}}</div></div>
<div class="card"><div class="k">p50 latency per task</div><div class="v">{{ms .R.Cand.P50LatencyMs}}</div><div class="d">was {{ms .R.Base.P50LatencyMs}} · {{optpct .R.LatChange}}</div></div>
</div>

{{if .R.Gate}}<h2>Release gate</h2>
<table><tr><th>Check</th><th>Limit</th><th>Actual</th><th></th></tr>
{{range .R.Gate}}<tr><td>{{.Name}}</td><td>{{.Limit}}</td><td>{{.Actual}}</td><td>{{if .Pass}}<span class="badge s-stable_pass">PASS</span>{{else}}<span class="badge s-regressed">FAIL</span>{{end}}</td></tr>{{end}}
</table>{{end}}

{{if .R.Tags}}<h2>By task type</h2>
<table><tr><th>Tag</th><th class="num">Tasks</th><th>Baseline</th><th>Candidate</th><th class="num">Regressed</th></tr>
{{range .R.Tags}}<tr><td>{{.Tag}}</td><td class="num">{{.Tasks}}</td>
<td>{{pct .BasePass}}<div class="bar"><i style="width:{{width .BasePass}};background:var(--mut)"></i></div></td>
<td>{{pct .CandPass}}<div class="bar"><i style="width:{{width .CandPass}};background:{{if lt .CandPass .BasePass}}var(--red){{else}}var(--green){{end}}"></i></div></td>
<td class="num">{{.Regressed}}</td></tr>{{end}}
</table>{{end}}

<h2>Tasks</h2>
{{range .R.Tasks}}<details{{if open .Status}} open{{end}}><summary><span class="badge s-{{.Status}}">{{label .Status}}</span><span class="id mono">{{.ID}}</span><span class="fr">{{frac .Base}} → {{frac .Cand}}</span></summary>
<div class="body"><p class="prompt">{{short .Prompt 400}}</p>
{{if .Notes}}<ul class="notes">{{range .Notes}}<li>{{.}}</li>{{end}}</ul>{{end}}
<div class="cols">
{{template "side" (dict "Name" "Baseline" "S" .Base)}}
{{template "side" (dict "Name" "Candidate" "S" .Cand)}}
</div></div></details>
{{end}}
<footer>Generated {{.Generated}} by modelflip {{.Version}}. Tool results come from recorded fixtures, so both models saw the same world.</footer>
</main></body></html>
{{define "side"}}{{$s := .S}}<div class="side"><h3>{{.Name}} · {{frac $s}} passed</h3>
<div class="sub">Usual path: <span class="mono">{{$s.TopPath}}</span> ({{pct $s.PathShare}} of trials)</div>
<div class="sub">{{printf "%.1f" $s.AvgCalls}} calls · {{printf "%.1f" $s.AvgTurns}} turns · {{money $s.AvgCostUSD}} · {{ms $s.AvgLatencyMs}} per trial</div>
{{with $s.Sample}}<div class="sub" style="margin-top:8px">Trial {{.Index}} ({{if .Pass}}passed{{else}}failed{{end}}){{if .Error}}: <span class="fail">{{.Error}}</span>{{end}}</div>
{{range failed .}}<div class="fail">✗ {{.Name}}{{if .Detail}} — {{.Detail}}{{end}}</div>{{end}}
{{if .Calls}}<ul class="trace mono">{{range .Calls}}<li class="fx-{{.Fixture}}">{{.Name}}({{if .RawArgs}}{{.RawArgs}}{{else}}{{args .Args}}{{end}}) → {{short .Result 140}}{{if ne .Fixture "matched"}}{{if ne .Fixture "default"}} [{{.Fixture}}]{{end}}{{end}}</li>{{end}}</ul>{{end}}
{{if .Final}}<div class="final">{{short .Final 1500}}</div>{{end}}{{end}}
</div>{{end}}`
