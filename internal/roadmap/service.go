package roadmap

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
	"skillpilot/internal/database"
	"skillpilot/internal/gaps"
	"skillpilot/internal/goals"
	"skillpilot/internal/profile"
	"skillpilot/internal/skills"
)

// Path is one version of a user's roadmap.
type Path struct {
	ID         int64
	GoalID     *int64
	GoalTitle  string
	Version    int
	Status     string
	Reason     string
	InputsHash string
	Summary    Summary
	CreatedAt  time.Time
	Steps      []Step
}

// Step is a persisted roadmap step.
type Step struct {
	ID                 int64
	PathID             int64
	Position           int
	SkillID            int
	SkillName          string
	Title              string
	Description        string
	Objectives         []string
	Prerequisites      []int
	FromLevel          skills.Level
	TargetLevel        skills.Level
	EstimatedHours     int
	Assignment         Assignment
	CompletionCriteria string
	Status             Status
	Implied            bool
	CarriedFrom        *int64
	StartedAt          *time.Time
	CompletedAt        *time.Time
	UpdatedAt          time.Time
}

// Stats summarises progress through a path.
type Stats struct {
	Total, Completed, InProgress, Blocked, Skipped, NotStarted int
	HoursTotal, HoursDone                                      int
	Percent                                                    int
}

// Stats computes progress statistics.
func (p Path) Stats() Stats {
	var s Stats
	for _, st := range p.Steps {
		s.Total++
		s.HoursTotal += st.EstimatedHours
		switch st.Status {
		case Completed:
			s.Completed++
			s.HoursDone += st.EstimatedHours
		case InProgress:
			s.InProgress++
		case Blocked:
			s.Blocked++
		case Skipped:
			s.Skipped++
		default:
			s.NotStarted++
		}
	}
	if s.Total > 0 {
		s.Percent = (s.Completed + s.Skipped) * 100 / s.Total
	}
	return s
}

// Step returns the step with id.
func (p Path) Step(id int64) (Step, bool) {
	for _, s := range p.Steps {
		if s.ID == id {
			return s, true
		}
	}
	return Step{}, false
}

// PrereqsDone reports whether every in-path prerequisite of st is completed or skipped.
func (p Path) PrereqsDone(st Step) bool {
	return len(p.PendingPrereqs(st)) == 0
}

// PendingPrereqs returns in-path prerequisite steps that are not yet done.
func (p Path) PendingPrereqs(st Step) []Step {
	var out []Step
	for _, o := range p.Steps {
		if slices.Contains(st.Prerequisites, o.SkillID) && !o.Status.Done() {
			out = append(out, o)
		}
	}
	return out
}

// Next recommends the next step: an in-progress step first, otherwise the first
// not-started step whose prerequisites are done. Blocked steps are never recommended.
func (p Path) Next() (Step, bool) {
	for _, s := range p.Steps {
		if s.Status == InProgress {
			return s, true
		}
	}
	for _, s := range p.Steps {
		if s.Status == NotStarted && p.PrereqsDone(s) {
			return s, true
		}
	}
	return Step{}, false
}

// Event is a progress history entry.
type Event struct {
	ID         int64
	StepID     int64
	StepTitle  string
	SkillName  string
	FromStatus Status
	ToStatus   Status
	Origin     string
	Note       string
	CreatedAt  time.Time
}

// Service implements roadmap generation, replanning and progress.
type Service struct {
	pool     *pgxpool.Pool
	graph    *skills.Graph
	profiles *profile.Store
	goals    *goals.Store
}

// NewService creates a Service.
func NewService(pool *pgxpool.Pool, g *skills.Graph, p *profile.Store, gs *goals.Store) *Service {
	return &Service{pool: pool, graph: g, profiles: p, goals: gs}
}

