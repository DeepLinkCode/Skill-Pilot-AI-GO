package gaps

import (
	"testing"

	"skillpilot/internal/skills"
)

// JSON(1) → REST(2) → OpenAI(3) ← Prompting(4); Tools(5) needs 3,4.
func testGraph(t *testing.T) *skills.Graph {
	t.Helper()
	g, err := skills.NewGraph([]skills.Skill{
		{ID: 1, Name: "JSON"}, {ID: 2, Name: "REST"}, {ID: 3, Name: "OpenAI"},
		{ID: 4, Name: "Prompting"}, {ID: 5, Name: "Tools"}, {ID: 6, Name: "Go"},
	}, map[int][]int{2: {1}, 3: {1, 2}, 5: {3, 4}})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestAnalyzeClassifiesRequirements(t *testing.T) {
	g := testGraph(t)
	res := Analyze(g, map[int]skills.Level{6: skills.Expert, 3: skills.Basic}, []Requirement{
		{6, skills.Advanced},     // met (above target)
		{3, skills.Intermediate}, // partial
		{5, skills.Intermediate}, // missing
	})
	byID := map[int]Item{}
	for _, it := range res.Items {
		byID[it.SkillID] = it
	}
	if byID[6].Status != StatusMet || byID[3].Status != StatusPartial || byID[5].Status != StatusMissing {
		t.Fatalf("unexpected statuses: %+v", res.Items)
	}
	if res.Met != 1 || res.Partial != 1 || res.Missing != 1 {
		t.Fatalf("counts: %+v", res)
	}
	// Implied: JSON, REST (via OpenAI and Tools) and Prompting (via Tools).
	for _, id := range []int{1, 2, 4} {
		if !byID[id].Implied || byID[id].Target != ImpliedLevel {
			t.Fatalf("skill %d should be an implied gap: %+v", id, byID[id])
		}
	}
	if res.Implied != 3 {
		t.Fatalf("implied count = %d", res.Implied)
	}
	// Coverage = (4 + 2 + 0) / (4 + 3 + 3) = 60%.
	if res.CoveragePct != 60 {
		t.Fatalf("coverage = %d", res.CoveragePct)
	}
}

func TestAnalyzeOrdersDependenciesFirst(t *testing.T) {
	g := testGraph(t)
	res := Analyze(g, nil, []Requirement{{5, skills.Intermediate}})
	pos := map[int]int{}
	for i, it := range res.Gaps() {
		pos[it.SkillID] = i
	}
	if !(pos[1] < pos[2] && pos[2] < pos[3] && pos[3] < pos[5] && pos[4] < pos[5]) {
		t.Fatalf("bad order: %+v", res.Gaps())
	}
}

func TestAnalyzeSkipsPrerequisitesAlreadyHeld(t *testing.T) {
	g := testGraph(t)
	res := Analyze(g, map[int]skills.Level{1: skills.Basic, 2: skills.Intermediate}, []Requirement{{3, skills.Basic}})
	for _, it := range res.Items {
		if it.Implied {
			t.Fatalf("no implied gaps expected, got %+v", it)
		}
	}
}

func TestAnalyzeIgnoresUnknownAndInvalidRequirements(t *testing.T) {
	g := testGraph(t)
	res := Analyze(g, nil, []Requirement{{999, skills.Basic}, {6, 0}, {6, 9}})
	if len(res.Items) != 0 || res.CoveragePct != 100 {
		t.Fatalf("expected empty analysis: %+v", res)
	}
}

func TestAnalyzeAllMet(t *testing.T) {
	g := testGraph(t)
	res := Analyze(g, map[int]skills.Level{6: skills.Expert}, []Requirement{{6, skills.Expert}})
	if res.CoveragePct != 100 || len(res.Gaps()) != 0 {
		t.Fatalf("%+v", res)
	}
}
