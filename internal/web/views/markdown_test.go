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

func TestMarkdownLinksAreSafe(t *testing.T) {
	cases := map[string]string{
		"Read [Effective Go](https://go.dev/doc/effective_go) first": `Read <a href="https://go.dev/doc/effective_go" target="_blank" rel="noopener noreferrer">Effective Go</a> first`,
		"[x](javascript:alert(1))":                                   "[x](javascript:alert(1))",
		"[x](http://insecure.example)":                               "[x](http://insecure.example)",
		`[<b>](https://a.example/"onmouseover=x)`:                    `<a href="https://a.example/%22onmouseover=x" target="_blank" rel="noopener noreferrer">&lt;b&gt;</a>`,
		"**[Bold](https://a.example/p?q=1&r=2)**":                    `<strong><a href="https://a.example/p?q=1&amp;r=2" target="_blank" rel="noopener noreferrer">Bold</a></strong>`,
	}
	for in, want := range cases {
		if got := renderMarkdown(in); got != "<p>"+want+"</p>" {
			t.Errorf("%s\n got %s\nwant <p>%s</p>", in, got, want)
		}
	}
}
