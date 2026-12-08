package aisettings

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
	"skillpilot/internal/llm"
)

// MaxChain is the number of models in the chain (primary + fallbacks).
const MaxChain = 5

// ProviderRow is a configured provider as shown in Settings (no key, only its hint).
type ProviderRow struct {
	ID      int64
	Name    string
	API     string
	BaseURL string
	KeyHint string
	HasKey  bool
}

// ChainItem is one model of the chain.
type ChainItem struct {
	Position   int
	ProviderID int64
	Provider   string // name, for display
	Model      string
}

// Tuning are the request settings shared by every provider (from env: timeout, retries).
type Tuning struct {
	Timeout    time.Duration
	MaxRetries int
}

// Store persists providers and the chain, and builds the live provider from them.
type Store struct {
	pool   *pgxpool.Pool
	box    *box
	tuning Tuning
	envDef llm.Provider // used when no chain is configured in the database
	client *http.Client

	mu       sync.Mutex
	cached   llm.Provider
	cachedAt time.Time
}

// NewStore creates the store. envDefault is the provider built from LLM_* env settings.
func NewStore(pool *pgxpool.Pool, secret []byte, tuning Tuning, envDefault llm.Provider) (*Store, error) {
	b, err := newBox(secret)
	if err != nil {
		return nil, err
	}
	return &Store{pool: pool, box: b, tuning: tuning, envDef: envDefault, client: &http.Client{Timeout: 30 * time.Second}}, nil
}

// ProviderInput is what the admin submits for a provider. An empty APIKey on update keeps the
// stored key; ClearKey removes it.
type ProviderInput struct {
	Name, API, BaseURL, APIKey string
	ClearKey                   bool
}

// Validate normalises the input. Production requires https base URLs (except loopback, for
// self-hosted models on the same host).
func (in *ProviderInput) Validate(production bool) error {
	v := apperr.Validation{}
	in.Name, in.API = strings.TrimSpace(in.Name), strings.TrimSpace(in.API)
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	in.APIKey = strings.TrimSpace(in.APIKey)
	if in.Name == "" || len(in.Name) > 60 {
		v.Add("name", "between 1 and 60 characters")
	}
	if in.API != llm.APIOpenAI && in.API != llm.APIAnthropic {
		v.Add("api", "choose OpenAI-compatible or Anthropic")
	}
	u, err := url.Parse(in.BaseURL)
	switch {
	case err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		v.Add("base_url", "an absolute http(s) URL such as https://api.openai.com/v1")
	case production && u.Scheme != "https" && !loopback(u.Hostname()):
		v.Add("base_url", "must use https in production")
	}
	if len(in.APIKey) > 500 || strings.ContainsAny(in.APIKey, " \t\r\n") {
		v.Add("api_key", "must be a single token without spaces")
	}
	return v.Err()
}

func loopback(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

func aad(id int64) []byte { return []byte("ai_providers:" + strconv.FormatInt(id, 10)) }

// SaveProvider creates (id == 0) or updates a provider, encrypting the key.
func (s *Store) SaveProvider(ctx context.Context, id int64, in ProviderInput) (int64, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if id == 0 {
			if err := tx.QueryRow(ctx, `INSERT INTO ai_providers (name, api, base_url) VALUES ($1, $2, $3) RETURNING id`,
				in.Name, in.API, in.BaseURL).Scan(&id); err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(ctx, `UPDATE ai_providers SET name = $2, api = $3, base_url = $4, updated_at = now() WHERE id = $1`,
				id, in.Name, in.API, in.BaseURL)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return apperr.ErrNotFound
			}
		}
		switch {
		case in.ClearKey:
			_, err := tx.Exec(ctx, `UPDATE ai_providers SET key_cipher = NULL, key_hint = '' WHERE id = $1`, id)
			return err
		case in.APIKey != "":
			sealed, err := s.box.seal(in.APIKey, aad(id))
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE ai_providers SET key_cipher = $2, key_hint = $3 WHERE id = $1`, id, sealed, hint(in.APIKey))
			return err
		}
		return nil
	})
	s.invalidate()
	return id, err
}

// DeleteProvider removes a provider and any chain entries that use it.
func (s *Store) DeleteProvider(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM ai_providers WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		err = apperr.ErrNotFound
	}
	s.invalidate()
	return err
}

// Providers lists the configured providers (never with keys).
func (s *Store) Providers(ctx context.Context) ([]ProviderRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, api, base_url, key_hint, key_cipher IS NOT NULL FROM ai_providers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ProviderRow, error) {
		var p ProviderRow
		err := r.Scan(&p.ID, &p.Name, &p.API, &p.BaseURL, &p.KeyHint, &p.HasKey)
		return p, err
	})
}

// Chain returns the configured chain in order.
func (s *Store) Chain(ctx context.Context) ([]ChainItem, error) {
	rows, err := s.pool.Query(ctx, `SELECT c.position, c.provider_id, p.name, c.model FROM ai_chain c
		JOIN ai_providers p ON p.id = c.provider_id ORDER BY c.position`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChainItem, error) {
		var c ChainItem
		err := r.Scan(&c.Position, &c.ProviderID, &c.Provider, &c.Model)
		return c, err
	})
}

// SetChain replaces the chain. Empty models are skipped; providers must exist.
func (s *Store) SetChain(ctx context.Context, items []ChainItem) error {
	var clean []ChainItem
	for _, it := range items {
		it.Model = strings.TrimSpace(it.Model)
		if it.Model == "" || it.ProviderID == 0 {
			continue
		}
		if len(it.Model) > 200 {
			return apperr.Invalid("model", "at most 200 characters")
		}
		clean = append(clean, it)
	}
	if len(clean) > MaxChain {
		return apperr.Invalid("model", fmt.Sprintf("at most %d models", MaxChain))
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM ai_chain`); err != nil {
			return err
		}
		for i, it := range clean {
			if _, err := tx.Exec(ctx, `INSERT INTO ai_chain (position, provider_id, model) VALUES ($1, $2, $3)`, i, it.ProviderID, it.Model); err != nil {
				if strings.Contains(err.Error(), "foreign key") {
					return apperr.Invalid("provider", "unknown provider")
				}
				return err
			}
		}
		return nil
	})
	s.invalidate()
	return err
}

