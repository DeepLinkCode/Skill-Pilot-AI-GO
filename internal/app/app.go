// Package app wires configuration, storage, domain services and the agent together.
package app

import (
	"context"
	"log/slog"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/agent"
	"skillpilot/internal/aisettings"
	"skillpilot/internal/assignments"
	"skillpilot/internal/auth"
	"skillpilot/internal/bootstrap"
	"skillpilot/internal/config"
	"skillpilot/internal/export"
	"skillpilot/internal/goals"
	"skillpilot/internal/library"
	"skillpilot/internal/llm"
	"skillpilot/internal/profile"
	"skillpilot/internal/roadmap"
	"skillpilot/internal/skillimport"
	"skillpilot/internal/skills"
)

// App holds the long-lived services.
type App struct {
	Config      config.Config
	Log         *slog.Logger
	Pool        *pgxpool.Pool
	Graph       *skills.Graph
	Profiles    *profile.Store
	Goals       *goals.Store
	Roadmaps    *roadmap.Service
	Assignments *assignments.Evaluator
	Mentor      *agent.Mentor
	Importer    *skillimport.Matcher
	Library     *library.Guides
	Shares      *export.Shares
	Provider    llm.Provider
	// AI holds providers and the model chain managed in Settings; when it has a chain, that
	// chain replaces Provider (the env default).
	AI   *aisettings.Store
	Auth *auth.Store
	// UseStoredAI makes ProviderFor use the chain stored in Settings (set by cmd/server; tests
	// that inject a scripted provider leave it off).
	UseStoredAI bool
	// OIDC is nil when Config.Auth.Mode is local (development without an identity provider).
	OIDC *auth.OIDC
}

// New builds the application from its dependencies. base is the configured LLM
// provider (llm.Disabled when none is configured).
func New(cfg config.Config, log *slog.Logger, pool *pgxpool.Pool, g *skills.Graph, base llm.Provider) *App {
	a := &App{Config: cfg, Log: log, Pool: pool, Graph: g, Provider: base}
	ai, err := aisettings.NewStore(pool, cfg.SettingsKey, aisettings.Tuning{Timeout: cfg.LLM.Timeout, MaxRetries: cfg.LLM.MaxRetries}, base)
	if err != nil {
		panic(err) // config validation guarantees a usable secret
	}
	a.AI = ai
	a.Profiles = profile.NewStore(pool, g)
	a.Auth = auth.NewStore(pool, cfg.SessionSecret)
	a.Shares = export.NewShares(pool, cfg.SessionSecret)
	if cfg.Auth.Mode == config.AuthAuth0 {
		a.OIDC = auth.NewOIDC(auth.OIDCConfig{Issuer: cfg.Auth.IssuerURL(), ClientID: cfg.Auth.ClientID,
			ClientSecret: cfg.Auth.ClientSecret, Scopes: cfg.Auth.Scopes})
	}
	a.Goals = goals.NewStore(pool, g)
	a.Roadmaps = roadmap.NewService(pool, g, a.Profiles, a.Goals)
	a.Importer = skillimport.NewMatcher(g)
	catalog, err := bootstrap.Catalog(g)
	if err != nil {
		panic(err) // embedded seed data is validated by tests; a bad build must not start
	}
	a.Library = library.NewGuides(pool, catalog, g, a.ProviderFor, cfg.LLM.Timeout*2, log)
	a.Assignments = assignments.NewEvaluator(pool, a.Roadmaps, a.ProviderFor, cfg.LLM.Timeout*2)
	tools := agent.Tools(agent.Domain{Roadmaps: a.Roadmaps, Assignments: a.Assignments, Library: a.Library.Catalog(), Graph: g})
	cb := &agent.ContextBuilder{Profiles: a.Profiles, Goals: a.Goals, Roadmaps: a.Roadmaps}
	a.Mentor = agent.NewMentor(pool, tools, cb, a.ProviderFor,
		agent.Config{MaxToolCalls: cfg.AgentMaxToolCalls, Budget: cfg.LLM.Timeout * 3}, log)
	return a
}

// ProviderFor returns the LLM provider for userID, honouring the per-user failure lab mode.
func (a *App) ProviderFor(ctx context.Context, userID int64) llm.Provider {
	if p, err := a.Profiles.Get(ctx, userID); err == nil {
		if sim := llm.Simulate(llm.FailureMode(p.FailureMode)); sim != nil {
			return sim
		}
	}
	if a.UseStoredAI {
		return a.AI.Current(ctx)
	}
	return a.Provider
}

// ProviderFromConfig builds the configured LLM provider.
func ProviderFromConfig(c config.LLMConfig) llm.Provider {
	if !c.Enabled() {
		return llm.Disabled{}
	}
	return llm.NewOpenAI(llm.OpenAIConfig{BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model, FallbackModels: c.FallbackModels,
		Timeout: c.Timeout, MaxRetries: c.MaxRetries})
}

// LiveSummary describes the model chain in use: the one saved in Settings, else the env one.
func (a *App) LiveSummary(ctx context.Context) map[string]string {
	m := a.ConfigSummary()
	if !a.UseStoredAI {
		return m
	}
	chain, err := a.AI.Chain(ctx)
	if err != nil || len(chain) == 0 {
		return m
	}
	var fb []string
	for _, it := range chain[1:] {
		fb = append(fb, it.Model+" ("+it.Provider+")")
	}
	m["Provider"] = chain[0].Provider + " (managed in Settings)"
	m["Model"] = chain[0].Model
	m["Fallback models"] = orDash(strings.Join(fb, ", "))
	m["Base URL"] = "see AI providers"
	return m
}

// ConfigSummary describes the env LLM configuration without secrets.
func (a *App) ConfigSummary() map[string]string {
	c := a.Config.LLM
	m := map[string]string{
		"Provider":                 c.Provider,
		"Model":                    orDash(c.Model),
		"Fallback models":          orDash(strings.Join(c.FallbackModels, ", ")),
		"Base URL":                 orDash(c.BaseURL),
		"Timeout":                  c.Timeout.String() + " per attempt",
		"Retries":                  strconv.Itoa(c.MaxRetries) + " (transient errors only)",
		"Max tool calls / message": strconv.Itoa(a.Config.AgentMaxToolCalls),
	}
	if !c.Enabled() {
		m["Provider"] = "none (deterministic fallback)"
	}
	return m
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
