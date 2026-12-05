// Package goals manages learning goals and their skill requirements.
//
// Templates (user_id IS NULL) are read-only definitions seeded from seeds/goals.json.
// Selecting a template copies it into a goal owned by the user, which they may edit freely.
package goals

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
	"skillpilot/internal/database"
	"skillpilot/internal/gaps"
	"skillpilot/internal/skills"
)

// Kinds of goal a user may pursue.
var Kinds = []string{"role", "stack", "project", "transition"}

// Goal is a target role, stack, project or career transition.
type Goal struct {
	ID           int64
	TemplateKey  string
	Kind         string
	Title        string
	Description  string
	Requirements []Requirement
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Requirement is a skill the goal needs at a target level.
type Requirement struct {
	SkillID int
	Name    string
	Target  skills.Level
}

// GapRequirements converts the goal requirements for gap analysis.
func (g Goal) GapRequirements() []gaps.Requirement {
	out := make([]gaps.Requirement, len(g.Requirements))
	for i, r := range g.Requirements {
		out[i] = gaps.Requirement{SkillID: r.SkillID, Target: r.Target}
	}
	return out
}

// Input describes a custom goal.
type Input struct {
	Kind        string
	Title       string
	Description string
}

func (in *Input) validate() error {
	v := apperr.Validation{}
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	if n := len([]rune(in.Title)); n < 1 || n > 120 {
		v.Add("title", "must be 1–120 characters")
	}
	if len([]rune(in.Description)) > 1000 {
		v.Add("description", "must be at most 1000 characters")
	}
	ok := false
	for _, k := range Kinds {
		ok = ok || k == in.Kind
	}
	if !ok {
		v.Add("kind", "must be one of role, stack, project, transition")
	}
	return v.Err()
}

// Store persists goals.
type Store struct {
	pool  *pgxpool.Pool
	graph *skills.Graph
}

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool, graph *skills.Graph) *Store {
	return &Store{pool: pool, graph: graph}
}

type templateFile struct {
	About     string `json:"about"`
	Templates []struct {
		Key          string `json:"key"`
		Kind         string `json:"kind"`
		Title        string `json:"title"`
		Description  string `json:"description"`
		Requirements []struct {
			Skill int `json:"skill"`
			Level int `json:"level"`
		} `json:"requirements"`
	} `json:"templates"`
}

