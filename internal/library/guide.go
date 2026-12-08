package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
	"skillpilot/internal/llm"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skills"
)

// Guide sources.
const (
	SourceLLM     = "llm"
	SourceCurated = "curated"
)

// Guide is a study guide for one milestone: what to learn, in which order, with which of the
// curated references, and what to practise. It never contains links outside the catalog.
type Guide struct {
	Overview  string     `json:"overview"`
	Concepts  []string   `json:"concepts"`
	Plan      []string   `json:"plan"`
	Pitfalls  []string   `json:"pitfalls"`
	Practice  string     `json:"practice"`
	Resources []Resource `json:"resources"`
	Source    string     `json:"source"`
	Model     string     `json:"model,omitempty"`
	// Notice explains a fallback guide ("the AI provider is unavailable…").
	Notice    string    `json:"notice,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Guides generates and caches study guides.
type Guides struct {
	pool     *pgxpool.Pool
	catalog  *Catalog
	graph    *skills.Graph
	provider func(ctx context.Context, userID int64) llm.Provider
	timeout  time.Duration
	log      *slog.Logger
}

// NewGuides creates the guide service. provider is resolved per user (failure lab aware).
func NewGuides(pool *pgxpool.Pool, c *Catalog, g *skills.Graph, provider func(context.Context, int64) llm.Provider, timeout time.Duration, log *slog.Logger) *Guides {
	if timeout <= 0 {
		timeout = 40 * time.Second
	}
	return &Guides{pool: pool, catalog: c, graph: g, provider: provider, timeout: timeout, log: log}
}

// Catalog returns the curated catalog.
func (s *Guides) Catalog() *Catalog { return s.catalog }

// cacheKey identifies a guide by what it is about, not by the step row, so a replan that
// keeps the milestone keeps its guide too.
func cacheKey(st roadmap.Step) string {
	h := sha256.New()
	fmt.Fprintf(h, "v1|%d|%d|%d|%s|%s", st.SkillID, st.FromLevel, st.TargetLevel, st.Assignment.Title, st.Assignment.Brief)
	return hex.EncodeToString(h.Sum(nil))
}

// Cached returns the stored guide for a step of userID's active roadmap, or ErrNotFound.
func (s *Guides) Cached(ctx context.Context, userID int64, st roadmap.Step) (Guide, error) {
	var raw []byte
	var g Guide
	err := s.pool.QueryRow(ctx, `SELECT guide, created_at FROM study_guides WHERE user_id = $1 AND cache_key = $2`,
		userID, cacheKey(st)).Scan(&raw, &g.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Guide{}, apperr.ErrNotFound
	}
	if err != nil {
		return Guide{}, err
	}
	created := g.CreatedAt
	if err := json.Unmarshal(raw, &g); err != nil {
		return Guide{}, err
	}
	g.CreatedAt = created
	return g, nil
}

// Generate writes (or rewrites, when refresh) the guide for stepID of userID's active roadmap.
// The LLM path is validated strictly; any failure yields the deterministic guide, labelled.
func (s *Guides) Generate(ctx context.Context, userID, stepID int64, roadmaps *roadmap.Service, refresh bool) (Guide, error) {
	p, err := roadmaps.Active(ctx, userID)
	if err != nil {
		return Guide{}, err
	}
	st, ok := p.Step(stepID)
	if !ok {
		return Guide{}, apperr.ErrNotFound
	}
	if !refresh {
		if g, err := s.Cached(ctx, userID, st); err == nil {
			return g, nil
		} else if !errors.Is(err, apperr.ErrNotFound) {
			return Guide{}, err
		}
	}
	res, _ := s.catalog.For(s.graph, st.SkillID)
	g, llmErr := s.withLLM(ctx, userID, st, res)
	if llmErr != nil {
		s.log.Warn("library: guide fell back", "user", userID, "kind", llm.KindOf(llmErr), "err", llmErr)
		g = Fallback(st, res)
		g.Notice = llm.UserMessage(llmErr) + " This guide was assembled by SkillPilot from the curated references (no AI)."
	}
	g.CreatedAt = time.Now()
	raw, _ := json.Marshal(g)
	_, err = s.pool.Exec(ctx, `INSERT INTO study_guides (user_id, cache_key, skill_id, guide, source)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (user_id, cache_key) DO UPDATE SET guide = EXCLUDED.guide, source = EXCLUDED.source, created_at = now()`,
		userID, cacheKey(st), st.SkillID, raw, g.Source)
	return g, err
}

const guidePrompt = `You are SkillPilot's study-guide writer. Write a concise study guide for ONE milestone of a developer's roadmap.
Use ONLY the facts given (skill, levels, objectives, assignment) and cite ONLY the numbered references provided, by number.
Reply with ONLY a JSON object of this exact shape:
{"overview": <string, at most 400 chars>, "concepts": [<string>], "plan": [<string>], "pitfalls": [<string>], "practice": <string, at most 400 chars>, "references": [<integer reference number>]}
concepts: 3-6 key ideas to understand. plan: 3-6 ordered study steps; mention a reference as [n] where it helps. pitfalls: 2-4 common mistakes.
practice: one small exercise that leads into the milestone assignment. references: the reference numbers worth reading, best first.
Each list item at most 200 characters. Do not invent links, versions, statistics or facts about the learner.`

func (s *Guides) withLLM(ctx context.Context, userID int64, st roadmap.Step, res []Resource) (Guide, error) {
	p := s.provider(ctx, userID)
	if _, off := p.(llm.Disabled); off {
		return Guide{}, &llm.Error{Kind: llm.KindDisabled, Message: "no provider configured"}
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	var refs strings.Builder
	for i, r := range res {
		fmt.Fprintf(&refs, "[%d] %s (%s): %s\n", i+1, r.Title, r.Kind, r.Note)
	}
	user := fmt.Sprintf("Skill: %s, from %s to %s, about %d hours.\nMilestone: %s\n%s\nObjectives:\n- %s\nAssignment: %s. %s\nReferences:\n%s",
		st.SkillName, st.FromLevel, st.TargetLevel, st.EstimatedHours, st.Title, st.Description,
		strings.Join(st.Objectives, "\n- "), st.Assignment.Title, st.Assignment.Brief, refs.String())
	resp, err := p.Generate(ctx, llm.Request{
		Messages:    []llm.Message{{Role: llm.RoleSystem, Content: guidePrompt}, {Role: llm.RoleUser, Content: user}},
		JSON:        true,
		Temperature: 0.3,
		MaxTokens:   4000, // thinking models spend part of the budget before the JSON
	})
	if err != nil {
		return Guide{}, err
	}
	g, err := ParseLLMGuide(resp.Content, res)
	if err != nil {
		return Guide{}, &llm.Error{Kind: llm.KindInvalidOutput, Message: err.Error()}
	}
	g.Model = strings.TrimPrefix(cmpOr(resp.Model, p.Name()), "openai-compatible/")
	return g, nil
}

// ParseLLMGuide validates a model's guide. Unknown fields, empty sections, oversized items and
// reference numbers outside the curated list are rejected or dropped, so the guide can only
// ever link to vetted URLs.
func ParseLLMGuide(raw string, res []Resource) (Guide, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "```json"), "```")
	raw = strings.TrimSuffix(raw, "```")
	var w struct {
		Overview   string   `json:"overview"`
		Concepts   []string `json:"concepts"`
		Plan       []string `json:"plan"`
		Pitfalls   []string `json:"pitfalls"`
		Practice   string   `json:"practice"`
		References []int    `json:"references"`
	}
	if err := json.Unmarshal([]byte(raw), &w); err != nil {
		return Guide{}, fmt.Errorf("guide is not valid JSON: %w", err)
	}
	cite := func(s string) string {
		return citeRe.ReplaceAllStringFunc(s, func(m string) string { return citation(m, res) })
	}
	g := Guide{Overview: cite(clip(w.Overview, 400)), Practice: cite(clip(w.Practice, 400)), Source: SourceLLM,
		Concepts: clean(w.Concepts, 6), Plan: clean(w.Plan, 6), Pitfalls: clean(w.Pitfalls, 4)}
	for _, list := range [][]string{g.Concepts, g.Plan, g.Pitfalls} {
		for i := range list {
			list[i] = cite(list[i])
		}
	}
	if g.Overview == "" || len(g.Concepts) == 0 || len(g.Plan) == 0 {
		return Guide{}, errors.New("guide is missing its overview, concepts or plan")
	}
	seen := map[int]bool{}
	for _, n := range w.References {
		if n >= 1 && n <= len(res) && !seen[n] {
			seen[n] = true
			g.Resources = append(g.Resources, res[n-1])
		}
	}
	if len(g.Resources) == 0 {
		g.Resources = res
	}
	return g, nil
}

