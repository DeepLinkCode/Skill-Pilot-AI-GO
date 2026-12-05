package skills

import (
	"errors"
	"slices"
	"strings"
	"testing"

	skillpilot "skillpilot"
)

func ip(i int) *int { return &i }

func TestParseOfficialTaxonomy(t *testing.T) {
	ext, err := skillpilot.Seeds.ReadFile("seeds/taxonomy.json")
	if err != nil {
		t.Fatal(err)
	}
	g, err := Parse(skillpilot.SkillsJSON, ext)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if g.Len() < 100 {
		t.Fatalf("expected official 100 skills plus extensions, got %d", g.Len())
	}
	pg, _ := g.Get(14)
	if pg.Name != "PostgreSQL" || pg.Source != SourceOfficial || *pg.ParentID != 92 {
		t.Fatalf("official skill not preserved: %+v", pg)
	}
	if s, _ := g.Get(10004); s.Source != SourceExtension {
		t.Fatal("extension skill must be marked as extension")
	}
	// Power BI → Power Platform → MS 365 exercises multi-level ancestry.
	if got := g.Ancestors(130); !slices.Equal(got, []int{749, 743}) {
		t.Fatalf("ancestors: %v", got)
	}
	if g.Category(130) != 743 {
		t.Fatal("category should be the root ancestor")
	}
}

func TestNewGraphRejectsMalformedData(t *testing.T) {
	cases := []struct {
		name    string
		skills  []Skill
		prereq  map[int][]int
		problem string
	}{
		{"duplicate id", []Skill{{ID: 1, Name: "A"}, {ID: 1, Name: "B"}}, nil, "duplicate skill id"},
		{"duplicate name", []Skill{{ID: 1, Name: "Go"}, {ID: 2, Name: "go"}}, nil, "duplicate skill name"},
		{"unknown parent", []Skill{{ID: 1, Name: "A", ParentID: ip(9)}}, nil, "unknown parent"},
		{"self parent", []Skill{{ID: 1, Name: "A", ParentID: ip(1)}}, nil, "own parent"},
		{"parent cycle", []Skill{{ID: 1, Name: "A", ParentID: ip(2)}, {ID: 2, Name: "B", ParentID: ip(1)}}, nil, "parent cycle"},
		{"prereq cycle", []Skill{{ID: 1, Name: "A"}, {ID: 2, Name: "B"}, {ID: 3, Name: "C"}},
			map[int][]int{1: {2}, 2: {3}, 3: {1}}, "prerequisite cycle"},
		{"unknown prereq", []Skill{{ID: 1, Name: "A"}}, map[int][]int{1: {5}}, "unknown prerequisite"},
		{"empty name", []Skill{{ID: 1, Name: "  "}}, nil, "empty name"},
		{"extension id range", []Skill{{ID: 5, Name: "X", Source: SourceExtension}}, nil, "must use an id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewGraph(tc.skills, tc.prereq)
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("expected ValidationError, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.problem) {
				t.Fatalf("error %q does not mention %q", err, tc.problem)
			}
		})
	}
}

func TestParseRejectsUnknownFields(t *testing.T) {
	if _, err := Parse([]byte(`[{"id":1,"name":"A","parent_id":null,"oops":1}]`), []byte(`{"version":1}`)); err == nil {
		t.Fatal("expected strict decode failure")
	}
}

func TestTopoOrderRespectsPrerequisites(t *testing.T) {
	g, err := NewGraph([]Skill{
		{ID: 1, Name: "JSON"}, {ID: 2, Name: "REST"}, {ID: 3, Name: "OpenAI"},
		{ID: 4, Name: "Prompting"}, {ID: 5, Name: "Tools"}, {ID: 6, Name: "Agents"},
	}, map[int][]int{2: {1}, 3: {1, 2}, 5: {3, 4}, 6: {5}})
	if err != nil {
		t.Fatal(err)
	}
	order := g.TopoOrder([]int{6, 5, 4, 3, 2, 1}, nil)
	pos := map[int]int{}
	for i, id := range order {
		pos[id] = i
	}
	for skill, reqs := range map[int][]int{2: {1}, 3: {1, 2}, 5: {3, 4}, 6: {5}} {
		for _, r := range reqs {
			if pos[r] > pos[skill] {
				t.Fatalf("%d must come before %d in %v", r, skill, order)
			}
		}
	}
	// Deterministic: identical input yields identical output.
	if again := g.TopoOrder([]int{1, 2, 3, 4, 5, 6}, nil); !slices.Equal(order, again) {
		t.Fatalf("non-deterministic order: %v vs %v", order, again)
	}
	if got := g.PrerequisiteClosure(6); !slices.Equal(got, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("closure: %v", got)
	}
	if g.Depth(6) != 4 || g.Depth(1) != 0 {
		t.Fatalf("depth: %d %d", g.Depth(6), g.Depth(1))
	}
}

func TestSearch(t *testing.T) {
	g, _ := NewGraph([]Skill{{ID: 1, Name: "PostgreSQL"}, {ID: 2, Name: "MySQL"}, {ID: 3, Name: "Go"}}, nil)
	got := g.Search("sql", 10)
	if len(got) != 2 || got[0].Name != "MySQL" {
		t.Fatalf("search: %+v", got)
	}
}
