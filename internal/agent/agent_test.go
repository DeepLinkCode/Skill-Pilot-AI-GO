package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"skillpilot/internal/agent"
	"skillpilot/internal/apperr"
	"skillpilot/internal/assignments"
	"skillpilot/internal/bootstrap"
	"skillpilot/internal/goals"
	"skillpilot/internal/llm"
	"skillpilot/internal/profile"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skills"
	"skillpilot/internal/testdb"
)

type env struct {
	userID   int64
	other    int64
	roadmaps *roadmap.Service
	registry *agent.Registry
	mentor   func(p llm.Provider, maxTools int) *agent.Mentor
	path     roadmap.Path
}

func setup(t *testing.T) env {
	t.Helper()
	pool := testdb.New(t)
	ctx := context.Background()
	g, err := bootstrap.ReferenceData(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	ps := profile.NewStore(pool, g)
	gs := goals.NewStore(pool, g)
	rs := roadmap.NewService(pool, g, ps, gs)
	u, _ := ps.Create(ctx, profile.Input{DisplayName: "Dev"}, false)
	o, _ := ps.Create(ctx, profile.Input{DisplayName: "Other"}, false)
	_ = ps.UpsertSkill(ctx, u.ID, profile.SkillInput{SkillID: 52, Proficiency: skills.Intermediate})
	_, _ = gs.ActivateTemplate(ctx, u.ID, "ai-agent-engineer")
	path, err := rs.Build(ctx, u.ID, "initial")
	if err != nil {
		t.Fatal(err)
	}
	var provider llm.Provider = llm.Disabled{}
	ev := assignments.NewEvaluator(pool, rs, func(context.Context, int64) llm.Provider { return provider }, time.Second)
	reg := agent.Tools(agent.Domain{Roadmaps: rs, Assignments: ev})
	cb := &agent.ContextBuilder{Profiles: ps, Goals: gs, Roadmaps: rs}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return env{
		userID: u.ID, other: o.ID, roadmaps: rs, registry: reg, path: path,
		mentor: func(p llm.Provider, maxTools int) *agent.Mentor {
			return agent.NewMentor(pool, reg, cb, func(context.Context, int64) llm.Provider { return p },
				agent.Config{MaxToolCalls: maxTools, Budget: 5 * time.Second}, log)
		},
	}
}

func call(id, name, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
}

func TestToolArgumentValidation(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	cases := []struct {
		tool, args string
		want       error
	}{
		{"nope", `{}`, agent.ErrUnknownTool},
		{"update_progress", `{"step_id": "abc", "status": "completed"}`, agent.ErrBadArguments},
		{"update_progress", `{"step_id": 1, "status": "finished"}`, agent.ErrBadArguments},
		{"update_progress", `{"step_id": 1, "status": "skipped", "user_id": 2}`, agent.ErrBadArguments},
		{"evaluate_assignment", `{"step_id": 1}`, agent.ErrBadArguments},
		{"replan_learning_path", `{}`, agent.ErrBadArguments},
		{"get_progress", `not json`, agent.ErrBadArguments},
	}
	for _, c := range cases {
		if _, err := e.registry.Execute(ctx, e.userID, c.tool, json.RawMessage(c.args)); !errors.Is(err, c.want) {
			t.Errorf("%s %s: got %v, want %v", c.tool, c.args, err, c.want)
		}
	}
}

func TestToolsEnforceOwnershipAndCompletionGuard(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	step := e.path.Steps[0]
	args := fmt.Sprintf(`{"step_id": %d, "status": "completed"}`, step.ID)

	// The model cannot complete a step without a passing evaluation.
	if _, err := e.registry.Execute(ctx, e.userID, "update_progress", json.RawMessage(args)); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("expected completion guard, got %v", err)
	}
	// Another user's session cannot touch this step even with a valid step_id.
	skip := fmt.Sprintf(`{"step_id": %d, "status": "skipped"}`, step.ID)
	if _, err := e.registry.Execute(ctx, e.other, "update_progress", json.RawMessage(skip)); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("expected not found for foreign step, got %v", err)
	}
	out, err := e.registry.Execute(ctx, e.userID, "get_progress", json.RawMessage(`{"include_steps": true}`))
	if err != nil || out.(agent.PathOut).Next == nil {
		t.Fatalf("get_progress: %+v %v", out, err)
	}
	gaps, err := e.registry.Execute(ctx, e.userID, "analyze_skill_gaps", nil)
	if err != nil || len(gaps.(agent.GapsOut).Gaps) == 0 {
		t.Fatalf("analyze: %+v %v", gaps, err)
	}
}

