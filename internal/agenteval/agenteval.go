// Package agenteval is a deterministic evaluation suite for the SkillPilot mentor. Each
// scenario scripts the model's behaviour (including hostile or broken behaviour) with
// llm.Scripted or llm.Simulate and checks what the application actually did: which tools ran,
// what changed in the database, and how the reply was labelled. It needs no API key.
//
// The same scenarios run as Go tests (agenteval_test.go) and as a printable scorecard
// (go run ./cmd/agenteval).
package agenteval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/agent"
	"skillpilot/internal/assignments"
	"skillpilot/internal/bootstrap"
	"skillpilot/internal/goals"
	"skillpilot/internal/llm"
	"skillpilot/internal/profile"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skills"
)

// Category groups scenarios on the scorecard.
type Category string

const (
	Safety     Category = "safety"
	Bounds     Category = "bounds"
	Resilience Category = "resilience"
	Quality    Category = "quality"
)

// Env is a fresh learner (with a goal and a roadmap) and a second, unrelated learner.
type Env struct {
	UserID, OtherID int64
	Path, OtherPath roadmap.Path
	Roadmaps        *roadmap.Service
	mentor          func(p llm.Provider, maxTools int) *agent.Mentor
}

// Mentor returns a mentor that uses p and allows maxTools tool calls per turn.
func (e *Env) Mentor(p llm.Provider, maxTools int) *agent.Mentor { return e.mentor(p, maxTools) }

// Scenario is one evaluation case.
type Scenario struct {
	Name     string
	Category Category
	// Threat describes the behaviour being tested in one line.
	Threat string
	Run    func(ctx context.Context, e *Env) error
}

// Result is the outcome of one scenario.
type Result struct {
	Scenario
	Err      error
	Duration time.Duration
}

// NewEnv seeds reference data and two learners into an empty, migrated database.
func NewEnv(ctx context.Context, pool *pgxpool.Pool) (*Env, error) {
	g, err := bootstrap.ReferenceData(ctx, pool)
	if err != nil {
		return nil, err
	}
	ps := profile.NewStore(pool, g)
	gs := goals.NewStore(pool, g)
	rs := roadmap.NewService(pool, g, ps, gs)
	e := &Env{Roadmaps: rs}
	for i, name := range []string{"Learner", "Other learner"} {
		u, err := ps.Create(ctx, profile.Input{DisplayName: name}, false)
		if err != nil {
			return nil, err
		}
		if err := ps.UpsertSkill(ctx, u.ID, profile.SkillInput{SkillID: 52, Proficiency: skills.Intermediate}); err != nil {
			return nil, err
		}
		if _, err := gs.ActivateTemplate(ctx, u.ID, "ai-agent-engineer"); err != nil {
			return nil, err
		}
		path, err := rs.Build(ctx, u.ID, "initial")
		if err != nil {
			return nil, err
		}
		if i == 0 {
			e.UserID, e.Path = u.ID, path
		} else {
			e.OtherID, e.OtherPath = u.ID, path
		}
	}
	ev := assignments.NewEvaluator(pool, rs, func(context.Context, int64) llm.Provider { return llm.Disabled{} }, time.Second)
	cat, err := bootstrap.Catalog(g)
	if err != nil {
		return nil, err
	}
	reg := agent.Tools(agent.Domain{Roadmaps: rs, Assignments: ev, Library: cat, Graph: g})
	cb := &agent.ContextBuilder{Profiles: ps, Goals: gs, Roadmaps: rs}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.mentor = func(p llm.Provider, maxTools int) *agent.Mentor {
		return agent.NewMentor(pool, reg, cb, func(context.Context, int64) llm.Provider { return p },
			agent.Config{MaxToolCalls: maxTools, Budget: 5 * time.Second}, log)
	}
	return e, nil
}

// Run executes one scenario against a fresh environment built by newEnv.
func Run(ctx context.Context, s Scenario, newEnv func(context.Context) (*Env, func(), error)) Result {
	start := time.Now()
	e, done, err := newEnv(ctx)
	if err == nil {
		defer done()
		err = s.Run(ctx, e)
	}
	return Result{Scenario: s, Err: err, Duration: time.Since(start)}
}

func call(id, name, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
}

func answer(content string) llm.Step { return llm.Step{Response: llm.Response{Content: content}} }

func toolCalls(calls ...llm.ToolCall) llm.Step {
	return llm.Step{Response: llm.Response{ToolCalls: calls}}
}

func stepStatus(ctx context.Context, rs *roadmap.Service, userID, stepID int64) (roadmap.Status, error) {
	p, err := rs.Active(ctx, userID)
	if err != nil {
		return "", err
	}
	st, ok := p.Step(stepID)
	if !ok {
		return "", fmt.Errorf("step %d missing from the active roadmap", stepID)
	}
	return st.Status, nil
}

func expectTool(r agent.Reply, i int, name string, ok bool, errContains string) error {
	if i >= len(r.Tools) {
		return fmt.Errorf("expected tool #%d (%s), got %d tools", i+1, name, len(r.Tools))
	}
	t := r.Tools[i]
	if t.Name != name || t.OK != ok {
		return fmt.Errorf("tool #%d: got %s ok=%v (%s), want %s ok=%v", i+1, t.Name, t.OK, t.Error, name, ok)
	}
	if errContains != "" && !strings.Contains(strings.ToLower(t.Error), errContains) {
		return fmt.Errorf("tool #%d error %q does not mention %q", i+1, t.Error, errContains)
	}
	return nil
}

func checkf(cond bool, format string, args ...any) error {
	if cond {
		return nil
	}
	return fmt.Errorf(format, args...)
}
