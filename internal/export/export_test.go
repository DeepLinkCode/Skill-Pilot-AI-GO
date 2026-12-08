package export

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"skillpilot/internal/roadmap"
	"skillpilot/internal/skills"
)

func path() roadmap.Path {
	return roadmap.Path{ID: 7, Version: 2, GoalTitle: "Go Backend, Engineer", Steps: []roadmap.Step{
		{ID: 1, Position: 1, Title: "Done step", SkillName: "Golang", Status: roadmap.Completed, EstimatedHours: 10,
			FromLevel: skills.Basic, TargetLevel: skills.Intermediate},
		{ID: 2, Position: 2, Title: "Learn [Go](javascript:x) <b>testing</b>", SkillName: "Go Testing", Status: roadmap.NotStarted,
			EstimatedHours: 16, FromLevel: skills.None, TargetLevel: skills.Intermediate, Objectives: []string{"Table tests"},
			Assignment: roadmap.Assignment{Title: "Table-driven tests", Brief: strings.Repeat("Write tests; cover edge cases, ünïcödé. ", 5),
				Rubric: []roadmap.Criterion{{Description: "Uses t.Run", Weight: 40}}}},
		{ID: 3, Position: 3, Title: "Concurrency", SkillName: "Go Concurrency", Status: roadmap.InProgress, EstimatedHours: 3},
	}}
}

func TestMarkdown(t *testing.T) {
	out := Markdown(path(), "Alex", time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC))
	for _, want := range []string{"# Learning roadmap: Go Backend, Engineer", "## 1. [x] Done step", "## 2. [ ] Learn",
		`\[Go\](javascript:x) &lt;b&gt;testing&lt;/b&gt;`, "[40 pts] Uses t.Run", "version 2", "exported 8 Dec 2026"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestICS(t *testing.T) {
	out := ICS(path(), 8, time.Date(2026, 12, 8, 15, 4, 5, 0, time.UTC), "skillpilot.test")
	if strings.Count(out, "BEGIN:VEVENT") != 2 {
		t.Fatalf("completed steps are not scheduled:\n%s", out)
	}
	// 16 h at 8 h/week = 14 days; the next step (3 h) starts when it ends and takes 3 days.
	for _, want := range []string{"DTSTART;VALUE=DATE:20261208", "DTEND;VALUE=DATE:20261222", "DTSTART;VALUE=DATE:20261222",
		"DTEND;VALUE=DATE:20261225", `X-WR-CALNAME:SkillPilot: Go Backend\, Engineer`, "UID:sp-path7-step2@skillpilot.test"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, l := range strings.Split(strings.TrimSuffix(out, "\r\n"), "\r\n") {
		if len(l) > 75 || !utf8.ValidString(l) {
			t.Errorf("line not folded to 75 octets on a rune boundary: %q", l)
		}
	}
	if strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\n") {
		t.Error("bare LF in output")
	}
}
