package llm

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Span is one timed step of an agent turn: an LLM call, a provider attempt, a tool or the fallback.
// It holds only safe metadata (names, timings, error kinds), never prompts, keys or raw bodies.
type Span struct {
	Kind       string `json:"kind"` // llm | attempt | tool | fallback
	Name       string `json:"name"`
	StartMs    int64  `json:"start_ms"` // offset from the start of the turn
	DurationMs int64  `json:"duration_ms"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"` // error kind and HTTP status only
	Detail     string `json:"detail,omitempty"`
}

// Trace collects the spans of one agent turn. A nil *Trace is valid and records nothing.
type Trace struct {
	mu    sync.Mutex
	start time.Time
	spans []Span
}

// NewTrace starts a trace now.
func NewTrace() *Trace { return &Trace{start: time.Now()} }

// Add records a span that started at start and ended now.
func (t *Trace) Add(kind, name string, start time.Time, err error, detail string) {
	t.Begin(kind, name, start)(err, detail)
}

// Begin reserves a span's position now (so a parent precedes the spans recorded while it
// runs) and returns a function that completes it.
func (t *Trace) Begin(kind, name string, start time.Time) func(err error, detail string) {
	if t == nil {
		return func(error, string) {}
	}
	t.mu.Lock()
	i := len(t.spans)
	t.spans = append(t.spans, Span{Kind: kind, Name: name, StartMs: start.Sub(t.start).Milliseconds()})
	t.mu.Unlock()
	return func(err error, detail string) {
		t.mu.Lock()
		defer t.mu.Unlock()
		s := &t.spans[i]
		s.DurationMs, s.OK, s.Detail = time.Since(start).Milliseconds(), err == nil, detail
		if err != nil {
			s.Error = errorLabel(err)
		}
	}
}

// Spans returns a copy of the recorded spans in order.
func (t *Trace) Spans() []Span {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Span(nil), t.spans...)
}

func errorLabel(err error) string {
	var e *Error
	if errors.As(err, &e) && e.Status != 0 {
		return fmt.Sprintf("%s (HTTP %d)", e.Kind, e.Status)
	}
	if k := KindOf(err); k != "" {
		return string(k)
	}
	return "error"
}

type traceKey struct{}

// WithTrace attaches t to ctx so providers can record their attempts.
func WithTrace(ctx context.Context, t *Trace) context.Context {
	return context.WithValue(ctx, traceKey{}, t)
}

// TraceFrom returns the trace attached to ctx, or nil.
func TraceFrom(ctx context.Context) *Trace {
	t, _ := ctx.Value(traceKey{}).(*Trace)
	return t
}
