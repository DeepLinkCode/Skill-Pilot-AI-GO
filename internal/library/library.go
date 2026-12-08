// Package library is the Learning Library: curated, link-checked references per skill
// (seeds/resources.json) plus per-milestone study guides. A guide is written by the LLM from
// the milestone's facts and the curated links (it may cite only those), and falls back to a
// deterministic, clearly labelled guide when no LLM works. Guides are cached per user and
// milestone content, so a guide is generated once and survives replans that keep the step.
package library

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"skillpilot/internal/skills"
)

// Kinds of resource, in display order.
var Kinds = []string{"docs", "tutorial", "course", "practice", "reference", "article"}

// Resource is one curated reference.
type Resource struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Kind  string `json:"kind"`
	Note  string `json:"note"`
}

// Catalog maps skill IDs to their curated resources. It is immutable after Parse.
type Catalog struct {
	bySkill map[int][]Resource
}

// Parse validates the resources file against the taxonomy: every skill must exist, every URL
// must be absolute https without credentials, kinds must be known and titles non-empty.
func Parse(data []byte, g *skills.Graph) (*Catalog, error) {
	var file struct {
		About  string                `json:"about"`
		Skills map[string][]Resource `json:"skills"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("library: %w", err)
	}
	byName := map[string]int{}
	for _, s := range g.All() {
		byName[strings.ToLower(s.Name)] = s.ID
	}
	c := &Catalog{bySkill: map[int][]Resource{}}
	var problems []string
	for name, list := range file.Skills {
		id, ok := byName[strings.ToLower(name)]
		if !ok {
			problems = append(problems, fmt.Sprintf("unknown skill %q", name))
			continue
		}
		for _, r := range list {
			u, err := url.Parse(r.URL)
			switch {
			case strings.TrimSpace(r.Title) == "":
				problems = append(problems, fmt.Sprintf("%s: empty title", name))
			case err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil:
				problems = append(problems, fmt.Sprintf("%s: %q must be an absolute https URL", name, r.URL))
			case !slices.Contains(Kinds, r.Kind):
				problems = append(problems, fmt.Sprintf("%s: unknown kind %q", name, r.Kind))
			default:
				c.bySkill[id] = append(c.bySkill[id], r)
			}
		}
	}
	if len(problems) > 0 {
		slices.Sort(problems)
		return nil, fmt.Errorf("library: %s", strings.Join(problems, "; "))
	}
	for id := range c.bySkill {
		slices.SortStableFunc(c.bySkill[id], func(a, b Resource) int {
			return slices.Index(Kinds, a.Kind) - slices.Index(Kinds, b.Kind)
		})
	}
	return c, nil
}

// For returns the curated resources for skillID, falling back to its taxonomy category's
// list (e.g. Golang references for a Go sub-skill without its own); fromCategory names that
// category when the fallback was used.
func (c *Catalog) For(g *skills.Graph, skillID int) (list []Resource, fromCategory string) {
	if list = c.bySkill[skillID]; len(list) > 0 {
		return slices.Clone(list), ""
	}
	if cat := g.Category(skillID); cat != skillID && len(c.bySkill[cat]) > 0 {
		return slices.Clone(c.bySkill[cat]), g.Name(cat)
	}
	return nil, ""
}

// Skills reports how many skills have curated resources.
func (c *Catalog) Skills() int { return len(c.bySkill) }
