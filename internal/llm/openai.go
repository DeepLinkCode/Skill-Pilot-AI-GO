package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// OpenAIConfig configures an OpenAI-compatible /chat/completions endpoint.
type OpenAIConfig struct {
	BaseURL string // e.g. https://api.openai.com/v1
	APIKey  string // optional for local servers
	Model   string
	// FallbackModels are tried in order, on the same endpoint, when Model keeps failing with
	// a transient error (overload, 5xx, timeout, 429). They are never used for auth or bad requests.
	FallbackModels []string
	Timeout        time.Duration // per attempt
	MaxRetries     int
	HTTPClient     *http.Client
	// BaseBackoff is the first retry delay; it doubles per attempt (with jitter).
	BaseBackoff time.Duration
}

// OpenAI is an adapter for OpenAI-compatible chat-completions APIs
// (OpenAI, Azure-compatible gateways, Ollama, LM Studio, vLLM, OpenRouter, ...).
type OpenAI struct {
	cfg    OpenAIConfig
	client *http.Client
}

// NewOpenAI creates the adapter.
func NewOpenAI(cfg OpenAIConfig) *OpenAI {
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
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &OpenAI{cfg: cfg, client: c}
}

// Name returns a display name that never includes credentials.
func (o *OpenAI) Name() string { return "openai-compatible/" + o.cfg.Model }

type oaFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Arguments   string          `json:"arguments,omitempty"`
}

type oaToolCall struct {
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	Function oaFunction `json:"function"`
	// ExtraContent carries provider-specific data that must be echoed back (Gemini thought signatures).
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
}

