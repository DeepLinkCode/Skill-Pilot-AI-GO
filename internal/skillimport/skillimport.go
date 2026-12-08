// Package skillimport finds taxonomy skills in pasted text: a CV or LinkedIn summary, a go.mod
// or a package.json. Matching is deterministic (taxonomy names, curated aliases and known
// module paths). A proficiency is suggested only from an explicit "N years" phrase near the
// skill; otherwise it defaults to Basic. Nothing is saved here: the user reviews every row.
package skillimport

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"skillpilot/internal/skills"
)

// MaxInput is the longest accepted paste, in bytes.
const MaxInput = 20000

// Kind is what the pasted text looks like.
type Kind string

const (
	KindText        Kind = "text"
	KindGoMod       Kind = "go.mod"
	KindPackageJSON Kind = "package.json"
)

// Match is one detected skill with the evidence for it.
type Match struct {
	SkillID   int
	Name      string
	Level     skills.Level
	Years     float64
	Evidence  string // e.g. "github.com/jackc/pgx/v5" or "6 years building Go services"
	FromYears bool   // Level comes from an explicit years phrase
}

// Result is the outcome of Detect.
type Result struct {
	Kind    Kind
	Matches []Match
}

// aliases maps lower-case surface forms to taxonomy names. Taxonomy names always match too.
var aliases = map[string]string{
	"golang": "Golang", "go": "Golang", "postgres": "PostgreSQL", "psql": "PostgreSQL", "k8s": "Kubernetes",
	"react": "React.js", "reactjs": "React.js", "node": "Node.js", "nodejs": "Node.js", "vue": "Vue.js",
	"vuejs": "Vue.js", "nextjs": "Next.js", "express": "Express.js", "nestjs": "Nest.js", "ts": "TypeScript",
	"csharp": "C#", "dotnet": ".NET", "asp.net": ".NET", "gcp": "Google Cloud", "power bi": "Microsoft Power BI",
	"gitlab ci": "GitLab", "rest": "REST API", "restful": "REST API", "openai": "OpenAI API",
	"retrieval-augmented generation": "RAG", "spring": "Spring Boot", "tailwindcss": "Tailwind",
	"sql server": "MSSQL", "goroutines": "Go Concurrency", "function calling": "LLM Tool Calling",
	"tool calling": "LLM Tool Calling", "ai agents": "Agent Orchestration",
}

// goModules maps go.mod module path prefixes to taxonomy names.
var goModules = map[string]string{
	"github.com/jackc/pgx": "PostgreSQL", "github.com/lib/pq": "PostgreSQL", "gorm.io/gorm": "SQL",
	"github.com/go-chi/chi": "Go Web Services", "github.com/gin-gonic/gin": "Go Web Services",
	"github.com/labstack/echo": "Go Web Services", "github.com/gofiber/fiber": "Go Web Services",
	"github.com/gorilla/mux": "Go Web Services", "github.com/stretchr/testify": "Go Testing",
	"golang.org/x/sync": "Go Concurrency", "github.com/redis/go-redis": "Redis", "github.com/go-redis/redis": "Redis",
	"go.mongodb.org/mongo-driver": "MongoDB", "github.com/aws/aws-sdk-go": "AWS",
	"github.com/sashabaranov/go-openai": "OpenAI API", "github.com/openai/openai-go": "OpenAI API",
	"github.com/tmc/langchaingo": "LangChain", "github.com/99designs/gqlgen": "GraphQL",
	"github.com/graphql-go/graphql": "GraphQL", "github.com/rabbitmq/amqp091-go": "RabbitMQ",
	"github.com/golang-jwt/jwt": "JWT", "k8s.io/client-go": "Kubernetes",
}

// npmPackages maps package.json dependency names to taxonomy names.
var npmPackages = map[string]string{
	"react": "React.js", "react-native": "React Native", "next": "Next.js", "vue": "Vue.js",
	"@angular/core": "Angular", "express": "Express.js", "@nestjs/core": "Nest.js", "typescript": "TypeScript",
	"jest": "Jest", "cypress": "Cypress", "@playwright/test": "Playwright", "tailwindcss": "Tailwind",
	"vite": "Vite", "jquery": "jQuery", "graphql": "GraphQL", "mongoose": "MongoDB", "mongodb": "MongoDB",
	"pg": "PostgreSQL", "mysql2": "MySQL", "redis": "Redis", "ioredis": "Redis", "openai": "OpenAI API",
	"langchain": "LangChain", "@langchain/core": "LangChain", "bootstrap": "Bootstrap", "firebase": "Firebase",
	"jsonwebtoken": "JWT", "amqplib": "RabbitMQ", "selenium-webdriver": "Selenium", "htmx.org": "HTMX",
}

var (
	yearsRe  = regexp.MustCompile(`(?i)(\d{1,2}(?:\.\d)?)\+?\s*(?:years?|yrs?)\b`)
	clauseRe = regexp.MustCompile(`[.;!?]\s+|[\n;•|]`)
)

// Matcher detects skills of one taxonomy. It is immutable and safe for concurrent use.
type Matcher struct {
	byName map[string]skills.Skill
	terms  []term // longest first, so "Go Testing" wins over "Go"
}

type term struct{ key, skill string }

// NewMatcher prepares a matcher for g.
func NewMatcher(g *skills.Graph) *Matcher {
	m := &Matcher{byName: map[string]skills.Skill{}}
	seen := map[string]bool{}
	for _, s := range g.All() {
		k := strings.ToLower(s.Name)
		m.byName[k] = s
		m.terms = append(m.terms, term{k, s.Name})
		seen[k] = true
	}
	for k, v := range aliases {
		if _, ok := m.byName[strings.ToLower(v)]; ok && !seen[k] {
			m.terms = append(m.terms, term{k, v})
		}
	}
	slices.SortFunc(m.terms, func(a, b term) int { return cmp.Or(cmp.Compare(len(b.key), len(a.key)), cmp.Compare(a.key, b.key)) })
	return m
}

