// Package demo creates the synthetic sample developer used in demonstrations.
// All data is fictional.
package demo

import (
	"context"

	"skillpilot/internal/goals"
	"skillpilot/internal/profile"
	"skillpilot/internal/skills"
)

// Profile is the synthetic demo developer.
var Profile = profile.Input{
	DisplayName:     "Alex Rivera (demo)",
	JobTitle:        "Senior Backend Developer (PHP/Laravel)",
	ExperienceYears: 7,
	CareerGoal:      "Move from PHP into Go backend and AI agent engineering.",
	HoursPerWeek:    8,
	LearningStyle:   "hands-on",
}

// Skills are the demo developer's self-reported skills.
var Skills = []profile.SkillInput{
	{SkillID: 1, Proficiency: skills.Advanced, Years: 7},     // PHP
	{SkillID: 4, Proficiency: skills.Advanced, Years: 5},     // Laravel
	{SkillID: 92, Proficiency: skills.Advanced, Years: 7},    // SQL
	{SkillID: 5, Proficiency: skills.Advanced, Years: 6},     // MySQL
	{SkillID: 14, Proficiency: skills.Basic, Years: 1},       // PostgreSQL
	{SkillID: 7, Proficiency: skills.Intermediate, Years: 5}, // JavaScript
	{SkillID: 21, Proficiency: skills.Advanced, Years: 7},    // HTML
	{SkillID: 22, Proficiency: skills.Intermediate, Years: 6},
	{SkillID: 377, Proficiency: skills.Advanced, Years: 6}, // REST API
	{SkillID: 256, Proficiency: skills.Advanced, Years: 6}, // JSON
	{SkillID: 233, Proficiency: skills.Advanced, Years: 7}, // Git
	{SkillID: 13, Proficiency: skills.Intermediate, Years: 3},
	{SkillID: 204, Proficiency: skills.Intermediate, Years: 5},
	{SkillID: 52, Proficiency: skills.Beginner, Years: 0.5}, // Golang
	{SkillID: 559, Proficiency: skills.Basic, Years: 0.5},   // Prompt Engineering
}

// GoalTemplate is the demo's initial goal.
const GoalTemplate = "go-backend"

// Create builds a fresh demo profile with skills and an active goal.
func Create(ctx context.Context, ps *profile.Store, gs *goals.Store) (profile.Profile, error) {
	p, err := ps.Create(ctx, Profile, true)
	if err != nil {
		return p, err
	}
	for _, s := range Skills {
		if err := ps.UpsertSkill(ctx, p.ID, s); err != nil {
			return p, err
		}
	}
	if _, err := gs.ActivateTemplate(ctx, p.ID, GoalTemplate); err != nil {
		return p, err
	}
	return ps.Get(ctx, p.ID)
}