func TestMentorToolLoopWithLLM(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	step := e.path.Steps[0]
	p := &llm.Scripted{Steps: []llm.Step{
		{Response: llm.Response{Model: "test-model", ToolCalls: []llm.ToolCall{call("1", "get_progress", `{}`)}},
			Check: func(r llm.Request) error {
				if len(r.Tools) != 6 || !strings.Contains(r.Messages[0].Content, "Active goal: AI Agent Engineer") {
					return errors.New("missing tools or context")
				}
				return nil
			}},
		{Response: llm.Response{ToolCalls: []llm.ToolCall{call("2", "update_progress", fmt.Sprintf(`{"step_id": %d, "status": "in_progress"}`, step.ID))}},
			Check: func(r llm.Request) error {
				last := r.Messages[len(r.Messages)-1]
				if last.Role != llm.RoleTool || last.ToolCallID != "1" || !strings.Contains(last.Content, "next_step") {
					return errors.New("tool result not fed back")
				}
				return nil
			}},
		{Response: llm.Response{Content: "Started your first step."}},
	}}
	reply, err := e.mentor(p, 4).Respond(ctx, e.userID, "Start my next step")
	if err != nil {
		t.Fatal(err)
	}
	if reply.Mode != agent.ModeLLM || reply.Content != "Started your first step." || len(reply.Tools) != 2 || !reply.Tools[1].OK || reply.Model != "test-model" {
		t.Fatalf("reply: %+v", reply)
	}
	path, _ := e.roadmaps.Active(ctx, e.userID)
	if st, _ := path.Step(step.ID); st.Status != roadmap.InProgress {
		t.Fatalf("tool side effect missing: %s", st.Status)
	}
	hist, _ := e.mentor(p, 4).History(ctx, e.userID, 10)
	if len(hist) != 2 || hist[1].Mode != agent.ModeLLM || len(hist[1].Tools) != 2 {
		t.Fatalf("history not persisted with run metadata: %+v", hist)
	}
}

func TestMentorBoundsToolCalls(t *testing.T) {
	e := setup(t)
	many := []llm.ToolCall{call("a", "get_progress", `{}`), call("b", "get_progress", `{}`), call("c", "get_progress", `{}`)}
	p := &llm.Scripted{Steps: []llm.Step{
		{Response: llm.Response{ToolCalls: many}},
		{Response: llm.Response{Content: "done"}, Check: func(r llm.Request) error {
			if r.Tools != nil {
				return errors.New("tools must be withheld after the limit")
			}
			return nil
		}},
	}}
	reply, err := e.mentor(p, 2).Respond(context.Background(), e.userID, "progress?")
	if err != nil || reply.Mode != agent.ModeLLM {
		t.Fatalf("%+v %v", reply, err)
	}
	executed := 0
	for _, tc := range reply.Tools {
		if tc.OK {
			executed++
		}
	}
	if executed != 2 || len(reply.Tools) != 3 {
		t.Fatalf("expected 2 executed + 1 skipped, got %+v", reply.Tools)
	}
}

