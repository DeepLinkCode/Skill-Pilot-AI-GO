package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// AnthropicConfig configures a native Anthropic Messages API endpoint (api.anthropic.com or a
// compatible gateway).
type AnthropicConfig struct {
	BaseURL     string // e.g. https://api.anthropic.com/v1
	APIKey      string
	Model       string
	Timeout     time.Duration // per attempt
	MaxRetries  int
	HTTPClient  *http.Client
	BaseBackoff time.Duration
}

// Anthropic is an adapter for the Anthropic Messages API with tool use.
type Anthropic struct {
	cfg    AnthropicConfig
	client *http.Client
}

// AnthropicVersion is the API version header sent with every request.
const AnthropicVersion = "2023-06-01"

// NewAnthropic creates the adapter.
func NewAnthropic(cfg AnthropicConfig) *Anthropic {
	c := cfg.HTTPClient
	if c == nil {
		c = &http.Client{}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = 500 * time.Millisecond
	}
	cfg.BaseURL = strings.TrimRight(cmpOr(cfg.BaseURL, "https://api.anthropic.com/v1"), "/")
	return &Anthropic{cfg: cfg, client: c}
}

// Name returns a display name that never includes credentials.
func (a *Anthropic) Name() string { return "anthropic/" + a.cfg.Model }

type anContent struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
}

type anMessage struct {
	Role    string      `json:"role"`
	Content []anContent `json:"content"`
}

type anTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anRequest struct {
	Model       string      `json:"model"`
	System      string      `json:"system,omitempty"`
	Messages    []anMessage `json:"messages"`
	Tools       []anTool    `json:"tools,omitempty"`
	MaxTokens   int         `json:"max_tokens"`
	Temperature *float64    `json:"temperature,omitempty"`
}

