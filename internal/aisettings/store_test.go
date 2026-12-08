package aisettings_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"skillpilot/internal/aisettings"
	"skillpilot/internal/llm"
	"skillpilot/internal/testdb"
)

func TestKeysAreEncryptedAndChainFallsBackAcrossProviders(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	secret := []byte("0123456789abcdef0123456789abcdef")

	var primaryCalls, backupCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer sk-primary-secret" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"fast-model"},{"id":"big-model"}]}`)
			return
		}
		w.WriteHeader(503)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		if r.Header.Get("x-api-key") != "ak-backup" {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, `{"model":"claude-test","content":[{"type":"text","text":"hello from backup"}]}`)
	}))
	defer backup.Close()

	envDefault := &llm.Scripted{}
	s, err := aisettings.NewStore(pool, secret, aisettings.Tuning{Timeout: 2 * time.Second, MaxRetries: 0}, envDefault)
	if err != nil {
		t.Fatal(err)
	}
	if s.Current(ctx) != llm.Provider(envDefault) || s.Configured(ctx) {
		t.Fatal("without a stored chain the env provider applies")
	}

	in := aisettings.ProviderInput{Name: "Gateway", API: llm.APIOpenAI, BaseURL: primary.URL + "/v1/", APIKey: "sk-primary-secret"}
	if err := in.Validate(false); err != nil {
		t.Fatal(err)
	}
	p1, err := s.SaveProvider(ctx, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	p2, _ := s.SaveProvider(ctx, 0, aisettings.ProviderInput{Name: "Claude", API: llm.APIAnthropic, BaseURL: backup.URL, APIKey: "ak-backup"})

	var raw []byte
	_ = pool.QueryRow(ctx, `SELECT key_cipher FROM ai_providers WHERE id = $1`, p1).Scan(&raw)
	if len(raw) == 0 || strings.Contains(string(raw), "sk-primary-secret") {
		t.Fatal("API keys must be stored encrypted")
	}
	list, _ := s.Providers(ctx)
	if len(list) != 2 || list[0].KeyHint != "••••cret" || !list[0].HasKey || list[0].BaseURL != primary.URL+"/v1" {
		t.Fatalf("providers: %+v", list)
	}

	models, err := s.Models(ctx, p1)
	if err != nil || len(models) != 2 || models[0].ID != "big-model" {
		t.Fatalf("models: %+v %v", models, err)
	}

	if err := s.SetChain(ctx, []aisettings.ChainItem{{ProviderID: p1, Model: "fast-model"}, {ProviderID: 0, Model: "skipped"}, {ProviderID: p2, Model: "claude-test"}}); err != nil {
		t.Fatal(err)
	}
	resp, err := s.Current(ctx).Generate(ctx, llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}})
	if err != nil || resp.Content != "hello from backup" || primaryCalls.Load() < 2 || backupCalls.Load() != 1 {
		t.Fatalf("cross-provider fallback: %+v %v (primary %d, backup %d)", resp, err, primaryCalls.Load(), backupCalls.Load())
	}

	// Updating without a key keeps it; a key row copied to another provider must not decrypt.
	if _, err := s.SaveProvider(ctx, p1, aisettings.ProviderInput{Name: "Gateway 2", API: llm.APIOpenAI, BaseURL: primary.URL + "/v1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Models(ctx, p1); err != nil {
		t.Fatalf("key must survive an update without a new key: %v", err)
	}
	_, _ = pool.Exec(ctx, `UPDATE ai_providers SET key_cipher = (SELECT key_cipher FROM ai_providers WHERE id = $1) WHERE id = $2`, p1, p2)
	if _, err := s.Models(ctx, p2); err == nil {
		t.Fatal("a ciphertext moved to another row must fail to decrypt")
	}
	other, _ := aisettings.NewStore(pool, []byte("another-secret-another-secret-xx"), aisettings.Tuning{}, envDefault)
	if _, err := other.Models(ctx, p1); err == nil {
		t.Fatal("a different server secret must not decrypt stored keys")
	}

	if err := s.DeleteProvider(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if chain, _ := s.Chain(ctx); len(chain) != 1 {
		t.Fatalf("deleting a provider removes its chain entries: %+v", chain)
	}
}

func TestProviderInputValidation(t *testing.T) {
	cases := []struct {
		in   aisettings.ProviderInput
		prod bool
		ok   bool
	}{
		{aisettings.ProviderInput{Name: "A", API: "openai", BaseURL: "https://api.x/v1"}, true, true},
		{aisettings.ProviderInput{Name: "A", API: "openai", BaseURL: "http://api.x/v1"}, true, false},
		{aisettings.ProviderInput{Name: "A", API: "openai", BaseURL: "http://localhost:11434/v1"}, true, true},
		{aisettings.ProviderInput{Name: "A", API: "gemini", BaseURL: "https://api.x/v1"}, false, false},
		{aisettings.ProviderInput{Name: "A", API: "openai", BaseURL: "https://u:p@api.x/v1"}, false, false},
		{aisettings.ProviderInput{Name: "A", API: "openai", BaseURL: "javascript:alert(1)"}, false, false},
		{aisettings.ProviderInput{Name: "", API: "openai", BaseURL: "https://api.x"}, false, false},
		{aisettings.ProviderInput{Name: "A", API: "openai", BaseURL: "https://api.x", APIKey: "a b"}, false, false},
	}
	for i, c := range cases {
		if err := c.in.Validate(c.prod); (err == nil) != c.ok {
			t.Errorf("case %d: %+v prod=%v: err=%v", i, c.in, c.prod, err)
		}
	}
}