func TestMentorFallbacks(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	cases := []struct {
		name     string
		provider llm.Provider
	}{
		{"disabled", llm.Disabled{}},
		{"outage", llm.Failing{Kind: llm.KindUnavailable}},
		{"timeout", &llm.Scripted{Steps: []llm.Step{{Err: &llm.Error{Kind: llm.KindTimeout, Message: "slow"}}}}},
		{"invalid output", &llm.Scripted{Steps: []llm.Step{{Response: llm.Response{Content: "  "}}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reply, err := e.mentor(c.provider, 4).Respond(ctx, e.userID, "What am I missing for my goal?")
			if err != nil {
				t.Fatal(err)
			}
			if reply.Mode != agent.ModeFallback || reply.Notice == "" || !strings.Contains(reply.Content, "coverage") {
				t.Fatalf("reply: %+v", reply)
			}
			if len(reply.Tools) != 1 || reply.Tools[0].Name != "analyze_skill_gaps" || !reply.Tools[0].OK {
				t.Fatalf("fallback must use the real tool: %+v", reply.Tools)
			}
		})
	}
}

func TestMentorDoesNotRerunToolsAfterMidLoopFailure(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	step := e.path.Steps[0]
	p := &llm.Scripted{Steps: []llm.Step{
		{Response: llm.Response{ToolCalls: []llm.ToolCall{call("1", "update_progress", fmt.Sprintf(`{"step_id": %d, "status": "in_progress"}`, step.ID))}}},
		{Err: &llm.Error{Kind: llm.KindRateLimited, Message: "429"}},
	}}
	reply, err := e.mentor(p, 4).Respond(ctx, e.userID, "start it")
	if err != nil {
		t.Fatal(err)
	}
	if reply.Mode != agent.ModeFallback || len(reply.Tools) != 1 || !strings.Contains(reply.Content, "already ran") {
		t.Fatalf("reply: %+v", reply)
	}
}

func TestFallbackChallengeAndEvaluate(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	m := e.mentor(llm.Disabled{}, 4)
	r, err := m.Respond(ctx, e.userID, "Give me a coding challenge")
	if err != nil || !strings.Contains(r.Content, "Challenge for") {
		t.Fatalf("challenge: %+v %v", r, err)
	}
	r, err = m.Respond(ctx, e.userID, "```go\npackage main\nfunc main() {}\n```")
	if err != nil || !strings.Contains(r.Content, "Heuristic rubric check") || len(r.Tools) != 2 {
		t.Fatalf("evaluate: %+v %v", r, err)
	}
	if _, err := m.Respond(ctx, e.userID, "   "); !apperr.IsValidation(err) {
		t.Fatalf("empty message: %v", err)
	}
}

func TestClassifyIntent(t *testing.T) {
	cases := map[string]agent.Intent{
		"What skills am I missing?":       agent.IntentGaps,
		"What should I do next?":          agent.IntentProgress,
		"Give me a coding challenge":      agent.IntentChallenge,
		"Why does this step matter?":      agent.IntentExplain,
		"Please replan my roadmap":        agent.IntentReplan,
		"```go\nfunc main(){}\n```":       agent.IntentEvaluate,
		"generate a learning path for me": agent.IntentGenerate,
		"hello":                           agent.IntentHelp,
	}
	for in, want := range cases {
		if got := agent.ClassifyIntent(in); got != want {
			t.Errorf("%q: got %s want %s", in, got, want)
		}
	}
}

func TestMentorFailureLabModes(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	llm.SimulatedTimeout = 30 * time.Millisecond
	for _, mode := range llm.FailureModes {
		t.Run(string(mode), func(t *testing.T) {
			reply, err := e.mentor(llm.Simulate(mode), 4).Respond(ctx, e.userID, "What am I missing for my goal?")
			if err != nil {
				t.Fatal(err)
			}
			if reply.Mode != agent.ModeFallback || reply.Notice == "" {
				t.Fatalf("every failure must end in a labelled fallback: %+v", reply)
			}
			if mode == llm.FailMidLoop {
				if len(reply.Tools) != 1 || reply.Tools[0].Name != "get_progress" || !strings.Contains(reply.Content, "already ran") {
					t.Fatalf("mid-loop failure must keep the executed tool and not re-run: %+v", reply)
				}
				return
			}
			if !strings.Contains(reply.Content, "coverage") {
				t.Fatalf("fallback should answer the gap question: %q", reply.Content)
			}
		})
	}
}

func TestMentorRecordsTraceTimeline(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	p := &llm.Scripted{Steps: []llm.Step{
		{Response: llm.Response{ToolCalls: []llm.ToolCall{call("1", "get_progress", `{}`)}}},
		{Err: &llm.Error{Kind: llm.KindUnavailable, Status: 503, Message: "down"}},
	}}
	reply, err := e.mentor(p, 4).Respond(ctx, e.userID, "What should I do next?")
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, s := range reply.Trace {
		kinds = append(kinds, s.Kind)
	}
	if got := strings.Join(kinds, ","); got != "llm,tool,llm,fallback" {
		t.Fatalf("trace order: %s (%+v)", got, reply.Trace)
	}
	if reply.Trace[2].OK || reply.Trace[2].Error != "unavailable (HTTP 503)" {
		t.Fatalf("failed call must carry its error kind: %+v", reply.Trace[2])
	}
	msgs, err := e.mentor(p, 4).History(ctx, e.userID, 2)
	if err != nil || len(msgs) != 2 || len(msgs[1].Trace) != 4 {
		t.Fatalf("trace must persist with the run: %v %+v", err, msgs)
	}
}

func TestReplanAndSkipNeedApproval(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	step := e.path.Steps[0]
	p := &llm.Scripted{Steps: []llm.Step{
		{Response: llm.Response{ToolCalls: []llm.ToolCall{
			call("1", "replan_learning_path", `{"reason": "goal changed"}`),
			call("2", "update_progress", fmt.Sprintf(`{"step_id": %d, "status": "skipped"}`, step.ID)),
			call("3", "update_progress", fmt.Sprintf(`{"step_id": %d, "status": "skipped"}`, e.path.Steps[1].ID+1_000_000)),
		}}, Check: nil},
		{Response: llm.Response{Content: "I've proposed both changes."}, Check: func(r llm.Request) error {
			if !strings.Contains(r.Messages[len(r.Messages)-3].Content, "awaiting_user_approval") {
				return errors.New("model must be told the change awaits approval")
			}
			return nil
		}},
	}}
	reply, err := e.mentor(p, 4).Respond(ctx, e.userID, "replan and skip the first step")
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Actions) != 2 || reply.Actions[0].ID == 0 || !reply.Tools[0].Pending || reply.Tools[2].OK {
		t.Fatalf("want 2 stored proposals and the unknown step rejected at once: %+v %+v", reply.Actions, reply.Tools)
	}
	if path, _ := e.roadmaps.Active(ctx, e.userID); path.Version != e.path.Version {
		t.Fatalf("nothing may change before approval (version %d)", path.Version)
	}

	mentor := e.mentor(p, 4)
	if _, err := mentor.Decide(ctx, e.other, reply.Actions[0].ID, true); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("another user must not decide: %v", err)
	}
	a, err := mentor.Decide(ctx, e.userID, reply.Actions[0].ID, true)
	if err != nil || a.Status != agent.ActionApproved {
		t.Fatalf("approve: %+v %v", a, err)
	}
	if path, _ := e.roadmaps.Active(ctx, e.userID); path.Version != e.path.Version+1 {
		t.Fatalf("approval must run the replan (version %d)", path.Version)
	}
	if _, err := mentor.Decide(ctx, e.userID, reply.Actions[0].ID, true); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("an action is single-use: %v", err)
	}
	r, err := mentor.Decide(ctx, e.userID, reply.Actions[1].ID, false)
	if err != nil || r.Status != agent.ActionRejected {
		t.Fatalf("reject: %+v %v", r, err)
	}
	hist, _ := mentor.History(ctx, e.userID, 2)
	if len(hist[1].Actions) != 2 || hist[1].Actions[0].Status != agent.ActionApproved || hist[1].Actions[1].Status != agent.ActionRejected {
		t.Fatalf("history must show decided actions: %+v", hist[1].Actions)
	}
}

