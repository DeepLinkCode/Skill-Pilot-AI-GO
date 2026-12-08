// Package config loads runtime configuration from environment variables.
package config

import (
	"bufio"
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Application environments accepted in APP_ENV.
const (
	EnvDevelopment = "development"
	EnvProduction  = "production"
)

// Authentication modes. AuthAuth0 is used whenever AUTH0_DOMAIN is set; AuthLocal
// (one-click demo and anonymous profiles, no identity provider) is allowed only in development.
const (
	AuthAuth0 = "auth0"
	AuthLocal = "local"
)

// Provider names accepted in LLM_PROVIDER.
const (
	ProviderNone             = "none"
	ProviderOpenAICompatible = "openai-compatible"
)

// Config is the fully resolved application configuration.
type Config struct {
	Env               string
	HTTPAddr          string
	DatabaseURL       string
	SessionSecret     []byte
	EphemeralSecret   bool
	AgentMaxToolCalls int
	LLM               LLMConfig

	// BaseURL is the canonical origin (scheme://host[:port]) used for redirects and as the
	// default OAuth callback origin. AllowedOrigins also contains every extra origin
	// (APP_ALLOWED_ORIGINS) that may serve the app, e.g. http://localhost:8080 next to the public domain.
	BaseURL        *url.URL
	AllowedOrigins []string
	// TrustedProxies lists peers whose X-Forwarded-Proto / X-Forwarded-For headers are honoured.
	TrustedProxies []netip.Prefix

	Auth    AuthConfig
	Session SessionConfig
	// DemoEmails (DEMO_ACCOUNTS) are verified emails or exact Auth0 user IDs ("auth0|...") that
	// receive the synthetic demo profile on first sign-in instead of an empty one.
	DemoEmails []string
	// AdminAccounts (ADMIN_ACCOUNTS) may change the AI provider settings: verified emails or
	// exact Auth0 user IDs. In local development (no identity provider) everyone is an admin.
	AdminAccounts []string
	// SettingsKey encrypts provider API keys stored in the database. It comes from
	// SETTINGS_ENCRYPTION_KEY, or SESSION_SECRET when unset.
	SettingsKey []byte
	LogLevel    string
	// Per-minute request budgets: sign-in starts per client IP, LLM-backed calls per user.
	LoginRatePerMinute, LLMRatePerMinute int
}

// AuthConfig holds the identity provider settings.
type AuthConfig struct {
	Mode         string
	Domain       string
	ClientID     string
	ClientSecret string
	CallbackPath string
	LogoutURL    string
	Scopes       []string
}

// IssuerURL is the OIDC issuer for the Auth0 tenant.
func (a AuthConfig) IssuerURL() string { return "https://" + a.Domain + "/" }

// SessionConfig controls the server-side session cookie.
type SessionConfig struct {
	Secure      bool
	SameSite    string
	IdleTimeout time.Duration
	MaxLifetime time.Duration
}

// Production reports whether APP_ENV=production.
func (c Config) Production() bool { return c.Env == EnvProduction }

// OriginAllowed reports whether origin (scheme://host) may serve the application.
func (c Config) OriginAllowed(origin string) bool {
	for _, o := range c.AllowedOrigins {
		if strings.EqualFold(o, origin) {
			return true
		}
	}
	return false
}

// CanonicalOrigin returns the configured canonical origin.
func (c Config) CanonicalOrigin() string { return originOf(c.BaseURL) }

// LLMConfig describes the optional external LLM provider.
type LLMConfig struct {
	Provider string
	BaseURL  string
	APIKey   string
	Model    string
	// FallbackModels (LLM_FALLBACK_MODELS) are tried when Model is overloaded or unreachable.
	FallbackModels []string
	Timeout        time.Duration
	MaxRetries     int
}

// Enabled reports whether an external provider is configured.
func (c LLMConfig) Enabled() bool {
	return c.Provider == ProviderOpenAICompatible && c.BaseURL != "" && c.Model != ""
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return LoadFrom(os.Getenv)
}

// LoadFrom reads configuration using the supplied lookup function.
func LoadFrom(getenv func(string) string) (Config, error) {
	cfg := Config{
		Env:         strings.ToLower(valueOr(getenv("APP_ENV"), EnvDevelopment)),
		HTTPAddr:    valueOr(getenv("HTTP_ADDR"), ":8080"),
		DatabaseURL: valueOr(getenv("DATABASE_URL"), "postgres://skillpilot:skillpilot@localhost:5433/skillpilot?sslmode=disable"),
		LLM: LLMConfig{
			Provider: strings.ToLower(valueOr(getenv("LLM_PROVIDER"), ProviderNone)),
			BaseURL:  strings.TrimRight(getenv("LLM_BASE_URL"), "/"),
			APIKey:   getenv("LLM_API_KEY"),
			Model:    getenv("LLM_MODEL"),
		},
	}

	var errs []error
	timeout, err := intOr(getenv("LLM_TIMEOUT_SECONDS"), 30)
	if err != nil || timeout <= 0 || timeout > 300 {
		errs = append(errs, fmt.Errorf("LLM_TIMEOUT_SECONDS must be between 1 and 300"))
	}
	cfg.LLM.Timeout = time.Duration(timeout) * time.Second

	retries, err := intOr(getenv("LLM_MAX_RETRIES"), 2)
	if err != nil || retries < 0 || retries > 5 {
		errs = append(errs, fmt.Errorf("LLM_MAX_RETRIES must be between 0 and 5"))
	}
	cfg.LLM.MaxRetries = retries
	for _, m := range splitList(getenv("LLM_FALLBACK_MODELS")) {
		if m != cfg.LLM.Model && len(cfg.LLM.FallbackModels) < 3 {
			cfg.LLM.FallbackModels = append(cfg.LLM.FallbackModels, m)
		}
	}

	maxTools, err := intOr(getenv("AGENT_MAX_TOOL_CALLS"), 4)
	if err != nil || maxTools < 1 || maxTools > 10 {
		errs = append(errs, fmt.Errorf("AGENT_MAX_TOOL_CALLS must be between 1 and 10"))
	}
	cfg.AgentMaxToolCalls = maxTools

	switch cfg.LLM.Provider {
	case ProviderNone:
	case ProviderOpenAICompatible:
		if cfg.LLM.BaseURL == "" || cfg.LLM.Model == "" {
			errs = append(errs, fmt.Errorf("LLM_PROVIDER=%s requires LLM_BASE_URL and LLM_MODEL", ProviderOpenAICompatible))
		}
	default:
		errs = append(errs, fmt.Errorf("unsupported LLM_PROVIDER %q (use %q or %q)", cfg.LLM.Provider, ProviderOpenAICompatible, ProviderNone))
	}

	if cfg.Env != EnvDevelopment && cfg.Env != EnvProduction {
		errs = append(errs, fmt.Errorf("APP_ENV must be %q or %q", EnvDevelopment, EnvProduction))
	}
	prod := cfg.Env == EnvProduction

	if secret := strings.TrimSpace(getenv("SESSION_SECRET")); secret != "" {
		minLen := 16
		if prod {
			minLen = 32
		}
		if len(secret) < minLen {
			errs = append(errs, fmt.Errorf("SESSION_SECRET must be at least %d characters", minLen))
		}
		cfg.SessionSecret = []byte(secret)
	} else if prod {
		errs = append(errs, fmt.Errorf("SESSION_SECRET is required in production"))
	} else {
		cfg.SessionSecret = make([]byte, 32)
		if _, err := rand.Read(cfg.SessionSecret); err != nil {
			errs = append(errs, fmt.Errorf("generate session secret: %w", err))
		}
		cfg.EphemeralSecret = true
	}

	errs = append(errs, cfg.loadOrigins(getenv, prod)...)
	errs = append(errs, cfg.loadAuth(getenv, prod)...)
	errs = append(errs, cfg.loadSession(getenv, prod)...)

	for _, e := range splitList(getenv("ADMIN_ACCOUNTS")) {
		cfg.AdminAccounts = append(cfg.AdminAccounts, strings.ToLower(e))
	}
	if k := strings.TrimSpace(getenv("SETTINGS_ENCRYPTION_KEY")); k != "" {
		if len(k) < 32 {
			errs = append(errs, fmt.Errorf("SETTINGS_ENCRYPTION_KEY must be at least 32 characters"))
		}
		cfg.SettingsKey = []byte(k)
	} else {
		cfg.SettingsKey = cfg.SessionSecret
	}
	for _, e := range splitList(valueOr(getenv("DEMO_ACCOUNTS"), getenv("DEMO_ACCOUNT_EMAILS"))) {
		cfg.DemoEmails = append(cfg.DemoEmails, strings.ToLower(e))
	}
	for _, rl := range []struct {
		key string
		def int
		dst *int
	}{{"RATE_LIMIT_LOGIN_PER_MINUTE", 20, &cfg.LoginRatePerMinute}, {"RATE_LIMIT_LLM_PER_MINUTE", 12, &cfg.LLMRatePerMinute}} {
		n, err := intOr(getenv(rl.key), rl.def)
		if err != nil || n < 1 || n > 10000 {
			errs = append(errs, fmt.Errorf("%s must be between 1 and 10000", rl.key))
		}
		*rl.dst = n
	}
	cfg.LogLevel = strings.ToLower(valueOr(getenv("LOG_LEVEL"), map[bool]string{true: "info", false: "debug"}[prod]))
	switch cfg.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("LOG_LEVEL must be debug, info, warn or error"))
	}

	return cfg, errors.Join(errs...)
}

