package report

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"strings"
	"testing"

	"github.com/perevozchiko/modelflip/internal/compare"
	"github.com/perevozchiko/modelflip/internal/runner"
	"github.com/perevozchiko/modelflip/internal/suite"
)

func demo(t *testing.T) *compare.Report {
	s, err := suite.Load("../../cmd/modelflip/templates/demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	run, err := runner.Execute(context.Background(), s, runner.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return compare.Build(run, s.Gate)
}

func TestText(t *testing.T) {
	var b bytes.Buffer
	Text(&b, demo(t), false, false)
	out := b.String()
	for _, want := range []string{"DO NOT SWITCH", "REGRESSED  refund-too-old", "3/3 → 0/3", "policy-guard", "FAIL  regressed tasks", "3 task(s) unchanged"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b[") {
		t.Error("colour codes with colour off")
	}
}

func TestMarkdown(t *testing.T) {
	var b bytes.Buffer
	Markdown(&b, demo(t))
	out := b.String()
	if !strings.HasPrefix(out, "### 🔴 modelflip: DO NOT SWITCH") || !strings.Contains(out, "| `refund-too-old` | REGRESSED | 3/3 | 0/3 |") {
		t.Fatal(out)
	}
}

func TestHTML(t *testing.T) {
	var b bytes.Buffer
	if err := HTML(&b, demo(t), "test"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"<!DOCTYPE html>", "DO NOT SWITCH", "refund-too-old", "issue_refund(", "s-regressed", "By task type", "</html>"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out, "<script") {
		t.Error("report must not need scripts")
	}
}

func TestHTMLEscapesModelOutput(t *testing.T) {
	r := demo(t)
	r.Tasks[0].Cand.Sample.Final = `<img src=x onerror=alert(1)>`
	var b bytes.Buffer
	if err := HTML(&b, r, "test"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "<img src=x") {
		t.Fatal("model output must be escaped")
	}
}

func TestJUnitAndJSON(t *testing.T) {
	r := demo(t)
	var b bytes.Buffer
	if err := JUnit(&b, r); err != nil {
		t.Fatal(err)
	}
	var parsed junitSuites
	if err := xml.Unmarshal(b.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	s := parsed.Suites[0]
	if s.Tests != 9 || s.Failures != 4 || s.Skipped != 0 {
		t.Fatalf("tests=%d failures=%d skipped=%d", s.Tests, s.Failures, s.Skipped)
	}
	b.Reset()
	if err := JSON(&b, r); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b.Bytes(), &m); err != nil || m["verdict"] != "block" {
		t.Fatalf("json: %v %v", err, m["verdict"])
	}
}
