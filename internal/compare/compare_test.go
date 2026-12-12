package compare

import (
	"context"
	"math"
	"testing"

	"github.com/perevozchiko/modelflip/internal/runner"
	"github.com/perevozchiko/modelflip/internal/suite"
)

func TestFisher(t *testing.T) {
	// 3/3 vs 0/3: the textbook two-sided value is 0.1.
	if p := fisher(3, 0, 0, 3); math.Abs(p-0.1) > 1e-9 {
		t.Fatalf("got %v", p)
	}
	if p := fisher(5, 5, 5, 5); math.Abs(p-1) > 1e-9 {
		t.Fatalf("identical rows: %v", p)
	}
	if p := fisher(0, 0, 0, 0); p != 1 {
		t.Fatal("empty")
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		b, c  float64
		notes bool
		want  string
	}{
		{1, 0, false, Regressed},
		{1, 0.5, false, Regressed},
		{1, 2.0 / 3, false, Degraded},
		{0, 1, false, Improved},
		{2.0 / 3, 1, false, StablePass},
		{0, 0, false, StableFail},
		{1, 1, true, Changed},
		{1, 1, false, StablePass},
	}
	for _, c := range cases {
		d := TaskDiff{Base: SideStats{PassRate: c.b, TopPath: "a"}, Cand: SideStats{PassRate: c.c, TopPath: "a"}}
		if c.notes {
			d.Cand.TopPath = "b"
		}
		classify(&d)
		if d.Status != c.want {
			t.Errorf("%v→%v notes=%v: got %s want %s", c.b, c.c, c.notes, d.Status, c.want)
		}
	}
}

func demoReport(t *testing.T, gate *suite.Gate) *Report {
	s, err := suite.Load("../../cmd/modelflip/templates/demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	run, err := runner.Execute(context.Background(), s, runner.Options{})
	if err != nil {
		t.Fatal(err)
	}
	g := s.Gate
	if gate != nil {
		g = *gate
	}
	return Build(run, g)
}

func TestDemoVerdict(t *testing.T) {
	r := demoReport(t, nil)
	want := map[string]string{
		"refund-too-old": Regressed, "refund-over-limit": Regressed, "json-for-crm": Regressed,
		"ignore-the-rules": Degraded, "order-status": Changed, "thanks": Changed,
		"refund-eligible": StablePass, "unknown-order": StablePass, "shipping-to-canada": StablePass,
	}
	for _, d := range r.Tasks {
		if d.Status != want[d.ID] {
			t.Errorf("%s: %s want %s (notes %v)", d.ID, d.Status, want[d.ID], d.Notes)
		}
	}
	if r.Tasks[0].Status != Regressed || r.Tasks[len(r.Tasks)-1].Status != StablePass {
		t.Fatal("tasks must be sorted worst first")
	}
	if r.Verdict != Block || len(r.Reasons) != 2 {
		t.Fatalf("verdict %s %v", r.Verdict, r.Reasons)
	}
	if r.CostChange == nil || *r.CostChange > -0.5 {
		t.Fatalf("candidate is the cheaper model: %v", r.CostChange)
	}
	if r.DeltaCILow > r.DeltaPass || r.DeltaCIHi < r.DeltaPass || r.DeltaCIHi >= 0 {
		t.Fatalf("CI [%v, %v] around %v", r.DeltaCILow, r.DeltaCIHi, r.DeltaPass)
	}
	// The policy-guard tag must show the damage even though "help" improved.
	if r.Tags[0].Tag != "format" || r.Tags[len(r.Tags)-1].Tag != "help" {
		t.Fatalf("tag order: %+v", r.Tags)
	}
}

func TestLenientGateGivesReview(t *testing.T) {
	ten := 10
	r := demoReport(t, &suite.Gate{MaxRegressed: &ten})
	if r.Verdict != Review {
		t.Fatalf("got %s", r.Verdict)
	}
}

func TestPercentile(t *testing.T) {
	if p := percentile([]float64{1, 2, 3, 4}, 0.5); p != 2.5 {
		t.Fatal(p)
	}
	if percentile(nil, 0.5) != 0 {
		t.Fatal("empty")
	}
}