func (cfg *Config) loadOrigins(getenv func(string) string, prod bool) []error {
	var errs []error
	raw := strings.TrimSpace(getenv("APP_BASE_URL"))
	if raw == "" {
		if prod {
			errs = append(errs, fmt.Errorf("APP_BASE_URL is required in production"))
		}
		raw = "http://localhost:8080"
	}
	base, err := parseOrigin(raw)
	if err != nil {
		errs = append(errs, fmt.Errorf("APP_BASE_URL: %w", err))
		base, _ = url.Parse("http://localhost:8080")
	} else if prod && base.Scheme != "https" {
		errs = append(errs, fmt.Errorf("APP_BASE_URL must use https in production"))
	}
	cfg.BaseURL = base
	cfg.AllowedOrigins = []string{originOf(base)}
	for _, o := range splitList(getenv("APP_ALLOWED_ORIGINS")) {
		u, err := parseOrigin(o)
		if err != nil {
			errs = append(errs, fmt.Errorf("APP_ALLOWED_ORIGINS %q: %w", o, err))
			continue
		}
		if prod && u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
			errs = append(errs, fmt.Errorf("APP_ALLOWED_ORIGINS %q: only https or loopback origins are allowed in production", o))
			continue
		}
		if !cfg.OriginAllowed(originOf(u)) {
			cfg.AllowedOrigins = append(cfg.AllowedOrigins, originOf(u))
		}
	}

	for _, p := range splitList(getenv("TRUSTED_PROXIES")) {
		prefix, err := netip.ParsePrefix(p)
		if err != nil {
			addr, aerr := netip.ParseAddr(p)
			if aerr != nil {
				errs = append(errs, fmt.Errorf("TRUSTED_PROXIES %q: not an IP or CIDR", p))
				continue
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		cfg.TrustedProxies = append(cfg.TrustedProxies, prefix.Masked())
	}
	return errs
}

func (cfg *Config) loadAuth(getenv func(string) string, prod bool) []error {
	var errs []error
	a := AuthConfig{
		Domain:       strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(getenv("AUTH0_DOMAIN")), "https://"), "/"),
		ClientID:     strings.TrimSpace(getenv("AUTH0_CLIENT_ID")),
		ClientSecret: strings.TrimSpace(getenv("AUTH0_CLIENT_SECRET")),
		CallbackPath: "/callback",
		Scopes:       strings.Fields(valueOr(getenv("AUTH0_SCOPES"), "openid profile email")),
	}
	if a.Domain == "" {
		a.Mode = AuthLocal
		if prod {
			errs = append(errs, fmt.Errorf("AUTH0_DOMAIN is required in production (local sign-in is development-only)"))
		}
		cfg.Auth = a
		return errs
	}
	a.Mode = AuthAuth0
	if a.ClientID == "" || a.ClientSecret == "" {
		errs = append(errs, fmt.Errorf("AUTH0_CLIENT_ID and AUTH0_CLIENT_SECRET are required when AUTH0_DOMAIN is set"))
	}
	hasOpenID := false
	for _, sc := range a.Scopes {
		hasOpenID = hasOpenID || sc == "openid"
	}
	if !hasOpenID {
		errs = append(errs, fmt.Errorf("AUTH0_SCOPES must include openid"))
	}
	// The callback must live on an allowed origin; only its path is reused for the other origins.
	if cb := strings.TrimSpace(getenv("AUTH0_CALLBACK_URL")); cb != "" {
		u, err := url.Parse(cb)
		switch {
		case err != nil || u.Host == "" || u.Path == "":
			errs = append(errs, fmt.Errorf("AUTH0_CALLBACK_URL must be an absolute URL with a path"))
		case !cfg.OriginAllowed(originOf(u)):
			errs = append(errs, fmt.Errorf("AUTH0_CALLBACK_URL must be on APP_BASE_URL or APP_ALLOWED_ORIGINS"))
		default:
			a.CallbackPath = u.Path
		}
	}
	if lo := strings.TrimSpace(getenv("AUTH0_LOGOUT_URL")); lo != "" {
		u, err := url.Parse(lo)
		if err != nil || u.Host == "" || !cfg.OriginAllowed(originOf(u)) {
			errs = append(errs, fmt.Errorf("AUTH0_LOGOUT_URL must be an absolute URL on an allowed origin"))
		} else {
			a.LogoutURL = u.String()
		}
	}
	cfg.Auth = a
	return errs
}