type oaMessage struct {
	Role       string       `json:"role"`
	Content    *string      `json:"content"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
}

type oaTool struct {
	Type     string     `json:"type"`
	Function oaFunction `json:"function"`
}

type oaRequest struct {
	Model          string      `json:"model"`
	Messages       []oaMessage `json:"messages"`
	Tools          []oaTool    `json:"tools,omitempty"`
	Temperature    float64     `json:"temperature"`
	MaxTokens      int         `json:"max_tokens,omitempty"`
	ResponseFormat *struct {
		Type string `json:"type"`
	} `json:"response_format,omitempty"`
}

type oaResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   *string      `json:"content"`
			ToolCalls []oaToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func toWire(model string, req Request, jsonMode bool) oaRequest {
	out := oaRequest{Model: model, Temperature: req.Temperature, MaxTokens: req.MaxTokens}
	for _, m := range req.Messages {
		content := m.Content
		wm := oaMessage{Role: string(m.Role), Content: &content, ToolCallID: m.ToolCallID}
		if m.Role == RoleAssistant && len(m.ToolCalls) > 0 && content == "" {
			wm.Content = nil
		}
		for _, tc := range m.ToolCalls {
			wm.ToolCalls = append(wm.ToolCalls, oaToolCall{ID: tc.ID, Type: "function",
				Function: oaFunction{Name: tc.Name, Arguments: string(tc.Arguments)}, ExtraContent: tc.ProviderData})
		}
		out.Messages = append(out.Messages, wm)
	}
	for _, t := range req.Tools {
		out.Tools = append(out.Tools, oaTool{Type: "function", Function: oaFunction{Name: t.Name, Description: t.Description, Parameters: t.Parameters}})
	}
	if jsonMode {
		out.ResponseFormat = &struct {
			Type string `json:"type"`
		}{Type: "json_object"}
	}
	return out
}

// Generate sends the request to the primary model and, if it stays unavailable after its
// retries, to each fallback model in turn. Only transient failures move on to the next model.
func (o *OpenAI) Generate(ctx context.Context, req Request) (Response, error) {
	models := append([]string{o.cfg.Model}, o.cfg.FallbackModels...)
	var err error
	for i, model := range models {
		var resp Response
		resp, err = o.generate(ctx, model, req, o.cfg.MaxRetries)
		if err == nil {
			if resp.Model == "" {
				resp.Model = model
			}
			return resp, nil
		}
		var e *Error
		if !errors.As(err, &e) || !e.Transient() || ctx.Err() != nil || i == len(models)-1 {
			return Response{}, err
		}
		Progress(ctx, fmt.Sprintf("%s is %s; trying fallback model %s…", model, e.Kind, models[i+1]))
	}
	return Response{}, err
}

// generate calls one model, retrying transient failures with exponential backoff.
// Fallback models get a single retry so a full outage still ends within the agent budget.
func (o *OpenAI) generate(ctx context.Context, model string, req Request, retries int) (Response, error) {
	if model != o.cfg.Model {
		retries = min(retries, 1)
	}
	jsonMode := req.JSON
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			delay := o.backoff(attempt, lastErr)
			Progress(ctx, fmt.Sprintf("%s returned %s; retrying in %.1fs…", model, KindOf(lastErr), delay.Seconds()))
			select {
			case <-ctx.Done():
				return Response{}, &Error{Kind: KindTimeout, Message: "cancelled while waiting to retry", Err: ctx.Err()}
			case <-time.After(delay):
			}
		}
		started := time.Now()
		resp, err := o.once(ctx, model, req, jsonMode)
		TraceFrom(ctx).Add("attempt", model, started, err, fmt.Sprintf("attempt %d", attempt+1))
		if err == nil {
			return resp, nil
		}
		lastErr = err
		var e *Error
		if !errors.As(err, &e) {
			return Response{}, err
		}
		// Some compatible servers reject response_format; retry once without it.
		if e.Kind == KindBadRequest && jsonMode && strings.Contains(strings.ToLower(e.Message), "response_format") {
			jsonMode = false
			attempt--
			continue
		}
		if !e.Transient() || ctx.Err() != nil {
			return Response{}, err
		}
	}
	return Response{}, lastErr
}

func (o *OpenAI) backoff(attempt int, last error) time.Duration {
	var e *Error
	if errors.As(last, &e) && e.Kind == KindRateLimited {
		if ra, ok := e.Err.(retryAfter); ok && ra > 0 {
			return min(time.Duration(ra), 10*time.Second)
		}
	}
	d := o.cfg.BaseBackoff << (attempt - 1)
	return d/2 + rand.N(d/2+1)
}

type retryAfter time.Duration

func (r retryAfter) Error() string { return "retry after " + time.Duration(r).String() }

func (o *OpenAI) once(ctx context.Context, model string, req Request, jsonMode bool) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, o.cfg.Timeout)
	defer cancel()

	body, err := json.Marshal(toWire(model, req, jsonMode))
	if err != nil {
		return Response{}, &Error{Kind: KindBadRequest, Message: "encode request", Err: err}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.cfg.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Response{}, &Error{Kind: KindBadRequest, Message: "build request", Err: err}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if o.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	}

	res, err := o.client.Do(httpReq)
	if err != nil {
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			return Response{}, &Error{Kind: KindTimeout, Message: fmt.Sprintf("no response within %s", o.cfg.Timeout), Err: err}
		}
		if errors.Is(err, context.Canceled) {
			return Response{}, &Error{Kind: KindTimeout, Message: "request cancelled", Err: err}
		}
		return Response{}, &Error{Kind: KindUnavailable, Message: "connection failed", Err: err}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil {
		return Response{}, &Error{Kind: KindUnavailable, Message: "read response", Err: err}
	}

	if res.StatusCode >= 400 {
		msg := providerMessage(raw)
		e := &Error{Status: res.StatusCode, Message: msg}
		switch {
		case res.StatusCode == http.StatusTooManyRequests:
			e.Kind = KindRateLimited
			if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil {
				e.Err = retryAfter(time.Duration(s) * time.Second)
			}
		case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
			e.Kind = KindAuth
		case res.StatusCode == http.StatusRequestTimeout || res.StatusCode == http.StatusGatewayTimeout:
			e.Kind = KindTimeout
		case res.StatusCode >= 500:
			e.Kind = KindUnavailable
		default:
			e.Kind = KindBadRequest
		}
		return Response{}, e
	}

	var wire oaResponse
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Response{}, &Error{Kind: KindInvalidOutput, Message: "response is not valid JSON", Err: err}
	}
	if wire.Error != nil {
		return Response{}, &Error{Kind: KindUnavailable, Message: wire.Error.Message}
	}
	if len(wire.Choices) == 0 {
		return Response{}, &Error{Kind: KindInvalidOutput, Message: "response has no choices"}
	}
	msg := wire.Choices[0].Message
	out := Response{Model: wire.Model}
	if msg.Content != nil {
		out.Content = *msg.Content
	}
	for _, tc := range msg.ToolCalls {
		args := json.RawMessage(tc.Function.Arguments)
		if strings.TrimSpace(tc.Function.Arguments) == "" {
			args = json.RawMessage("{}")
		}
		out.ToolCalls = append(out.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: args, ProviderData: tc.ExtraContent})
	}
	if out.Content == "" && len(out.ToolCalls) == 0 {
		return Response{}, &Error{Kind: KindInvalidOutput, Message: "empty response"}
	}
	return out, nil
}

// providerMessage extracts an error message without echoing large or sensitive bodies.
func providerMessage(raw []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	msg := ""
	if json.Unmarshal(raw, &e) == nil {
		msg = cmpOr(e.Error.Message, e.Message)
	}
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
	}
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return msg
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
