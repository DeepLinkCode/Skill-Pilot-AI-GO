package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"skillpilot/internal/apperr"
	"skillpilot/internal/llm"
)

// ErrUnknownTool is returned when the model asks for a tool that is not registered.
var ErrUnknownTool = errors.New("unknown tool")

// ErrBadArguments wraps argument decoding or validation failures.
var ErrBadArguments = errors.New("invalid tool arguments")

// Validator is implemented by tool inputs that need checks beyond JSON decoding.
type Validator interface{ Validate() error }

// Tool is a registered, typed operation the agent may request.
type Tool struct {
	Spec llm.ToolSpec
	// Mutates marks tools with side effects; they are never re-run by the fallback.
	Mutates bool
	run     func(ctx context.Context, userID int64, args json.RawMessage) (any, error)
	// propose, if set, decides whether a call needs the user's approval before it runs.
	propose func(ctx context.Context, userID int64, args json.RawMessage) (Proposal, error)
}

// Proposal describes a model-requested change that waits for the user's approval.
type Proposal struct {
	Needed  bool
	Summary string // shown to the user next to Approve / Reject
}

// newTool adapts a typed function into a Tool. Arguments are decoded strictly
// (unknown fields are rejected) and validated before fn runs.
func newTool[In any, Out any](name, desc, schema string, mutates bool, fn func(context.Context, int64, In) (Out, error)) Tool {
	return Tool{
		Spec:    llm.ToolSpec{Name: name, Description: desc, Parameters: json.RawMessage(schema)},
		Mutates: mutates,
		run: func(ctx context.Context, userID int64, raw json.RawMessage) (any, error) {
			in, err := decode[In](raw)
			if err != nil {
				return nil, err
			}
			return fn(ctx, userID, in)
		},
	}
}

// confirmWhen makes t ask for the user's approval whenever fn says so. fn sees the same
// strictly decoded, validated input as the tool and should also check ownership, so a bad
// call fails at once instead of becoming a proposal.
func confirmWhen[In any](t Tool, fn func(context.Context, int64, In) (Proposal, error)) Tool {
	t.propose = func(ctx context.Context, userID int64, raw json.RawMessage) (Proposal, error) {
		in, err := decode[In](raw)
		if err != nil {
			return Proposal{}, err
		}
		return fn(ctx, userID, in)
	}
	return t
}

func decode[In any](raw json.RawMessage) (In, error) {
	var in In
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, fmt.Errorf("%w: %v", ErrBadArguments, err)
	}
	if v, ok := any(&in).(Validator); ok {
		if err := v.Validate(); err != nil {
			return in, fmt.Errorf("%w: %v", ErrBadArguments, err)
		}
	}
	return in, nil
}

// Registry is an allow-list of tools.
type Registry struct {
	tools map[string]Tool
	order []string
}

// NewRegistry builds a registry from tools.
func NewRegistry(tools ...Tool) *Registry {
	r := &Registry{tools: map[string]Tool{}}
	for _, t := range tools {
		r.tools[t.Spec.Name] = t
		r.order = append(r.order, t.Spec.Name)
	}
	return r
}

// Specs returns tool declarations in registration order.
func (r *Registry) Specs() []llm.ToolSpec {
	out := make([]llm.ToolSpec, len(r.order))
	for i, n := range r.order {
		out[i] = r.tools[n].Spec
	}
	return out
}

// Get returns a tool by name.
func (r *Registry) Get(name string) (Tool, bool) { t, ok := r.tools[name]; return t, ok }

// Execute runs a tool for userID. The user ID always comes from the session, never from arguments.
func (r *Registry) Execute(ctx context.Context, userID int64, name string, args json.RawMessage) (any, error) {
	t, ok := r.tools[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownTool, name)
	}
	return t.run(ctx, userID, args)
}

// Propose reports whether running name with args needs the user's approval first.
func (r *Registry) Propose(ctx context.Context, userID int64, name string, args json.RawMessage) (Proposal, error) {
	t, ok := r.tools[name]
	if !ok {
		return Proposal{}, fmt.Errorf("%w: %q", ErrUnknownTool, name)
	}
	if t.propose == nil {
		return Proposal{}, nil
	}
	return t.propose(ctx, userID, args)
}

// toolErrorMessage is the safe error text returned to the model and shown in the UI.
func toolErrorMessage(err error) string {
	switch {
	case errors.Is(err, ErrUnknownTool), errors.Is(err, ErrBadArguments), apperr.IsValidation(err):
		return err.Error()
	case errors.Is(err, apperr.ErrNotFound):
		return "not found (or not owned by this user)"
	case errors.Is(err, apperr.ErrConflict):
		return strings.TrimPrefix(err.Error(), "conflict: ")
	}
	return "internal error while executing the tool"
}
