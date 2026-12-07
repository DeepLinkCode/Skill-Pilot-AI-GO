package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func adapter(url string, retries int, timeout time.Duration) *OpenAI {
	return NewOpenAI(OpenAIConfig{BaseURL: url, APIKey: "test-key", Model: "m", Timeout: timeout, MaxRetries: retries, BaseBackoff: time.Millisecond})
}

func TestOpenAIToolCallRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("bad request: %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "m" || len(body["tools"].([]any)) != 1 {
			t.Errorf("unexpected body: %v", body)
		}
		io.WriteString(w, `{"model":"m-2024","choices":[{"message":{"content":null,"tool_calls":[
			{"id":"c1","type":"function","function":{"name":"get_progress","arguments":"{}"}}]}}]}`)
	}))
	defer srv.Close()
	resp, err := adapter(srv.URL, 0, time.Second).Generate(context.Background(), Request{
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
		Tools:    []ToolSpec{{Name: "get_progress", Parameters: json.RawMessage(`{"type":"object"}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Model != "m-2024" || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "get_progress" {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestOpenAIRetriesTransientThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"message":"slow down"}}`)
		case 2:
			w.WriteHeader(http.StatusBadGateway)
		default:
			io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
		}
	}))
	defer srv.Close()
	trace := NewTrace()
	ctx := WithTrace(context.Background(), trace)
	resp, err := adapter(srv.URL, 2, time.Second).Generate(ctx, Request{Messages: []Message{{Role: RoleUser, Content: "x"}}})
	if err != nil || resp.Content != "ok" || calls.Load() != 3 {
		t.Fatalf("resp=%+v err=%v calls=%d", resp, err, calls.Load())
	}
	spans := trace.Spans()
	if len(spans) != 3 || spans[0].Error != "rate_limited (HTTP 429)" || spans[1].Error != "unavailable (HTTP 502)" || !spans[2].OK {
		t.Fatalf("every attempt should be traced with its error kind: %+v", spans)
	}
}

func TestOpenAIFailureClassification(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		kind    Kind
		calls   int32 // expected attempts with MaxRetries=2
	}{
		{"auth not retried", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }, KindAuth, 1},
		{"bad request not retried", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(400) }, KindBadRequest, 1},
		{"unavailable retried", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }, KindUnavailable, 3},
		{"invalid json", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>") }, KindInvalidOutput, 1},
		{"no choices", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"choices":[]}`) }, KindInvalidOutput, 1},
		{"timeout", func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}, KindTimeout, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				tc.handler(w, r)
			}))
			defer srv.Close()
			_, err := adapter(srv.URL, 2, 50*time.Millisecond).Generate(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "x"}}})
			if KindOf(err) != tc.kind {
				t.Fatalf("kind = %q (%v), want %q", KindOf(err), err, tc.kind)
			}
			if calls.Load() != tc.calls {
				t.Fatalf("attempts = %d, want %d", calls.Load(), tc.calls)
			}
			if strings.Contains(err.Error(), "test-key") {
				t.Fatal("error leaks API key")
			}
		})
	}
}

func TestOpenAIUnreachable(t *testing.T) {
	_, err := adapter("http://127.0.0.1:1", 0, time.Second).Generate(context.Background(), Request{Messages: []Message{{Role: RoleUser}}})
	if KindOf(err) != KindUnavailable {
		t.Fatalf("got %v", err)
	}
}

func TestOpenAIDropsResponseFormatWhenRejected(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "response_format") {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"response_format is not supported"}}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"{}"}}]}`)
	}))
	defer srv.Close()
	if _, err := adapter(srv.URL, 0, time.Second).Generate(context.Background(), Request{JSON: true, Messages: []Message{{Role: RoleUser}}}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestContextCancellationStopsRetries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	a := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, Model: "m", Timeout: time.Second, MaxRetries: 5, BaseBackoff: time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := a.Generate(ctx, Request{Messages: []Message{{Role: RoleUser}}})
	if err == nil || time.Since(start) > 900*time.Millisecond {
		t.Fatalf("expected fast failure, got %v after %s", err, time.Since(start))
	}
}

func TestOpenAIFallsBackToNextModelOnlyWhenTransient(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seen = append(seen, body.Model)
		switch body.Model {
		case "busy", "busy-2":
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"message":"This model is currently experiencing high demand."}}`)
		case "denied":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
		}
	}))
	defer srv.Close()
	req := Request{Messages: []Message{{Role: RoleUser, Content: "x"}}}

	o := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, Model: "busy", FallbackModels: []string{"steady"}, Timeout: time.Second, MaxRetries: 1, BaseBackoff: time.Millisecond})
	resp, err := o.Generate(context.Background(), req)
	if err != nil || resp.Content != "ok" || resp.Model != "steady" || strings.Join(seen, ",") != "busy,busy,steady" {
		t.Fatalf("resp=%+v err=%v seen=%v", resp, err, seen)
	}

	seen = nil
	o = NewOpenAI(OpenAIConfig{BaseURL: srv.URL, Model: "denied", FallbackModels: []string{"steady"}, Timeout: time.Second, BaseBackoff: time.Millisecond})
	if _, err := o.Generate(context.Background(), req); KindOf(err) != KindAuth || len(seen) != 1 {
		t.Fatalf("auth errors must not fall back: err=%v seen=%v", err, seen)
	}

	seen = nil
	o = NewOpenAI(OpenAIConfig{BaseURL: srv.URL, Model: "busy", FallbackModels: []string{"busy-2"}, Timeout: time.Second, MaxRetries: 3, BaseBackoff: time.Millisecond})
	if _, err := o.Generate(context.Background(), req); KindOf(err) != KindUnavailable || len(seen) != 6 {
		t.Fatalf("all models down must report unavailable after bounded attempts: err=%v seen=%v", err, seen)
	}
}

// Gemini rejects follow-up turns unless each tool call's extra_content (thought_signature) is echoed back.
func TestOpenAIEchoesToolCallExtraContent(t *testing.T) {
	var second map[string]any
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"id":"c1","type":"function",
				"function":{"name":"get_progress","arguments":"{}"},"extra_content":{"google":{"thought_signature":"sig-123"}}}]}}]}`)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&second)
		io.WriteString(w, `{"choices":[{"message":{"content":"done"}}]}`)
	}))
	defer srv.Close()
	o := adapter(srv.URL, 0, time.Second)
	first, err := o.Generate(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil || len(first.ToolCalls) != 1 {
		t.Fatalf("first: %+v %v", first, err)
	}
	_, err = o.Generate(context.Background(), Request{Messages: []Message{
		{Role: RoleUser, Content: "hi"},
		{Role: RoleAssistant, ToolCalls: first.ToolCalls},
		{Role: RoleTool, ToolCallID: "c1", Content: "{}"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(second["messages"])
	if !strings.Contains(string(b), `"extra_content":{"google":{"thought_signature":"sig-123"}}`) {
		t.Fatalf("thought signature not echoed: %s", b)
	}
}
