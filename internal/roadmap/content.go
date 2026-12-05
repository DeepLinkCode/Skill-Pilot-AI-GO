package roadmap

import (
	"fmt"
	"strings"

	"skillpilot/internal/skills"
)

// Criterion is one rubric line used to evaluate an assignment.
type Criterion struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Weight      int    `json:"weight"`
	// Keywords drive the deterministic fallback evaluator. They are evidence
	// hints, not a substitute for running the code.
	Keywords []string `json:"keywords"`
}

// Assignment is the practical exercise attached to a step.
type Assignment struct {
	Title       string      `json:"title"`
	Brief       string      `json:"brief"`
	Deliverable string      `json:"deliverable"`
	Rubric      []Criterion `json:"rubric"`
}

// PassScore is the minimum rubric score (0–100) for an assignment to pass.
const PassScore = 70

// Prefs are the learner preferences that shape generated content.
type Prefs struct {
	LearningStyle string
	HoursPerWeek  int
}

// Content is the generated, deterministic body of a learning step.
type Content struct {
	Title              string
	Description        string
	Objectives         []string
	EstimatedHours     int
	Assignment         Assignment
	CompletionCriteria string
}

var hoursPerLevel = [...]int{0, 4, 6, 10, 16, 24}

// EstimateHours sums the effort of every level between from (exclusive) and to (inclusive).
func EstimateHours(from, to skills.Level) int {
	h := 0
	for l := max(from+1, skills.Beginner); l <= min(to, skills.Expert); l++ {
		h += hoursPerLevel[l]
	}
	return max(h, 1)
}

var levelObjectives = map[skills.Level][]string{
	skills.Beginner:     {"Explain what %s is, which problems it solves and where it fits in a stack", "Set up a working %s environment and run a first example"},
	skills.Basic:        {"Use the core features of %s to finish small tasks without a tutorial", "Read and modify existing %s code or configuration confidently"},
	skills.Intermediate: {"Design and build a small feature end-to-end with %s", "Apply common %s patterns and recognise the usual pitfalls", "Prove your %s work with tests or automated checks"},
	skills.Advanced:     {"Make and justify production trade-offs in %s (performance, reliability, security)", "Debug, profile and harden non-trivial %s systems"},
	skills.Expert:       {"Set %s conventions for a team and review others' work", "Teach an advanced %s topic and explain its internals"},
}

var stylePhrase = map[string]string{
	"hands-on": "Work through it by building: short reading, then code.",
	"reading":  "Start from the official documentation and one in-depth article, then apply it.",
	"video":    "Start with a focused talk or course module, then apply it in code.",
	"mixed":    "Mix a short read or video with a hands-on exercise.",
}

// Generate builds deterministic step content for raising skillID from one level to another.
// requiredBy names the goal skills that depend on this one when it is an implied prerequisite.
func Generate(g *skills.Graph, skillID int, from, to skills.Level, requiredBy []int, p Prefs) Content {
	name := g.Name(skillID)
	c := Content{EstimatedHours: EstimateHours(from, to)}

	switch {
	case from == skills.None && to <= skills.Basic:
		c.Title = "Get started with " + name
	case from == skills.None:
		c.Title = fmt.Sprintf("Learn %s to %s level", name, to)
	default:
		c.Title = fmt.Sprintf("Level up %s: %s → %s", name, from, to)
	}

	var desc strings.Builder
	if len(requiredBy) > 0 {
		names := make([]string, len(requiredBy))
		for i, id := range requiredBy {
			names[i] = g.Name(id)
		}
		fmt.Fprintf(&desc, "Prerequisite step: %s comes before %s in the skill graph. ", name, strings.Join(names, ", "))
	} else {
		fmt.Fprintf(&desc, "Your goal needs %s at %s level; you are currently at %s. ", name, to, from)
	}
	if ph, ok := stylePhrase[p.LearningStyle]; ok {
		desc.WriteString(ph)
	}
	c.Description = desc.String()

	for l := max(from+1, skills.Beginner); l <= to && len(c.Objectives) < 4; l++ {
		for _, o := range levelObjectives[l] {
			if len(c.Objectives) < 4 {
				c.Objectives = append(c.Objectives, fmt.Sprintf(o, name))
			}
		}
	}

	c.Assignment = assignmentFor(skillID, name, to)
	crit := make([]string, len(c.Assignment.Rubric))
	for i, r := range c.Assignment.Rubric {
		crit[i] = r.Description
	}
	c.CompletionCriteria = fmt.Sprintf("Submit the assignment and reach a rubric score of at least %d, or self-review against: %s.",
		PassScore, strings.Join(crit, "; "))
	return c
}

