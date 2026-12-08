package views

import (
	"skillpilot/internal/agent"
	"skillpilot/internal/aisettings"
	"skillpilot/internal/assignments"
	"skillpilot/internal/export"
	"skillpilot/internal/gaps"
	"skillpilot/internal/goals"
	"skillpilot/internal/library"
	"skillpilot/internal/profile"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skillimport"
	"skillpilot/internal/skills"
)

// OverviewData feeds the overview page.
type OverviewData struct {
	Profile  profile.Profile
	Skills   []profile.UserSkill
	Goal     *goals.Goal
	Gaps     gaps.Result
	Path     *roadmap.Path
	Stale    bool
	Messages []agent.Message
	Events   []roadmap.Event
}

// SkillsData feeds the My Skills page.
type SkillsData struct {
	Profile profile.Profile
	Skills  []profile.UserSkill
	Graph   *skills.Graph
	Errors  map[string]string
}

// ImportRow is one detected skill on the import review screen.
type ImportRow struct {
	skillimport.Match
	Current skills.Level // the user's current level, None when not on the profile
}

// ImportData feeds the import review screen.
type ImportData struct {
	Kind skillimport.Kind
	Rows []ImportRow
}

// IntelData feeds the Skill Intelligence page.
type IntelData struct {
	Goal      *goals.Goal
	Goals     []goals.Goal
	Templates []goals.Goal
	Gaps      gaps.Result
	Graph     *skills.Graph
	HasPath   bool
	Stale     bool
	Error     string
}

// RoadmapData feeds the roadmap page.
type RoadmapData struct {
	Path    *roadmap.Path
	Goal    *goals.Goal
	Stale   bool
	Graph   *skills.Graph
	Evals   map[int64]assignments.Evaluation
	Levels  map[int]skills.Level
	Error   string
	History []roadmap.Path
	Share   export.Share
}

// SharedData feeds the public, read-only roadmap page.
type SharedData struct {
	Path  roadmap.Path
	Owner string // empty unless the owner chose to show their name
}

// StepData feeds a single step card.
type StepData struct {
	Path   roadmap.Path
	Step   roadmap.Step
	Graph  *skills.Graph
	Eval   *assignments.Evaluation
	Level  skills.Level
	Error  string
	IsNext bool
	Open   bool
}

// MentorData feeds the AI Mentor page.
type MentorData struct {
	Messages []agent.Message
	Next     *roadmap.Step
	AI       AIStatus
}

// LibraryData feeds the Learning Library page.
type LibraryData struct {
	Path     *roadmap.Path
	Items    []LibraryItem
	Selected *LibraryItem
	Guide    *library.Guide
}

// LibraryItem is one roadmap milestone with its curated references.
type LibraryItem struct {
	Step         roadmap.Step
	Resources    []library.Resource
	FromCategory string
	HasGuide     bool
}

// ProgressData feeds the progress page.
type ProgressData struct {
	Path    *roadmap.Path
	Events  []roadmap.Event
	Evals   []assignments.Evaluation
	History []roadmap.Path
	Steps   map[int64]string
}

// SettingsData feeds the settings page.
type SettingsData struct {
	Profile profile.Profile
	AI      AIStatus
	Stats   agent.RunStats
	Errors  map[string]string
	Config  map[string]string
	// FailureModes are the failure lab options (excluding "off").
	FailureModes []Option
}

// AISettingsData feeds the AI providers page.
type AISettingsData struct {
	Admin     bool
	Stored    bool // a chain is saved in the database (otherwise env settings apply)
	Providers []aisettings.ProviderRow
	Chain     []aisettings.ChainItem
	Env       map[string]string
}

// TestResult is the outcome of "Send test" for one model.
type TestResult struct {
	Model, Reply, Error, Took string
}

// Option is a value/label pair for radio groups and selects.
type Option struct{ Value, Label string }
