// Package assignments stores submissions and evaluates them against a step's rubric,
// using a validated LLM review when available and a deterministic heuristic otherwise.
package assignments

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
	"skillpilot/internal/llm"
	"skillpilot/internal/roadmap"
)

// Source of an evaluation.
const (
	SourceLLM       = "llm"
	SourceHeuristic = "heuristic"
)

// MaxSubmission is the maximum accepted submission length in characters.
const MaxSubmission = 20000

// Evaluation is the structured review of one submission.
type Evaluation struct {
	ID              int64     `json:"-"`
	SubmissionID    int64     `json:"-"`
	StepID          int64     `json:"-"`
	Score           int       `json:"score"`
	Passed          bool      `json:"passed"`
	Strengths       []string  `json:"strengths"`
	Issues          []string  `json:"issues"`
	Recommendations []string  `json:"recommendations"`
	NextAction      string    `json:"next_action"`
	Source          string    `json:"source"`
	Model           string    `json:"model,omitempty"`
	Notice          string    `json:"notice,omitempty"`
	Duplicate       bool      `json:"duplicate,omitempty"`
	CreatedAt       time.Time `json:"-"`
	// Content is the submitted solution this evaluation belongs to (owner-only; never sent to tools).
	Content string `json:"-"`
}

// Evaluator evaluates submissions.
type Evaluator struct {
	pool     *pgxpool.Pool
	roadmaps *roadmap.Service
	provider func(ctx context.Context, userID int64) llm.Provider
	timeout  time.Duration
}

// NewEvaluator creates an Evaluator. provider returns the LLM to use for a given user
// (it may be llm.Disabled, or a failing provider when an outage is simulated).
func NewEvaluator(pool *pgxpool.Pool, rs *roadmap.Service, provider func(context.Context, int64) llm.Provider, timeout time.Duration) *Evaluator {
	return &Evaluator{pool: pool, roadmaps: rs, provider: provider, timeout: timeout}
}

// Submit stores and evaluates content for stepID on userID's active roadmap.
// Re-submitting identical content returns the stored evaluation with Duplicate=true.
func (e *Evaluator) Submit(ctx context.Context, userID, stepID int64, content string) (Evaluation, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return Evaluation{}, apperr.Invalid("content", "paste your solution before submitting")
	}
	if utf8.RuneCountInString(content) > MaxSubmission {
		return Evaluation{}, apperr.Invalid("content", fmt.Sprintf("must be at most %d characters", MaxSubmission))
	}
	path, err := e.roadmaps.Active(ctx, userID)
	if err != nil {
		return Evaluation{}, err
	}
	step, ok := path.Step(stepID)
	if !ok {
		return Evaluation{}, apperr.ErrNotFound
	}
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])

	if ev, err := e.byHash(ctx, stepID, hash); err == nil {
		ev.Duplicate = true
		return ev, nil
	} else if !errors.Is(err, apperr.ErrNotFound) {
		return Evaluation{}, err
	}

	ev := e.evaluate(ctx, userID, step, content)

	err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		var subID int64
		err := tx.QueryRow(ctx, `INSERT INTO assignment_submissions (user_id, step_id, content, content_hash)
			VALUES ($1, $2, $3, $4) ON CONFLICT (step_id, content_hash) DO NOTHING RETURNING id`,
			userID, stepID, content, hash).Scan(&subID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errDuplicateRace
		}
		if err != nil {
			return err
		}
		ev.SubmissionID = subID
		s, _ := json.Marshal(ev.Strengths)
		i, _ := json.Marshal(ev.Issues)
		r, _ := json.Marshal(ev.Recommendations)
		return tx.QueryRow(ctx, `INSERT INTO assignment_evaluations
			(submission_id, score, passed, strengths, issues, recommendations, next_action, source, model, notice)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id, created_at`,
			subID, ev.Score, ev.Passed, s, i, r, ev.NextAction, ev.Source, ev.Model, ev.Notice).Scan(&ev.ID, &ev.CreatedAt)
	})
	if errors.Is(err, errDuplicateRace) {
		ev, err = e.byHash(ctx, stepID, hash)
		ev.Duplicate = true
		return ev, err
	}
	ev.StepID = stepID
	ev.Content = content
	return ev, err
}

var errDuplicateRace = errors.New("duplicate submission")

func (e *Evaluator) evaluate(ctx context.Context, userID int64, step roadmap.Step, content string) Evaluation {
	p := e.provider(ctx, userID)
	if _, disabled := p.(llm.Disabled); !disabled {
		ctx, cancel := context.WithTimeout(ctx, e.timeout)
		defer cancel()
		ev, err := evaluateWithLLM(ctx, p, step, content)
		if err == nil {
			return ev
		}
		h := Heuristic(step.Assignment, content)
		h.Notice = llm.UserMessage(err) + " Showing the deterministic rubric check instead."
		return h
	}
	h := Heuristic(step.Assignment, content)
	h.Notice = "AI review is not configured; showing the deterministic rubric check."
	return h
}

