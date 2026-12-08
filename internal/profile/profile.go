// Package profile stores developer profiles ("Skill DNA") and their self-reported skills.
package profile

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
	"skillpilot/internal/database"
	"skillpilot/internal/skills"
)

// Learning styles accepted by the profile.
var LearningStyles = []string{"hands-on", "reading", "video", "mixed"}

// Theme preferences. ThemeSystem follows the operating system's light/dark setting.
const (
	ThemeSystem = "system"
	ThemeLight  = "light"
	ThemeDark   = "dark"
)

// ValidTheme reports whether t is a supported theme preference.
func ValidTheme(t string) bool { return t == ThemeSystem || t == ThemeLight || t == ThemeDark }

// Profile is a developer's professional profile.
type Profile struct {
	ID              int64
	DisplayName     string
	JobTitle        string
	ExperienceYears float64
	CareerGoal      string
	HoursPerWeek    int
	LearningStyle   string
	IsDemo          bool
	SimulateFailure bool
	// FailureMode is the simulated LLM failure ("none" when off); see llm.FailureMode.
	FailureMode  string
	Theme        string
	ActiveGoalID *int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Input is the editable part of a profile.
type Input struct {
	DisplayName     string
	JobTitle        string
	ExperienceYears float64
	CareerGoal      string
	HoursPerWeek    int
	LearningStyle   string
}

// Validate normalises and checks the input.
func (in *Input) Validate() error {
	v := apperr.Validation{}
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.JobTitle = strings.TrimSpace(in.JobTitle)
	in.CareerGoal = strings.TrimSpace(in.CareerGoal)
	if n := len([]rune(in.DisplayName)); n < 1 || n > 80 {
		v.Add("display_name", "must be 1–80 characters")
	}
	if len([]rune(in.JobTitle)) > 120 {
		v.Add("job_title", "must be at most 120 characters")
	}
	if len([]rune(in.CareerGoal)) > 500 {
		v.Add("career_goal", "must be at most 500 characters")
	}
	if in.ExperienceYears < 0 || in.ExperienceYears > 60 {
		v.Add("experience_years", "must be between 0 and 60")
	}
	if in.HoursPerWeek == 0 {
		in.HoursPerWeek = 6
	}
	if in.HoursPerWeek < 1 || in.HoursPerWeek > 60 {
		v.Add("hours_per_week", "must be between 1 and 60")
	}
	if in.LearningStyle == "" {
		in.LearningStyle = "hands-on"
	}
	valid := false
	for _, s := range LearningStyles {
		valid = valid || s == in.LearningStyle
	}
	if !valid {
		v.Add("learning_style", "unknown learning style")
	}
	return v.Err()
}

// UserSkill is a skill the developer reports holding.
type UserSkill struct {
	SkillID     int
	Name        string
	Proficiency skills.Level
	Years       float64
	// Source is "self" (entered by the user) or "milestone" (accepted after completing a roadmap step).
	Source    string
	UpdatedAt time.Time
}

// SkillInput is a create/update request for a user skill.
type SkillInput struct {
	SkillID     int
	Proficiency skills.Level
	Years       float64
}

// Store persists profiles in PostgreSQL. Every method is scoped by user ID.
type Store struct {
	pool  *pgxpool.Pool
	graph *skills.Graph
}

// NewStore creates a Store.
func NewStore(pool *pgxpool.Pool, graph *skills.Graph) *Store {
	return &Store{pool: pool, graph: graph}
}

const profileCols = `id, display_name, job_title, experience_years, career_goal, hours_per_week,
	learning_style, is_demo, simulate_llm_failure, llm_failure_mode, theme, active_goal_id, created_at, updated_at`

func scanProfile(row pgx.Row) (Profile, error) {
	var p Profile
	err := row.Scan(&p.ID, &p.DisplayName, &p.JobTitle, &p.ExperienceYears, &p.CareerGoal,
		&p.HoursPerWeek, &p.LearningStyle, &p.IsDemo, &p.SimulateFailure, &p.FailureMode, &p.Theme, &p.ActiveGoalID, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, apperr.ErrNotFound
	}
	return p, err
}

// Create inserts a profile.
func (s *Store) Create(ctx context.Context, in Input, demo bool) (Profile, error) {
	if err := in.Validate(); err != nil {
		return Profile{}, err
	}
	return scanProfile(s.pool.QueryRow(ctx, `INSERT INTO users
		(display_name, job_title, experience_years, career_goal, hours_per_week, learning_style, is_demo)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+profileCols,
		in.DisplayName, in.JobTitle, in.ExperienceYears, in.CareerGoal, in.HoursPerWeek, in.LearningStyle, demo))
}

// Get loads the profile of userID.
func (s *Store) Get(ctx context.Context, userID int64) (Profile, error) {
	return scanProfile(s.pool.QueryRow(ctx, `SELECT `+profileCols+` FROM users WHERE id = $1`, userID))
}

// Update changes the editable fields of userID's profile.
func (s *Store) Update(ctx context.Context, userID int64, in Input) (Profile, error) {
	if err := in.Validate(); err != nil {
		return Profile{}, err
	}
	return scanProfile(s.pool.QueryRow(ctx, `UPDATE users SET display_name = $2, job_title = $3,
		experience_years = $4, career_goal = $5, hours_per_week = $6, learning_style = $7, updated_at = now()
		WHERE id = $1 RETURNING `+profileCols,
		userID, in.DisplayName, in.JobTitle, in.ExperienceYears, in.CareerGoal, in.HoursPerWeek, in.LearningStyle))
}

// Skills lists userID's skills, highest proficiency first.
func (s *Store) Skills(ctx context.Context, userID int64) ([]UserSkill, error) {
	rows, err := s.pool.Query(ctx, `SELECT us.skill_id, sk.name, us.proficiency, us.years, us.source, us.updated_at
		FROM user_skills us JOIN skills sk ON sk.id = us.skill_id
		WHERE us.user_id = $1 ORDER BY us.proficiency DESC, sk.name`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UserSkill, error) {
		var u UserSkill
		var lvl int16
		err := r.Scan(&u.SkillID, &u.Name, &lvl, &u.Years, &u.Source, &u.UpdatedAt)
		u.Proficiency = skills.Level(lvl)
		return u, err
	})
}

// Levels returns userID's proficiency per skill.
func (s *Store) Levels(ctx context.Context, userID int64) (map[int]skills.Level, error) {
	list, err := s.Skills(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make(map[int]skills.Level, len(list))
	for _, u := range list {
		out[u.SkillID] = u.Proficiency
	}
	return out, nil
}

func (s *Store) validateSkill(in SkillInput) error {
	v := apperr.Validation{}
	if _, ok := s.graph.Get(in.SkillID); !ok {
		v.Add("skill_id", "unknown skill")
	}
	if !in.Proficiency.Valid() {
		v.Add("proficiency", "must be between 1 (Beginner) and 5 (Expert)")
	}
	if in.Years < 0 || in.Years > 60 {
		v.Add("years", "must be between 0 and 60")
	}
	return v.Err()
}

// UpsertSkill adds or updates a self-reported skill.
func (s *Store) UpsertSkill(ctx context.Context, userID int64, in SkillInput) error {
	if err := s.validateSkill(in); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO user_skills (user_id, skill_id, proficiency, years, source)
		VALUES ($1, $2, $3, $4, 'self')
		ON CONFLICT (user_id, skill_id) DO UPDATE
		SET proficiency = EXCLUDED.proficiency, years = EXCLUDED.years, source = 'self', updated_at = now()`,
		userID, in.SkillID, int16(in.Proficiency), in.Years)
	return wrapFK(err)
}

// UpsertSkills saves several self-reported skills in one transaction: all are validated
// first, and nothing is written if any is invalid.
func (s *Store) UpsertSkills(ctx context.Context, userID int64, in []SkillInput) error {
	for _, sk := range in {
		if err := s.validateSkill(sk); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, sk := range in {
			if _, err := tx.Exec(ctx, `INSERT INTO user_skills (user_id, skill_id, proficiency, years, source)
				VALUES ($1, $2, $3, $4, 'self')
				ON CONFLICT (user_id, skill_id) DO UPDATE
				SET proficiency = EXCLUDED.proficiency, years = EXCLUDED.years, source = 'self', updated_at = now()`,
				userID, sk.SkillID, int16(sk.Proficiency), sk.Years); err != nil {
				return wrapFK(err)
			}
		}
		return nil
	})
}

// RaiseSkillFromMilestone raises a skill to at least level after the user
// accepts a completed milestone. It never lowers an existing level.
func (s *Store) RaiseSkillFromMilestone(ctx context.Context, q database.Querier, userID int64, skillID int, level skills.Level) error {
	if !level.Valid() {
		return apperr.Invalid("proficiency", "invalid level")
	}
	_, err := q.Exec(ctx, `INSERT INTO user_skills (user_id, skill_id, proficiency, years, source)
		VALUES ($1, $2, $3, 0, 'milestone')
		ON CONFLICT (user_id, skill_id) DO UPDATE
		SET proficiency = GREATEST(user_skills.proficiency, EXCLUDED.proficiency),
		    source = CASE WHEN EXCLUDED.proficiency > user_skills.proficiency THEN 'milestone' ELSE user_skills.source END,
		    updated_at = now()`, userID, skillID, int16(level))
	return err
}

// RemoveSkill deletes a skill from userID's profile.
func (s *Store) RemoveSkill(ctx context.Context, userID int64, skillID int) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM user_skills WHERE user_id = $1 AND skill_id = $2`, userID, skillID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.ErrNotFound
	}
	return nil
}

// SetFailureMode stores the simulated LLM failure for userID ("none" turns it off). The caller
// validates mode; the database CHECK constraint rejects anything else.
func (s *Store) SetFailureMode(ctx context.Context, userID int64, mode string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE users SET llm_failure_mode = $2, simulate_llm_failure = ($2 <> 'none'), updated_at = now()
		WHERE id = $1`, userID, mode)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.ErrNotFound
	}
	return nil
}

// Delete removes userID and all owned data (cascade).
// SetTheme stores userID's theme preference.
func (s *Store) SetTheme(ctx context.Context, userID int64, theme string) error {
	if !ValidTheme(theme) {
		return apperr.Invalid("theme", "choose light, dark or system")
	}
	tag, err := s.pool.Exec(ctx, `UPDATE users SET theme = $2, updated_at = now() WHERE id = $1`, userID, theme)
	if err == nil && tag.RowsAffected() == 0 {
		return apperr.ErrNotFound
	}
	return err
}

// Delete removes userID's profile and, through ON DELETE CASCADE, all of its data.
func (s *Store) Delete(ctx context.Context, userID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	return err
}

func wrapFK(err error) error {
	if database.IsForeignKeyViolation(err) {
		return fmt.Errorf("%w: referenced record does not exist", apperr.ErrNotFound)
	}
	return err
}
