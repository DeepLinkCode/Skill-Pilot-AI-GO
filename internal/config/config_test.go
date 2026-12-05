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