// lineageCTE maps each step of userID's active roadmap ($1) to itself and to the earlier-version
// steps it was carried over from, as long as the assignment stayed identical. Replanning creates
// new step rows, so this keeps submitted work and its evaluations attached to the same assignment.
const lineageCTE = `WITH RECURSIVE lineage (step_id, ancestor) AS (
		SELECT st.id, st.id FROM learning_steps st JOIN learning_paths p ON p.id = st.path_id
		WHERE p.user_id = $1 AND p.status = 'active'
	UNION
		SELECT l.step_id, cur.carried_from FROM lineage l
		JOIN learning_steps cur ON cur.id = l.ancestor
		JOIN learning_steps prev ON prev.id = cur.carried_from
		WHERE prev.assignment = cur.assignment
	)`

// LatestByStep returns the newest evaluation per step of userID's active roadmap, including
// work submitted for the same assignment in earlier roadmap versions. StepID is the active step.
func (e *Evaluator) LatestByStep(ctx context.Context, userID int64) (map[int64]Evaluation, error) {
	rows, err := e.pool.Query(ctx, lineageCTE+` SELECT DISTINCT ON (l.step_id) `+evalColsFor("l.step_id")+`
		FROM lineage l
		JOIN assignment_submissions s ON s.step_id = l.ancestor AND s.user_id = $1
		JOIN assignment_evaluations ev ON ev.submission_id = s.id
		ORDER BY l.step_id, ev.created_at DESC, ev.id DESC`, userID)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Evaluation, error) { return scanEval(r) })
	out := map[int64]Evaluation{}
	for _, ev := range list {
		out[ev.StepID] = ev
	}
	return out, err
}

// HasPassed reports whether userID has a passing evaluation for stepID, counting submissions for
// the same assignment in earlier roadmap versions.
func (e *Evaluator) HasPassed(ctx context.Context, userID, stepID int64) (bool, error) {
	var ok bool
	err := e.pool.QueryRow(ctx, lineageCTE+` SELECT EXISTS (SELECT 1 FROM lineage l
		JOIN assignment_submissions s ON s.step_id = l.ancestor AND s.user_id = $1
		JOIN assignment_evaluations ev ON ev.submission_id = s.id
		WHERE l.step_id = $2 AND ev.passed)`, userID, stepID).Scan(&ok)
	return ok, err
}

// History returns recent evaluations for userID.
func (e *Evaluator) History(ctx context.Context, userID int64, limit int) ([]Evaluation, error) {
	rows, err := e.pool.Query(ctx, `SELECT `+evalCols+`
		FROM assignment_evaluations ev JOIN assignment_submissions s ON s.id = ev.submission_id
		WHERE s.user_id = $1 ORDER BY ev.created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Evaluation, error) { return scanEval(r) })
}

const evalCols = `ev.id, ev.submission_id, s.step_id, ev.score, ev.passed, ev.strengths, ev.issues, ev.recommendations,
	ev.next_action, ev.source, ev.model, ev.notice, ev.created_at, s.content`

// evalColsFor selects the evaluation columns, reporting stepCol as the step ID.
func evalColsFor(stepCol string) string {
	return strings.Replace(evalCols, "s.step_id", stepCol, 1)
}

func scanEval(r pgx.Row) (Evaluation, error) {
	var ev Evaluation
	var st, is, rc []byte
	err := r.Scan(&ev.ID, &ev.SubmissionID, &ev.StepID, &ev.Score, &ev.Passed, &st, &is, &rc,
		&ev.NextAction, &ev.Source, &ev.Model, &ev.Notice, &ev.CreatedAt, &ev.Content)
	if errors.Is(err, pgx.ErrNoRows) {
		return ev, apperr.ErrNotFound
	}
	if err != nil {
		return ev, err
	}
	_ = json.Unmarshal(st, &ev.Strengths)
	_ = json.Unmarshal(is, &ev.Issues)
	_ = json.Unmarshal(rc, &ev.Recommendations)
	return ev, nil
}

func (e *Evaluator) byHash(ctx context.Context, stepID int64, hash string) (Evaluation, error) {
	return scanEval(e.pool.QueryRow(ctx, `SELECT `+evalCols+`
		FROM assignment_evaluations ev JOIN assignment_submissions s ON s.id = ev.submission_id
		WHERE s.step_id = $1 AND s.content_hash = $2`, stepID, hash))
}
