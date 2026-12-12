package report

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"github.com/perevozchiko/modelflip/internal/compare"
)

type junitSuites struct {
	XMLName xml.Name     `xml:"testsuites"`
	Suites  []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Skipped  int         `xml:"skipped,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitFailure `xml:"failure,omitempty"`
	Skipped   *struct{}     `xml:"skipped,omitempty"`
	SystemOut string        `xml:"system-out,omitempty"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

// JUnit writes one test case per task: a regression is a failure, a task
// that fails on both models is skipped, everything else passes.
func JUnit(w io.Writer, r *compare.Report) error {
	s := junitSuite{Name: "modelflip: " + r.Suite + " (" + modelName(r.Base) + " → " + modelName(r.Cand) + ")"}
	for _, t := range r.Tasks {
		c := junitCase{Name: t.ID, Classname: "modelflip." + r.Suite,
			Time:      fmt.Sprintf("%.3f", t.Cand.AvgLatencyMs/1000),
			SystemOut: fmt.Sprintf("baseline %s, candidate %s\n%s", frac(t.Base), frac(t.Cand), strings.Join(t.Notes, "\n"))}
		switch t.Status {
		case compare.Regressed, compare.Degraded:
			msg := fmt.Sprintf("%s: %s → %s", Labels[t.Status], frac(t.Base), frac(t.Cand))
			c.Failure = &junitFailure{Message: msg, Type: t.Status, Body: strings.Join(t.Notes, "\n")}
			s.Failures++
		case compare.StableFail:
			c.Skipped = &struct{}{}
			s.Skipped++
		}
		s.Tests++
		s.Cases = append(s.Cases, c)
	}
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	return enc.Encode(junitSuites{Suites: []junitSuite{s}})
}
