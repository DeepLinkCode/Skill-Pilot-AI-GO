package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"skillpilot/internal/apperr"
	"skillpilot/internal/assignments"
	"skillpilot/internal/library"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skills"
)

// Domain is the set of services the tools call. It is the same code the UI uses.
type Domain struct {
	Roadmaps    *roadmap.Service
	Assignments *assignments.Evaluator
	// Library and Graph are optional; without them get_learning_resources is not offered.
	Library *library.Catalog
	Graph   *skills.Graph
}

// ResourcesIn are the arguments of get_learning_resources.
type ResourcesIn struct {
	StepID int64 `json:"step_id"`
}

func (in *ResourcesIn) Validate() error {
	if in.StepID < 0 {
		return apperr.Invalid("step_id", "must be a step_id from get_progress, or 0 for the next step")
	}
	return nil
}

// ResourcesOut is the result of get_learning_resources.
type ResourcesOut struct {
	StepID    int64              `json:"step_id"`
	Skill     string             `json:"skill"`
	Resources []library.Resource `json:"resources"`
	Note      string             `json:"note,omitempty"`
	Library   string             `json:"library_url"`
}

// GapsOut is the result of analyze_skill_gaps.
type GapsOut struct {
	Goal        string    `json:"goal"`
	CoveragePct int       `json:"coverage_pct"`
	Met         int       `json:"met"`
	Partial     int       `json:"partial"`
	Missing     int       `json:"missing"`
	Implied     int       `json:"implied_prerequisites"`
	Gaps        []GapItem `json:"gaps"`
}

// GapItem is one unmet skill.
type GapItem struct {
	Skill      string   `json:"skill"`
	Current    string   `json:"current"`
	Target     string   `json:"target"`
	Status     string   `json:"status"`
	Implied    bool     `json:"implied_prerequisite,omitempty"`
	RequiredBy []string `json:"required_by,omitempty"`
}

// StepOut describes a roadmap step to the model.
type StepOut struct {
	StepID        int64    `json:"step_id"`
	Position      int      `json:"position"`
	Title         string   `json:"title"`
	Skill         string   `json:"skill"`
	From          string   `json:"from_level"`
	Target        string   `json:"target_level"`
	Status        string   `json:"status"`
	Hours         int      `json:"estimated_hours"`
	Assignment    string   `json:"assignment,omitempty"`
	Brief         string   `json:"assignment_brief,omitempty"`
	Pending       []string `json:"waiting_for,omitempty"`
	CompletionReq string   `json:"completion_criteria,omitempty"`
}

// PathOut is the result of generate/get/replan.
type PathOut struct {
	Version    int       `json:"version"`
	Goal       string    `json:"goal"`
	Stale      bool      `json:"stale,omitempty"`
	Percent    int       `json:"percent_complete"`
	Completed  int       `json:"completed"`
	Total      int       `json:"total"`
	HoursLeft  int       `json:"hours_left"`
	Next       *StepOut  `json:"next_step,omitempty"`
	Steps      []StepOut `json:"steps,omitempty"`
	Changes    *Changes  `json:"changes,omitempty"`
	NeedsSetup string    `json:"needs_setup,omitempty"`
}

// Changes summarises a replan.
type Changes struct {
	Kept      []string `json:"kept"`
	Added     []string `json:"added"`
	Dropped   []string `json:"dropped"`
	Preserved []string `json:"preserved_history"`
}

type noArgs struct{}

// GeneratePathIn are the arguments of generate_learning_path.
type GeneratePathIn struct {
	Reason string `json:"reason"`
}

func (in *GeneratePathIn) Validate() error {
	in.Reason = strings.TrimSpace(in.Reason)
	if len(in.Reason) > 200 {
		return apperr.Invalid("reason", "at most 200 characters")
	}
	return nil
}

// GetProgressIn are the arguments of get_progress.
type GetProgressIn struct {
	IncludeSteps bool `json:"include_steps"`
}

// UpdateProgressIn are the arguments of update_progress.
type UpdateProgressIn struct {
	StepID int64  `json:"step_id"`
	Status string `json:"status"`
	Note   string `json:"note"`
}

