package llm

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// FailureMode selects a failure that Simulate injects in place of the real provider.
type FailureMode string

const (
	FailNone          FailureMode = "none"
	FailUnavailable   FailureMode = "unavailable"
	FailTimeout       FailureMode = "timeout"
	FailRateLimited   FailureMode = "rate_limited"
	FailAuth          FailureMode = "auth"
	FailInvalidOutput FailureMode = "invalid_output"
	FailMidLoop       FailureMode = "mid_loop"
)

// FailureModes lists every simulated failure in display order.
var FailureModes = []FailureMode{FailUnavailable, FailTimeout, FailRateLimited, FailAuth, FailInvalidOutput, FailMidLoop}

// Valid reports whether m is a known mode (including FailNone).
func (m FailureMode) Valid() bool {
	if m == FailNone {
		return true
	}
	for _, k := range FailureModes {
		if k == m {
			return true
		}
	}
	return false
}

// Label is a short human description of the mode.
func (m FailureMode) Label() string {
	switch m {
	case FailUnavailable:
		return "Provider down (HTTP 503)"
	case FailTimeout:
		return "Timeout (no response)"
	case FailRateLimited:
		return "Rate limited (HTTP 429)"
	case FailAuth:
		return "Bad credentials (HTTP 401)"
	case FailInvalidOutput:
		return "Invalid output (empty / unparseable)"
	case FailMidLoop:
		return "Fails mid-loop, after one tool call"
	}
	return "Off (real provider)"
}

// SimulatedTimeout is how long the timeout mode waits before giving up (or until ctx ends).
var SimulatedTimeout = 1500 * time.Millisecond

// Simulate returns a provider that fails in the given mode. Each call to Simulate starts a
// fresh sequence, so mid-loop counts calls per agent turn. FailNone returns nil.
func Simulate(mode FailureMode) Provider {
	if mode == FailNone || !mode.Valid() {
		return nil
	}
	return &simulated{mode: mode}
}

type simulated struct {
	mode  FailureMode
	mu    sync.Mutex
	calls int
}

func (s *simulated) Name() string { return "simulated-" + string(s.mode) }

func (s *simulated) Generate(ctx context.Context, req Request) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, &Error{Kind: KindTimeout, Message: "context done", Err: err}
	}
	s.mu.Lock()
	s.calls++
	n := s.calls
	s.mu.Unlock()

	switch s.mode {
	case FailTimeout:
		t := time.NewTimer(SimulatedTimeout)
		defer t.Stop()
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		return Response{}, &Error{Kind: KindTimeout, Message: "simulated: no response before the deadline"}
	case FailRateLimited:
		return Response{}, &Error{Kind: KindRateLimited, Status: 429, Message: "simulated: too many requests"}
	case FailAuth:
		return Response{}, &Error{Kind: KindAuth, Status: 401, Message: "simulated: invalid API key"}
	case FailInvalidOutput:
		// A 200 response whose body is useless: the caller's own validation must catch it.
		return Response{Content: "", Model: s.Name()}, nil
	case FailMidLoop:
		if n == 1 && len(req.Tools) > 0 {
			return Response{Model: s.Name(), ToolCalls: []ToolCall{{ID: "sim-1", Name: "get_progress", Arguments: json.RawMessage(`{}`)}}}, nil
		}
		return Response{}, &Error{Kind: KindUnavailable, Status: 503, Message: "simulated: provider dropped mid-conversation"}
	}
	return Response{}, &Error{Kind: KindUnavailable, Status: 503, Message: "simulated outage"}
}
