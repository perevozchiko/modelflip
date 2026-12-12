package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func inTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
	return dir
}

func run(args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := realMain(args, &o, &e)
	return code, o.String(), e.String()
}

func TestDemoEndToEnd(t *testing.T) {
	inTemp(t)
	if code, _, e := run("init", "--demo"); code != 0 {
		t.Fatal(e)
	}
	if code, _, _ := run("init", "--demo"); code != 2 {
		t.Fatal("init must not overwrite")
	}
	if code, out, e := run("validate"); code != 0 || !strings.Contains(out, "9 task(s)") {
		t.Fatal(out, e)
	}
	code, out, e := run("run", "--md", "out/pr.md", "--html", "out/r.html", "--junit", "out/j.xml", "--json", "out/r.json")
	if code != 1 {
		t.Fatalf("demo must block (exit 1), got %d\n%s\n%s", code, out, e)
	}
	for _, f := range []string{"out/pr.md", "out/r.html", "out/j.xml", "out/r.json", ".modelflip/runs/latest.json", ".modelflip/.gitignore"} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	if !strings.Contains(out, "DO NOT SWITCH") {
		t.Fatal(out)
	}
	// Rebuild the report from the saved run, with and without the suite gate.
	if code, out, _ := run("report", ".modelflip/runs/latest.json", "--suite", "modelflip.yaml"); code != 1 || !strings.Contains(out, "DO NOT SWITCH") {
		t.Fatal(out)
	}
	// Reuse the baseline: only the candidate runs again.
	code, out, e = run("run", "--baseline-from", ".modelflip/runs/latest.json", "--no-cache")
	if code != 1 || !strings.Contains(e, "× 1 model(s)") || !strings.Contains(out, "results reused from") {
		t.Fatalf("reuse: %d\n%s\n%s", code, out, e)
	}
	// Overriding trials makes the saved baseline incompatible.
	if code, _, e := run("run", "--baseline-from", ".modelflip/runs/latest.json", "--trials", "2"); code != 2 || !strings.Contains(e, "trials") {
		t.Fatal(e)
	}
}

func TestFailOnReview(t *testing.T) {
	inTemp(t)
	src := `
models:
  baseline: {provider: mock, script: {a: [{say: "hello there"}]}}
  candidate: {provider: mock, script: {a: [{call: [{tool: t}]}, {say: "hello there"}]}}
tools: [{name: t, responses: [{return: ok}]}]
tasks: [{id: a, prompt: hi, expect: {contains: [hello]}}]
`
	os.WriteFile("modelflip.yaml", []byte(src), 0o644)
	if code, out, e := run("run", "-v"); code != 0 || !strings.Contains(out, "REVIEW BEFORE SWITCHING") || !strings.Contains(out, "CHANGED") {
		t.Fatalf("%d %s %s", code, out, e)
	}
	if code, _, _ := run("run", "--fail-on", "review"); code != 1 {
		t.Fatal("review must fail with --fail-on review")
	}
	if code, _, _ := run("run", "--fail-on", "maybe"); code != 2 {
		t.Fatal("bad flag value")
	}
}

// A full run against a fake OpenAI-compatible server: the agent loop, the
// fixtures, the cache (second run makes no calls) and the candidate-model
// override all work over real HTTP.
func TestOpenAICompatibleServer(t *testing.T) {
	inTemp(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string  `json:"role"`
				Content *string `json:"content"`
			} `json:"messages"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &req)
		last := req.Messages[len(req.Messages)-1]
		if last.Role == "tool" {
			answer := "It shipped."
			if req.Model == "new" {
				answer = "Unknown."
			}
			io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"`+answer+`"}}],"usage":{"prompt_tokens":100,"completion_tokens":10}}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"get_order","arguments":"{\"order_id\":\"A-1\"}"}}]}}],"usage":{"prompt_tokens":80,"completion_tokens":12}}`)
	}))
	defer srv.Close()
	src := `
trials: 2
models:
  baseline: {provider: openai, base_url: "` + srv.URL + `", model: old, price: {input_per_mtok: 1, output_per_mtok: 2}}
  candidate: {provider: openai, base_url: "` + srv.URL + `", model: old2, price: {input_per_mtok: 1, output_per_mtok: 2}}
tools:
  - name: get_order
    parameters: {type: object, properties: {order_id: {type: string}}}
    responses: [{when: {order_id: A-1}, return: {status: shipped}}]
tasks: [{id: status, prompt: where is A-1, expect: {args: [{tool: get_order, match: {order_id: A-1}}], contains: [shipped]}}]
`
	os.WriteFile("modelflip.yaml", []byte(src), 0o644)
	code, out, e := run("run")
	if code != 0 || calls.Load() != 8 || !strings.Contains(out, "SAFE TO SWITCH") {
		t.Fatalf("code=%d calls=%d\n%s\n%s", code, calls.Load(), out, e)
	}
	if code, out, _ := run("run"); code != 0 || calls.Load() != 8 || !strings.Contains(out, "all from cache") {
		t.Fatalf("second run must be served from the cache: calls=%d\n%s", calls.Load(), out)
	}
	code, out, _ = run("run", "--candidate-model", "new")
	if code != 1 || calls.Load() != 12 || !strings.Contains(out, "REGRESSED") || !strings.Contains(out, "openai:new") {
		t.Fatalf("code=%d calls=%d\n%s", code, calls.Load(), out)
	}
	runs, _ := filepath.Glob(".modelflip/runs/2*.json")
	if len(runs) == 0 {
		t.Fatal("no run files")
	}
}

func TestUsageErrors(t *testing.T) {
	inTemp(t)
	if code, _, _ := run(); code != 2 {
		t.Fatal("no args")
	}
	if code, _, _ := run("frobnicate"); code != 2 {
		t.Fatal("unknown command")
	}
	if code, _, e := run("run"); code != 2 || !strings.Contains(e, "modelflip.yaml") {
		t.Fatal("missing suite:", e)
	}
	if code, out, _ := run("version"); code != 0 || !strings.Contains(out, "modelflip") {
		t.Fatal("version")
	}
}
