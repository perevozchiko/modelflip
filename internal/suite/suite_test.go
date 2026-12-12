package suite

import (
	"os"
	"strings"
	"testing"
)

func TestTemplatesAreValid(t *testing.T) {
	for _, p := range []string{"../../cmd/modelflip/templates/demo.yaml", "../../cmd/modelflip/templates/starter.yaml"} {
		s, err := Load(p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if len(s.Tasks) != 9 || len(s.Tools) != 4 {
			t.Fatalf("%s: got %d tasks %d tools", p, len(s.Tasks), len(s.Tools))
		}
		if s.Gate.MaxRegressed == nil || *s.Gate.MaxRegressed != 0 {
			t.Fatalf("%s: gate default", p)
		}
	}
}

func TestDefaults(t *testing.T) {
	s, err := Parse([]byte(`
models:
  baseline: {provider: mock}
  candidate: {provider: mock}
tasks:
  - {id: a, prompt: hi, expect: {no_calls: true}}
`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Trials != 3 || s.MaxTurns != 8 || s.Concurrency != 4 || s.Version != 1 {
		t.Fatalf("defaults: %+v", s)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]string{
		"models.candidate: missing": `
models: {baseline: {provider: mock}}
tasks: [{id: a, prompt: hi, expect: {no_calls: true}}]`,
		"unknown provider \"gemini\"": `
models: {baseline: {provider: mock}, candidate: {provider: gemini, model: x}}
tasks: [{id: a, prompt: hi, expect: {no_calls: true}}]`,
		"unknown tool \"nope\"": `
models: {baseline: {provider: mock}, candidate: {provider: mock}}
tasks: [{id: a, prompt: hi, expect: {calls: [nope]}}]`,
		"duplicate id": `
models: {baseline: {provider: mock}, candidate: {provider: mock}}
tasks: [{id: a, prompt: hi, expect: {no_calls: true}}, {id: a, prompt: hi, expect: {no_calls: true}}]`,
		"no checks": `
models: {baseline: {provider: mock}, candidate: {provider: mock}}
tasks: [{id: a, prompt: hi}]`,
		"expect.regex": `
models: {baseline: {provider: mock}, candidate: {provider: mock}}
tasks: [{id: a, prompt: hi, expect: {regex: "("}}]`,
		"field contain not found": `
models: {baseline: {provider: mock}, candidate: {provider: mock}}
tasks: [{id: a, prompt: hi, expect: {contain: [x]}}]`,
		"model: missing": `
models: {baseline: {provider: openai}, candidate: {provider: mock}}
tasks: [{id: a, prompt: hi, expect: {no_calls: true}}]`,
	}
	for want, src := range cases {
		_, err := Parse([]byte(src))
		if err == nil {
			t.Errorf("%s: expected an error", want)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %q", want, err)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(os.TempDir() + "/does-not-exist.yaml"); err == nil {
		t.Fatal("expected error")
	}
}

func TestNormalize(t *testing.T) {
	v := Normalize(map[string]any{"a": map[any]any{1: []any{map[any]any{"x": 2}}}})
	m := v.(map[string]any)["a"].(map[string]any)["1"].([]any)[0].(map[string]any)
	if m["x"] != 2 {
		t.Fatalf("got %v", v)
	}
}
