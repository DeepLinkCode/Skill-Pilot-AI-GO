// Package llm defines a provider-independent chat interface with tool calling,
// an OpenAI-compatible HTTP adapter and a deterministic scripted provider for tests.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Role of a chat message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is one chat turn.
type Message struct {
	Role       Role
	Content    string
	ToolCalls  []ToolCall // assistant messages requesting tools
	ToolCallID string     // tool result messages
}

// ToolCall is a model request to execute a tool.
type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
	// ProviderData is opaque per-call metadata that some providers require to be sent back
	// unchanged with the conversation (e.g. Gemini's thought_signature in extra_content).
	// It is never shown to users, logged or persisted.
	ProviderData json.RawMessage `json:"-"`
}

// ToolSpec declares a tool to the model.
type ToolSpec struct {
	Name        string
	Description string
	Parameters  json.RawMessage // JSON Schema object
}

// Request is a provider-independent generation request.
type Request struct {
	Messages []Message
	Tools    []ToolSpec
	// JSON asks the provider for a JSON object response when supported.
	JSON        bool
	Temperature float64
	MaxTokens   int
}

// Response is the provider's reply.
type Response struct {
	Content   string
	ToolCalls []ToolCall
	Model     string
}

// Provider generates chat completions.
type Provider interface {
	Generate(ctx context.Context, req Request) (Response, error)
	// Name identifies the provider and model for display and logs (never secrets).
	Name() string
}

// Kind classifies a provider failure.
type Kind string

const (
	KindTimeout       Kind = "timeout"
	KindRateLimited   Kind = "rate_limited"
	KindUnavailable   Kind = "unavailable"
	KindAuth          Kind = "auth"
	KindBadRequest    Kind = "bad_request"
	KindInvalidOutput Kind = "invalid_output"
	KindDisabled      Kind = "disabled"
)

// Error is a classified provider error.
type Error struct {
	Kind    Kind
	Status  int
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("llm %s (HTTP %d): %s", e.Kind, e.Status, e.Message)
	}
	return fmt.Sprintf("llm %s: %s", e.Kind, e.Message)
}

func (e *Error) Unwrap() error { return e.Err }

// Transient reports whether retrying may succeed.
func (e *Error) Transient() bool {
	return e.Kind == KindTimeout || e.Kind == KindRateLimited || e.Kind == KindUnavailable
}

// KindOf returns the classified kind of err, or "" if err is not an *Error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return KindTimeout
	}
	return ""
}

// UserMessage turns an error into a short, safe explanation for end users.
func UserMessage(err error) string {
	switch KindOf(err) {
	case KindTimeout:
		return "The AI provider did not respond in time."
	case KindRateLimited:
		return "The AI provider is rate-limiting requests."
	case KindUnavailable:
		return "The AI provider is unavailable."
	case KindAuth:
		return "The AI provider rejected the configured credentials."
	case KindBadRequest:
		return "The AI provider rejected the request."
	case KindInvalidOutput:
		return "The AI provider returned output that failed validation."
	case KindDisabled:
		return "No AI provider is configured."
	}
	return "The AI provider failed."
}

// Disabled is the provider used when no LLM is configured. It always fails with KindDisabled.
type Disabled struct{}

func (Disabled) Generate(context.Context, Request) (Response, error) {
	return Response{}, &Error{Kind: KindDisabled, Message: "LLM_PROVIDER is none"}
}

func (Disabled) Name() string { return "none" }

// Failing always returns the configured error kind. It backs the "simulate outage" demo switch.
type Failing struct{ Kind Kind }

func (f Failing) Generate(ctx context.Context, _ Request) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	return Response{}, &Error{Kind: f.Kind, Status: 503, Message: "simulated outage"}
}

func (f Failing) Name() string { return "simulated-outage" }
