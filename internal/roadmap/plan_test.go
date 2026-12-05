package roadmap

import (
	"errors"
	"testing"

	"skillpilot/internal/gaps"
	"skillpilot/internal/skills"
)

func graph(t *testing.T) *skills.Graph {
	t.Helper()
	g, err := skills.NewGraph([]skills.Skill{
		{ID: 1, Name: "JSON"}, {ID: 2, Name: "REST"}, {ID: 3, Name: "OpenAI"},
		{ID: 4, Name: "Prompting"}, {ID: 5, Name: "Tools"}, {ID: 6, Name: "Go"}, {ID: 7, Name: "Docker"},
	}, map[int][]int{2: {1}, 3: {1, 2}, 5: {3, 4}})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestPlanOrdersPrerequisitesFirstAndFillsContent(t *testing.T) {
	g := graph(t)
	res := gaps.Analyze(g, map[int]skills.Level{6: skills.Basic}, []gaps.Requirement{
		{SkillID: 5, Target: skills.Intermediate}, {SkillID: 6, Target: skills.Advanced},
	})
	drafts := Plan(g, res, Prefs{LearningStyle: "hands-on"})
	pos := map[int]int{}
	for i, d := range drafts {
		pos[d.SkillID] = i
		if d.Content.Title == "" || len(d.Content.Objectives) == 0 || d.Content.EstimatedHours <= 0 ||
			len(d.Content.Assignment.Rubric) == 0 || d.Content.CompletionCriteria == "" {
			t.Fatalf("incomplete content for %d: %+v", d.SkillID, d.Content)
		}
		for _, p := range d.Prerequisites {
			if pos[p] >= i {
				t.Fatalf("prerequisite %d after %d", p, d.SkillID)
			}
		}
	}
	if len(drafts) != 6 { // 1,2,3,4 implied + 5 + 6
		t.Fatalf("expected 6 drafts, got %d", len(drafts))
	}
	if d := drafts[pos[6]]; d.FromLevel != skills.Basic || d.TargetLevel != skills.Advanced {
		t.Fatalf("Go step levels: %+v", d)
	}
	if !drafts[pos[1]].Implied || drafts[pos[5]].Implied {
		t.Fatal("implied flags wrong")
	}
}

func TestEstimateHours(t *testing.T) {
	if EstimateHours(0, skills.Basic) != 10 || EstimateHours(skills.Basic, skills.Intermediate) != 10 || EstimateHours(3, 3) != 1 {
		t.Fatal("unexpected hour estimates")
	}
}

func TestReplanCarriesProgressAndExplainsChanges(t *testing.T) {
	g := graph(t)
	prefs := Prefs{LearningStyle: "reading"}
	prev := []PrevStep{
		{ID: 10, SkillID: 1, TargetLevel: skills.Basic, Status: Completed, Content: Content{Title: "old json"}},
		{ID: 11, SkillID: 6, TargetLevel: skills.Intermediate, Status: Completed},
		{ID: 12, SkillID: 7, TargetLevel: skills.Basic, Status: Completed},
		{ID: 13, SkillID: 2, TargetLevel: skills.Basic, Status: InProgress, Content: Content{Title: "old rest"}},
		{ID: 14, SkillID: 4, TargetLevel: skills.Basic, Status: NotStarted},
	}
	res := gaps.Analyze(g, nil, []gaps.Requirement{
		{SkillID: 1, Target: skills.Basic},    // completed, same target → kept completed
		{SkillID: 6, Target: skills.Advanced}, // completed, higher target → continues from Intermediate
		{SkillID: 2, Target: skills.Basic},    // in progress, same target → kept
		{SkillID: 3, Target: skills.Basic},    // new
	})
	out, sum := Replan(g, Plan(g, res, prefs), prev, prefs)
	by := map[int]Draft{}
	for _, d := range out {
		by[d.SkillID] = d
	}
	if d := by[1]; d.Status != Completed || d.Content.Title != "old json" || d.CarriedFrom == nil || *d.CarriedFrom != 10 {
		t.Fatalf("JSON should be carried as completed: %+v", d)
	}
	if d := by[6]; d.Status != NotStarted || d.FromLevel != skills.Intermediate || d.TargetLevel != skills.Advanced {
		t.Fatalf("Go should continue from Intermediate: %+v", d)
	}
	if d := by[2]; d.Status != InProgress || d.Content.Title != "old rest" {
		t.Fatalf("REST should keep progress: %+v", d)
	}
	if by[3].CarriedFrom != nil {
		t.Fatal("new step must not be carried")
	}
	names := func(cs []Change) map[int]bool {
		m := map[int]bool{}
		for _, c := range cs {
			m[c.SkillID] = true
		}
		return m
	}
	if !names(sum.Preserved)[7] {
		t.Fatalf("completed Docker step must be preserved in summary: %+v", sum)
	}
	if !names(sum.Dropped)[4] {
		t.Fatalf("unstarted Prompting step must be dropped: %+v", sum)
	}
	if !names(sum.Added)[3] || !names(sum.Added)[6] || !names(sum.Kept)[1] || !names(sum.Kept)[2] {
		t.Fatalf("summary: %+v", sum)
	}
}

func TestCheckTransition(t *testing.T) {
	cases := []struct {
		from, to Status
		prereqs  bool
		want     error
	}{
		{NotStarted, InProgress, true, nil},
		{NotStarted, InProgress, false, ErrPrerequisites},
		{NotStarted, Completed, false, ErrPrerequisites},
		{NotStarted, Skipped, false, nil},
		{InProgress, Completed, true, nil},
		{Completed, NotStarted, true, ErrTransition},
		{Completed, InProgress, true, nil},
		{Blocked, Completed, true, ErrTransition},
		{NotStarted, "done", true, ErrTransition},
	}
	for _, c := range cases {
		err := CheckTransition(c.from, c.to, c.prereqs)
		if (c.want == nil) != (err == nil) || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s→%s prereqs=%v: got %v want %v", c.from, c.to, c.prereqs, err, c.want)
		}
	}
}

func TestPathNextAndStats(t *testing.T) {
	p := Path{Steps: []Step{
		{ID: 1, SkillID: 1, Status: Completed, EstimatedHours: 4},
		{ID: 2, SkillID: 2, Status: Blocked, Prerequisites: []int{1}, EstimatedHours: 6},
		{ID: 3, SkillID: 3, Status: NotStarted, Prerequisites: []int{2}, EstimatedHours: 6},
		{ID: 4, SkillID: 4, Status: NotStarted, EstimatedHours: 6},
	}}
	next, ok := p.Next()
	if !ok || next.ID != 4 {
		t.Fatalf("blocked/unready steps must be skipped, got %+v", next)
	}
	p.Steps[3].Status = InProgress
	if next, _ := p.Next(); next.ID != 4 {
		t.Fatal("in-progress step should be recommended first")
	}
	s := p.Stats()
	if s.Completed != 1 || s.Blocked != 1 || s.Percent != 25 || s.HoursDone != 4 || s.HoursTotal != 22 {
		t.Fatalf("stats: %+v", s)
	}
}
