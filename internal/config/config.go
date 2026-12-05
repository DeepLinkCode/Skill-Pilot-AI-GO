// Package config loads runtime configuration from environment variables.
package config

import (
	"bufio"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Provider names accepted in LLM_PROVIDER.
const (
	ProviderNone             = "none"
	ProviderOpenAICompatible = "openai-compatible"
)

// Config is the fully resolved application configuration.
type Config struct {
	HTTPAddr          string
	DatabaseURL       string
	SessionSecret     []byte
	EphemeralSecret   bool
	AgentMaxToolCalls int
	LLM               LLMConfig
}

// LLMConfig describes the optional external LLM provider.
type LLMConfig struct {
	Provider   string
	BaseURL    string
	APIKey     string
	Model      string
	Timeout    time.Duration
	MaxRetries int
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

	if secret := getenv("SESSION_SECRET"); secret != "" {
		if len(secret) < 16 {
			errs = append(errs, fmt.Errorf("SESSION_SECRET must be at least 16 characters"))
		}
		cfg.SessionSecret = []byte(secret)
	} else {
		cfg.SessionSecret = make([]byte, 32)
		if _, err := rand.Read(cfg.SessionSecret); err != nil {
			errs = append(errs, fmt.Errorf("generate session secret: %w", err))
		}
		cfg.EphemeralSecret = true
	}

	return cfg, errors.Join(errs...)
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