type anResponse struct {
	Model      string      `json:"model"`
	Content    []anContent `json:"content"`
	StopReason string      `json:"stop_reason"`
	Error      *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// toAnthropic maps the provider-independent request. System messages are concatenated into
// the top-level system field; consecutive tool results are merged into one user turn, as the
// API requires alternating roles.
func toAnthropic(model string, req Request) anRequest {
	out := anRequest{Model: model, MaxTokens: req.MaxTokens}
	if out.MaxTokens <= 0 {
		out.MaxTokens = 1024
	}
	if req.Temperature > 0 {
		t := req.Temperature
		out.Temperature = &t
	}
	var system []string
	add := func(role string, c anContent) {
		if n := len(out.Messages); n > 0 && out.Messages[n-1].Role == role {
			out.Messages[n-1].Content = append(out.Messages[n-1].Content, c)
			return
		}
		out.Messages = append(out.Messages, anMessage{Role: role, Content: []anContent{c}})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleSystem:
			system = append(system, m.Content)
		case RoleUser:
			add("user", anContent{Type: "text", Text: m.Content})
		case RoleAssistant:
			if strings.TrimSpace(m.Content) != "" {
				add("assistant", anContent{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				input := tc.Arguments
				if !json.Valid(input) || len(bytes.TrimSpace(input)) == 0 {
					input = json.RawMessage("{}")
				}
				add("assistant", anContent{Type: "tool_use", ID: tc.ID, Name: tc.Name, Input: input})
			}
		case RoleTool:
			add("user", anContent{Type: "tool_result", ToolUseID: m.ToolCallID, Content: m.Content})
		}
	}
	if req.JSON {
		system = append(system, "Reply with a single JSON object only, no prose and no code fences.")
	}
	out.System = strings.Join(system, "\n\n")
	for _, t := range req.Tools {
		schema := t.Parameters
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out.Tools = append(out.Tools, anTool{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	return out
}

// Generate calls the model, retrying transient failures with exponential backoff.
func (a *Anthropic) Generate(ctx context.Context, req Request) (Response, error) {
	var lastErr error
	for attempt := 0; attempt <= a.cfg.MaxRetries; attempt++ {
		if attempt > 0 {
			delay := backoffDelay(a.cfg.BaseBackoff, attempt, lastErr)
			Progress(ctx, fmt.Sprintf("%s returned %s; retrying in %.1fs…", a.cfg.Model, KindOf(lastErr), delay.Seconds()))
			select {
			case <-ctx.Done():
				return Response{}, &Error{Kind: KindTimeout, Message: "cancelled while waiting to retry", Err: ctx.Err()}
			case <-time.After(delay):
			}
		}
		started := time.Now()
		resp, err := a.once(ctx, req)
		TraceFrom(ctx).Add("attempt", a.cfg.Model, started, err, fmt.Sprintf("attempt %d", attempt+1))
		if err == nil {
			return resp, nil
		}
		lastErr = err
		var e *Error
		if !errors.As(err, &e) || !e.Transient() || ctx.Err() != nil {
			return Response{}, err
		}
	}
	return Response{}, lastErr
}

func (a *Anthropic) once(ctx context.Context, req Request) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()
	body, err := json.Marshal(toAnthropic(a.cfg.Model, req))
	if err != nil {
		return Response{}, &Error{Kind: KindBadRequest, Message: "encode request", Err: err}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.BaseURL+"/messages", bytes.NewReader(body))
	if err != nil {
		return Response{}, &Error{Kind: KindBadRequest, Message: "build request", Err: err}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("anthropic-version", AnthropicVersion)
	if a.cfg.APIKey != "" {
		httpReq.Header.Set("x-api-key", a.cfg.APIKey)
	}
	res, err := a.client.Do(httpReq)
	if err != nil {
		return Response{}, transportError(err, a.cfg.Timeout)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil {
		return Response{}, &Error{Kind: KindUnavailable, Message: "read response", Err: err}
	}
	if res.StatusCode >= 400 {
		e := statusError(res.StatusCode, providerMessage(raw), res.Header.Get("Retry-After"))
		if res.StatusCode == 529 { // Anthropic "overloaded"
			e.Kind = KindUnavailable
		}
		return Response{}, e
	}
	var wire anResponse
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Response{}, &Error{Kind: KindInvalidOutput, Message: "response is not valid JSON", Err: err}
	}
	if wire.Error != nil {
		return Response{}, &Error{Kind: KindUnavailable, Message: wire.Error.Message}
	}
	out := Response{Model: wire.Model}
	var text []string
	for _, c := range wire.Content {
		switch c.Type {
		case "text":
			text = append(text, c.Text)
		case "tool_use":
			args := c.Input
			if len(bytes.TrimSpace(args)) == 0 {
				args = json.RawMessage("{}")
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{ID: c.ID, Name: c.Name, Arguments: args})
		}
	}
	out.Content = strings.Join(text, "")
	if strings.TrimSpace(out.Content) == "" && len(out.ToolCalls) == 0 {
		return Response{}, &Error{Kind: KindInvalidOutput, Message: "empty response (stop_reason " + wire.StopReason + ")"}
	}
	return out, nil
}

// transportError classifies a failed HTTP round trip.
func transportError(err error, timeout time.Duration) *Error {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return &Error{Kind: KindTimeout, Message: fmt.Sprintf("no response within %s", timeout), Err: err}
	case errors.Is(err, context.Canceled):
		return &Error{Kind: KindTimeout, Message: "request cancelled", Err: err}
	}
	return &Error{Kind: KindUnavailable, Message: "connection failed", Err: err}
}

// statusError classifies an HTTP error status the same way for every adapter.
func statusError(status int, msg, retryAfterHeader string) *Error {
	e := &Error{Status: status, Message: msg}
	switch {
	case status == http.StatusTooManyRequests:
		e.Kind = KindRateLimited
		if s, err := strconv.Atoi(retryAfterHeader); err == nil {
			e.Err = retryAfter(time.Duration(s) * time.Second)
		}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		e.Kind = KindAuth
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout:
		e.Kind = KindTimeout
	case status >= 500:
		e.Kind = KindUnavailable
	default:
		e.Kind = KindBadRequest
	}
	return e
}
