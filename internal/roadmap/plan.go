// Package roadmap turns gap analyses into ordered, versioned learning paths and
// manages progress through them.
package roadmap

import (
	"cmp"
	"slices"
	"time"

	"skillpilot/internal/gaps"
	"skillpilot/internal/skills"
)

// Status is the progress state of a step.
type Status string

const (
	NotStarted Status = "not_started"
	InProgress Status = "in_progress"
	Completed  Status = "completed"
	Blocked    Status = "blocked"
	Skipped    Status = "skipped"
)

// Statuses lists every status in display order.
var Statuses = []Status{NotStarted, InProgress, Completed, Blocked, Skipped}

// Valid reports whether s is a known status.
func (s Status) Valid() bool { return slices.Contains(Statuses, s) }

// Label is a human-readable status name.
func (s Status) Label() string {
	switch s {
	case NotStarted:
		return "Not started"
	case InProgress:
		return "In progress"
	case Completed:
		return "Completed"
	case Blocked:
		return "Blocked"
	case Skipped:
		return "Skipped"
	}
	return string(s)
}

// Done reports whether the step no longer blocks dependants.
func (s Status) Done() bool { return s == Completed || s == Skipped }

// Draft is a planned step before persistence.
type Draft struct {
	SkillID       int
	FromLevel     skills.Level
	TargetLevel   skills.Level
	Implied       bool
	RequiredBy    []int
	Prerequisites []int // in-path prerequisite skill IDs
	Content       Content
	// Carried state from a previous version.
	Status      Status
	CarriedFrom *int64
	StartedAt   *time.Time
	CompletedAt *time.Time
}

// Plan orders the unmet gaps of res into step drafts. Ordering is a stable
// topological sort over curated prerequisites, so prerequisites always come first.
func Plan(g *skills.Graph, res gaps.Result, p Prefs) []Draft {
	items := res.Gaps()
	inPath := map[int]bool{}
	for _, it := range items {
		inPath[it.SkillID] = true
	}
	drafts := make([]Draft, 0, len(items))
	for _, it := range items {
		var pre []int
		for _, pr := range g.PrerequisiteClosure(it.SkillID) {
			if inPath[pr] {
				pre = append(pre, pr)
			}
		}
		drafts = append(drafts, Draft{
			SkillID:       it.SkillID,
			FromLevel:     it.Current,
			TargetLevel:   it.Target,
			Implied:       it.Implied,
			RequiredBy:    it.RequiredBy,
			Prerequisites: pre,
			Content:       Generate(g, it.SkillID, it.Current, it.Target, it.RequiredBy, p),
			Status:        NotStarted,
		})
	}
	return drafts
}

// PrevStep is the minimum information about a step in the previous version needed for replanning.
type PrevStep struct {
	ID          int64
	SkillID     int
	FromLevel   skills.Level
	TargetLevel skills.Level
	Status      Status
	Content     Content
	StartedAt   *time.Time
	CompletedAt *time.Time
}

// Change describes how a skill's step changed between versions.
type Change struct {
	SkillID int    `json:"skill_id"`
	Name    string `json:"name"`
	Note    string `json:"note"`
}

// Summary explains a replan to the user. It is stored as JSONB.
type Summary struct {
	Kept    []Change `json:"kept"`
	Added   []Change `json:"added"`
	Dropped []Change `json:"dropped"`
	// Preserved lists completed work from the previous version that no longer
	// appears in the plan; it remains visible in history.
	Preserved []Change `json:"preserved"`
}

// Empty reports whether nothing changed.
func (s Summary) Empty() bool {
	return len(s.Added) == 0 && len(s.Dropped) == 0 && len(s.Preserved) == 0
}

// Replan merges new drafts with the previous version's steps.
//
// Steps are matched by skill. A completed step whose target already satisfies
// the new target is carried over as completed; otherwise the new step starts at
// the previously reached level. In-progress, blocked and skipped steps keep their
// status and content. Completed work that drops out of the plan is reported as Preserved.
func Replan(g *skills.Graph, drafts []Draft, prev []PrevStep, p Prefs) ([]Draft, Summary) {
	var sum Summary
	old := map[int]PrevStep{}
	for _, s := range prev {
		old[s.SkillID] = s
	}
	used := map[int]bool{}
	out := make([]Draft, 0, len(drafts))
	for _, d := range drafts {
		o, ok := old[d.SkillID]
		if !ok {
			sum.Added = append(sum.Added, Change{d.SkillID, g.Name(d.SkillID), "new gap for this goal"})
			out = append(out, d)
			continue
		}
		used[d.SkillID] = true
		id := o.ID
		switch {
		case o.Status == Completed && o.TargetLevel >= d.TargetLevel:
			d.Status, d.Content, d.FromLevel, d.TargetLevel = Completed, o.Content, o.FromLevel, o.TargetLevel
			d.StartedAt, d.CompletedAt = o.StartedAt, o.CompletedAt
			sum.Kept = append(sum.Kept, Change{d.SkillID, g.Name(d.SkillID), "completed step carried over"})
		case o.Status == Completed:
			from := max(d.FromLevel, o.TargetLevel)
			d.FromLevel = from
			d.Content = Generate(g, d.SkillID, from, d.TargetLevel, d.RequiredBy, p)
			sum.Added = append(sum.Added, Change{d.SkillID, g.Name(d.SkillID),
				"target raised to " + d.TargetLevel.String() + "; continues from " + from.String()})
		case o.TargetLevel == d.TargetLevel:
			d.Status, d.Content, d.FromLevel = o.Status, o.Content, o.FromLevel
			d.StartedAt = o.StartedAt
			sum.Kept = append(sum.Kept, Change{d.SkillID, g.Name(d.SkillID), "kept with status " + o.Status.Label()})
		default:
			if o.Status == InProgress {
				d.Status, d.StartedAt = InProgress, o.StartedAt
			}
			sum.Kept = append(sum.Kept, Change{d.SkillID, g.Name(d.SkillID),
				"target changed " + o.TargetLevel.String() + " → " + d.TargetLevel.String()})
		}
		d.CarriedFrom = &id
		out = append(out, d)
	}
	for _, o := range prev {
		if used[o.SkillID] {
			continue
		}
		c := Change{o.SkillID, g.Name(o.SkillID), ""}
		if o.Status == Completed {
			c.Note = "completed earlier; no longer required, kept in history"
			sum.Preserved = append(sum.Preserved, c)
		} else {
			c.Note = "not needed for the new goal"
			sum.Dropped = append(sum.Dropped, c)
		}
	}
	byName := func(a, b Change) int { return cmp.Compare(a.Name, b.Name) }
	slices.SortFunc(sum.Kept, byName)
	slices.SortFunc(sum.Added, byName)
	slices.SortFunc(sum.Dropped, byName)
	slices.SortFunc(sum.Preserved, byName)
	return out, sum
}
