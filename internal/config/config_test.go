package config

import (
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaultsToNoProvider(t *testing.T) {
	cfg, err := LoadFrom(env(nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.LLM.Enabled() {
		t.Fatal("LLM must be disabled without configuration")
	}
	if !cfg.EphemeralSecret || len(cfg.SessionSecret) != 32 {
		t.Fatal("expected generated ephemeral session secret")
	}
	if cfg.LLM.Timeout != 30*time.Second || cfg.AgentMaxToolCalls != 4 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadOpenAICompatible(t *testing.T) {
	cfg, err := LoadFrom(env(map[string]string{
		"LLM_PROVIDER":        "openai-compatible",
		"LLM_BASE_URL":        "https://example.test/v1/",
		"LLM_MODEL":           "some-model",
		"LLM_TIMEOUT_SECONDS": "5",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.LLM.Enabled() || cfg.LLM.BaseURL != "https://example.test/v1" || cfg.LLM.Timeout != 5*time.Second {
		t.Fatalf("unexpected llm config: %+v", cfg.LLM)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	cases := map[string]map[string]string{
		"unknown provider": {"LLM_PROVIDER": "magic"},
		"missing model":    {"LLM_PROVIDER": "openai-compatible", "LLM_BASE_URL": "http://x"},
		"bad timeout":      {"LLM_TIMEOUT_SECONDS": "0"},
		"short secret":     {"SESSION_SECRET": "short"},
		"too many tools":   {"AGENT_MAX_TOOL_CALLS": "99"},
	}
	for name, vars := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadFrom(env(vars)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func prodEnv(over map[string]string) map[string]string {
	m := map[string]string{
		"APP_ENV": "production", "APP_BASE_URL": "https://skillpilot.example.com/",
		"SESSION_SECRET": "0123456789abcdef0123456789abcdef01", "AUTH0_DOMAIN": "tenant.us.auth0.com",
		"AUTH0_CLIENT_ID": "cid", "AUTH0_CLIENT_SECRET": "secret",
		"AUTH0_CALLBACK_URL": "https://skillpilot.example.com/callback", "AUTH0_LOGOUT_URL": "https://skillpilot.example.com/",
		"APP_ALLOWED_ORIGINS": "http://localhost:8080", "TRUSTED_PROXIES": "100.94.122.75, 10.0.0.0/8",
	}
	for k, v := range over {
		m[k] = v
	}
	return m
}

func TestLoadProduction(t *testing.T) {
	cfg, err := LoadFrom(env(prodEnv(nil)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.Production() || cfg.Auth.Mode != AuthAuth0 || !cfg.Session.Secure || cfg.CanonicalOrigin() != "https://skillpilot.example.com" {
		t.Fatalf("unexpected production config: %+v", cfg)
	}
	if !cfg.OriginAllowed("http://localhost:8080") || cfg.OriginAllowed("http://skillpilot.example.com") || len(cfg.TrustedProxies) != 2 {
		t.Fatalf("origins/proxies: %v %v", cfg.AllowedOrigins, cfg.TrustedProxies)
	}
	if cfg.Auth.IssuerURL() != "https://tenant.us.auth0.com/" || cfg.Auth.CallbackPath != "/callback" || cfg.LogLevel != "info" {
		t.Fatalf("auth: %+v", cfg.Auth)
	}
}

func TestProductionRejectsInsecureSettings(t *testing.T) {
	cases := map[string]map[string]string{
		"no session secret":     {"SESSION_SECRET": ""},
		"short session secret":  {"SESSION_SECRET": "only-twenty-chars-xx"},
		"no auth0":              {"AUTH0_DOMAIN": ""},
		"no client secret":      {"AUTH0_CLIENT_SECRET": ""},
		"http base url":         {"APP_BASE_URL": "http://skillpilot.example.com"},
		"missing base url":      {"APP_BASE_URL": ""},
		"insecure cookies":      {"AUTH0_COOKIE_SECURE": "false"},
		"http-only disabled":    {"AUTH0_COOKIE_HTTP_ONLY": "false"},
		"samesite none":         {"AUTH0_COOKIE_SAME_SITE": "none"},
		"foreign callback":      {"AUTH0_CALLBACK_URL": "https://evil.example/callback"},
		"foreign logout":        {"AUTH0_LOGOUT_URL": "https://evil.example/"},
		"public http origin":    {"APP_ALLOWED_ORIGINS": "http://skillpilot.example.com"},
		"bad proxy":             {"TRUSTED_PROXIES": "not-an-ip"},
		"base url with path":    {"APP_BASE_URL": "https://skillpilot.example.com/app"},
		"scopes without openid": {"AUTH0_SCOPES": "profile email"},
		"unknown environment":   {"APP_ENV": "staging"},
	}
	for name, over := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadFrom(env(prodEnv(over))); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestDevelopmentAllowsLocalAuth(t *testing.T) {
	cfg, err := LoadFrom(env(map[string]string{"TRUSTED_PROXIES": "127.0.0.1"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Production() || cfg.Auth.Mode != AuthLocal || cfg.Session.Secure || cfg.CanonicalOrigin() != "http://localhost:8080" {
		t.Fatalf("unexpected dev config: %+v", cfg)
	}
}