// InputsHash fingerprints the goal definition a roadmap was planned from.
func InputsHash(goal goals.Goal) string {
	reqs := slices.Clone(goal.Requirements)
	slices.SortFunc(reqs, func(a, b goals.Requirement) int { return cmp.Compare(a.SkillID, b.SkillID) })
	var b strings.Builder
	b.WriteString(strconv.FormatInt(goal.ID, 10))
	for _, r := range reqs {
		fmt.Fprintf(&b, "|%d:%d", r.SkillID, r.Target)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

// Analysis is the gap analysis for the user's active goal.
type Analysis struct {
	Goal   goals.Goal
	Levels map[int]skills.Level
	Result gaps.Result
}

// Analyze runs gap analysis for userID's active goal.
func (s *Service) Analyze(ctx context.Context, userID int64) (Analysis, error) {
	goal, err := s.goals.Active(ctx, userID)
	if err != nil {
		return Analysis{}, err
	}
	levels, err := s.profiles.Levels(ctx, userID)
	if err != nil {
		return Analysis{}, err
	}
	return Analysis{Goal: goal, Levels: levels, Result: gaps.Analyze(s.graph, levels, goal.GapRequirements())}, nil
}

// Stale reports whether the active path was planned for a different goal definition.
func (s *Service) Stale(ctx context.Context, userID int64, p Path) (bool, error) {
	goal, err := s.goals.Active(ctx, userID)
	if errors.Is(err, apperr.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return InputsHash(goal) != p.InputsHash, nil
}

// Build plans a new roadmap version for userID's active goal and makes it active.
// Progress from the previous active version is carried over (see Replan).
func (s *Service) Build(ctx context.Context, userID int64, reason string) (Path, error) {
	prof, err := s.profiles.Get(ctx, userID)
	if err != nil {
		return Path{}, err
	}
	an, err := s.Analyze(ctx, userID)
	if errors.Is(err, apperr.ErrNotFound) {
		return Path{}, apperr.Invalid("goal", "select a goal before generating a roadmap")
	}
	if err != nil {
		return Path{}, err
	}
	prefs := Prefs{LearningStyle: prof.LearningStyle, HoursPerWeek: prof.HoursPerWeek}
	drafts := Plan(s.graph, an.Result, prefs)

	var newID int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialise concurrent rebuilds for the same user.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, userID); err != nil {
			return err
		}
		var prevID int64
		var version int
		err := tx.QueryRow(ctx, `SELECT id, version FROM learning_paths WHERE user_id = $1 AND status = 'active'`, userID).Scan(&prevID, &version)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		sum := Summary{}
		if prevID != 0 {
			prev, err := loadSteps(ctx, tx, prevID)
			if err != nil {
				return err
			}
			ps := make([]PrevStep, len(prev))
			for i, p := range prev {
				ps[i] = PrevStep{ID: p.ID, SkillID: p.SkillID, FromLevel: p.FromLevel, TargetLevel: p.TargetLevel,
					Status: p.Status, StartedAt: p.StartedAt, CompletedAt: p.CompletedAt, Content: p.content()}
			}
			drafts, sum = Replan(s.graph, drafts, ps, prefs)
			if _, err := tx.Exec(ctx, `UPDATE learning_paths SET status = 'superseded' WHERE id = $1`, prevID); err != nil {
				return err
			}
		} else {
			for _, d := range drafts {
				sum.Added = append(sum.Added, Change{d.SkillID, s.graph.Name(d.SkillID), "initial plan"})
			}
		}
		if version == 0 {
			if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM learning_paths WHERE user_id = $1`, userID).Scan(&version); err != nil {
				return err
			}
		}
		summaryJSON, _ := json.Marshal(sum)
		if err := tx.QueryRow(ctx, `INSERT INTO learning_paths (user_id, goal_id, goal_title, version, status, reason, inputs_hash, change_summary)
			VALUES ($1, $2, $3, $4, 'active', $5, $6, $7) RETURNING id`,
			userID, an.Goal.ID, an.Goal.Title, version+1, reason, InputsHash(an.Goal), summaryJSON).Scan(&newID); err != nil {
			return err
		}
		for i, d := range drafts {
			objectives, _ := json.Marshal(d.Content.Objectives)
			assignment, _ := json.Marshal(d.Content.Assignment)
			pre := d.Prerequisites
			if pre == nil {
				pre = []int{}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO learning_steps
				(path_id, position, skill_id, title, description, objectives, prerequisite_skills, from_level, target_level,
				 estimated_hours, assignment, completion_criteria, status, implied, carried_from, started_at, completed_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
				newID, i+1, d.SkillID, d.Content.Title, d.Content.Description, objectives, pre,
				int16(d.FromLevel), int16(d.TargetLevel), d.Content.EstimatedHours, assignment, d.Content.CompletionCriteria,
				string(d.Status), d.Implied, d.CarriedFrom, d.StartedAt, d.CompletedAt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Path{}, err
	}
	return s.path(ctx, s.pool, userID, newID)
}

func (st Step) content() Content {
	return Content{Title: st.Title, Description: st.Description, Objectives: st.Objectives,
		EstimatedHours: st.EstimatedHours, Assignment: st.Assignment, CompletionCriteria: st.CompletionCriteria}
}

// Active returns userID's active path, or ErrNotFound.
func (s *Service) Active(ctx context.Context, userID int64) (Path, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id FROM learning_paths WHERE user_id = $1 AND status = 'active'`, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Path{}, apperr.ErrNotFound
	}
	if err != nil {
		return Path{}, err
	}
	return s.path(ctx, s.pool, userID, id)
}

// History lists every roadmap version of userID, newest first, without steps.
func (s *Service) History(ctx context.Context, userID int64) ([]Path, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+pathCols+` FROM learning_paths WHERE user_id = $1 ORDER BY version DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Path, error) { return scanPath(r) })
}

// Version returns one roadmap version (with steps) owned by userID.
func (s *Service) Version(ctx context.Context, userID int64, version int) (Path, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id FROM learning_paths WHERE user_id = $1 AND version = $2`, userID, version).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Path{}, apperr.ErrNotFound
	}
	if err != nil {
		return Path{}, err
	}
	return s.path(ctx, s.pool, userID, id)
}