// endpoint loads a provider with its decrypted key.
func (s *Store) endpoint(ctx context.Context, id int64) (llm.Endpoint, string, error) {
	var ep llm.Endpoint
	var name string
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT name, api, base_url, key_cipher FROM ai_providers WHERE id = $1`, id).
		Scan(&name, &ep.API, &ep.BaseURL, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return ep, "", apperr.ErrNotFound
	}
	if err != nil {
		return ep, "", err
	}
	if sealed != nil {
		if ep.APIKey, err = s.box.open(sealed, aad(id)); err != nil {
			return ep, "", err
		}
	}
	return ep, name, nil
}

// Models fetches the model list of a stored provider.
func (s *Store) Models(ctx context.Context, providerID int64) ([]llm.ModelInfo, error) {
	ep, _, err := s.endpoint(ctx, providerID)
	if err != nil {
		return nil, err
	}
	return llm.ListModels(ctx, s.client, ep)
}

// Test sends a tiny request to one model of a stored provider.
func (s *Store) Test(ctx context.Context, providerID int64, model string) (llm.Response, time.Duration, error) {
	ep, _, err := s.endpoint(ctx, providerID)
	if err != nil {
		return llm.Response{}, 0, err
	}
	p := s.build(ep, model, Tuning{Timeout: 30 * time.Second})
	start := time.Now()
	resp, err := p.Generate(ctx, llm.Request{MaxTokens: 200, Messages: []llm.Message{{Role: llm.RoleUser, Content: "Reply with the single word OK."}}})
	return resp, time.Since(start), err
}

func (s *Store) build(ep llm.Endpoint, model string, t Tuning) llm.Provider {
	if ep.API == llm.APIAnthropic {
		return llm.NewAnthropic(llm.AnthropicConfig{BaseURL: ep.BaseURL, APIKey: ep.APIKey, Model: model,
			Timeout: t.Timeout, MaxRetries: t.MaxRetries, HTTPClient: s.client})
	}
	return llm.NewOpenAI(llm.OpenAIConfig{BaseURL: ep.BaseURL, APIKey: ep.APIKey, Model: model,
		Timeout: t.Timeout, MaxRetries: t.MaxRetries, HTTPClient: s.client})
}

// Configured reports whether a chain is stored in the database (otherwise env settings apply).
func (s *Store) Configured(ctx context.Context) bool {
	var n int
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM ai_chain`).Scan(&n)
	return n > 0
}

// Current returns the live provider: the stored chain if any, else the env default. It is
// rebuilt at most every 30 seconds, or immediately after a change.
func (s *Store) Current(ctx context.Context) llm.Provider {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached != nil && time.Since(s.cachedAt) < 30*time.Second {
		return s.cached
	}
	p, err := s.load(ctx)
	if err != nil || p == nil {
		p = s.envDef
	}
	s.cached, s.cachedAt = p, time.Now()
	return p
}

func (s *Store) invalidate() {
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
}

func (s *Store) load(ctx context.Context) (llm.Provider, error) {
	chain, err := s.Chain(ctx)
	if err != nil || len(chain) == 0 {
		return nil, err
	}
	c := &llm.Chain{}
	for i, it := range chain {
		ep, name, err := s.endpoint(ctx, it.ProviderID)
		if err != nil {
			return nil, err
		}
		t := s.tuning
		if i > 0 {
			t.MaxRetries = min(t.MaxRetries, 1) // fallbacks get one retry so an outage ends within budget
		}
		c.Links = append(c.Links, llm.Link{Label: name, Provider: s.build(ep, it.Model, t)})
	}
	return c, nil
}
