package goals_test

import (
	"context"
	"errors"
	"testing"

	"skillpilot/internal/apperr"
	"skillpilot/internal/bootstrap"
	"skillpilot/internal/gaps"
	"skillpilot/internal/goals"
	"skillpilot/internal/profile"
	"skillpilot/internal/skills"
	"skillpilot/internal/testdb"
)

func TestGoalLifecycleAndOwnership(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	g, err := bootstrap.ReferenceData(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	profiles := profile.NewStore(pool, g)
	store := goals.NewStore(pool, g)

	alice, err := profiles.Create(ctx, profile.Input{DisplayName: "Alice"}, false)
	if err != nil {
		t.Fatal(err)
	}
	bob, _ := profiles.Create(ctx, profile.Input{DisplayName: "Bob"}, false)

	tpls, err := store.Templates(ctx)
	if err != nil || len(tpls) != 4 {
		t.Fatalf("templates: %d %v", len(tpls), err)
	}

	goalID, err := store.ActivateTemplate(ctx, alice.ID, "go-backend")
	if err != nil {
		t.Fatal(err)
	}
	active, err := store.Active(ctx, alice.ID)
	if err != nil || active.ID != goalID || len(active.Requirements) == 0 {
		t.Fatalf("active goal: %+v %v", active, err)
	}

	// Editing the copy must not change the template.
	if err := store.SetRequirement(ctx, alice.ID, goalID, 88, skills.Basic); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveRequirement(ctx, alice.ID, goalID, 52); err != nil {
		t.Fatal(err)
	}
	tpls, _ = store.Templates(ctx)
	for _, tpl := range tpls {
		if tpl.TemplateKey == "go-backend" {
			for _, r := range tpl.Requirements {
				if r.SkillID == 88 {
					t.Fatal("template was modified through a user copy")
				}
			}
		}
	}

	// Bob cannot read or edit Alice's goal.
	if _, err := store.Get(ctx, bob.ID, goalID); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if err := store.SetRequirement(ctx, bob.ID, goalID, 13, skills.Expert); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if err := store.SetActive(ctx, pool, bob.ID, goalID); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if _, err := store.Active(ctx, bob.ID); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("bob has no active goal, got %v", err)
	}

	// Validation.
	if err := store.SetRequirement(ctx, alice.ID, goalID, 424242, skills.Basic); !apperr.IsValidation(err) {
		t.Fatalf("unknown skill must be a validation error, got %v", err)
	}
	if _, err := store.CreateAndActivate(ctx, alice.ID, goals.Input{Kind: "nope", Title: ""}, nil); !apperr.IsValidation(err) {
		t.Fatalf("expected validation error, got %v", err)
	}
	custom, err := store.CreateAndActivate(ctx, alice.ID,
		goals.Input{Kind: "project", Title: "Build a CLI in Go"}, []gaps.Requirement{{SkillID: 52, Target: skills.Intermediate}})
	if err != nil {
		t.Fatal(err)
	}
	active, _ = store.Active(ctx, alice.ID)
	if active.ID != custom || len(active.Requirements) != 1 {
		t.Fatalf("custom goal not active: %+v", active)
	}
}

func TestProfileSkillsGapIntegration(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	g, _ := bootstrap.ReferenceData(ctx, pool)
	profiles := profile.NewStore(pool, g)
	store := goals.NewStore(pool, g)

	p, err := profiles.Create(ctx, profile.Input{DisplayName: "Dev", ExperienceYears: 6, LearningStyle: "hands-on"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := profiles.Create(ctx, profile.Input{DisplayName: "x", LearningStyle: "telepathy"}, false); !apperr.IsValidation(err) {
		t.Fatalf("expected validation error, got %v", err)
	}
	for _, in := range []profile.SkillInput{
		{SkillID: 52, Proficiency: skills.Intermediate, Years: 2},
		{SkillID: 377, Proficiency: skills.Advanced, Years: 5},
		{SkillID: 14, Proficiency: skills.Basic, Years: 1},
	} {
		if err := profiles.UpsertSkill(ctx, p.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	if err := profiles.UpsertSkill(ctx, p.ID, profile.SkillInput{SkillID: 52, Proficiency: 7}); !apperr.IsValidation(err) {
		t.Fatalf("expected validation error, got %v", err)
	}
	if err := profiles.RemoveSkill(ctx, p.ID, 14); err != nil {
		t.Fatal(err)
	}
	if err := profiles.RemoveSkill(ctx, p.ID, 14); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("double remove: %v", err)
	}

	if err := profiles.RaiseSkillFromMilestone(ctx, pool, p.ID, 377, skills.Basic); err != nil {
		t.Fatal(err)
	}
	levels, _ := profiles.Levels(ctx, p.ID)
	if levels[377] != skills.Advanced {
		t.Fatal("milestone must never lower an existing level")
	}

	if _, err := store.ActivateTemplate(ctx, p.ID, "go-backend"); err != nil {
		t.Fatal(err)
	}
	goal, _ := store.Active(ctx, p.ID)
	res := gaps.Analyze(g, levels, goal.GapRequirements())
	if res.Met+res.Partial+res.Missing != len(goal.Requirements) || res.CoveragePct <= 0 || res.CoveragePct >= 100 {
		t.Fatalf("unexpected analysis: %+v", res)
	}
}
