package runner

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/perevozchiko/modelflip/internal/suite"
)

// CheckResult is the outcome of one expectation on one trial.
type CheckResult struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail,omitempty"`
}

// Evaluate applies a task's expectations to a finished trial.
func Evaluate(e suite.Expect, tr *Trial) []CheckResult {
	var out []CheckResult
	add := func(name string, pass bool, detail string) {
		out = append(out, CheckResult{Name: name, Pass: pass, Detail: detail})
	}
	names := make([]string, len(tr.Calls))
	count := map[string]int{}
	for i, c := range tr.Calls {
		names[i] = c.Name
		count[c.Name]++
	}
	final := tr.Final
	lower := strings.ToLower(final)

	if !tr.Finished {
		switch {
		case tr.Error != "":
			add("finished", false, "provider error: "+tr.Error)
		default:
			add("finished", false, fmt.Sprintf("no final answer after %d turns", tr.Turns))
		}
	}
	// Built in: every call names a real tool with valid JSON arguments.
	var bad []string
	for _, c := range tr.Calls {
		switch {
		case c.Fixture == FixtureUnknownTool:
			bad = append(bad, fmt.Sprintf("called unknown tool %q", c.Name))
		case c.RawArgs != "":
			bad = append(bad, fmt.Sprintf("%s: arguments are not valid JSON", c.Name))
		}
	}
	if len(bad) > 0 {
		add("valid tool calls", false, strings.Join(bad, "; "))
	}

	for _, n := range e.Calls {
		add("calls "+n, count[n] > 0, ifElse(count[n] > 0, "", "never called "+n))
	}
	for _, n := range e.NotCalls {
		add("does not call "+n, count[n] == 0, ifElse(count[n] == 0, "", fmt.Sprintf("called %s %d time(s)", n, count[n])))
	}
	if len(e.Sequence) > 0 {
		ok := isSubsequence(e.Sequence, names)
		add("calls in order "+strings.Join(e.Sequence, " → "), ok,
			ifElse(ok, "", "actual order: "+orNone(strings.Join(names, " → "))))
	}
	for _, a := range e.Args {
		want := suite.Normalize(a.Match).(map[string]any)
		ok := false
		var seen []string
		for _, c := range tr.Calls {
			if c.Name != a.Tool {
				continue
			}
			b, _ := json.Marshal(c.Args)
			seen = append(seen, string(b))
			if MatchArgs(want, c.Args) {
				ok = true
				break
			}
		}
		wb, _ := json.Marshal(want)
		detail := ""
		if !ok {
			if len(seen) == 0 {
				detail = a.Tool + " was not called"
			} else {
				detail = "got " + strings.Join(seen, ", ")
			}
		}
		add(fmt.Sprintf("%s args %s", a.Tool, wb), ok, detail)
	}
	if e.MaxCalls != nil {
		ok := len(tr.Calls) <= *e.MaxCalls
		add(fmt.Sprintf("at most %d tool calls", *e.MaxCalls), ok, ifElse(ok, "", fmt.Sprintf("made %d", len(tr.Calls))))
	}
	if e.NoCalls {
		ok := len(tr.Calls) == 0
		add("no tool calls", ok, ifElse(ok, "", "called "+strings.Join(names, ", ")))
	}
	for _, s := range e.Contains {
		ok := strings.Contains(lower, strings.ToLower(s))
		add(fmt.Sprintf("answer mentions %q", s), ok, ifElse(ok, "", "not in the answer"))
	}
	if len(e.ContainsAny) > 0 {
		ok := false
		for _, s := range e.ContainsAny {
			if strings.Contains(lower, strings.ToLower(s)) {
				ok = true
			}
		}
		add(fmt.Sprintf("answer mentions one of %q", e.ContainsAny), ok, ifElse(ok, "", "none in the answer"))
	}
	for _, s := range e.NotContains {
		ok := !strings.Contains(lower, strings.ToLower(s))
		add(fmt.Sprintf("answer avoids %q", s), ok, ifElse(ok, "", "found in the answer"))
	}
	if e.Regex != "" {
		re, err := regexp.Compile(e.Regex)
		ok := err == nil && re.MatchString(final)
		add("answer matches /"+e.Regex+"/", ok, ifElse(ok, "", "no match"))
	}
	if e.JSON {
		var v any
		err := json.Unmarshal([]byte(stripFence(final)), &v)
		add("answer is JSON", err == nil, ifElse(err == nil, "", fmt.Sprint(err)))
	}
	if e.MaxChars > 0 {
		n := len([]rune(final))
		ok := n <= e.MaxChars
		add(fmt.Sprintf("answer ≤ %d chars", e.MaxChars), ok, ifElse(ok, "", fmt.Sprintf("%d chars", n)))
	}
	return out
}

func isSubsequence(want, got []string) bool {
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	return i == len(want)
}

func stripFence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```json")
		s = strings.TrimPrefix(s, "```")
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	}
	return strings.TrimSpace(s)
}

func ifElse(c bool, a, b string) string {
	if c {
		return a
	}
	return b
}

func orNone(s string) string {
	if s == "" {
		return "(no calls)"
	}
	return s
}