var citeRe = regexp.MustCompile(`\[(\d{1,2})\]`)

// citation turns the model's "[n]" into the referenced title, or removes an out-of-range one.
func citation(m string, res []Resource) string {
	n, _ := strconv.Atoi(strings.Trim(m, "[]"))
	if n >= 1 && n <= len(res) {
		return "(" + res[n-1].Title + ")"
	}
	return ""
}

// Fallback builds a guide without AI from the milestone and its curated references.
func Fallback(st roadmap.Step, res []Resource) Guide {
	g := Guide{Source: SourceCurated, Resources: res,
		Overview: fmt.Sprintf("Take %s from %s to %s (about %d hours). %s", st.SkillName, st.FromLevel, st.TargetLevel,
			st.EstimatedHours, st.Description)}
	g.Concepts = append(g.Concepts, st.Objectives...)
	byKind := map[string]Resource{}
	for _, r := range res {
		if _, ok := byKind[r.Kind]; !ok {
			byKind[r.Kind] = r
		}
	}
	step := func(kind, format string) {
		if r, ok := byKind[kind]; ok {
			g.Plan = append(g.Plan, fmt.Sprintf(format, r.Title))
		}
	}
	step("tutorial", "Work through %s to get hands-on quickly.")
	step("course", "Follow %s for a structured path.")
	step("docs", "Read %s for the concepts behind what you built.")
	step("practice", "Drill with %s until the basics feel automatic.")
	step("reference", "Keep %s open as a reference while you build.")
	step("article", "Read %s for patterns and trade-offs.")
	if st.Assignment.Title != "" {
		g.Plan = append(g.Plan, "Build the milestone assignment: "+st.Assignment.Title+".")
		g.Practice = st.Assignment.Brief
	}
	for _, c := range st.Assignment.Rubric {
		g.Pitfalls = append(g.Pitfalls, "Reviewers check: "+c.Description)
	}
	if len(g.Pitfalls) > 4 {
		g.Pitfalls = g.Pitfalls[:4]
	}
	return g
}

func clean(xs []string, n int) []string {
	var out []string
	for _, x := range xs {
		if x = clip(x, 200); x != "" && len(out) < n {
			out = append(out, x)
		}
	}
	return out
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n-1]) + "…"
	}
	return s
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
