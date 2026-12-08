package library_test

import (
	"strings"
	"testing"

	"skillpilot/internal/bootstrap"
	"skillpilot/internal/library"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skills"
)

func graph(t *testing.T) *skills.Graph {
	t.Helper()
	g, err := bootstrap.Graph()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestEmbeddedCatalogIsValid(t *testing.T) {
	g := graph(t)
	c, err := bootstrap.Catalog(g)
	if err != nil {
		t.Fatal(err)
	}
	if c.Skills() < 20 {
		t.Fatalf("expected the curated catalog to cover the demo goals, got %d skills", c.Skills())
	}
	golang := g.Search("Golang", 1)[0].ID
	if list, from := c.For(g, golang); len(list) == 0 || from != "" || list[0].Kind != "docs" && list[0].Kind != "tutorial" {
		t.Fatalf("Golang resources should exist and be ordered docs/tutorial first: %+v %q", list, from)
	}
}

func TestParseRejectsBadEntries(t *testing.T) {
	g := graph(t)
	cases := map[string]string{
		`{"skills":{"Nope":[{"title":"x","url":"https://a.b","kind":"docs","note":""}]}}`:      "unknown skill",
		`{"skills":{"Golang":[{"title":"x","url":"http://a.b","kind":"docs","note":""}]}}`:     "https",
		`{"skills":{"Golang":[{"title":"x","url":"javascript:x","kind":"docs","note":""}]}}`:   "https",
		`{"skills":{"Golang":[{"title":"x","url":"https://a.b","kind":"video","note":""}]}}`:   "unknown kind",
		`{"skills":{"Golang":[{"title":" ","url":"https://a.b","kind":"docs","note":""}]}}`:    "empty title",
		`{"skills":{"Golang":[{"title":"x","url":"https://a.b","kind":"docs","extra":true}]}}`: "unknown field",
	}
	for in, want := range cases {
		if _, err := library.Parse([]byte(in), g); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", in, err, want)
		}
	}
}

func TestParseLLMGuideOnlyLinksCuratedReferences(t *testing.T) {
	res := []library.Resource{{Title: "A", URL: "https://a.example"}, {Title: "B", URL: "https://b.example"}}
	g, err := library.ParseLLMGuide("```json\n"+`{"overview":"Learn it.","concepts":["c1"],"plan":["p1 [2]"],"pitfalls":[],"practice":"do",`+
		`"references":[2, 9, 0, 2, -1]}`+"\n```", res)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Resources) != 1 || g.Resources[0].URL != "https://b.example" || g.Source != library.SourceLLM {
		t.Fatalf("out-of-range and duplicate references must be dropped: %+v", g.Resources)
	}
	if g.Plan[0] != "p1 (B)" {
		t.Fatalf("citations must name the reference: %q", g.Plan[0])
	}
	for _, bad := range []string{`not json`, `{"overview":"","concepts":["x"],"plan":["y"]}`, `{"overview":"o","concepts":[],"plan":["y"]}`} {
		if _, err := library.ParseLLMGuide(bad, res); err == nil {
			t.Errorf("expected rejection of %s", bad)
		}
	}
}

func TestFallbackGuideUsesMilestoneAndReferences(t *testing.T) {
	st := roadmap.Step{SkillName: "Go Testing", FromLevel: skills.None, TargetLevel: skills.Intermediate, EstimatedHours: 20,
		Objectives: []string{"Write table tests"},
		Assignment: roadmap.Assignment{Title: "Table tests", Brief: "Test a parser.", Rubric: []roadmap.Criterion{{Description: "Uses t.Run"}}}}
	res := []library.Resource{{Title: "Package testing", Kind: "docs"}, {Title: "Add a test", Kind: "tutorial"}}
	g := library.Fallback(st, res)
	joined := strings.Join(g.Plan, "|")
	if g.Source != library.SourceCurated || !strings.Contains(joined, "Add a test") || !strings.Contains(joined, "Table tests") ||
		g.Practice != "Test a parser." || g.Pitfalls[0] != "Reviewers check: Uses t.Run" || g.Concepts[0] != "Write table tests" {
		t.Fatalf("fallback guide: %+v", g)
	}
}
