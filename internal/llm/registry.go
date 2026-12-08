package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// API kinds an endpoint can speak.
const (
	APIOpenAI    = "openai"
	APIAnthropic = "anthropic"
)

// Endpoint is one configured provider endpoint (credentials included; never log it).
type Endpoint struct {
	API     string // APIOpenAI or APIAnthropic
	BaseURL string
	APIKey  string
}

// ModelInfo describes a model an endpoint offers.
type ModelInfo struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Tools bool   `json:"tools"` // known to support tool calling (or unknown: true)
}

// ListModels asks the endpoint for its models (GET {base}/models), for both the OpenAI and
// Anthropic shapes. IDs are de-duplicated and sorted; "models/" prefixes (Gemini) are removed.
func ListModels(ctx context.Context, client *http.Client, ep Endpoint) ([]ModelInfo, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	u := strings.TrimRight(ep.BaseURL, "/") + "/models"
	if ep.API == APIAnthropic {
		u += "?limit=1000" // Anthropic pages at 20 by default; other APIs reject unknown parameters
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, &Error{Kind: KindBadRequest, Message: "invalid base URL", Err: err}
	}
	if ep.API == APIAnthropic {
		req.Header.Set("anthropic-version", AnthropicVersion)
		if ep.APIKey != "" {
			req.Header.Set("x-api-key", ep.APIKey)
		}
	} else if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, transportError(err, 20*time.Second)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, &Error{Kind: KindUnavailable, Message: "read response", Err: err}
	}
	if res.StatusCode >= 400 {
		return nil, statusError(res.StatusCode, providerMessage(raw), res.Header.Get("Retry-After"))
	}
	var wire struct {
		Data []struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			DisplayName  string `json:"display_name"`
			Capabilities *struct {
				ToolCalling *bool `json:"tool_calling"`
			} `json:"capabilities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, &Error{Kind: KindInvalidOutput, Message: "model list is not valid JSON", Err: err}
	}
	seen := map[string]bool{}
	var out []ModelInfo
	for _, m := range wire.Data {
		id := strings.TrimPrefix(strings.TrimSpace(m.ID), "models/")
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		tools := m.Capabilities == nil || m.Capabilities.ToolCalling == nil || *m.Capabilities.ToolCalling
		out = append(out, ModelInfo{ID: id, Name: cmpOr(m.DisplayName, m.Name), Tools: tools})
	}
	slices.SortFunc(out, func(a, b ModelInfo) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// Link is one model on one endpoint, a member of a fallback chain.
type Link struct {
	Label    string // provider name shown in traces, e.g. "Omniroute"
	Provider Provider
}

// Chain tries each link in order and moves on only for transient failures (overload, 5xx,
// timeout, 429) or a provider that is misconfigured (auth). Bad requests and invalid output stop
// the chain: they would fail the same way elsewhere and the caller falls back deterministically.
type Chain struct {
	Links []Link
}

// Name names the primary link.
func (c *Chain) Name() string {
	if len(c.Links) == 0 {
		return "none"
	}
	return c.Links[0].Provider.Name()
}

// Generate implements Provider.
func (c *Chain) Generate(ctx context.Context, req Request) (Response, error) {
	if len(c.Links) == 0 {
		return Response{}, &Error{Kind: KindDisabled, Message: "no provider configured"}
	}
	var err error
	for i, l := range c.Links {
		var resp Response
		resp, err = l.Provider.Generate(ctx, req)
		if err == nil {
			if resp.Model == "" {
				resp.Model = l.Provider.Name()
			}
			return resp, nil
		}
		var e *Error
		if !errors.As(err, &e) || ctx.Err() != nil || i == len(c.Links)-1 || !(e.Transient() || e.Kind == KindAuth) {
			return Response{}, err
		}
		next := c.Links[i+1]
		Progress(ctx, fmt.Sprintf("%s on %s failed (%s); falling back to %s on %s…", modelOf(l.Provider), l.Label, kindPhrase(e.Kind), modelOf(next.Provider), next.Label))
	}
	return Response{}, err
}

// kindPhrase is a short human description of an error kind for progress lines.
func kindPhrase(k Kind) string {
	switch k {
	case KindAuth:
		return "key or model rejected"
	case KindRateLimited:
		return "rate limited"
	case KindTimeout:
		return "timed out"
	}
	return "unavailable"
}

func modelOf(p Provider) string {
	n := p.Name()
	if i := strings.Index(n, "/"); i >= 0 {
		return n[i+1:]
	}
	return n
}
