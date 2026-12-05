package roadmap_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
	"skillpilot/internal/bootstrap"
	"skillpilot/internal/goals"
	"skillpilot/internal/profile"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skills"
	"skillpilot/internal/testdb"
)

type fixture struct {
	pool     *pgxpool.Pool
	profiles *profile.Store
	goals    *goals.Store
	svc      *roadmap.Service
}

func setup(t *testing.T) fixture {
	pool := testdb.New(t)
	g, err := bootstrap.ReferenceData(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	p := profile.NewStore(pool, g)
	gs := goals.NewStore(pool, g)
	return fixture{pool, p, gs, roadmap.NewService(pool, g, p, gs)}
}

func TestBuildTransitionAndReplan(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	u, _ := f.profiles.Create(ctx, profile.Input{DisplayName: "Dev"}, false)
	_ = f.profiles.UpsertSkill(ctx, u.ID, profile.SkillInput{SkillID: 52, Proficiency: skills.Intermediate})

	if _, err := f.svc.Build(ctx, u.ID, "no goal"); !apperr.IsValidation(err) {
		t.Fatalf("building without a goal must fail validation, got %v", err)
	}
	if _, err := f.goals.ActivateTemplate(ctx, u.ID, "go-backend"); err != nil {
		t.Fatal(err)
	}
	p1, err := f.svc.Build(ctx, u.ID, "initial")
	if err != nil {
		t.Fatal(err)
	}
	if p1.Version != 1 || len(p1.Steps) == 0 {
		t.Fatalf("path: %+v", p1)
	}
	if stale, _ := f.svc.Stale(ctx, u.ID, p1); stale {
		t.Fatal("fresh path reported stale")
	}

	next, ok := p1.Next()
	if !ok {
		t.Fatal("expected next step")
	}
	// A step with unmet prerequisites cannot start.
	for _, st := range p1.Steps {
		if !p1.PrereqsDone(st) {
			_, err := f.svc.Transition(ctx, u.ID, roadmap.TransitionInput{StepID: st.ID, To: roadmap.InProgress, Origin: "manual"})
			if !errors.Is(err, apperr.ErrConflict) || !errors.Is(err, roadmap.ErrPrerequisites) {
				t.Fatalf("expected prerequisite conflict, got %v", err)
			}
			break
		}
	}

	// Duplicate submissions: concurrent identical completions produce exactly one event.
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = f.svc.Transition(ctx, u.ID, roadmap.TransitionInput{StepID: next.ID, To: roadmap.Completed, Origin: "manual"})
		}()
	}
	wg.Wait()
	events, _ := f.svc.Events(ctx, u.ID, 10)
	if len(events) != 1 || events[0].ToStatus != roadmap.Completed {
		t.Fatalf("expected exactly one completion event, got %+v", events)
	}
	res, err := f.svc.Transition(ctx, u.ID, roadmap.TransitionInput{StepID: next.ID, To: roadmap.Completed, Origin: "manual"})
	if err != nil || res.Changed {
		t.Fatalf("repeat must be a no-op: %+v %v", res, err)
	}
	stale := roadmap.NotStarted
	if _, err := f.svc.Transition(ctx, u.ID, roadmap.TransitionInput{StepID: next.ID, To: roadmap.InProgress, Expected: &stale, Origin: "manual"}); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("stale expected status must conflict, got %v", err)
	}

	// Another user cannot touch this step.
	other, _ := f.profiles.Create(ctx, profile.Input{DisplayName: "Other"}, false)
	if _, err := f.svc.Transition(ctx, other.ID, roadmap.TransitionInput{StepID: next.ID, To: roadmap.Skipped, Origin: "manual"}); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("expected not found for foreign step, got %v", err)
	}

	// Editing the goal marks the path stale; replanning keeps the completed step.
	goal, _ := f.goals.Active(ctx, u.ID)
	if err := f.goals.SetRequirement(ctx, u.ID, goal.ID, 88, skills.Basic); err != nil {
		t.Fatal(err)
	}
	if stale, _ := f.svc.Stale(ctx, u.ID, p1); !stale {
		t.Fatal("path should be stale after goal edit")
	}
	p2, err := f.svc.Build(ctx, u.ID, "goal edited")
	if err != nil {
		t.Fatal(err)
	}
	carried := false
	for _, st := range p2.Steps {
		if st.SkillID == next.SkillID && st.Status == roadmap.Completed && st.CarriedFrom != nil && *st.CarriedFrom == next.ID {
			carried = true
		}
	}
	if p2.Version != 2 || !carried {
		t.Fatalf("completed step not carried into v2: %+v", p2.Steps)
	}

	// Switching goal entirely: completed work is preserved in history.
	if _, err := f.goals.ActivateTemplate(ctx, u.ID, "ai-engineer"); err != nil {
		t.Fatal(err)
	}
	p3, err := f.svc.Build(ctx, u.ID, "goal changed")
	if err != nil {
		t.Fatal(err)
	}
	hist, _ := f.svc.History(ctx, u.ID)
	if len(hist) != 3 || hist[0].Version != 3 || hist[0].Status != "active" || hist[2].Status != "superseded" {
		t.Fatalf("history: %+v", hist)
	}
	if len(p3.Summary.Added) == 0 {
		t.Fatalf("expected added steps in summary: %+v", p3.Summary)
	}
	v1, err := f.svc.Version(ctx, u.ID, 1)
	if err != nil || len(v1.Steps) != len(p1.Steps) {
		t.Fatalf("old version must remain intact: %v", err)
	}
}

func TestAcceptLevelAndMove(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	u, _ := f.profiles.Create(ctx, profile.Input{DisplayName: "Dev"}, false)
	_, _ = f.goals.ActivateTemplate(ctx, u.ID, "fullstack-go")
	p, err := f.svc.Build(ctx, u.ID, "initial")
	if err != nil {
		t.Fatal(err)
	}
	first := p.Steps[0]
	if _, err := f.svc.AcceptLevel(ctx, u.ID, first.ID); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("accepting an unfinished step must conflict, got %v", err)
	}
	if _, err := f.svc.Transition(ctx, u.ID, roadmap.TransitionInput{StepID: first.ID, To: roadmap.Completed, Origin: "manual"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AcceptLevel(ctx, u.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	us, _ := f.profiles.Skills(ctx, u.ID)
	if len(us) != 1 || us[0].SkillID != first.SkillID || us[0].Source != "milestone" || us[0].Proficiency != first.TargetLevel {
		t.Fatalf("profile not updated from milestone: %+v", us)
	}

	if err := f.svc.Move(ctx, u.ID, first.ID, -1); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("moving top step up must conflict, got %v", err)
	}
	// Find two adjacent steps without a prerequisite relation and swap them.
	for i := 0; i+1 < len(p.Steps); i++ {
		a, b := p.Steps[i], p.Steps[i+1]
		dep := false
		for _, pr := range b.Prerequisites {
			dep = dep || pr == a.SkillID
		}
		if dep {
			if err := f.svc.Move(ctx, u.ID, a.ID, 1); !errors.Is(err, apperr.ErrConflict) {
				t.Fatalf("moving a prerequisite after its dependant must conflict, got %v", err)
			}
			continue
		}
		if err := f.svc.Move(ctx, u.ID, a.ID, 1); err != nil {
			t.Fatal(err)
		}
		after, _ := f.svc.Active(ctx, u.ID)
		if after.Steps[i].ID != b.ID || after.Steps[i+1].ID != a.ID {
			t.Fatal("steps not swapped")
		}
		return
	}
	t.Fatal("no swappable pair found")
}
