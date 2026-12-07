package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"skillpilot/internal/assignments"
)

// Intent is a deterministic interpretation of a user message used when no LLM is available.
type Intent string

const (
	IntentGaps      Intent = "gaps"
	IntentProgress  Intent = "progress"
	IntentChallenge Intent = "challenge"
	IntentEvaluate  Intent = "evaluate"
	IntentReplan    Intent = "replan"
	IntentGenerate  Intent = "generate"
	IntentExplain   Intent = "explain"
	IntentHelp      Intent = "help"
)

// ClassifyIntent maps a message to an intent with simple, documented keyword rules.
func ClassifyIntent(text string) Intent {
	t := strings.ToLower(text)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(t, w) {
				return true
			}
		}
		return false
	}
	codeLike := strings.Contains(text, "```") || strings.Count(text, "\n") >= 4
	switch {
	case codeLike || (has("evaluate", "review", "grade", "check my") && len(text) > 120):
		return IntentEvaluate
	case has("replan", "re-plan", "rebuild", "recalculate", "update my roadmap", "update the roadmap", "adapt"):
		return IntentReplan
	case has("challenge", "exercise", "assignment", "practice", "task for me", "kata"):
		return IntentChallenge
	case has("why", "explain", "matter", "important"):
		return IntentExplain
	case has("gap", "missing", "lack", "need to learn", "weak"):
		return IntentGaps
	case has("generate", "create a roadmap", "create roadmap", "make a plan", "build a plan", "learning path"):
		return IntentGenerate
	case has("next", "progress", "status", "where am i", "how am i doing", "what should i", "roadmap", "plan"):
		return IntentProgress
	}
	return IntentHelp
}

// fallback answers deterministically by calling the same tools. Tools already
// executed during a failed LLM attempt are reported instead of being re-run.
func (m *Mentor) fallback(ctx context.Context, userID int64, text string, done Reply) Reply {
	executed := done.Tools
	reply := Reply{Mode: ModeFallback, Tools: executed, Actions: done.Actions}
	if len(executed) > 0 {
		var b strings.Builder
		b.WriteString("The AI provider failed part-way through, so here are the results of the actions that already ran:\n")
		for _, ex := range executed {
			if ex.Pending {
				fmt.Fprintf(&b, "\n• %s — proposed, waiting for your approval below", ex.Name)
			} else if ex.OK {
				fmt.Fprintf(&b, "\n• %s — %s", ex.Name, summarizeResult(ex))
			} else {
				fmt.Fprintf(&b, "\n• %s — failed: %s", ex.Name, ex.Error)
			}
		}
		reply.Content = b.String()
		return reply
	}

	run := func(name string, args any) (ToolExecution, bool) {
		raw, _ := json.Marshal(args)
		ex := m.call(ctx, userID, name, raw, &reply)
		return ex, ex.OK && !ex.Pending
	}

	switch ClassifyIntent(text) {
	case IntentGaps:
		ex, ok := run("analyze_skill_gaps", map[string]any{})
		reply.Content = cond(ok, func() string { return renderGaps(ex) }, "I couldn't analyse your gaps: "+ex.Error)
	case IntentGenerate:
		ex, ok := run("generate_learning_path", map[string]any{"reason": "requested in mentor chat"})
		reply.Content = cond(ok, func() string { return "Your roadmap is ready.\n" + renderPath(ex) }, "I couldn't generate a roadmap: "+ex.Error)
	case IntentReplan:
		ex, ok := run("replan_learning_path", map[string]any{"reason": "requested in mentor chat"})
		switch {
		case ex.Pending:
			reply.Content = "I've prepared a replan of your roadmap. Nothing changes until you approve it below; completed work is carried forward."
		case ok:
			reply.Content = renderReplan(ex)
		default:
			reply.Content = "I couldn't replan: " + ex.Error
		}
	case IntentChallenge:
		ex, ok := run("get_progress", map[string]any{})
		reply.Content = cond(ok, func() string { return renderChallenge(ex) }, "I couldn't load your roadmap: "+ex.Error)
	case IntentExplain:
		ex, ok := run("get_progress", map[string]any{})
		reply.Content = cond(ok, func() string { return renderExplain(ex) }, "I couldn't load your roadmap: "+ex.Error)
	case IntentEvaluate:
		pex, ok := run("get_progress", map[string]any{})
		var p PathOut
		if !ok || json.Unmarshal(pex.Result, &p) != nil || p.Next == nil {
			reply.Content = "I need an active roadmap step to evaluate against. Generate a roadmap first, or submit from the step's card on the Roadmap page."
			break
		}
		ex, ok := run("evaluate_assignment", map[string]any{"step_id": p.Next.StepID, "submission": text})
		reply.Content = cond(ok, func() string { return renderEvaluation(ex, p.Next.Title) }, "I couldn't evaluate that: "+ex.Error)
	case IntentProgress:
		ex, ok := run("get_progress", map[string]any{})
		reply.Content = cond(ok, func() string { return renderPath(ex) }, "I couldn't load your progress: "+ex.Error)
	default:
		reply.Content = "In fallback mode I can:\n• show your skill gaps (\"What am I missing?\")\n• show progress and the next step (\"What's next?\")\n" +
			"• give you a coding challenge (\"Give me a challenge\")\n• explain why the next step matters (\"Why this step?\")\n" +
			"• evaluate pasted code (paste it in a ``` block)\n• replan your roadmap (\"Replan my roadmap\")"
	}
	return reply
}

func cond(ok bool, yes func() string, no string) string {
	if ok {
		return yes()
	}
	return no
}