const pathCols = `id, goal_id, goal_title, version, status, reason, inputs_hash, change_summary, created_at`

func scanPath(r pgx.Row) (Path, error) {
	var p Path
	var sum []byte
	err := r.Scan(&p.ID, &p.GoalID, &p.GoalTitle, &p.Version, &p.Status, &p.Reason, &p.InputsHash, &sum, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, apperr.ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(sum, &p.Summary)
	}
	return p, err
}

func (s *Service) path(ctx context.Context, q database.Querier, userID, pathID int64) (Path, error) {
	p, err := scanPath(q.QueryRow(ctx, `SELECT `+pathCols+` FROM learning_paths WHERE id = $1 AND user_id = $2`, pathID, userID))
	if err != nil {
		return Path{}, err
	}
	p.Steps, err = loadSteps(ctx, q, pathID)
	return p, err
}

const stepCols = `st.id, st.path_id, st.position, st.skill_id, sk.name, st.title, st.description, st.objectives,
	st.prerequisite_skills, st.from_level, st.target_level, st.estimated_hours, st.assignment, st.completion_criteria,
	st.status, st.implied, st.carried_from, st.started_at, st.completed_at, st.updated_at`

func scanStep(r pgx.Row) (Step, error) {
	var st Step
	var objectives, assignment []byte
	var from, target int16
	var status string
	err := r.Scan(&st.ID, &st.PathID, &st.Position, &st.SkillID, &st.SkillName, &st.Title, &st.Description, &objectives,
		&st.Prerequisites, &from, &target, &st.EstimatedHours, &assignment, &st.CompletionCriteria,
		&status, &st.Implied, &st.CarriedFrom, &st.StartedAt, &st.CompletedAt, &st.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, apperr.ErrNotFound
	}
	if err != nil {
		return st, err
	}
	st.FromLevel, st.TargetLevel, st.Status = skills.Level(from), skills.Level(target), Status(status)
	if err := json.Unmarshal(objectives, &st.Objectives); err != nil {
		return st, err
	}
	return st, json.Unmarshal(assignment, &st.Assignment)
}

func loadSteps(ctx context.Context, q database.Querier, pathID int64) ([]Step, error) {
	rows, err := q.Query(ctx, `SELECT `+stepCols+` FROM learning_steps st JOIN skills sk ON sk.id = st.skill_id
		WHERE st.path_id = $1 ORDER BY st.position`, pathID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Step, error) { return scanStep(r) })
}

// TransitionInput requests a status change.
type TransitionInput struct {
	StepID int64
	To     Status
	// Expected, when set, must equal the current status (optimistic concurrency).
	Expected *Status
	Origin   string // manual, agent, assignment
	Note     string
}

// TransitionResult reports what happened.
type TransitionResult struct {
	Step    Step
	From    Status
	Changed bool
}

