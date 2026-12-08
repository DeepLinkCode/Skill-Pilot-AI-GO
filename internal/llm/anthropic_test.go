package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAnthropicToolRoundTrip(t *testing.T) {
	var got anRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "k" || r.Header.Get("anthropic-version") != AnthropicVersion {
			t.Errorf("bad request %s %v", r.URL.Path, r.Header)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"model":"claude-x","stop_reason":"tool_use","content":[{"type":"text","text":"Let me check."},`+
			`{"type":"tool_use","id":"tu_1","name":"get_progress","input":{"include_steps":true}}]}`)
	}))
	defer srv.Close()
	a := NewAnthropic(AnthropicConfig{BaseURL: srv.URL + "/v1", APIKey: "k", Model: "claude-x"})
	resp, err := a.Generate(context.Background(), Request{
		Messages: []Message{
			{Role: RoleSystem, Content: "sys"},
			{Role: RoleUser, Content: "hi"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "tu_0", Name: "analyze_skill_gaps", Arguments: json.RawMessage(`{}`)}}},
			{Role: RoleTool, ToolCallID: "tu_0", Content: `{"coverage":40}`},
		},
		Tools:     []ToolSpec{{Name: "get_progress", Parameters: json.RawMessage(`{"type":"object"}`)}},
		MaxTokens: 500, JSON: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "Let me check." || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "tu_1" || string(resp.ToolCalls[0].Arguments) != `{"include_steps":true}` {
		t.Fatalf("response: %+v", resp)
	}
	if !strings.HasPrefix(got.System, "sys") || !strings.Contains(got.System, "JSON object") || len(got.Messages) != 3 ||
		got.Messages[1].Content[0].Type != "tool_use" || got.Messages[2].Role != "user" || got.Messages[2].Content[0].ToolUseID != "tu_0" ||
		got.Tools[0].Name != "get_progress" || got.MaxTokens != 500 {
		t.Fatalf("wire request: %+v", got)
	}
}

func TestAnthropicErrorsAreClassified(t *testing.T) {
	for status, kind := range map[int]Kind{529: KindUnavailable, 401: KindAuth, 429: KindRateLimited, 400: KindBadRequest} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, `{"type":"error","error":{"type":"x","message":"nope"}}`)
		}))
		a := NewAnthropic(AnthropicConfig{BaseURL: srv.URL, Model: "m", BaseBackoff: time.Millisecond})
		_, err := a.Generate(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "x"}}})
		if KindOf(err) != kind {
			t.Errorf("%d: got %v, want %s", status, err, kind)
		}
		srv.Close()
	}
}

func TestListModelsBothShapes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" && r.Header.Get("x-api-key") == "" {
			w.WriteHeader(400) // like Gemini: unknown query parameters are rejected
			return
		}
		if r.Header.Get("x-api-key") != "" {
			io.WriteString(w, `{"data":[{"id":"claude-b","display_name":"Claude B"},{"id":"claude-a"}]}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, `{"data":[{"id":"models/gemini-x"},{"id":"gpt-y","capabilities":{"tool_calling":false}},{"id":"gpt-y"}]}`)
	}))
	defer srv.Close()
	ms, err := ListModels(context.Background(), nil, Endpoint{API: APIOpenAI, BaseURL: srv.URL, APIKey: "k"})
	if err != nil || len(ms) != 2 || ms[0].ID != "gemini-x" || ms[1].ID != "gpt-y" || ms[1].Tools {
		t.Fatalf("openai models: %+v %v", ms, err)
	}
	ms, err = ListModels(context.Background(), nil, Endpoint{API: APIAnthropic, BaseURL: srv.URL, APIKey: "a"})
	if err != nil || len(ms) != 2 || ms[0].ID != "claude-a" || ms[1].Name != "Claude B" {
		t.Fatalf("anthropic models: %+v %v", ms, err)
	}
	if _, err := ListModels(context.Background(), nil, Endpoint{API: APIOpenAI, BaseURL: srv.URL}); KindOf(err) != KindAuth {
		t.Fatalf("missing key must classify as auth: %v", err)
	}
}

func TestChainFallsBackAcrossProviders(t *testing.T) {
	down := &Scripted{Steps: []Step{{Err: &Error{Kind: KindUnavailable, Status: 503, Message: "down"}}}}
	up := &Scripted{Steps: []Step{{Response: Response{Content: "ok", Model: "backup-model"}}}}
	var progress []string
	ctx := WithProgress(context.Background(), func(m string) { progress = append(progress, m) })
	c := &Chain{Links: []Link{{Label: "A", Provider: down}, {Label: "B", Provider: up}}}
	resp, err := c.Generate(ctx, Request{})
	if err != nil || resp.Content != "ok" || len(progress) != 1 || !strings.Contains(progress[0], "on B") {
		t.Fatalf("fallback: %+v %v %v", resp, err, progress)
	}
	bad := &Scripted{Steps: []Step{{Err: &Error{Kind: KindBadRequest, Status: 400, Message: "bad"}}}}
	never := &Scripted{}
	c = &Chain{Links: []Link{{Label: "A", Provider: bad}, {Label: "B", Provider: never}}}
	if _, err := c.Generate(context.Background(), Request{}); KindOf(err) != KindBadRequest || len(never.Requests) != 0 {
		t.Fatalf("bad requests must not cascade: %v", err)
	}
}