func (in *UpdateProgressIn) Validate() error {
	v := apperr.Validation{}
	if in.StepID <= 0 {
		v.Add("step_id", "required")
	}
	if !roadmap.Status(in.Status).Valid() {
		v.Add("status", "must be one of not_started, in_progress, completed, blocked, skipped")
	}
	if len(in.Note) > 300 {
		v.Add("note", "at most 300 characters")
	}
	return v.Err()
}

// UpdateProgressOut is the result of update_progress.
type UpdateProgressOut struct {
	StepID  int64    `json:"step_id"`
	Title   string   `json:"title"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Changed bool     `json:"changed"`
	Next    *StepOut `json:"next_step,omitempty"`
}

// EvaluateIn are the arguments of evaluate_assignment.
type EvaluateIn struct {
	StepID     int64  `json:"step_id"`
	Submission string `json:"submission"`
}

func (in *EvaluateIn) Validate() error {
	v := apperr.Validation{}
	if in.StepID <= 0 {
		v.Add("step_id", "required")
	}
	if strings.TrimSpace(in.Submission) == "" {
		v.Add("submission", "required")
	}
	if len(in.Submission) > assignments.MaxSubmission {
		v.Add("submission", "too long")
	}
	return v.Err()
}

// ReplanIn are the arguments of replan_learning_path.
type ReplanIn struct {
	Reason string `json:"reason"`
}

func (in *ReplanIn) Validate() error {
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" {
		return apperr.Invalid("reason", "explain why the roadmap is being replanned")
	}
	if len(in.Reason) > 200 {
		return apperr.Invalid("reason", "at most 200 characters")
	}
	return nil
}

func stepOut(p roadmap.Path, st roadmap.Step, detail bool) StepOut {
	o := StepOut{StepID: st.ID, Position: st.Position, Title: st.Title, Skill: st.SkillName,
		From: st.FromLevel.String(), Target: st.TargetLevel.String(), Status: string(st.Status), Hours: st.EstimatedHours}
	for _, pp := range p.PendingPrereqs(st) {
		o.Pending = append(o.Pending, pp.SkillName)
	}
	if detail {
		o.Assignment, o.Brief, o.CompletionReq = st.Assignment.Title, st.Assignment.Brief, st.CompletionCriteria
	}
	return o
}

func pathOut(p roadmap.Path, withSteps bool) PathOut {
	s := p.Stats()
	out := PathOut{Version: p.Version, Goal: p.GoalTitle, Percent: s.Percent, Completed: s.Completed, Total: s.Total,
		HoursLeft: s.HoursTotal - s.HoursDone}
	if n, ok := p.Next(); ok {
		so := stepOut(p, n, true)
		out.Next = &so
	}
	if withSteps {
		for _, st := range p.Steps {
			out.Steps = append(out.Steps, stepOut(p, st, false))
		}
	}
	return out
}

func changesOut(s roadmap.Summary) *Changes {
	names := func(cs []roadmap.Change) []string {
		out := []string{}
		for _, c := range cs {
			out = append(out, c.Name+" ("+c.Note+")")
		}
		return out
	}
	return &Changes{Kept: names(s.Kept), Added: names(s.Added), Dropped: names(s.Dropped), Preserved: names(s.Preserved)}
}

const (
	schemaNone      = `{"type":"object","properties":{},"additionalProperties":false}`
	schemaReason    = `{"type":"object","properties":{"reason":{"type":"string","maxLength":200,"description":"Why the roadmap is (re)generated"}},"additionalProperties":false}`
	schemaReplan    = `{"type":"object","properties":{"reason":{"type":"string","maxLength":200,"description":"Why the roadmap is replanned"}},"required":["reason"],"additionalProperties":false}`
	schemaProgress  = `{"type":"object","properties":{"include_steps":{"type":"boolean","description":"Include every step, not only the next one"}},"additionalProperties":false}`
	schemaUpdate    = `{"type":"object","properties":{"step_id":{"type":"integer"},"status":{"type":"string","enum":["not_started","in_progress","completed","blocked","skipped"]},"note":{"type":"string","maxLength":300}},"required":["step_id","status"],"additionalProperties":false}`
	schemaResources = `{"type":"object","properties":{"step_id":{"type":"integer","description":"A step_id from get_progress; 0 or omitted means the next step"}},"additionalProperties":false}`
	schemaEval      = `{"type":"object","properties":{"step_id":{"type":"integer"},"submission":{"type":"string","description":"The learner's code or text, verbatim"}},"required":["step_id","submission"],"additionalProperties":false}`
)

// Tools builds the mentor's tool registry over the domain services.
func Tools(d Domain) *Registry {
	tools := []Tool{
		newTool("analyze_skill_gaps",
			"Deterministic gap analysis of the user's skills against their active goal, using the skill graph. Returns coverage and unmet skills in learning order.",
			schemaNone, false,
			func(ctx context.Context, uid int64, _ noArgs) (GapsOut, error) {
				an, err := d.Roadmaps.Analyze(ctx, uid)
				if errors.Is(err, apperr.ErrNotFound) {
					return GapsOut{}, apperr.Invalid("goal", "the user has not selected a goal yet")
				}
				if err != nil {
					return GapsOut{}, err
				}
				r := an.Result
				out := GapsOut{Goal: an.Goal.Title, CoveragePct: r.CoveragePct, Met: r.Met, Partial: r.Partial, Missing: r.Missing, Implied: r.Implied}
				for _, it := range r.Gaps() {
					gi := GapItem{Skill: it.Name, Current: it.Current.String(), Target: it.Target.String(), Status: string(it.Status), Implied: it.Implied}
					for _, id := range it.RequiredBy {
						for _, other := range r.Items {
							if other.SkillID == id {
								gi.RequiredBy = append(gi.RequiredBy, other.Name)
							}
						}
					}
					out.Gaps = append(out.Gaps, gi)
				}
				return out, nil
			}),
		newTool("generate_learning_path",
			"Create a roadmap for the active goal if none exists, or return the current one. Use replan_learning_path to rebuild an existing roadmap.",
			schemaReason, true,
			func(ctx context.Context, uid int64, in GeneratePathIn) (PathOut, error) {
				p, err := d.Roadmaps.Active(ctx, uid)
				if err == nil {
					return pathOut(p, true), nil
				}
				if !errors.Is(err, apperr.ErrNotFound) {
					return PathOut{}, err
				}
				p, err = d.Roadmaps.Build(ctx, uid, cmpOr(in.Reason, "generated by mentor"))
				if err != nil {
					return PathOut{}, err
				}
				return pathOut(p, true), nil
			}),
		newTool("get_progress",
			"Current roadmap progress: completion, next recommended step (with its assignment) and optionally all steps with step_id values.",
			schemaProgress, false,
			func(ctx context.Context, uid int64, in GetProgressIn) (PathOut, error) {
				p, err := d.Roadmaps.Active(ctx, uid)
				if errors.Is(err, apperr.ErrNotFound) {
					return PathOut{NeedsSetup: "no roadmap yet; call generate_learning_path"}, nil
				}
				if err != nil {
					return PathOut{}, err
				}
				out := pathOut(p, in.IncludeSteps)
				out.Stale, _ = d.Roadmaps.Stale(ctx, uid, p)
				return out, nil
			}),
		confirmWhen(newTool("update_progress",
			"Change a step's status. Marking a step completed requires a passing assignment evaluation for that step; otherwise ask the user to submit their work or complete it themselves in the UI.",
			schemaUpdate, true,
			func(ctx context.Context, uid int64, in UpdateProgressIn) (UpdateProgressOut, error) {
				to := roadmap.Status(in.Status)
				if to == roadmap.Completed {
					ok, err := d.Assignments.HasPassed(ctx, uid, in.StepID)
					if err != nil {
						return UpdateProgressOut{}, err
					}
					if !ok {
						return UpdateProgressOut{}, fmt.Errorf("%w: no passing assignment evaluation for this step; the agent may not mark it complete", apperr.ErrConflict)
					}
				}
				res, err := d.Roadmaps.Transition(ctx, uid, roadmap.TransitionInput{StepID: in.StepID, To: to, Origin: "agent", Note: in.Note})
				if err != nil {
					return UpdateProgressOut{}, err
				}
				out := UpdateProgressOut{StepID: res.Step.ID, Title: res.Step.Title, From: string(res.From), To: string(res.Step.Status), Changed: res.Changed}
				if p, err := d.Roadmaps.Active(ctx, uid); err == nil {
					if n, ok := p.Next(); ok {
						so := stepOut(p, n, false)
						out.Next = &so
					}
				}
				return out, nil
			}), func(ctx context.Context, uid int64, in UpdateProgressIn) (Proposal, error) {
			// Starting or completing (which needs a passed evaluation) runs at once; moving a
			// step back, blocking or skipping it discards visible progress, so the user decides.
			to := roadmap.Status(in.Status)
			if to == roadmap.InProgress || to == roadmap.Completed {
				return Proposal{}, nil
			}
			p, err := d.Roadmaps.Active(ctx, uid)
			if err != nil {
				return Proposal{}, err
			}
			st, ok := p.Step(in.StepID)
			if !ok {
				return Proposal{}, apperr.ErrNotFound
			}
			if st.Status == to {
				return Proposal{}, nil
			}
			return Proposal{Needed: true, Summary: fmt.Sprintf("Change %q from %s to %s", st.Title, statusLabel(st.Status), statusLabel(to))}, nil
		}),
		newTool("evaluate_assignment",
			"Evaluate the learner's submission for a step against its rubric. Returns score, pass/fail, strengths, issues and recommendations. Does not execute code.",
			schemaEval, true,
			func(ctx context.Context, uid int64, in EvaluateIn) (assignments.Evaluation, error) {
				return d.Assignments.Submit(ctx, uid, in.StepID, in.Submission)
			}),
		confirmWhen(newTool("replan_learning_path",
			"Rebuild the roadmap for the current goal and skills, carrying completed work forward. Returns what was kept, added, dropped and preserved.",
			schemaReplan, true,
			func(ctx context.Context, uid int64, in ReplanIn) (PathOut, error) {
				p, err := d.Roadmaps.Build(ctx, uid, in.Reason)
				if err != nil {
					return PathOut{}, err
				}
				out := pathOut(p, false)
				out.Changes = changesOut(p.Summary)
				return out, nil
			}), func(ctx context.Context, uid int64, in ReplanIn) (Proposal, error) {
			p, err := d.Roadmaps.Active(ctx, uid)
			if errors.Is(err, apperr.ErrNotFound) {
				return Proposal{Needed: true, Summary: "Create a roadmap (" + in.Reason + ")"}, nil
			}
			if err != nil {
				return Proposal{}, err
			}
			return Proposal{Needed: true, Summary: fmt.Sprintf("Replan: replace roadmap v%d with a new version (%s)", p.Version, in.Reason)}, nil
		}),
	}
	if d.Library != nil && d.Graph != nil {
		tools = append(tools, newTool("get_learning_resources",
			"Curated, link-checked tutorials, docs and practice for a roadmap step (default: the next step). Recommend ONLY these links; never invent URLs.",
			schemaResources, false,
			func(ctx context.Context, uid int64, in ResourcesIn) (ResourcesOut, error) {
				p, err := d.Roadmaps.Active(ctx, uid)
				if err != nil {
					return ResourcesOut{}, err
				}
				st, ok := p.Step(in.StepID)
				if in.StepID == 0 {
					st, ok = p.Next()
				}
				if !ok {
					return ResourcesOut{}, apperr.ErrNotFound
				}
				res, from := d.Library.For(d.Graph, st.SkillID)
				out := ResourcesOut{StepID: st.ID, Skill: st.SkillName, Resources: res, Library: fmt.Sprintf("/library?step=%d", st.ID)}
				if from != "" {
					out.Note = "no references specific to " + st.SkillName + "; these are for " + from
				}
				return out, nil
			}))
	}
	return NewRegistry(tools...)
}

func statusLabel(s roadmap.Status) string { return strings.ReplaceAll(string(s), "_", " ") }

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
