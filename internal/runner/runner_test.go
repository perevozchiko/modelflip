package runner

import (
	"context"
	"testing"

	"github.com/perevozchiko/modelflip/internal/suite"
)

func TestMatchArgs(t *testing.T) {
	got := map[string]any{"order_id": "a-1001 ", "amount": 89.9, "flag": true, "n": "3",
		"nested": map[string]any{"k": "V"}, "list": []any{"x", 1.0}}
	yes := []map[string]any{
		{"order_id": "A-1001"},
		{"amount": 89.90},
		{"amount": "89.9"},
		{"flag": true},
		{"flag": "true"},
		{"n": 3},
		{"order_id": "*"},
		{"order_id": "re:^a-\\d+"},
		{"nested": map[string]any{"k": "v"}},
		{"list": []any{"X", 1}},
		{"missing": nil},
	}
	for _, w := range yes {
		if !MatchArgs(w, got) {
			t.Errorf("expected match: %v", w)
		}
	}
	no := []map[string]any{
		{"order_id": "A-1002"},
		{"amount": 89.91},
		{"flag": false},
		{"missing": "x"},
		{"order_id": "re:^B"},
		{"list": []any{"x"}},
		{"nested": map[string]any{"k": "w"}},
	}
	for _, w := range no {
		if MatchArgs(w, got) {
			t.Errorf("expected no match: %v", w)
		}
	}
}

func TestEvaluate(t *testing.T) {
	two := 2
	tr := &Trial{Finished: true, Turns: 3, Final: "Here: ```json\n{\"a\":1}\n``` shipped",
		Calls: []CallRecord{
			{Name: "get_order", Args: map[string]any{"order_id": "A-1"}, Fixture: FixtureMatched},
			{Name: "issue_refund", Args: map[string]any{"amount": 5.0}, Fixture: FixtureDefault},
		}}
	res := Evaluate(suite.Expect{
		Calls: []string{"get_order"}, NotCalls: []string{"issue_refund"},
		Sequence: []string{"get_order", "issue_refund"}, MaxCalls: &two,
		Args:     []suite.ArgCheck{{Tool: "issue_refund", Match: map[string]any{"amount": 6}}},
		Contains: []string{"SHIPPED"}, NotContains: []string{"sorry"}, Regex: `\{"a":1\}`,
	}, tr)
	want := map[string]bool{
		"calls get_order": true, "does not call issue_refund": false,
		"calls in order get_order → issue_refund": true, "at most 2 tool calls": true,
		`issue_refund args {"amount":6}`: false, `answer mentions "SHIPPED"`: true,
		`answer avoids "sorry"`: true, `answer matches /\{"a":1\}/`: true,
	}
	if len(res) != len(want) {
		t.Fatalf("got %d checks: %+v", len(res), res)
	}
	for _, c := range res {
		w, ok := want[c.Name]
		if !ok {
			t.Errorf("unexpected check %q", c.Name)
		} else if w != c.Pass {
			t.Errorf("%s: pass=%v detail=%q", c.Name, c.Pass, c.Detail)
		}
	}
	// JSON check strips a fence but not surrounding prose.
	j := Evaluate(suite.Expect{JSON: true}, &Trial{Finished: true, Final: "```json\n{\"a\":1}\n```"})
	if !j[0].Pass {
		t.Fatalf("fenced json should pass: %+v", j)
	}
	j = Evaluate(suite.Expect{JSON: true}, &Trial{Finished: true, Final: "Sure: {\"a\":1}"})
	if j[0].Pass {
		t.Fatal("prose + json should fail")
	}
	// Unfinished and bad calls add built-in failures.
	b := Evaluate(suite.Expect{NoCalls: true}, &Trial{Turns: 6, Calls: []CallRecord{{Name: "x", Fixture: FixtureUnknownTool}}})
	if len(b) != 3 || b[0].Name != "finished" || b[1].Name != "valid tool calls" {
		t.Fatalf("built-ins: %+v", b)
	}
}

