package llm

import (
	"context"
	"fmt"
	"sync"
)

// Step is one scripted reply (or error) of a Scripted provider.
type Step struct {
	Response Response
	Err      error
	// Check, if set, inspects the request that produced this step.
	Check func(Request) error
}

// Scripted is a deterministic provider for tests: it returns its steps in order.
type Scripted struct {
	mu       sync.Mutex
	Steps    []Step
	Requests []Request
}

// Generate returns the next scripted step.
func (s *Scripted) Generate(ctx context.Context, req Request) (Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Requests = append(s.Requests, req)
	if err := ctx.Err(); err != nil {
		return Response{}, &Error{Kind: KindTimeout, Message: "context done", Err: err}
	}
	if len(s.Steps) == 0 {
		return Response{}, &Error{Kind: KindInvalidOutput, Message: "scripted provider exhausted"}
	}
	st := s.Steps[0]
	s.Steps = s.Steps[1:]
	if st.Check != nil {
		if err := st.Check(req); err != nil {
			return Response{}, fmt.Errorf("scripted check: %w", err)
		}
	}
	return st.Response, st.Err
}

// Name identifies the scripted provider.
func (s *Scripted) Name() string { return "scripted-test" }