func assignmentFor(skillID int, name string, to skills.Level) Assignment {
	if a, ok := curated[skillID]; ok {
		return a
	}
	scope := "a small, self-contained exercise"
	if to >= skills.Intermediate {
		scope = "a small but realistic feature"
	}
	token := strings.ToLower(strings.Fields(name)[0])
	return Assignment{
		Title:       fmt.Sprintf("%s practice: %s level", name, to),
		Brief:       fmt.Sprintf("Build %s that uses %s at %s level. Paste the key code or configuration and a short explanation of your approach.", scope, name, to),
		Deliverable: "Code or configuration excerpt (≤ 300 lines) plus a 5–10 sentence explanation.",
		Rubric: []Criterion{
			{ID: "working", Description: "Shows concrete, working " + name + " code or configuration", Weight: 40, Keywords: []string{token, "func", "class", "def", "select", "{"}},
			{ID: "approach", Description: "Explains the approach and at least one trade-off", Weight: 25, Keywords: []string{"because", "trade-off", "tradeoff", "instead", "approach", "chose"}},
			{ID: "quality", Description: "Handles errors or edge cases, or includes a test", Weight: 20, Keywords: []string{"error", "test", "edge", "validate", "assert", "fail"}},
			{ID: "reflection", Description: "Names a limitation or next improvement", Weight: 15, Keywords: []string{"improve", "next", "limitation", "would", "todo", "later"}},
		},
	}
}

