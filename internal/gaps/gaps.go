// Package gaps performs deterministic skill-gap analysis against the skill graph.
// The LLM never decides what is missing; it may only explain these results.
package gaps

import (
	"cmp"
	"slices"

	"skillpilot/internal/skills"
)

// Status classifies a requirement.
type Status string

const (
	StatusMet     Status = "met"
	StatusPartial Status = "partial" // held, but below target
	StatusMissing Status = "missing" // not held at all
)

// ImpliedLevel is the target for a prerequisite that is not an explicit goal
// requirement but is needed before one.
const ImpliedLevel = skills.Basic

// Requirement is one skill a goal needs.
type Requirement struct {
	SkillID int
	Target  skills.Level
}

// Item is the analysis outcome for one skill.
type Item struct {
	SkillID int
	Name    string
	Current skills.Level
	Target  skills.Level
	Status  Status
	// Implied marks a prerequisite gap not explicitly listed in the goal.
	Implied bool
	// RequiredBy lists explicit requirements that depend on this implied skill.
	RequiredBy []int
	// Prerequisites are the direct curated prerequisites of this skill.
	Prerequisites []int
	Depth         int
}

// Delta is how many levels are missing.
func (i Item) Delta() int { return max(0, int(i.Target-i.Current)) }

// Result is a complete gap analysis.
type Result struct {
	Items       []Item
	Met         int
	Partial     int
	Missing     int
	Implied     int
	CoveragePct int
}

// Gaps returns items that are not met, in learning order (dependencies first).
func (r Result) Gaps() []Item {
	var out []Item
	for _, it := range r.Items {
		if it.Status != StatusMet {
			out = append(out, it)
		}
	}
	return out
}

// Analyze compares current levels with goal requirements.
//
// Explicit requirements are compared directly. Every transitive prerequisite of
// an unmet requirement that the user holds below ImpliedLevel becomes an
// implied gap. Coverage is Σ min(current, target) / Σ target over explicit
// requirements, so partial knowledge counts proportionally.
func Analyze(g *skills.Graph, current map[int]skills.Level, reqs []Requirement) Result {
	var res Result
	explicit := map[int]skills.Level{}
	for _, r := range reqs {
		if _, ok := g.Get(r.SkillID); ok && r.Target.Valid() {
			explicit[r.SkillID] = max(explicit[r.SkillID], r.Target)
		}
	}

	var sumTarget, sumHave int
	unmet := []int{}
	items := map[int]Item{}
	for id, target := range explicit {
		have := current[id]
		sumTarget += int(target)
		sumHave += int(min(have, target))
		it := Item{SkillID: id, Name: g.Name(id), Current: have, Target: target, Prerequisites: g.Prerequisites(id), Depth: g.Depth(id)}
		switch {
		case have >= target:
			it.Status = StatusMet
			res.Met++
		case have == skills.None:
			it.Status = StatusMissing
			res.Missing++
			unmet = append(unmet, id)
		default:
			it.Status = StatusPartial
			res.Partial++
			unmet = append(unmet, id)
		}
		items[id] = it
	}

	for _, root := range unmet {
		for _, p := range g.PrerequisiteClosure(root) {
			if _, isExplicit := explicit[p]; isExplicit || current[p] >= ImpliedLevel {
				continue
			}
			it, seen := items[p]
			if !seen {
				it = Item{SkillID: p, Name: g.Name(p), Current: current[p], Target: ImpliedLevel,
					Implied: true, Prerequisites: g.Prerequisites(p), Depth: g.Depth(p)}
				if it.Current == skills.None {
					it.Status = StatusMissing
				} else {
					it.Status = StatusPartial
				}
				res.Implied++
			}
			if !slices.Contains(it.RequiredBy, root) {
				it.RequiredBy = append(it.RequiredBy, root)
				slices.Sort(it.RequiredBy)
			}
			items[p] = it
		}
	}

	ids := make([]int, 0, len(items))
	for id := range items {
		ids = append(ids, id)
	}
	order := g.TopoOrder(ids, func(a, b int) int {
		return cmp.Or(
			cmp.Compare(items[a].Depth, items[b].Depth),
			cmp.Compare(items[b].Delta(), items[a].Delta()),
			cmp.Compare(items[a].Name, items[b].Name),
		)
	})
	for _, id := range order {
		res.Items = append(res.Items, items[id])
	}
	if sumTarget > 0 {
		res.CoveragePct = sumHave * 100 / sumTarget
	} else {
		res.CoveragePct = 100
	}
	return res
}
