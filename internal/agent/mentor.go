// Package agent implements the SkillPilot Mentor: a single, bounded tool-calling
// agent whose tools are typed Go functions over the domain services.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
	"skillpilot/internal/llm"
)

// Mode says who produced a reply.
type Mode string

const (
	ModeLLM      Mode = "llm"
	ModeFallback Mode = "fallback"
)

// MaxMessage is the longest accepted user message.
const MaxMessage = 4000

// ToolExecution records one tool call for display and audit.
type ToolExecution struct {
	Name       string          `json:"name"`
	Arguments  json.RawMessage `json:"arguments"`
	OK         bool            `json:"ok"`
	Error      string          `json:"error,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	DurationMs int64           `json:"duration_ms"`
	// Pending means the call was turned into a proposal and has not run.
	Pending bool `json:"pending,omitempty"`
}

// Reply is the outcome of one mentor turn.
type Reply struct {
	MessageID int64
	Content   string
	Mode      Mode
	Provider  string
	Model     string
	Tools     []ToolExecution
	// Notice explains a fallback or degraded response to the user.
	Notice string
	// Trace is the timeline of the turn: LLM calls, provider attempts, tools and fallback.
	Trace []llm.Span
	// Actions are proposed changes waiting for the user's approval.
	Actions   []Action
	CreatedAt time.Time
}

// Message is a persisted chat message.
type Message struct {
	ID        int64
	Role      string
	Content   string
	Mode      Mode
	Tools     []ToolExecution
	Notice    string
	Trace     []llm.Span
	Actions   []Action
	CreatedAt time.Time
}

// Config bounds the agent loop.
type Config struct {
	MaxToolCalls int
	// Budget caps total time spent waiting for the LLM in one turn.
	Budget time.Duration
	// HistoryTurns is how many previous messages are sent as context.
	HistoryTurns int
}

// Mentor orchestrates the LLM, the tool registry and the deterministic fallback.
type Mentor struct {
	pool     *pgxpool.Pool
	tools    *Registry
	context  *ContextBuilder
	provider func(ctx context.Context, userID int64) llm.Provider
	cfg      Config
	log      *slog.Logger
}

// NewMentor creates a Mentor.
func NewMentor(pool *pgxpool.Pool, tools *Registry, cb *ContextBuilder, provider func(context.Context, int64) llm.Provider, cfg Config, log *slog.Logger) *Mentor {
	if cfg.MaxToolCalls <= 0 {
		cfg.MaxToolCalls = 4
	}
	if cfg.Budget <= 0 {
		cfg.Budget = 60 * time.Second
	}
	if cfg.HistoryTurns <= 0 {
		cfg.HistoryTurns = 8
	}
	return &Mentor{pool: pool, tools: tools, context: cb, provider: provider, cfg: cfg, log: log}
}

// Tools returns the mentor's tool registry.
func (m *Mentor) Tools() *Registry { return m.tools }

const systemPrompt = `You are SkillPilot Mentor, an engineering learning coach inside the SkillPilot app.
Facts about the learner (profile, goal, gaps, roadmap) come ONLY from the context block and tool results. Never invent skills, levels, experience or progress.
Use tools to read or change state:
- analyze_skill_gaps: what is missing for the goal (deterministic).
- get_progress: roadmap status and the next step (call with include_steps=true to see step_id values).
- get_learning_resources: curated tutorials and docs for a step. When recommending reading, use ONLY these links and mention the Learning Library page.
- generate_learning_path / replan_learning_path: create or rebuild the roadmap.
- update_progress: change a step status. You may only mark a step completed after evaluate_assignment returned passed=true.
Replanning, and moving a step back, blocking or skipping it, need the user's approval: such calls return status "awaiting_user_approval" and nothing changes until they click Approve. Say so plainly; never claim the change happened.
- evaluate_assignment: review a submission the learner pasted, against the step rubric. Pass the submission verbatim.
When asked for a coding challenge, base it on the next step's assignment and skill; make it concrete, with acceptance criteria.
Be concise (under 250 words), practical and specific. Use short paragraphs or bullet lists. Do not claim you ran code.`

// Respond handles one user message end-to-end and persists the conversation and run metadata.
func (m *Mentor) Respond(ctx context.Context, userID int64, text string) (Reply, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Reply{}, apperr.Invalid("message", "type a question for the mentor")
	}
	if utf8.RuneCountInString(text) > MaxMessage {
		return Reply{}, apperr.Invalid("message", fmt.Sprintf("must be at most %d characters", MaxMessage))
	}
	history, err := m.History(ctx, userID, m.cfg.HistoryTurns)
	if err != nil {
		return Reply{}, err
	}
	if _, err := m.save(ctx, userID, text); err != nil {
		return Reply{}, err
	}

	start := time.Now()
	trace := llm.NewTrace()
	ctx = llm.WithTrace(ctx, trace)
	provider := m.provider(ctx, userID)
	reply, llmErr := m.runLLM(ctx, userID, provider, history, text)
	if llmErr != nil {
		m.log.Warn("mentor: llm path failed, using fallback", "user", userID, "kind", llm.KindOf(llmErr), "err", llmErr)
		llm.Progress(ctx, llm.UserMessage(llmErr)+" Answering with SkillPilot's deterministic fallback…")
		executed := reply.Tools
		fbStart := time.Now()
		reply = m.fallback(ctx, userID, text, reply)
		trace.Add("fallback", "deterministic fallback", fbStart, nil, fallbackDetail(executed, text))
		reply.Notice = llm.UserMessage(llmErr) + " " + fallbackNotice(executed)
		reply.Provider = provider.Name()
	}
	reply.Trace = trace.Spans()

	toolsJSON := jsonArray(reply.Tools)
	traceJSON := jsonArray(reply.Trace)
	errText := ""
	if llmErr != nil {
		errText = truncate(llmErr.Error(), 500)
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO agent_messages (user_id, role, content, mode) VALUES ($1, 'assistant', $2, $3)
			RETURNING id, created_at`, userID, reply.Content, string(reply.Mode)).Scan(&reply.MessageID, &reply.CreatedAt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO agent_runs (user_id, message_id, mode, provider, model, tool_calls, error, latency_ms, trace)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, userID, reply.MessageID, string(reply.Mode), reply.Provider, reply.Model,
			toolsJSON, cmpOr(reply.Notice, errText), time.Since(start).Milliseconds(), traceJSON)
		if err != nil {
			return err
		}
		return m.saveActions(ctx, tx, userID, reply.MessageID, reply.Actions)
	})
	return reply, err
}

