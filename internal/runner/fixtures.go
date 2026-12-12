package runner

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/perevozchiko/modelflip/internal/suite"
)

// Fixture outcomes recorded on each tool call.
const (
	FixtureMatched     = "matched"
	FixtureDefault     = "default"
	FixtureNone        = "no_fixture"
	FixtureUnknownTool = "unknown_tool"
)

// resolveFixture finds the recorded response for a tool call.
func resolveFixture(s *suite.Suite, name string, args map[string]any) (string, string) {
	t := s.ToolByName(name)
	if t == nil {
		return jsonString(map[string]any{"error": fmt.Sprintf("unknown tool %q", name)}), FixtureUnknownTool
	}
	var def *suite.Fixture
	for _, f := range t.Responses {
		if len(f.When) == 0 {
			if def == nil {
				def = f
			}
			continue
		}
		if MatchArgs(suite.Normalize(f.When).(map[string]any), args) {
			return jsonString(suite.Normalize(f.Return)), FixtureMatched
		}
	}
	if def != nil {
		return jsonString(suite.Normalize(def.Return)), FixtureDefault
	}
	return jsonString(map[string]any{"error": "no recorded response for these arguments"}), FixtureNone
}

func jsonString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// MatchArgs reports whether every key in want matches the same key in got.
func MatchArgs(want, got map[string]any) bool {
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			if w == nil {
				continue
			}
			return false
		}
		if !matchValue(w, g) {
			return false
		}
	}
	return true
}

var (
	reMu    sync.Mutex
	reCache = map[string]*regexp.Regexp{}
)

func cachedRegexp(expr string) *regexp.Regexp {
	reMu.Lock()
	defer reMu.Unlock()
	re, ok := reCache[expr]
	if !ok {
		re, _ = regexp.Compile(expr) // nil on error
		reCache[expr] = re
	}
	return re
}

func matchValue(want, got any) bool {
	switch w := want.(type) {
	case nil:
		return got == nil
	case string:
		if w == "*" {
			return true
		}
		if strings.HasPrefix(w, "re:") {
			re := cachedRegexp(w[3:])
			return re != nil && re.MatchString(scalarString(got))
		}
		switch g := got.(type) {
		case string:
			return strings.EqualFold(strings.TrimSpace(w), strings.TrimSpace(g))
		case float64, int, int64, bool:
			return strings.EqualFold(strings.TrimSpace(w), scalarString(g))
		}
		return false
	case bool:
		switch g := got.(type) {
		case bool:
			return w == g
		case string:
			return strings.EqualFold(g, strconv.FormatBool(w))
		}
		return false
	case int, int64, float64:
		wf := toFloat(w)
		switch g := got.(type) {
		case float64, int, int64:
			return math.Abs(wf-toFloat(g)) < 1e-9
		case string:
			gf, err := strconv.ParseFloat(strings.TrimSpace(g), 64)
			return err == nil && math.Abs(wf-gf) < 1e-9
		}
		return false
	case map[string]any:
		g, ok := got.(map[string]any)
		return ok && MatchArgs(w, g)
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !matchValue(w[i], g[i]) {
				return false
			}
		}
		return true
	}
	return fmt.Sprint(want) == fmt.Sprint(got)
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case float64:
		return x
	}
	return math.NaN()
}

func scalarString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}