func summarizeResult(ex ToolExecution) string {
	switch ex.Name {
	case "analyze_skill_gaps":
		return firstLine(renderGaps(ex))
	case "evaluate_assignment":
		var ev assignments.Evaluation
		if json.Unmarshal(ex.Result, &ev) == nil {
			return fmt.Sprintf("score %d/100, %s", ev.Score, passText(ev.Passed))
		}
	case "update_progress":
		var u UpdateProgressOut
		if json.Unmarshal(ex.Result, &u) == nil {
			return fmt.Sprintf("%q is now %s", u.Title, u.To)
		}
	default:
		var p PathOut
		if json.Unmarshal(ex.Result, &p) == nil {
			return fmt.Sprintf("roadmap v%d, %d%% complete", p.Version, p.Percent)
		}
	}
	return "done"
}

func firstLine(s string) string { l, _, _ := strings.Cut(s, "\n"); return l }

func passText(p bool) string {
	if p {
		return "passed"
	}
	return "not passed yet"
}

func renderGaps(ex ToolExecution) string {
	var g GapsOut
	if json.Unmarshal(ex.Result, &g) != nil {
		return "Gap analysis completed."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "For %s you're at %d%% coverage: %d met, %d partial, %d missing", g.Goal, g.CoveragePct, g.Met, g.Partial, g.Missing)
	if g.Implied > 0 {
		fmt.Fprintf(&b, ", plus %d prerequisite skill(s)", g.Implied)
	}
	b.WriteString(".\n")
	for i, it := range g.Gaps {
		if i == 6 {
			fmt.Fprintf(&b, "\n…and %d more on the Skill Intelligence page.", len(g.Gaps)-6)
			break
		}
		fmt.Fprintf(&b, "\n• %s: %s → %s", it.Skill, it.Current, it.Target)
		if it.Implied {
			fmt.Fprintf(&b, " (prerequisite for %s)", strings.Join(it.RequiredBy, ", "))
		}
	}
	return b.String()
}

func renderPath(ex ToolExecution) string {
	var p PathOut
	if json.Unmarshal(ex.Result, &p) != nil {
		return "Roadmap loaded."
	}
	if p.NeedsSetup != "" {
		return "You don't have a roadmap yet. Ask me to \"generate a learning path\" or use the Roadmap page."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Roadmap v%d for %s: %d of %d steps done (%d%%), about %d hours left.", p.Version, p.Goal, p.Completed, p.Total, p.Percent, p.HoursLeft)
	if p.Stale {
		b.WriteString("\nYour goal changed since this roadmap was built — ask me to replan.")
	}
	if p.Next != nil {
		fmt.Fprintf(&b, "\n\nNext: %s (%s → %s, ~%dh).\nAssignment: %s", p.Next.Title, p.Next.From, p.Next.Target, p.Next.Hours, p.Next.Assignment)
	} else if p.Total > 0 {
		b.WriteString("\n\nNo step is ready right now — everything is completed, skipped or blocked.")
	}
	return b.String()
}

func renderChallenge(ex ToolExecution) string {
	var p PathOut
	if json.Unmarshal(ex.Result, &p) != nil || p.NeedsSetup != "" {
		return "Generate a roadmap first; challenges come from your next roadmap step."
	}
	if p.Next == nil {
		return "You have no open step to practise. Replan or reopen a step to get a new challenge."
	}
	n := p.Next
	return fmt.Sprintf("Challenge for %s (%s → %s): %s\n\n%s\n\nDone when: %s\n\nPaste your solution here in a ``` block, or submit it on the Roadmap page, and I'll evaluate it against the rubric.",
		n.Skill, n.From, n.Target, n.Assignment, n.Brief, n.CompletionReq)
}

func renderExplain(ex ToolExecution) string {
	var p PathOut
	if json.Unmarshal(ex.Result, &p) != nil || p.Next == nil {
		return "There's no open step to explain right now."
	}
	n := p.Next
	s := fmt.Sprintf("%s matters for your goal (%s) because the plan needs it at %s level, and you're at %s.", n.Skill, p.Goal, n.Target, n.From)
	if len(n.Pending) > 0 {
		s += " It's waiting on: " + strings.Join(n.Pending, ", ") + "."
	}
	return s + " Steps are ordered by the skill graph: prerequisites come first, so each step builds on the previous one."
}

func renderReplan(ex ToolExecution) string {
	var p PathOut
	if json.Unmarshal(ex.Result, &p) != nil {
		return "Roadmap replanned."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Replanned: roadmap v%d for %s (%d%% complete).", p.Version, p.Goal, p.Percent)
	if c := p.Changes; c != nil {
		list := func(title string, xs []string) {
			if len(xs) > 0 {
				fmt.Fprintf(&b, "\n%s: %s", title, strings.Join(xs, "; "))
			}
		}
		list("Kept", c.Kept)
		list("Added", c.Added)
		list("Dropped", c.Dropped)
		list("Preserved in history", c.Preserved)
	}
	return b.String()
}

func renderEvaluation(ex ToolExecution, step string) string {
	var ev assignments.Evaluation
	if json.Unmarshal(ex.Result, &ev) != nil {
		return "Evaluation completed."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Evaluation for %q: %d/100 — %s.", step, ev.Score, passText(ev.Passed))
	if ev.Source == assignments.SourceHeuristic {
		b.WriteString(" (Heuristic rubric check — your code was not executed.)")
	}
	for _, s := range ev.Strengths {
		b.WriteString("\n✓ " + s)
	}
	for _, s := range ev.Issues {
		b.WriteString("\n✗ " + s)
	}
	if ev.NextAction != "" {
		b.WriteString("\n\nNext: " + ev.NextAction)
	}
	return b.String()
}
