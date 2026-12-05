package assignments

import (
	"strings"
	"testing"

	"skillpilot/internal/roadmap"
)

func TestParseLLMEvaluation(t *testing.T) {
	ev, err := ParseLLMEvaluation("```json\n" + `{"score": 82, "passed": false, "strengths": ["a", " "], "issues": [], "recommendations": ["r"], "next_action": "go"}` + "\n```")
	if err != nil {
		t.Fatal(err)
	}
	if !ev.Passed || ev.Notice == "" || len(ev.Strengths) != 1 || ev.Source != SourceLLM {
		t.Fatalf("app must own the pass rule and record the override: %+v", ev)
	}

	bad := []string{
		`not json`,
		`{"score": 120, "passed": true, "next_action": "x"}`,
		`{"passed": true, "next_action": "x"}`,
		`{"score": 50, "passed": false, "next_action": ""}`,
		`{"score": 50, "passed": false, "next_action": "x", "mark_complete": true}`,
		`{"score": "high", "passed": true, "next_action": "x"}`,
	}
	for _, raw := range bad {
		if _, err := ParseLLMEvaluation(raw); err == nil {
			t.Errorf("expected rejection of %s", raw)
		}
	}
}

func TestHeuristicScoresEvidence(t *testing.T) {
	a := roadmap.Assignment{Rubric: []roadmap.Criterion{
		{ID: "a", Description: "Uses goroutines", Weight: 50, Keywords: []string{"go func", "sync.WaitGroup"}},
		{ID: "b", Description: "Handles cancellation", Weight: 50, Keywords: []string{"ctx.Done()", "context.Context"}},
	}}
	strong := strings.Repeat("word ", 30) + "go func() { defer wg.Done() } sync.WaitGroup select { case <-ctx.Done(): } func f(ctx context.Context)"
	ev := Heuristic(a, strong)
	if ev.Score != 100 || !ev.Passed || ev.Source != SourceHeuristic {
		t.Fatalf("strong: %+v", ev)
	}
	weak := Heuristic(a, "I would use go func")
	if weak.Passed || len(weak.Issues) < 2 {
		t.Fatalf("weak: %+v", weak)
	}
}