func fallbackDetail(executed []ToolExecution, text string) string {
	if len(executed) > 0 {
		return "reported tools that already ran (not re-run)"
	}
	return "intent: " + string(ClassifyIntent(text))
}

func fallbackNotice(executed []ToolExecution) string {
	if len(executed) > 0 {
		return "Actions already performed were kept; this answer was produced by SkillPilot's deterministic fallback."
	}
	return "This answer was produced by SkillPilot's deterministic fallback (no AI)."
}

// runLLM executes the bounded tool-calling loop. On error, the returned Reply
// still carries the tools that were executed so they are not re-run.
func (m *Mentor) runLLM(ctx context.Context, userID int64, p llm.Provider, history []Message, text string) (Reply, error) {
	reply := Reply{Mode: ModeLLM, Provider: p.Name()}
	if _, disabled := p.(llm.Disabled); disabled {
		return reply, &llm.Error{Kind: llm.KindDisabled, Message: "no provider configured"}
	}
	ctx, cancel := context.WithTimeout(ctx, m.cfg.Budget)
	defer cancel()

	llm.Progress(ctx, "Reading your profile, goal and roadmap…")
	snapshot, err := m.context.Build(ctx, userID)
	if err != nil {
		return reply, err
	}
	msgs := []llm.Message{{Role: llm.RoleSystem, Content: systemPrompt + "\n\n<context>\n" + snapshot + "\n</context>"}}
	for _, h := range history {
		role := llm.RoleUser
		if h.Role == "assistant" {
			role = llm.RoleAssistant
		}
		msgs = append(msgs, llm.Message{Role: role, Content: h.Content})
	}
	msgs = append(msgs, llm.Message{Role: llm.RoleUser, Content: text})

	calls := 0
	for {
		tools := m.tools.Specs()
		if calls >= m.cfg.MaxToolCalls {
			tools = nil // budget exhausted: force a final answer
		}
		model := strings.TrimPrefix(p.Name(), "openai-compatible/")
		if len(msgs) > 2+len(history) {
			llm.Progress(ctx, "Sending tool results back to "+model+"…")
		} else {
			llm.Progress(ctx, "Asking "+model+"…")
		}
		done := llm.TraceFrom(ctx).Begin("llm", model, time.Now())
		resp, err := p.Generate(ctx, llm.Request{Messages: msgs, Tools: tools, Temperature: 0.3, MaxTokens: 900})
		done(err, llmDetail(resp, err, tools == nil))
		if err != nil {
			return reply, err
		}
		reply.Model = cmpOr(resp.Model, reply.Model)
		if len(resp.ToolCalls) == 0 {
			content := strings.TrimSpace(resp.Content)
			if content == "" {
				return reply, &llm.Error{Kind: llm.KindInvalidOutput, Message: "empty final answer"}
			}
			reply.Content = truncate(content, 6000)
			return reply, nil
		}
		if tools == nil {
			return reply, &llm.Error{Kind: llm.KindInvalidOutput, Message: "model kept requesting tools after the limit"}
		}
		msgs = append(msgs, llm.Message{Role: llm.RoleAssistant, Content: resp.Content, ToolCalls: resp.ToolCalls})
		for _, tc := range resp.ToolCalls {
			var result string
			if calls >= m.cfg.MaxToolCalls {
				result = `{"error":"tool call limit reached for this message; answer with the information you have"}`
				reply.Tools = append(reply.Tools, ToolExecution{Name: tc.Name, Arguments: safeJSON(tc.Arguments), Error: "skipped: tool call limit reached"})
			} else {
				calls++
				exec := m.call(ctx, userID, tc.Name, tc.Arguments, &reply)
				if exec.OK {
					result = string(exec.Result)
				} else {
					b, _ := json.Marshal(map[string]string{"error": exec.Error})
					result = string(b)
				}
			}
			msgs = append(msgs, llm.Message{Role: llm.RoleTool, ToolCallID: tc.ID, Content: result})
		}
	}
}