func TestFallbackReplanIsAProposal(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	reply, err := e.mentor(llm.Disabled{}, 4).Respond(ctx, e.userID, "Please replan my roadmap")
	if err != nil {
		t.Fatal(err)
	}
	if reply.Mode != agent.ModeFallback || len(reply.Actions) != 1 || !strings.Contains(reply.Content, "approve") {
		t.Fatalf("fallback replan must wait for approval: %+v", reply)
	}
}

func TestStatsCountAnswersWithoutTools(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	m := e.mentor(&llm.Scripted{Steps: []llm.Step{{Response: llm.Response{Content: "Hello!"}}}}, 4)
	if _, err := m.Respond(ctx, e.userID, "hi"); err != nil {
		t.Fatal(err)
	}
	st, err := m.Stats(ctx, e.userID)
	if err != nil || st.Total != 1 || st.LLM != 1 || st.ToolCalls != 0 {
		t.Fatalf("a reply without tools must still be counted: %+v %v", st, err)
	}
}

func TestLearningResourcesToolReturnsOnlyCuratedLinks(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	g, _ := bootstrap.Graph()
	cat, err := bootstrap.Catalog(g)
	if err != nil {
		t.Fatal(err)
	}
	reg := agent.Tools(agent.Domain{Roadmaps: e.roadmaps, Library: cat, Graph: g})
	out, err := reg.Execute(ctx, e.userID, "get_learning_resources", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	res := out.(agent.ResourcesOut)
	next, _ := e.path.Next()
	if res.StepID != next.ID || len(res.Resources) == 0 || !strings.HasPrefix(res.Library, "/library?step=") {
		t.Fatalf("resources for the next step: %+v", res)
	}
	for _, r := range res.Resources {
		if !strings.HasPrefix(r.URL, "https://") {
			t.Fatalf("only vetted https links: %+v", r)
		}
	}
	other := setup(t)
	if _, err := reg.Execute(ctx, e.userID, "get_learning_resources", json.RawMessage(fmt.Sprintf(`{"step_id": %d}`, other.path.Steps[0].ID+1000))); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("unknown or foreign step must be not found: %v", err)
	}
	if _, err := reg.Execute(ctx, e.userID, "get_learning_resources", json.RawMessage(`{"url": "https://evil"}`)); !errors.Is(err, agent.ErrBadArguments) {
		t.Fatalf("extra arguments must be rejected: %v", err)
	}
}