func (cfg *Config) loadSession(getenv func(string) string, prod bool) []error {
	var errs []error
	sc := SessionConfig{Secure: prod, SameSite: "lax"}
	secureRaw := valueOr(getenv("AUTH0_COOKIE_SECURE"), getenv("COOKIE_SECURE"))
	if secureRaw != "" {
		v, err := strconv.ParseBool(secureRaw)
		if err != nil {
			errs = append(errs, fmt.Errorf("AUTH0_COOKIE_SECURE must be true or false"))
		}
		sc.Secure = v
	}
	if prod && !sc.Secure {
		errs = append(errs, fmt.Errorf("cookies must be Secure in production (AUTH0_COOKIE_SECURE=true)"))
	}
	if v := getenv("AUTH0_COOKIE_HTTP_ONLY"); v != "" && strings.ToLower(strings.TrimSpace(v)) != "true" {
		errs = append(errs, fmt.Errorf("AUTH0_COOKIE_HTTP_ONLY cannot be disabled: session cookies are always HttpOnly"))
	}
	sc.SameSite = strings.ToLower(valueOr(getenv("AUTH0_COOKIE_SAME_SITE"), "lax"))
	if sc.SameSite != "lax" && sc.SameSite != "strict" {
		errs = append(errs, fmt.Errorf("AUTH0_COOKIE_SAME_SITE must be lax or strict"))
	}
	idle, err := intOr(getenv("SESSION_IDLE_HOURS"), 24)
	if err != nil || idle < 1 || idle > 24*30 {
		errs = append(errs, fmt.Errorf("SESSION_IDLE_HOURS must be between 1 and 720"))
	}
	maxLife, err := intOr(getenv("SESSION_MAX_HOURS"), 24*7)
	if err != nil || maxLife < idle || maxLife > 24*90 {
		errs = append(errs, fmt.Errorf("SESSION_MAX_HOURS must be between SESSION_IDLE_HOURS and 2160"))
	}
	sc.IdleTimeout = time.Duration(idle) * time.Hour
	sc.MaxLifetime = time.Duration(maxLife) * time.Hour
	cfg.Session = sc
	return errs
}

func parseOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("must be an absolute http(s) origin such as https://example.com")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, fmt.Errorf("must be an origin without path, query or credentials")
	}
	return &url.URL{Scheme: u.Scheme, Host: strings.ToLower(u.Host)}, nil
}

func originOf(u *url.URL) string { return u.Scheme + "://" + strings.ToLower(u.Host) }

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.IsLoopback()
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// LoadDotEnv sets variables from a simple KEY=VALUE file without overriding
// variables that are already present in the environment. A missing file is not an error.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if _, exists := os.LookupEnv(key); !exists {
			os.Setenv(key, value)
		}
	}
	return scanner.Err()
}

func valueOr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return strings.TrimSpace(v)
}

func intOr(v string, fallback int) (int, error) {
	if strings.TrimSpace(v) == "" {
		return fallback, nil
	}
	return strconv.Atoi(strings.TrimSpace(v))
}
