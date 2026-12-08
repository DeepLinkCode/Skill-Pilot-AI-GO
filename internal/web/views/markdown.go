package views

import (
	"context"
	"html"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/a-h/templ"
)

// Markdown renders the small Markdown subset LLM replies use (headings, bold, italics,
// inline code, fenced code, bullet and numbered lists, paragraphs). All text is HTML-escaped
// first and only the tags produced here are emitted, so model output can never inject markup.
func Markdown(src string) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, renderMarkdown(src))
		return err
	})
}

func renderMarkdown(src string) string {
	var b strings.Builder
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	list := "" // "ul", "ol" or ""
	var para []string

	flushPara := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + inline(strings.Join(para, " ")) + "</p>")
			para = nil
		}
	}
	closeList := func() {
		if list != "" {
			b.WriteString("</" + list + ">")
			list = ""
		}
	}
	openList := func(kind string) {
		if list != kind {
			closeList()
			b.WriteString("<" + kind + ">")
			list = kind
		}
	}

	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t")
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			flushPara()
			closeList()
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, lines[i])
			}
			b.WriteString("<pre><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>")
		case trimmed == "":
			flushPara()
			closeList()
		case strings.HasPrefix(trimmed, "#"):
			flushPara()
			closeList()
			level := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
			text := strings.TrimSpace(trimmed[level:])
			tag := "h4"
			if level >= 3 {
				tag = "h5"
			}
			b.WriteString("<" + tag + ">" + inline(text) + "</" + tag + ">")
		case trimmed == "---" || trimmed == "***":
			flushPara()
			closeList()
			b.WriteString("<hr>")
		case bulletItem(trimmed) != "":
			flushPara()
			openList("ul")
			b.WriteString("<li>" + inline(bulletItem(trimmed)) + "</li>")
		case orderedItem(trimmed) != "":
			flushPara()
			openList("ol")
			b.WriteString("<li>" + inline(orderedItem(trimmed)) + "</li>")
		default:
			if list != "" && (strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t")) {
				// Continuation of the previous list item.
				out := b.String()
				if strings.HasSuffix(out, "</li>") {
					b.Reset()
					b.WriteString(strings.TrimSuffix(out, "</li>") + " " + inline(trimmed) + "</li>")
					continue
				}
			}
			closeList()
			para = append(para, trimmed)
		}
	}
	flushPara()
	closeList()
	return b.String()
}

func bulletItem(s string) string {
	for _, p := range []string{"* ", "- ", "• "} {
		if strings.HasPrefix(s, p) {
			return strings.TrimSpace(s[len(p):])
		}
	}
	return ""
}

func orderedItem(s string) string {
	i := 0
	for i < len(s) && i < 3 && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(s) && (s[i] == '.' || s[i] == ')') && s[i+1] == ' ' {
		return strings.TrimSpace(s[i+2:])
	}
	return ""
}

// inline escapes text and then applies `code`, **bold** and *italic* spans.
func inline(s string) string {
	var b strings.Builder
	parts := strings.Split(s, "`")
	for i, p := range parts {
		if i%2 == 1 && i < len(parts)-1 {
			b.WriteString("<code>" + html.EscapeString(p) + "</code>")
			continue
		}
		if i%2 == 1 {
			p = "`" + p
		}
		b.WriteString(links(emphasis(html.EscapeString(p))))
	}
	return b.String()
}

func emphasis(s string) string {
	s = wrapPairs(s, "**", "<strong>", "</strong>")
	s = wrapPairs(s, "__", "<strong>", "</strong>")
	return wrapPairs(s, "*", "<em>", "</em>")
}

// wrapPairs replaces balanced delimiter pairs. An opening delimiter must be followed by a
// non-space and the span must be closed; anything else is kept as literal text.
func wrapPairs(s, delim, open, close string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, delim)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		rest := s[i+len(delim):]
		j := strings.Index(rest, delim)
		if j <= 0 || strings.HasPrefix(rest, " ") || strings.HasSuffix(rest[:j], " ") {
			b.WriteString(s[:i+len(delim)])
			s = rest
			continue
		}
		b.WriteString(s[:i] + open + rest[:j] + close)
		s = rest[j+len(delim):]
	}
}

// mdLink matches [text](https://...) after HTML escaping. Only https links are turned into
// anchors (opened in a new tab, without referrer); anything else stays literal text.
var mdLink = regexp.MustCompile(`\[([^\[\]]{1,200})\]\((https://[^\s()<>"]+)\)`)

func links(s string) string {
	return mdLink.ReplaceAllStringFunc(s, func(m string) string {
		g := mdLink.FindStringSubmatch(m)
		u, err := url.Parse(html.UnescapeString(g[2]))
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return m
		}
		return `<a href="` + html.EscapeString(u.String()) + `" target="_blank" rel="noopener noreferrer">` + g[1] + `</a>`
	})
}
