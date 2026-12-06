package assignments_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"skillpilot/internal/apperr"
	"skillpilot/internal/assignments"
	"skillpilot/internal/bootstrap"
	"skillpilot/internal/goals"
	"skillpilot/internal/llm"
	"skillpilot/internal/profile"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/testdb"
)

func TestSubmitWithLLMFallbackAndDedup(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	g, _ := bootstrap.ReferenceData(ctx, pool)
	ps := profile.NewStore(pool, g)
	gs := goals.NewStore(pool, g)
	rs := roadmap.NewService(pool, g, ps, gs)

	u, _ := ps.Create(ctx, profile.Input{DisplayName: "Dev"}, false)
	_, _ = gs.ActivateTemplate(ctx, u.ID, "go-backend")
	path, err := rs.Build(ctx, u.ID, "initial")
	if err != nil {
		t.Fatal(err)
	}
	step := path.Steps[0]

	scripted := &llm.Scripted{Steps: []llm.Step{
		{Response: llm.Response{Content: `{"score": 91, "passed": true, "strengths": ["clear"], "issues": [], "recommendations": [], "next_action": "Mark complete"}`, Model: "test-model"}},
		{Response: llm.Response{Content: `{"score": "oops"}`}},
	}}
	ev := assignments.NewEvaluator(pool, rs, func(context.Context, int64) llm.Provider { return scripted }, time.Second)

	r1, err := ev.Submit(ctx, u.ID, step.ID, "package main\nfunc main() {}")
	if err != nil || r1.Source != assignments.SourceLLM || !r1.Passed || r1.Model != "test-model" || r1.Content != "package main\nfunc main() {}" {
		t.Fatalf("llm evaluation: %+v %v", r1, err)
	}
	// The submitted solution is stored and returned with the latest evaluation for the step.
	latest, err := ev.LatestByStep(ctx, u.ID)
	if err != nil || latest[step.ID].ID != r1.ID || latest[step.ID].Content != "package main\nfunc main() {}" {
		t.Fatalf("latest: %+v %v", latest[step.ID], err)
	}
	// Identical resubmission returns the stored evaluation without another LLM call.
	r2, err := ev.Submit(ctx, u.ID, step.ID, "  package main\nfunc main() {}  ")
	if err != nil || !r2.Duplicate || r2.ID != r1.ID || len(scripted.Requests) != 1 {
		t.Fatalf("duplicate: %+v %v requests=%d", r2, err, len(scripted.Requests))
	}
	// Invalid model output falls back to the heuristic and says so.
	r3, err := ev.Submit(ctx, u.ID, step.ID, "a different attempt")
	if err != nil || r3.Source != assignments.SourceHeuristic || !strings.Contains(r3.Notice, "validation") {
		t.Fatalf("fallback: %+v %v", r3, err)
	}
	if ok, _ := ev.HasPassed(ctx, u.ID, step.ID); !ok {
		t.Fatal("expected a passing evaluation on record")
	}

	// Simulated outage and disabled provider both degrade to the heuristic.
	for _, p := range []llm.Provider{llm.Failing{Kind: llm.KindUnavailable}, llm.Disabled{}} {
		e := assignments.NewEvaluator(pool, rs, func(context.Context, int64) llm.Provider { return p }, time.Second)
		r, err := e.Submit(ctx, u.ID, step.ID, "attempt for "+p.Name())
		if err != nil || r.Source != assignments.SourceHeuristic || r.Notice == "" {
			t.Fatalf("%s: %+v %v", p.Name(), r, err)
		}
	}

	if _, err := ev.Submit(ctx, u.ID, step.ID, "   "); !apperr.IsValidation(err) {
		t.Fatalf("empty submission: %v", err)
	}
	other, _ := ps.Create(ctx, profile.Input{DisplayName: "Other"}, false)
	if _, err := ev.Submit(ctx, other.ID, step.ID, "x"); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("foreign step: %v", err)
	}
	hist, _ := ev.History(ctx, u.ID, 10)
	if len(hist) != 4 {
		t.Fatalf("history: %d", len(hist))
	}
}

// Replanning creates new step rows; submissions for an unchanged assignment must stay attached.
func TestEvaluationsFollowCarriedSteps(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	g, _ := bootstrap.ReferenceData(ctx, pool)
	ps := profile.NewStore(pool, g)
	gs := goals.NewStore(pool, g)
	rs := roadmap.NewService(pool, g, ps, gs)
	u, _ := ps.Create(ctx, profile.Input{DisplayName: "Dev"}, false)
	_, _ = gs.ActivateTemplate(ctx, u.ID, "go-backend")
	v1, err := rs.Build(ctx, u.ID, "initial")
	if err != nil {
		t.Fatal(err)
	}
	ev := assignments.NewEvaluator(pool, rs, func(context.Context, int64) llm.Provider { return llm.Disabled{} }, time.Second)
	old := v1.Steps[0]
	r1, err := ev.Submit(ctx, u.ID, old.ID, "my solution v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE assignment_evaluations SET passed = true WHERE id = $1`, r1.ID); err != nil {
		t.Fatal(err)
	}

	v2, err := rs.Build(ctx, u.ID, "replan")
	if err != nil {
		t.Fatal(err)
	}
	var carried roadmap.Step
	for _, st := range v2.Steps {
		if st.SkillID == old.SkillID {
			carried = st
		}
	}
	if carried.ID == 0 || carried.ID == old.ID {
		t.Fatalf("expected a new carried step, got %+v", carried)
	}
	latest, err := ev.LatestByStep(ctx, u.ID)
	if err != nil || latest[carried.ID].ID != r1.ID || latest[carried.ID].StepID != carried.ID || latest[carried.ID].Content != "my solution v1" {
		t.Fatalf("evaluation not carried to the new version: %+v %v", latest[carried.ID], err)
	}
	if ok, err := ev.HasPassed(ctx, u.ID, carried.ID); err != nil || !ok {
		t.Fatalf("passing evaluation not recognised after replan: %v %v", ok, err)
	}
	other, _ := ps.Create(ctx, profile.Input{DisplayName: "Other"}, false)
	if m, _ := ev.LatestByStep(ctx, other.ID); len(m) != 0 {
		t.Fatalf("another user must not see these evaluations: %v", m)
	}
}