// SeedTemplates validates and upserts goal templates in one transaction.
func (s *Store) SeedTemplates(ctx context.Context, data []byte) error {
	var f templateFile
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("decode goal templates: %w", err)
	}
	seen := map[string]bool{}
	for _, t := range f.Templates {
		in := Input{Kind: t.Kind, Title: t.Title, Description: t.Description}
		if err := in.validate(); err != nil {
			return fmt.Errorf("template %q: %w", t.Key, err)
		}
		if t.Key == "" || seen[t.Key] {
			return fmt.Errorf("template key %q is empty or duplicated", t.Key)
		}
		seen[t.Key] = true
		for _, r := range t.Requirements {
			if _, ok := s.graph.Get(r.Skill); !ok || !skills.Level(r.Level).Valid() {
				return fmt.Errorf("template %q: invalid requirement skill=%d level=%d", t.Key, r.Skill, r.Level)
			}
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, t := range f.Templates {
			var id int64
			err := tx.QueryRow(ctx, `INSERT INTO goals (user_id, template_key, kind, title, description)
				VALUES (NULL, $1, $2, $3, $4)
				ON CONFLICT (template_key) WHERE user_id IS NULL
				DO UPDATE SET kind = EXCLUDED.kind, title = EXCLUDED.title, description = EXCLUDED.description, updated_at = now()
				RETURNING id`, t.Key, t.Kind, t.Title, t.Description).Scan(&id)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM goal_skills WHERE goal_id = $1`, id); err != nil {
				return err
			}
			for _, r := range t.Requirements {
				if _, err := tx.Exec(ctx, `INSERT INTO goal_skills (goal_id, skill_id, target_level) VALUES ($1, $2, $3)`,
					id, r.Skill, r.Level); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Templates lists the read-only goal templates with requirements.
func (s *Store) Templates(ctx context.Context) ([]Goal, error) {
	return s.list(ctx, s.pool, `user_id IS NULL`, nil)
}

// List returns userID's goals.
func (s *Store) List(ctx context.Context, userID int64) ([]Goal, error) {
	return s.list(ctx, s.pool, `user_id = $1`, []any{userID})
}

// Get returns goalID if owned by userID.
func (s *Store) Get(ctx context.Context, userID, goalID int64) (Goal, error) {
	return s.get(ctx, s.pool, userID, goalID)
}

func (s *Store) get(ctx context.Context, q database.Querier, userID, goalID int64) (Goal, error) {
	list, err := s.list(ctx, q, `user_id = $1 AND id = $2`, []any{userID, goalID})
	if err != nil {
		return Goal{}, err
	}
	if len(list) == 0 {
		return Goal{}, apperr.ErrNotFound
	}
	return list[0], nil
}

// where is always a constant from this package; values are passed as arguments.
func (s *Store) list(ctx context.Context, q database.Querier, where string, args []any) ([]Goal, error) {
	rows, err := q.Query(ctx, `SELECT id, COALESCE(template_key, ''), kind, title, description, created_at, updated_at
		FROM goals WHERE `+where+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Goal, error) {
		var g Goal
		err := r.Scan(&g.ID, &g.TemplateKey, &g.Kind, &g.Title, &g.Description, &g.CreatedAt, &g.UpdatedAt)
		return g, err
	})
	if err != nil || len(list) == 0 {
		return list, err
	}
	ids := make([]int64, len(list))
	idx := map[int64]int{}
	for i, g := range list {
		ids[i] = g.ID
		idx[g.ID] = i
	}
	rrows, err := q.Query(ctx, `SELECT gs.goal_id, gs.skill_id, sk.name, gs.target_level
		FROM goal_skills gs JOIN skills sk ON sk.id = gs.skill_id
		WHERE gs.goal_id = ANY($1) ORDER BY gs.target_level DESC, sk.name`, ids)
	if err != nil {
		return nil, err
	}
	defer rrows.Close()
	for rrows.Next() {
		var gid int64
		var r Requirement
		var lvl int16
		if err := rrows.Scan(&gid, &r.SkillID, &r.Name, &lvl); err != nil {
			return nil, err
		}
		r.Target = skills.Level(lvl)
		list[idx[gid]].Requirements = append(list[idx[gid]].Requirements, r)
	}
	return list, rrows.Err()
}

// AdoptTemplate copies a template into a goal owned by userID, inside q's transaction.
func (s *Store) AdoptTemplate(ctx context.Context, q database.Querier, userID int64, key string) (int64, error) {
	var tplID, id int64
	err := q.QueryRow(ctx, `SELECT id FROM goals WHERE user_id IS NULL AND template_key = $1`, key).Scan(&tplID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, apperr.ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	err = q.QueryRow(ctx, `INSERT INTO goals (user_id, template_key, kind, title, description)
		SELECT $1, template_key, kind, title, description FROM goals WHERE id = $2 RETURNING id`, userID, tplID).Scan(&id)
	if err != nil {
		return 0, err
	}
	_, err = q.Exec(ctx, `INSERT INTO goal_skills (goal_id, skill_id, target_level)
		SELECT $1, skill_id, target_level FROM goal_skills WHERE goal_id = $2`, id, tplID)
	return id, err
}

// Create inserts a custom goal for userID with an optional initial requirement set.
func (s *Store) Create(ctx context.Context, q database.Querier, userID int64, in Input, reqs []gaps.Requirement) (int64, error) {
	if err := in.validate(); err != nil {
		return 0, err
	}
	for _, r := range reqs {
		if err := s.validateRequirement(r.SkillID, r.Target); err != nil {
			return 0, err
		}
	}
	var id int64
	if err := q.QueryRow(ctx, `INSERT INTO goals (user_id, kind, title, description) VALUES ($1, $2, $3, $4) RETURNING id`,
		userID, in.Kind, in.Title, in.Description).Scan(&id); err != nil {
		return 0, err
	}
	for _, r := range reqs {
		if _, err := q.Exec(ctx, `INSERT INTO goal_skills (goal_id, skill_id, target_level) VALUES ($1, $2, $3)
			ON CONFLICT (goal_id, skill_id) DO UPDATE SET target_level = EXCLUDED.target_level`, id, r.SkillID, int16(r.Target)); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func (s *Store) validateRequirement(skillID int, target skills.Level) error {
	v := apperr.Validation{}
	if _, ok := s.graph.Get(skillID); !ok {
		v.Add("skill_id", "unknown skill")
	}
	if !target.Valid() {
		v.Add("target_level", "must be between 1 and 5")
	}
	return v.Err()
}

// SetRequirement adds or updates a requirement on a goal owned by userID.
func (s *Store) SetRequirement(ctx context.Context, userID, goalID int64, skillID int, target skills.Level) error {
	if err := s.validateRequirement(skillID, target); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `INSERT INTO goal_skills (goal_id, skill_id, target_level)
		SELECT id, $3, $4 FROM goals WHERE id = $2 AND user_id = $1
		ON CONFLICT (goal_id, skill_id) DO UPDATE SET target_level = EXCLUDED.target_level`,
		userID, goalID, skillID, int16(target))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.ErrNotFound
	}
	return s.touch(ctx, goalID)
}

// RemoveRequirement deletes a requirement from a goal owned by userID.
func (s *Store) RemoveRequirement(ctx context.Context, userID, goalID int64, skillID int) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM goal_skills gs USING goals g
		WHERE gs.goal_id = g.id AND g.id = $2 AND g.user_id = $1 AND gs.skill_id = $3`, userID, goalID, skillID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.ErrNotFound
	}
	return s.touch(ctx, goalID)
}

func (s *Store) touch(ctx context.Context, goalID int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE goals SET updated_at = now() WHERE id = $1`, goalID)
	return err
}

// SetActive points userID's profile at goalID, which must be owned by userID.
func (s *Store) SetActive(ctx context.Context, q database.Querier, userID, goalID int64) error {
	tag, err := q.Exec(ctx, `UPDATE users SET active_goal_id = $2, updated_at = now()
		WHERE id = $1 AND EXISTS (SELECT 1 FROM goals WHERE id = $2 AND user_id = $1)`, userID, goalID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.ErrNotFound
	}
	return nil
}

// Active returns userID's active goal, or ErrNotFound if none is selected.
func (s *Store) Active(ctx context.Context, userID int64) (Goal, error) {
	var id *int64
	if err := s.pool.QueryRow(ctx, `SELECT active_goal_id FROM users WHERE id = $1`, userID).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Goal{}, apperr.ErrNotFound
		}
		return Goal{}, err
	}
	if id == nil {
		return Goal{}, apperr.ErrNotFound
	}
	return s.Get(ctx, userID, *id)
}

// ActivateTemplate copies a template and makes it the active goal, atomically.
func (s *Store) ActivateTemplate(ctx context.Context, userID int64, key string) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if id, err = s.AdoptTemplate(ctx, tx, userID, key); err != nil {
			return err
		}
		return s.SetActive(ctx, tx, userID, id)
	})
	return id, err
}

// CreateAndActivate creates a custom goal and makes it active, atomically.
func (s *Store) CreateAndActivate(ctx context.Context, userID int64, in Input, reqs []gaps.Requirement) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if id, err = s.Create(ctx, tx, userID, in, reqs); err != nil {
			return err
		}
		return s.SetActive(ctx, tx, userID, id)
	})
	return id, err
}