// curated holds hand-written assignments for skills used by the demo goals.
var curated = map[int]Assignment{
	52: {
		Title:       "Idiomatic Go: a word-frequency CLI",
		Brief:       "Write a Go program that reads text from stdin and prints the 10 most frequent words. Use a map, a slice of structs and sort.Slice or slices.SortFunc. Return errors instead of panicking.",
		Deliverable: "main.go plus a short explanation.",
		Rubric: []Criterion{
			{ID: "compiles", Description: "Complete Go program with package main and func main", Weight: 30, Keywords: []string{"package main", "func main"}},
			{ID: "data", Description: "Uses maps and slices idiomatically", Weight: 25, Keywords: []string{"map[", "[]", "append(", "sort", "slices."}},
			{ID: "errors", Description: "Handles errors explicitly (if err != nil)", Weight: 25, Keywords: []string{"err != nil", "error", "bufio"}},
			{ID: "explain", Description: "Explains design choices", Weight: 20, Keywords: []string{"because", "chose", "instead", "trade-off"}},
		},
	},
	10002: {
		Title:       "Table-driven tests in Go",
		Brief:       "Write a function ParseLevel(s string) (int, error) that maps \"beginner\"…\"expert\" to 1–5, and a table-driven test covering valid input, mixed case and invalid input. Use t.Run subtests.",
		Deliverable: "level.go and level_test.go.",
		Rubric: []Criterion{
			{ID: "table", Description: "Uses a table of test cases", Weight: 30, Keywords: []string{"[]struct", "tests :=", "cases", "tt."}},
			{ID: "subtests", Description: "Runs subtests with t.Run", Weight: 25, Keywords: []string{"t.Run"}},
			{ID: "errors", Description: "Covers the error path", Weight: 25, Keywords: []string{"err == nil", "err != nil", "wantErr", "invalid"}},
			{ID: "assert", Description: "Clear failure messages (t.Errorf/t.Fatalf)", Weight: 20, Keywords: []string{"t.Errorf", "t.Fatalf", "got", "want"}},
		},
	},
	10003: {
		Title:       "A JSON HTTP endpoint with net/http",
		Brief:       "Implement POST /skills with net/http (ServeMux patterns or chi) that decodes JSON, validates name (non-empty) and level (1–5), returns 201 with the created object or 400 with an error message. Add an httptest-based test.",
		Deliverable: "handler code, test and a short explanation.",
		Rubric: []Criterion{
			{ID: "handler", Description: "Implements an http.Handler / HandlerFunc", Weight: 25, Keywords: []string{"http.ResponseWriter", "*http.Request", "HandleFunc", "Handle("}},
			{ID: "json", Description: "Decodes and encodes JSON safely", Weight: 25, Keywords: []string{"json.NewDecoder", "json.NewEncoder", "json.Unmarshal", "Content-Type"}},
			{ID: "validation", Description: "Validates input and returns proper status codes", Weight: 25, Keywords: []string{"StatusBadRequest", "400", "StatusCreated", "201"}},
			{ID: "test", Description: "Tests the handler with httptest", Weight: 25, Keywords: []string{"httptest", "NewRecorder", "NewRequest"}},
		},
	},
	10001: {
		Title:       "Bounded worker pool",
		Brief:       "Process a slice of URLs (simulate work with time.Sleep) with at most 3 concurrent workers, collect results in order, and stop early when a context is cancelled.",
		Deliverable: "Go code plus an explanation of how you avoid leaks and races.",
		Rubric: []Criterion{
			{ID: "goroutines", Description: "Uses goroutines with a bounded concurrency limit", Weight: 30, Keywords: []string{"go func", "semaphore", "chan struct{}", "errgroup", "SetLimit", "workers"}},
			{ID: "sync", Description: "Synchronises correctly (WaitGroup, channels, mutex)", Weight: 25, Keywords: []string{"sync.WaitGroup", "wg.", "<-", "sync.Mutex"}},
			{ID: "ctx", Description: "Honours context cancellation", Weight: 25, Keywords: []string{"ctx.Done()", "context.Context", "ctx.Err()"}},
			{ID: "explain", Description: "Explains leak and race avoidance", Weight: 20, Keywords: []string{"leak", "race", "-race", "because"}},
		},
	},
	14: {
		Title:       "Model and query learning progress in PostgreSQL",
		Brief:       "Design tables for users, skills and user_skills (with proficiency 1–5 as a CHECK constraint), then write a query that lists each user's three strongest skills using a window function.",
		Deliverable: "DDL plus the query and a short explanation.",
		Rubric: []Criterion{
			{ID: "ddl", Description: "Tables with primary and foreign keys", Weight: 30, Keywords: []string{"create table", "primary key", "references"}},
			{ID: "constraints", Description: "Uses constraints to protect data", Weight: 20, Keywords: []string{"check", "not null", "unique"}},
			{ID: "query", Description: "Uses a window function or lateral join correctly", Weight: 30, Keywords: []string{"over (", "row_number", "rank()", "partition by", "lateral"}},
			{ID: "explain", Description: "Explains indexing or design choices", Weight: 20, Keywords: []string{"index", "because", "trade-off"}},
		},
	},
	377: {
		Title:       "Design a REST resource",
		Brief:       "Design the REST API for a learning roadmap: list, get, create and update steps. Give methods, paths, status codes, an example request/response and how you version and paginate.",
		Deliverable: "API description (markdown) with examples.",
		Rubric: []Criterion{
			{ID: "resources", Description: "Resource-oriented paths and correct methods", Weight: 30, Keywords: []string{"get /", "post /", "patch /", "put /", "delete /"}},
			{ID: "status", Description: "Appropriate status codes", Weight: 25, Keywords: []string{"200", "201", "400", "404", "409"}},
			{ID: "examples", Description: "Example JSON request/response", Weight: 25, Keywords: []string{"{", "\":"}},
			{ID: "evolution", Description: "Addresses versioning or pagination", Weight: 20, Keywords: []string{"version", "/v1", "page", "cursor", "limit"}},
		},
	},
	558: {
		Title:       "Call a chat-completions API safely",
		Brief:       "Write code that calls an OpenAI-compatible /chat/completions endpoint with a timeout, retries transient 429/5xx errors with backoff, and parses the reply. Never hard-code the API key.",
		Deliverable: "Code plus an explanation of failure handling.",
		Rubric: []Criterion{
			{ID: "request", Description: "Builds a correct chat-completions request", Weight: 25, Keywords: []string{"chat/completions", "messages", "model", "role"}},
			{ID: "timeout", Description: "Uses timeouts / context deadlines", Weight: 25, Keywords: []string{"timeout", "context.WithTimeout", "deadline"}},
			{ID: "retry", Description: "Retries only transient errors with backoff", Weight: 25, Keywords: []string{"429", "retry", "backoff", "5xx", "500"}},
			{ID: "secret", Description: "Reads the key from configuration/env", Weight: 25, Keywords: []string{"getenv", "env", "api_key", "authorization"}},
		},
	},
	559: {
		Title:       "Prompt for structured output",
		Brief:       "Write a system prompt and a user prompt that make a model return a JSON object {score:int, passed:bool, issues:[string]} for a code review, plus the validation you would apply to the reply.",
		Deliverable: "The prompts and validation code or pseudo-code.",
		Rubric: []Criterion{
			{ID: "system", Description: "Clear system role and constraints", Weight: 25, Keywords: []string{"system", "you are", "must", "only"}},
			{ID: "schema", Description: "Specifies an exact output schema", Weight: 30, Keywords: []string{"json", "schema", "score", "passed"}},
			{ID: "validate", Description: "Validates the model reply before use", Weight: 30, Keywords: []string{"validate", "unmarshal", "parse", "range", "reject"}},
			{ID: "examples", Description: "Uses an example or delimiters", Weight: 15, Keywords: []string{"example", "```", "<", "delimit"}},
		},
	},
	10004: {
		Title:       "Implement a typed tool for an LLM",
		Brief:       "Define a tool get_weather(city string) with a JSON schema, decode the model's tool-call arguments into a Go struct, validate them, execute, and return the result as a tool message. Reject unknown tools and malformed arguments.",
		Deliverable: "Go code plus an explanation of the validation.",
		Rubric: []Criterion{
			{ID: "schema", Description: "Declares the tool with a JSON schema", Weight: 25, Keywords: []string{"parameters", "properties", "\"type\"", "schema"}},
			{ID: "decode", Description: "Decodes arguments into a typed struct", Weight: 25, Keywords: []string{"json.Unmarshal", "struct", "DisallowUnknownFields"}},
			{ID: "validate", Description: "Validates arguments and rejects unknown tools", Weight: 30, Keywords: []string{"unknown tool", "invalid", "validate", "err != nil"}},
			{ID: "result", Description: "Returns the result as a tool message", Weight: 20, Keywords: []string{"tool_call_id", "role", "tool"}},
		},
	},
	10005: {
		Title:       "A bounded agent loop",
		Brief:       "Sketch an agent loop that alternates model calls and tool executions, stops after N tool calls or a final answer, logs each step, and falls back to a deterministic answer when the model fails.",
		Deliverable: "Go code or detailed pseudo-code.",
		Rubric: []Criterion{
			{ID: "loop", Description: "Alternates model and tool calls", Weight: 25, Keywords: []string{"for ", "tool_calls", "loop"}},
			{ID: "bound", Description: "Enforces a maximum number of steps", Weight: 25, Keywords: []string{"max", "limit", "budget"}},
			{ID: "fallback", Description: "Has a deterministic fallback on failure", Weight: 30, Keywords: []string{"fallback", "err != nil", "timeout", "degrade"}},
			{ID: "observe", Description: "Records each step for observability", Weight: 20, Keywords: []string{"log", "trace", "record", "persist"}},
		},
	},
	10006: {
		Title:       "Live search with HTMX",
		Brief:       "Build a search box that calls GET /search?q= with hx-get and hx-trigger=\"keyup changed delay:300ms\", swapping server-rendered results into a list. Explain what the server returns.",
		Deliverable: "HTML and handler code.",
		Rubric: []Criterion{
			{ID: "attrs", Description: "Uses hx-get / hx-target / hx-swap correctly", Weight: 35, Keywords: []string{"hx-get", "hx-target", "hx-swap"}},
			{ID: "trigger", Description: "Debounces input with hx-trigger", Weight: 25, Keywords: []string{"hx-trigger", "delay:"}},
			{ID: "server", Description: "Server returns an HTML fragment", Weight: 25, Keywords: []string{"fragment", "partial", "text/html", "template"}},
			{ID: "explain", Description: "Explains the interaction", Weight: 15, Keywords: []string{"because", "instead", "swap"}},
		},
	},
	13: {
		Title:       "Containerise a Go service",
		Brief:       "Write a multi-stage Dockerfile for a Go HTTP service and a docker-compose.yml that adds PostgreSQL with a health check. Run as a non-root user.",
		Deliverable: "Dockerfile, docker-compose.yml and explanation.",
		Rubric: []Criterion{
			{ID: "multistage", Description: "Multi-stage build with a small runtime image", Weight: 30, Keywords: []string{"as build", "from ", "copy --from"}},
			{ID: "compose", Description: "Compose file with a database service", Weight: 25, Keywords: []string{"services:", "postgres", "depends_on"}},
			{ID: "health", Description: "Health check or readiness", Weight: 20, Keywords: []string{"healthcheck", "pg_isready", "condition"}},
			{ID: "security", Description: "Non-root user / no secrets in image", Weight: 25, Keywords: []string{"user ", "nonroot", "env", "secret"}},
		},
	},
}