func llmDetail(resp llm.Response, err error, final bool) string {
	switch {
	case err != nil:
		return ""
	case len(resp.ToolCalls) > 0:
		return fmt.Sprintf("requested %d tool call(s)", len(resp.ToolCalls))
	case final:
		return "final answer (tool budget used)"
	}
	return "final answer"
}

func (m *Mentor) execute(ctx context.Context, userID int64, name string, args json.RawMessage) ToolExecution {
	start := time.Now()
	exec := ToolExecution{Name: name, Arguments: safeJSON(args)}
	out, err := m.tools.Execute(ctx, userID, name, args)
	exec.DurationMs = time.Since(start).Milliseconds()
	var traceErr error
	if err != nil {
		traceErr = errors.New("tool error")
	}
	llm.TraceFrom(ctx).Add("tool", name, start, traceErr, "")
	if err != nil {
		exec.Error = toolErrorMessage(err)
		if !errors.Is(err, ErrBadArguments) && !errors.Is(err, ErrUnknownTool) && !apperr.IsValidation(err) &&
			!errors.Is(err, apperr.ErrNotFound) && !errors.Is(err, apperr.ErrConflict) {
			m.log.Error("mentor: tool failed", "tool", name, "err", err)
		}
		return exec
	}
	b, err := json.Marshal(out)
	if err != nil {
		exec.Error = "could not encode result"
		return exec
	}
	exec.OK, exec.Result = true, b
	return exec
}