// Transition changes the status of a step on userID's active roadmap.
// Repeating a transition to the current status is a no-op (Changed=false).
func (s *Service) Transition(ctx context.Context, userID int64, in TransitionInput) (TransitionResult, error) {
	if !in.To.Valid() {
		return TransitionResult{}, apperr.Invalid("status", "unknown status")
	}
	switch in.Origin {
	case "manual", "agent", "assignment":
	default:
		return TransitionResult{}, apperr.Invalid("origin", "unknown origin")
	}
	if len(in.Note) > 500 {
		in.Note = in.Note[:500]
	}
	var res TransitionResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		st, err := scanStep(tx.QueryRow(ctx, `SELECT `+stepCols+` FROM learning_steps st
			JOIN skills sk ON sk.id = st.skill_id
			JOIN learning_paths lp ON lp.id = st.path_id
			WHERE st.id = $1 AND lp.user_id = $2 AND lp.status = 'active'
			FOR UPDATE OF st`, in.StepID, userID))
		if err != nil {
			return err
		}
		res.From = st.Status
		if in.Expected != nil && *in.Expected != st.Status {
			return fmt.Errorf("%w: step is %s, expected %s", apperr.ErrConflict, st.Status.Label(), in.Expected.Label())
		}
		if st.Status == in.To {
			res.Step = st
			return nil
		}
		var pending int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM learning_steps
			WHERE path_id = $1 AND skill_id = ANY($2) AND status NOT IN ('completed', 'skipped')`,
			st.PathID, st.Prerequisites).Scan(&pending); err != nil {
			return err
		}
		if err := CheckTransition(st.Status, in.To, pending == 0); err != nil {
			return fmt.Errorf("%w: %w", apperr.ErrConflict, err)
		}
		if _, err := tx.Exec(ctx, `UPDATE learning_steps SET status = $2, updated_at = now(),
			started_at = CASE WHEN $2 = 'in_progress' AND started_at IS NULL THEN now() ELSE started_at END,
			completed_at = CASE WHEN $2 = 'completed' THEN now() ELSE NULL END
			WHERE id = $1`, st.ID, string(in.To)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO progress_events (user_id, step_id, from_status, to_status, origin, note)
			VALUES ($1, $2, $3, $4, $5, $6)`, userID, st.ID, string(st.Status), string(in.To), in.Origin, in.Note); err != nil {
			return err
		}
		res.Changed = true
		res.Step, err = scanStep(tx.QueryRow(ctx, `SELECT `+stepCols+` FROM learning_steps st JOIN skills sk ON sk.id = st.skill_id
			WHERE st.id = $1`, st.ID))
		return err
	})
	return res, err
}

// Move shifts a step one position up (delta=-1) or down (delta=+1) on the active
// roadmap. Moves that would place a step before one of its prerequisites are rejected.
func (s *Service) Move(ctx context.Context, userID, stepID int64, delta int) error {
	if delta != -1 && delta != 1 {
		return apperr.Invalid("direction", "must be up or down")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var pathID int64
		var pos int
		err := tx.QueryRow(ctx, `SELECT st.path_id, st.position FROM learning_steps st
			JOIN learning_paths lp ON lp.id = st.path_id
			WHERE st.id = $1 AND lp.user_id = $2 AND lp.status = 'active' FOR UPDATE OF st`, stepID, userID).Scan(&pathID, &pos)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.ErrNotFound
		}
		if err != nil {
			return err
		}
		steps, err := loadSteps(ctx, tx, pathID)
		if err != nil {
			return err
		}
		i, j := pos-1, pos-1+delta
		if j < 0 || j >= len(steps) {
			return fmt.Errorf("%w: step is already at the %s", apperr.ErrConflict, map[int]string{-1: "top", 1: "bottom"}[delta])
		}
		first, second := steps[min(i, j)], steps[max(i, j)]
		if slices.Contains(second.Prerequisites, first.SkillID) {
			return fmt.Errorf("%w: %s is a prerequisite of %s", apperr.ErrConflict, first.SkillName, second.SkillName)
		}
		_, err = tx.Exec(ctx, `UPDATE learning_steps SET position = CASE id WHEN $1 THEN $3::int WHEN $2 THEN $4::int END, updated_at = now()
			WHERE id IN ($1, $2)`, steps[i].ID, steps[j].ID, j+1, i+1)
		return err
	})
}

// AcceptLevel records the target level of a completed step in the user's profile.
// It is the only path by which roadmap progress changes self-reported skills.
func (s *Service) AcceptLevel(ctx context.Context, userID, stepID int64) (Step, error) {
	var st Step
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		st, err = scanStep(tx.QueryRow(ctx, `SELECT `+stepCols+` FROM learning_steps st
			JOIN skills sk ON sk.id = st.skill_id JOIN learning_paths lp ON lp.id = st.path_id
			WHERE st.id = $1 AND lp.user_id = $2`, stepID, userID))
		if err != nil {
			return err
		}
		if st.Status != Completed {
			return fmt.Errorf("%w: only completed steps can update your skill level", apperr.ErrConflict)
		}
		return s.profiles.RaiseSkillFromMilestone(ctx, tx, userID, st.SkillID, st.TargetLevel)
	})
	return st, err
}

// Events returns recent progress events for userID.
func (s *Service) Events(ctx context.Context, userID int64, limit int) ([]Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.step_id, st.title, sk.name, e.from_status, e.to_status, e.origin, e.note, e.created_at
		FROM progress_events e JOIN learning_steps st ON st.id = e.step_id JOIN skills sk ON sk.id = st.skill_id
		WHERE e.user_id = $1 ORDER BY e.created_at DESC, e.id DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
		var e Event
		var from, to string
		err := r.Scan(&e.ID, &e.StepID, &e.StepTitle, &e.SkillName, &from, &to, &e.Origin, &e.Note, &e.CreatedAt)
		e.FromStatus, e.ToStatus = Status(from), Status(to)
		return e, err
	})
}
