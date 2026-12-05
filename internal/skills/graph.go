// Package skills models the skill taxonomy as a validated, deterministic graph.
//
// Two relations exist and are kept deliberately distinct:
//   - Parent: the taxonomy category from the official skills.json (PostgreSQL → SQL).
//   - Prerequisite: a curated "learn this first" edge used for ordering roadmaps.
package skills

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Source distinguishes official taxonomy entries from SkillPilot additions.
type Source string

const (
	SourceOfficial  Source = "official"
	SourceExtension Source = "extension"
)

// ExtensionIDFloor is the lowest ID allowed for application-defined skills,
// keeping them clear of the official ID space.
const ExtensionIDFloor = 10000

// Skill is a node of the taxonomy.
type Skill struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	ParentID *int   `json:"parent_id"`
	Source   Source `json:"-"`
}

// Graph is an immutable, validated view of the taxonomy and its prerequisite edges.
type Graph struct {
	byID     map[int]Skill
	children map[int][]int
	prereqs  map[int][]int
	ordered  []Skill
}

// ValidationError aggregates every problem found in seed data.
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string {
	return "invalid skill graph: " + strings.Join(e.Problems, "; ")
}

// NewGraph validates skills and prerequisite edges (skill → prerequisites) and builds a Graph.
// It rejects duplicate IDs or names, unknown references, self references and cycles.
func NewGraph(all []Skill, prerequisites map[int][]int) (*Graph, error) {
	var problems []string
	g := &Graph{
		byID:     make(map[int]Skill, len(all)),
		children: map[int][]int{},
		prereqs:  map[int][]int{},
	}
	names := map[string]int{}
	for _, s := range all {
		s.Name = strings.TrimSpace(s.Name)
		switch {
		case s.ID <= 0:
			problems = append(problems, fmt.Sprintf("skill %q has invalid id %d", s.Name, s.ID))
			continue
		case s.Name == "":
			problems = append(problems, fmt.Sprintf("skill %d has an empty name", s.ID))
			continue
		}
		if _, dup := g.byID[s.ID]; dup {
			problems = append(problems, fmt.Sprintf("duplicate skill id %d", s.ID))
			continue
		}
		key := strings.ToLower(s.Name)
		if other, dup := names[key]; dup {
			problems = append(problems, fmt.Sprintf("duplicate skill name %q (ids %d and %d)", s.Name, other, s.ID))
			continue
		}
		names[key] = s.ID
		if s.Source == SourceExtension && s.ID < ExtensionIDFloor {
			problems = append(problems, fmt.Sprintf("extension skill %d must use an id >= %d", s.ID, ExtensionIDFloor))
		}
		g.byID[s.ID] = s
	}

	for _, s := range g.byID {
		if s.ParentID == nil {
			continue
		}
		p := *s.ParentID
		switch {
		case p == s.ID:
			problems = append(problems, fmt.Sprintf("skill %d is its own parent", s.ID))
		case !g.has(p):
			problems = append(problems, fmt.Sprintf("skill %d references unknown parent %d", s.ID, p))
		default:
			g.children[p] = append(g.children[p], s.ID)
		}
	}

	for skill, reqs := range prerequisites {
		if !g.has(skill) {
			problems = append(problems, fmt.Sprintf("prerequisite edge for unknown skill %d", skill))
			continue
		}
		seen := map[int]bool{}
		for _, r := range reqs {
			switch {
			case r == skill:
				problems = append(problems, fmt.Sprintf("skill %d lists itself as prerequisite", skill))
			case !g.has(r):
				problems = append(problems, fmt.Sprintf("skill %d has unknown prerequisite %d", skill, r))
			case !seen[r]:
				seen[r] = true
				g.prereqs[skill] = append(g.prereqs[skill], r)
			}
		}
	}

	if len(problems) == 0 {
		if c := findCycle(g.byID, func(id int) []int {
			if p := g.byID[id].ParentID; p != nil {
				return []int{*p}
			}
			return nil
		}); c != nil {
			problems = append(problems, "parent cycle: "+g.formatPath(c))
		}
		if c := findCycle(g.byID, func(id int) []int { return g.prereqs[id] }); c != nil {
			problems = append(problems, "prerequisite cycle: "+g.formatPath(c))
		}
	}
	if len(problems) > 0 {
		slices.Sort(problems)
		return nil, &ValidationError{Problems: problems}
	}

	for id := range g.children {
		slices.Sort(g.children[id])
	}
	for id := range g.prereqs {
		slices.Sort(g.prereqs[id])
	}
	for _, s := range g.byID {
		g.ordered = append(g.ordered, s)
	}
	slices.SortFunc(g.ordered, func(a, b Skill) int { return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return g, nil
}

// findCycle runs a colouring DFS over next() and returns one cycle, if any.
func findCycle(nodes map[int]Skill, next func(int) []int) []int {
	const (
		white = iota
		grey
		black
	)
	color := make(map[int]int, len(nodes))
	ids := make([]int, 0, len(nodes))
	for id := range nodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	var stack []int
	var visit func(int) []int
	visit = func(id int) []int {
		color[id] = grey
		stack = append(stack, id)
		for _, n := range next(id) {
			switch color[n] {
			case grey:
				i := slices.Index(stack, n)
				return append(slices.Clone(stack[i:]), n)
			case white:
				if c := visit(n); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[id] = black
		return nil
	}
	for _, id := range ids {
		if color[id] == white {
			if c := visit(id); c != nil {
				return c
			}
		}
	}
	return nil
}

func (g *Graph) formatPath(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprintf("%s(%d)", g.byID[id].Name, id)
	}
	return strings.Join(parts, " → ")
}

func (g *Graph) has(id int) bool { _, ok := g.byID[id]; return ok }

// Len returns the number of skills.
func (g *Graph) Len() int { return len(g.byID) }

// Get returns a skill by ID.
func (g *Graph) Get(id int) (Skill, bool) { s, ok := g.byID[id]; return s, ok }

// Name returns the skill name or a placeholder for unknown IDs.
func (g *Graph) Name(id int) string {
	if s, ok := g.byID[id]; ok {
		return s.Name
	}
	return fmt.Sprintf("skill #%d", id)
}

// All returns every skill sorted by name.
func (g *Graph) All() []Skill { return slices.Clone(g.ordered) }

// Children returns direct taxonomy children of id.
func (g *Graph) Children(id int) []int { return slices.Clone(g.children[id]) }

// Prerequisites returns the direct curated prerequisites of id.
func (g *Graph) Prerequisites(id int) []int { return slices.Clone(g.prereqs[id]) }

// Ancestors returns taxonomy ancestors of id from nearest to root.
func (g *Graph) Ancestors(id int) []int {
	var out []int
	for s, ok := g.byID[id]; ok && s.ParentID != nil; s, ok = g.byID[*s.ParentID] {
		out = append(out, *s.ParentID)
	}
	return out
}

// Category returns the root taxonomy category for id (itself when it is a root).
func (g *Graph) Category(id int) int {
	if a := g.Ancestors(id); len(a) > 0 {
		return a[len(a)-1]
	}
	return id
}

// Related returns skills sharing the same direct parent, or children when id is a root.
func (g *Graph) Related(id int) []int {
	s, ok := g.byID[id]
	if !ok {
		return nil
	}
	var out []int
	if s.ParentID != nil {
		out = append(out, *s.ParentID)
		for _, c := range g.children[*s.ParentID] {
			if c != id {
				out = append(out, c)
			}
		}
	} else {
		out = append(out, g.children[id]...)
	}
	return out
}

// PrerequisiteClosure returns all transitive prerequisites of ids, excluding ids themselves.
func (g *Graph) PrerequisiteClosure(ids ...int) []int {
	seen := map[int]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	var out []int
	queue := slices.Clone(ids)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, p := range g.prereqs[id] {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
				queue = append(queue, p)
			}
		}
	}
	slices.Sort(out)
	return out
}

// Depth is the length of the longest prerequisite chain below id.
func (g *Graph) Depth(id int) int {
	memo := map[int]int{}
	var depth func(int) int
	depth = func(n int) int {
		if d, ok := memo[n]; ok {
			return d
		}
		best := 0
		for _, p := range g.prereqs[n] {
			best = max(best, depth(p)+1)
		}
		memo[n] = best
		return best
	}
	return depth(id)
}

// TopoOrder orders ids so every prerequisite (restricted to ids) precedes its dependants.
// Ties are broken by less, then by ID, so the output is fully deterministic.
func (g *Graph) TopoOrder(ids []int, less func(a, b int) int) []int {
	in := map[int]bool{}
	for _, id := range ids {
		in[id] = true
	}
	indeg := map[int]int{}
	dependants := map[int][]int{}
	for id := range in {
		indeg[id] += 0
		for _, p := range g.prereqs[id] {
			if in[p] {
				indeg[id]++
				dependants[p] = append(dependants[p], id)
			}
		}
	}
	order := func(a, b int) int {
		if less != nil {
			if c := less(a, b); c != 0 {
				return c
			}
		}
		return cmp.Compare(a, b)
	}
	var ready, out []int
	for id, d := range indeg {
		if d == 0 {
			ready = append(ready, id)
		}
	}
	for len(ready) > 0 {
		slices.SortFunc(ready, order)
		id := ready[0]
		ready = ready[1:]
		out = append(out, id)
		for _, d := range dependants[id] {
			indeg[d]--
			if indeg[d] == 0 {
				ready = append(ready, d)
			}
		}
	}
	return out
}

// Search returns skills whose name contains q (case-insensitive), up to limit results.
func (g *Graph) Search(q string, limit int) []Skill {
	q = strings.ToLower(strings.TrimSpace(q))
	var out []Skill
	for _, s := range g.ordered {
		if q == "" || strings.Contains(strings.ToLower(s.Name), q) {
			out = append(out, s)
			if limit > 0 && len(out) == limit {
				break
			}
		}
	}
	return out
}

// ErrUnknownSkill is returned when a referenced skill does not exist.
var ErrUnknownSkill = errors.New("unknown skill")