// Detect finds skills in text. Unrecognised input yields no matches, never an error.
func (m *Matcher) Detect(text string) Result {
	if len(text) > MaxInput {
		text = text[:MaxInput]
	}
	d := &detection{m: m, found: map[int]*Match{}}
	trimmed := strings.TrimSpace(text)
	kind := KindText
	switch {
	case strings.HasPrefix(trimmed, "module ") || strings.Contains(text, "\nrequire"):
		kind = KindGoMod
		d.goMod(text)
	case strings.HasPrefix(trimmed, "{") && d.packageJSON(trimmed):
		kind = KindPackageJSON
	default:
		d.prose(text)
	}
	out := make([]Match, 0, len(d.found))
	for _, mt := range d.found {
		out = append(out, *mt)
	}
	slices.SortFunc(out, func(a, b Match) int { return cmp.Or(cmp.Compare(b.Level, a.Level), cmp.Compare(a.Name, b.Name)) })
	return Result{Kind: kind, Matches: out}
}

type detection struct {
	m     *Matcher
	found map[int]*Match
}

func (d *detection) add(name, evidence string, years float64, fromYears bool) {
	s, ok := d.m.byName[strings.ToLower(name)]
	if !ok {
		return
	}
	level := skills.Basic
	if fromYears {
		level = LevelForYears(years)
	}
	if cur, ok := d.found[s.ID]; ok {
		if fromYears && (!cur.FromYears || years > cur.Years) {
			cur.Level, cur.Years, cur.Evidence, cur.FromYears = level, years, evidence, true
		}
		return
	}
	d.found[s.ID] = &Match{SkillID: s.ID, Name: s.Name, Level: level, Years: years, Evidence: evidence, FromYears: fromYears}
}

func (d *detection) goMod(text string) {
	d.add("Golang", "go.mod", 0, false)
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require "))
		if len(f) == 0 {
			continue
		}
		for prefix, skill := range goModules {
			if strings.HasPrefix(f[0], prefix) {
				d.add(skill, f[0], 0, false)
			}
		}
	}
}

func (d *detection) packageJSON(text string) bool {
	var pkg struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal([]byte(text), &pkg) != nil || len(pkg.Dependencies)+len(pkg.DevDependencies) == 0 {
		return false
	}
	d.add("Node.js", "package.json", 0, false)
	d.add("JavaScript", "package.json", 0, false)
	for _, deps := range []map[string]string{pkg.Dependencies, pkg.DevDependencies} {
		for name := range deps {
			if skill, ok := npmPackages[name]; ok {
				d.add(skill, name, 0, false)
			}
		}
	}
	return true
}

// prose scans free text clause by clause; a "N years" phrase applies to the skills named in the
// same clause, the nearest phrase winning, so "6 years of Go; some Docker" gives only Go 6 years.
func (d *detection) prose(text string) {
	for _, clause := range clauseRe.Split(text, -1) {
		years := yearsRe.FindAllStringSubmatchIndex(clause, -1)
		for _, hit := range d.m.find(clause) {
			y, from, best := 0.0, false, -1
			for _, ya := range years {
				dist := max(ya[0]-hit.pos, hit.pos-ya[0])
				if v, err := strconv.ParseFloat(clause[ya[2]:ya[3]], 64); err == nil && v <= 60 && (best < 0 || dist < best) {
					best, y, from = dist, v, true
				}
			}
			d.add(hit.skill, excerpt(clause, hit.pos), y, from)
		}
	}
}

type hit struct {
	skill string
	pos   int
}

// find returns taxonomy terms in clause on word boundaries, without overlaps.
func (m *Matcher) find(clause string) []hit {
	lower := strings.ToLower(clause)
	covered := make([]bool, len(lower))
	var out []hit
	for _, t := range m.terms {
		for i := 0; i < len(lower); {
			j := strings.Index(lower[i:], t.key)
			if j < 0 {
				break
			}
			start, end := i+j, i+j+len(t.key)
			i = end
			if !boundary(lower, start, end) || slices.Contains(covered[start:end], true) {
				continue
			}
			// "go" is an English verb: accept it only capitalised ("Go") in the original.
			if t.key == "go" && clause[start:end] != "Go" {
				continue
			}
			for k := start; k < end; k++ {
				covered[k] = true
			}
			out = append(out, hit{skill: t.skill, pos: start})
		}
	}
	return out
}

func boundary(s string, start, end int) bool {
	word := func(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' }
	if start > 0 && (word(s[start-1]) || s[start-1] == '.') {
		return false
	}
	return end >= len(s) || !(word(s[end]) || s[end] == '#' || s[end] == '+')
}

func excerpt(clause string, pos int) string {
	clause = strings.TrimSpace(clause)
	if len(clause) <= 90 {
		return clause
	}
	start := max(0, pos-40)
	end := min(len(clause), start+90)
	for start > 0 && !utf8Start(clause[start]) {
		start--
	}
	for end < len(clause) && !utf8Start(clause[end]) {
		end++
	}
	return "…" + strings.TrimSpace(clause[start:end]) + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// LevelForYears maps stated experience to a starting proficiency the user can adjust.
func LevelForYears(y float64) skills.Level {
	switch {
	case y < 1:
		return skills.Beginner
	case y < 3:
		return skills.Basic
	case y < 5:
		return skills.Intermediate
	case y < 8:
		return skills.Advanced
	}
	return skills.Expert
}
