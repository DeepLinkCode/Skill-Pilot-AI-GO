package views

import (
	"strings"
	"testing"
)

func TestRenderMarkdown(t *testing.T) {
	cases := map[string]string{
		"**Step 1** is *key*":           "<p><strong>Step 1</strong> is <em>key</em></p>",
		"### Why this first?\ntext":     "<h5>Why this first?</h5><p>text</p>",
		"* a\n* **b**\n\nafter":         "<ul><li>a</li><li><strong>b</strong></li></ul><p>after</p>",
		"1. one\n2. two":                "<ol><li>one</li><li>two</li></ol>",
		"use `go test` now":             "<p>use <code>go test</code> now</p>",
		"```go\nif a < b {}\n```":       "<pre><code>if a &lt; b {}</code></pre>",
		"2 * 3 * 4":                     "<p>2 * 3 * 4</p>",
		"• Golang: Beginner → Advanced": "<ul><li>Golang: Beginner → Advanced</li></ul>",
	}
	for in, want := range cases {
		if got := renderMarkdown(in); got != want {
			t.Errorf("renderMarkdown(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestRenderMarkdownEscapesHTML(t *testing.T) {
	out := renderMarkdown("<script>alert(1)</script> **<img src=x onerror=y>** `<b>`\n* <a href=javascript:x>")
	for _, bad := range []string{"<script", "<img", "<a ", "<b>"} {
		if strings.Contains(out, bad) {
			t.Fatalf("unescaped %q in %s", bad, out)
		}
	}
}
