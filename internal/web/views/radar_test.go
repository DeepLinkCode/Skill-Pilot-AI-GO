package views

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"skillpilot/internal/gaps"
	"skillpilot/internal/skills"
)

func TestSkillRadar(t *testing.T) {
	r := gaps.Result{Items: []gaps.Item{
		{Name: "Golang", Current: skills.Basic, Target: skills.Advanced, Status: gaps.StatusPartial},
		{Name: "Docker", Current: skills.Intermediate, Target: skills.Intermediate, Status: gaps.StatusMet},
		{Name: "Go <Testing>", Current: skills.None, Target: skills.Intermediate, Status: gaps.StatusMissing},
		{Name: "SQL", Current: skills.None, Target: skills.Basic, Status: gaps.StatusMissing, Implied: true},
	}}
	var b bytes.Buffer
	if err := SkillRadar(r).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	if strings.Count(html, `class="radar-spoke"`) != 3 {
		t.Errorf("one spoke per explicit requirement (implied excluded): %s", html)
	}
	if strings.Contains(html, "style=") || strings.Contains(html, "<Testing>") {
		t.Error("no inline styles (CSP) and labels must be escaped")
	}
	if !strings.Contains(html, "Golang: Basic of Advanced") {
		t.Error("each point needs an accessible title")
	}

	b.Reset()
	_ = SkillRadar(gaps.Result{Items: r.Items[:2]}).Render(context.Background(), &b)
	if b.Len() != 0 {
		t.Error("fewer than three axes cannot form a radar and must render nothing")
	}
}