func safeJSON(raw json.RawMessage) json.RawMessage {
	if json.Valid(raw) {
		return raw
	}
	b, _ := json.Marshal(string(raw))
	return b
}

func (m *Mentor) save(ctx context.Context, userID int64, content string) (int64, error) {
	var id int64
	err := m.pool.QueryRow(ctx, `INSERT INTO agent_messages (user_id, role, content) VALUES ($1, 'user', $2) RETURNING id`,
		userID, content).Scan(&id)
	return id, err
}

// History returns the last n messages for userID in chronological order, with run metadata for assistant messages.
func (m *Mentor) History(ctx context.Context, userID int64, n int) ([]Message, error) {
	rows, err := m.pool.Query(ctx, `SELECT * FROM (
			SELECT am.id, am.role, am.content, am.mode, COALESCE(ar.tool_calls, '[]'::jsonb), COALESCE(ar.error, ''),
				COALESCE(ar.trace, '[]'::jsonb), am.created_at
			FROM agent_messages am LEFT JOIN agent_runs ar ON ar.message_id = am.id
			WHERE am.user_id = $1 ORDER BY am.id DESC LIMIT $2) t
		ORDER BY id`, userID, n)
	if err != nil {
		return nil, err
	}
	msgs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Message, error) {
		var msg Message
		var mode string
		var tools, trace []byte
		err := r.Scan(&msg.ID, &msg.Role, &msg.Content, &mode, &tools, &msg.Notice, &trace, &msg.CreatedAt)
		msg.Mode = Mode(mode)
		_ = json.Unmarshal(tools, &msg.Tools)
		_ = json.Unmarshal(trace, &msg.Trace)
		return msg, err
	})
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, msg := range msgs {
		if msg.Role == "assistant" {
			ids = append(ids, msg.ID)
		}
	}
	acts, err := m.actionsFor(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	for i := range msgs {
		msgs[i].Actions = acts[msgs[i].ID]
	}
	return msgs, nil
}

// RunStats summarises recent agent runs for the settings page.
type RunStats struct {
	Total, LLM, Fallback, ToolCalls int
	LastError                       string
	LastAt                          *time.Time
}

// Stats returns run statistics for userID.
func (m *Mentor) Stats(ctx context.Context, userID int64) (RunStats, error) {
	var s RunStats
	err := m.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE mode = 'llm'), count(*) FILTER (WHERE mode = 'fallback'),
		COALESCE(sum(CASE WHEN jsonb_typeof(tool_calls) = 'array' THEN jsonb_array_length(tool_calls) END), 0), max(created_at),
		COALESCE((SELECT error FROM agent_runs WHERE user_id = $1 AND error <> '' ORDER BY id DESC LIMIT 1), '')
		FROM agent_runs WHERE user_id = $1`, userID).Scan(&s.Total, &s.LLM, &s.Fallback, &s.ToolCalls, &s.LastAt, &s.LastError)
	return s, err
}

// Clear deletes userID's conversation and its run logs.
func (m *Mentor) Clear(ctx context.Context, userID int64) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM agent_runs WHERE user_id = $1`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM agent_messages WHERE user_id = $1`, userID)
		return err
	})
}

// jsonArray encodes a slice as JSON, writing [] (never null) for an empty one so JSONB array
// functions keep working on every stored row.
func jsonArray[T any](xs []T) []byte {
	if len(xs) == 0 {
		return []byte("[]")
	}
	b, err := json.Marshal(xs)
	if err != nil {
		return []byte("[]")
	}
	return b
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
