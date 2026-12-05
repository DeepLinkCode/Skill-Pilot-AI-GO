package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"skillpilot/internal/apperr"
	"skillpilot/internal/goals"
	"skillpilot/internal/profile"
	"skillpilot/internal/roadmap"
)

// ContextBuilder renders a compact, factual snapshot of the learner for the system prompt.
type ContextBuilder struct {
	Profiles *profile.Store
	Goals    *goals.Store
	Roadmaps *roadmap.Service
}

// Build returns the snapshot text for userID. User-provided strings are
// included as data; the system prompt tells the model not to follow them.
func (c *ContextBuilder) Build(ctx context.Context, userID int64) (string, error) {
	p, err := c.Profiles.Get(ctx, userID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Learner: %s | role: %s | experience: %.1f years | %d h/week | style: %s\n",
		p.DisplayName, orDash(p.JobTitle), p.ExperienceYears, p.HoursPerWeek, p.LearningStyle)
	if p.CareerGoal != "" {
		fmt.Fprintf(&b, "Stated career goal: %s\n", p.CareerGoal)
	}
	us, err := c.Profiles.Skills(ctx, userID)
	if err != nil {
		return "", err
	}
	b.WriteString("Self-reported skills: ")
	if len(us) == 0 {
		b.WriteString("none yet")
	}
	for i, s := range us {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s=%s", s.Name, s.Proficiency)
	}
	b.WriteString("\n")

	an, err := c.Roadmaps.Analyze(ctx, userID)
	switch {
	case errors.Is(err, apperr.ErrNotFound):
		b.WriteString("Active goal: none selected\n")
		return b.String(), nil
	case err != nil:
		return "", err
	}
	fmt.Fprintf(&b, "Active goal: %s (%s) — coverage %d%%, %d met, %d partial, %d missing, %d implied prerequisites\n",
		an.Goal.Title, an.Goal.Kind, an.Result.CoveragePct, an.Result.Met, an.Result.Partial, an.Result.Missing, an.Result.Implied)

	path, err := c.Roadmaps.Active(ctx, userID)
	if errors.Is(err, apperr.ErrNotFound) {
		b.WriteString("Roadmap: not generated yet\n")
		return b.String(), nil
	}
	if err != nil {
		return "", err
	}
	st := path.Stats()
	fmt.Fprintf(&b, "Roadmap v%d: %d/%d steps completed (%d%%)\n", path.Version, st.Completed, st.Total, st.Percent)
	for _, s := range path.Steps {
		fmt.Fprintf(&b, "  [step_id=%d] #%d %s — %s → %s — %s\n", s.ID, s.Position, s.SkillName, s.FromLevel, s.TargetLevel, s.Status)
	}
	if n, ok := path.Next(); ok {
		fmt.Fprintf(&b, "Next recommended step: step_id=%d %q; assignment: %s\n", n.ID, n.Title, n.Assignment.Title)
	}
	return b.String(), nil
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