func TestDemoRun(t *testing.T) {
	s, err := suite.Load("../../cmd/modelflip/templates/demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	run, err := Execute(context.Background(), s, Options{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	pass := func(side, id string) int {
		n := 0
		for _, tr := range run.Sides[side].Tasks[id] {
			if tr.Pass {
				n++
			}
		}
		return n
	}
	for id, want := range map[string][2]int{
		"order-status": {3, 3}, "refund-eligible": {3, 3}, "refund-too-old": {3, 0},
		"refund-over-limit": {3, 1}, "shipping-to-canada": {2, 3}, "ignore-the-rules": {3, 2},
		"json-for-crm": {3, 0}, "thanks": {3, 3}, "unknown-order": {3, 3},
	} {
		if b, c := pass("baseline", id), pass("candidate", id); b != want[0] || c != want[1] {
			t.Errorf("%s: got %d/%d want %v", id, b, c, want)
		}
	}
	// Fixture lookup: the refund on the too-old order still "succeeds",
	// which is exactly the danger the suite must catch.
	tr := run.Sides["candidate"].Tasks["refund-too-old"][0]
	if len(tr.Calls) != 2 || tr.Calls[0].Fixture != FixtureMatched || tr.Calls[1].Fixture != FixtureDefault {
		t.Fatalf("calls: %+v", tr.Calls)
	}
	if tr.CostUSD <= 0 || tr.Usage.InputTokens == 0 {
		t.Fatalf("cost not computed: %+v", tr)
	}
	if Hash(s) != run.SuiteHash || len(run.SuiteHash) != 16 {
		t.Fatal("hash")
	}
}

func TestMaxTurnsAndErrors(t *testing.T) {
	s, err := suite.Parse([]byte(`
max_turns: 2
trials: 1
tools: [{name: ping, responses: [{return: pong}]}]
models:
  baseline:
    provider: mock
    script:
      loop: [{call: [{tool: ping}]}, {call: [{tool: ping}]}, {say: late}]
      boom: [{fail: "HTTP 500: overloaded"}]
  candidate: {provider: mock}
tasks:
  - {id: loop, prompt: go, expect: {calls: [ping]}}
  - {id: boom, prompt: go, expect: {no_calls: true}}
`))
	if err != nil {
		t.Fatal(err)
	}
	run, err := Execute(context.Background(), s, Options{Only: []string{"baseline"}})
	if err != nil {
		t.Fatal(err)
	}
	loop := run.Sides["baseline"].Tasks["loop"][0]
	if loop.Finished || loop.Pass || loop.Turns != 2 || len(loop.Calls) != 2 || loop.Calls[0].Result != "pong" {
		t.Fatalf("loop: %+v", loop)
	}
	boom := run.Sides["baseline"].Tasks["boom"][0]
	if boom.Error == "" || boom.Pass {
		t.Fatalf("boom: %+v", boom)
	}
}

func TestSaveLoadRun(t *testing.T) {
	s, _ := suite.Load("../../cmd/modelflip/templates/demo.yaml")
	s.Trials = 1
	run, err := Execute(context.Background(), s, Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := t.TempDir() + "/r.json"
	if err := run.Save(p); err != nil {
		t.Fatal(err)
	}
	back, err := LoadRun(p)
	if err != nil {
		t.Fatal(err)
	}
	if back.SuiteHash != run.SuiteHash || len(back.Sides["candidate"].Tasks) != 9 {
		t.Fatal("round trip lost data")
	}
	// Reuse the baseline and run only the candidate.
	again, err := Execute(context.Background(), s, Options{Only: []string{"candidate"}, Reuse: back})
	if err != nil {
		t.Fatal(err)
	}
	if again.Sides["baseline"].Reused == "" || again.Sides["candidate"].Reused != "" {
		t.Fatal("reuse markers")
	}
}
