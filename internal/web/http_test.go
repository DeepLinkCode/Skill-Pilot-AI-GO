package web_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"skillpilot/internal/app"
	"skillpilot/internal/bootstrap"
	"skillpilot/internal/config"
	"skillpilot/internal/llm"
	"skillpilot/internal/testdb"
	"skillpilot/internal/web"

	"io/fs"
	skillpilot "skillpilot"
)

type client struct {
	t   *testing.T
	srv *httptest.Server
	c   *http.Client
}

// newServer starts the app in local (development) sign-in mode.
func newServer(t *testing.T, provider llm.Provider) (*httptest.Server, *app.App) {
	return newServerWith(t, provider, nil)
}

// newServerWith starts the app with extra environment variables. The listener is created first,
// so env values may reference its URL through the "{srv}" placeholder.
func newServerWith(t *testing.T, provider llm.Provider, env map[string]string) (*httptest.Server, *app.App) {
	t.Helper()
	pool := testdb.New(t)
	ctx := context.Background()
	g, err := bootstrap.ReferenceData(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	base := "http://" + srv.Listener.Addr().String()
	cfg, err := config.LoadFrom(func(k string) string {
		if k == "APP_BASE_URL" {
			return base
		}
		return strings.ReplaceAll(env[k], "{srv}", base)
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.LLM.Timeout = 2 * time.Second
	a := app.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), pool, g, provider)
	static, _ := fs.Sub(skillpilot.Static, "web/static")
	srv.Config.Handler = web.New(a, static).Routes()
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, a
}

func newClient(t *testing.T, srv *httptest.Server) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, srv: srv, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *client) do(method, path string, form url.Values, htmx bool) (*http.Response, string) {
	c.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, c.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	res, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func (c *client) get(path string) (*http.Response, string) {
	return c.do(http.MethodGet, path, nil, false)
}
func (c *client) post(path string, form url.Values) (*http.Response, string) {
	return c.do(http.MethodPost, path, form, true)
}

func expect(t *testing.T, res *http.Response, body string, code int, contains ...string) {
	t.Helper()
	if res.StatusCode != code {
		t.Fatalf("%s %s: status %d, want %d\n%s", res.Request.Method, res.Request.URL.Path, res.StatusCode, code, truncate(body))
	}
	for _, s := range contains {
		if !strings.Contains(body, s) {
			t.Fatalf("%s %s: body missing %q\n%s", res.Request.Method, res.Request.URL.Path, s, truncate(body))
		}
	}
}

func truncate(s string) string {
	if len(s) > 1500 {
		return s[:1500] + "…"
	}
	return s
}

var stepIDRe = regexp.MustCompile(`id="step-(\d+)"`)

func TestHealthAndLanding(t *testing.T) {
	srv, _ := newServer(t, llm.Disabled{})
	c := newClient(t, srv)
	res, body := c.get("/healthz")
	expect(t, res, body, 200, `"database":"ok"`)
	if strings.Contains(body, "llm") {
		t.Fatal("health check must not reveal configuration")
	}
	res, body = c.get("/login")
	expect(t, res, body, 200, "Open the demo profile", `data-theme="system"`)
	for _, p := range []string{"/", "/skills", "/intel", "/roadmap", "/mentor", "/progress", "/settings"} {
		res, _ = c.get(p)
		if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
			t.Fatalf("anonymous %s must redirect to /login, got %d %s", p, res.StatusCode, res.Header.Get("Location"))
		}
	}
	res, _ = c.get("/roadmap")
	if loc := res.Header.Get("Location"); loc != "/login?next=%2Froadmap" {
		t.Fatalf("redirect must keep the requested page: %s", loc)
	}
	res, body = c.get("/api/v1/gaps")
	expect(t, res, body, 401, "authentication required")
	res, _ = c.post("/roadmap/build", url.Values{})
	if res.StatusCode != http.StatusNoContent || !strings.HasPrefix(res.Header.Get("HX-Redirect"), "/login") {
		t.Fatalf("anonymous HTMX POST must be sent to login, got %d", res.StatusCode)
	}
	res, body = c.get("/no-such-page")
	expect(t, res, body, 404, "does not exist")
}

// TestDemoJourney walks the full five-capability demo through HTTP.
func TestDemoJourney(t *testing.T) {
	srv, _ := newServer(t, llm.Disabled{})
	c := newClient(t, srv)

	// 1. Skill profile.
	res, _ := c.do(http.MethodPost, "/demo", url.Values{}, false)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("demo: %d", res.StatusCode)
	}
	res, body := c.get("/")
	expect(t, res, body, 200, "Alex Rivera", "Go Backend Engineer", "coverage")
	res, body = c.get("/skills")
	expect(t, res, body, 200, "Laravel", "self-reported")
	res, body = c.post("/skills", url.Values{"skill_name": {"Kubernetes"}, "proficiency": {"2"}, "years": {"1"}})
	expect(t, res, body, 200, "Kubernetes")
	if !strings.Contains(res.Header.Get("HX-Trigger"), "toast") {
		t.Fatal("expected toast trigger")
	}
	res, body = c.post("/skills", url.Values{"skill_name": {"Not A Skill"}, "proficiency": {"2"}})
	expect(t, res, body, 422)
	res, body = c.post("/skills/88/delete", url.Values{})
	expect(t, res, body, 200)
	res, body = c.post("/profile", url.Values{"display_name": {""}})
	expect(t, res, body, 422, "field-error")

	// 2. Gap analysis, and editing requirements recalculates.
	res, body = c.get("/intel")
	expect(t, res, body, 200, "Gap summary", "Skill dependency map", "prerequisite")
	res, body = c.get("/api/v1/gaps")
	expect(t, res, body, 200, `"coverage_pct"`)
	var before struct {
		CoveragePct int `json:"coverage_pct"`
	}
	_ = json.Unmarshal([]byte(body), &before)
	goalID := regexp.MustCompile(`/goals/(\d+)/requirements`).FindStringSubmatch(mustGet(c, "/intel"))[1]
	res, body = c.post("/goals/"+goalID+"/requirements", url.Values{"skill_name": {"Kubernetes"}, "target_level": {"3"}})
	expect(t, res, body, 200, "Kubernetes")
	_, body = c.get("/api/v1/gaps")
	var after struct {
		CoveragePct int `json:"coverage_pct"`
	}
	_ = json.Unmarshal([]byte(body), &after)
	if after.CoveragePct >= before.CoveragePct {
		t.Fatalf("adding a missing requirement must lower coverage: %d → %d", before.CoveragePct, after.CoveragePct)
	}
	res, body = c.post("/goals/"+goalID+"/requirements/88/delete", url.Values{})
	expect(t, res, body, 200)

	// 3. Learning path.
	res, body = c.post("/roadmap/build", url.Values{})
	expect(t, res, body, 200, "Version 1", "Next recommended step")
	ids := stepIDRe.FindAllStringSubmatch(body, -1)
	if len(ids) < 3 {
		t.Fatalf("expected several steps, got %d", len(ids))
	}
	first := ids[0][1]

	// 4. Progress check: complete a step, see the next recommendation; duplicate is a no-op.
	res, body = c.post("/steps/"+first+"/status", url.Values{"status": {"completed"}, "expected": {"not_started"}})
	expect(t, res, body, 200)
	if !strings.Contains(res.Header.Get("HX-Trigger"), "Next:") {
		t.Fatalf("completion toast must name the next step: %s", res.Header.Get("HX-Trigger"))
	}
	res, body = c.post("/steps/"+first+"/status", url.Values{"status": {"completed"}, "expected": {"not_started"}})
	expect(t, res, body, 409)
	res, body = c.post("/steps/"+first+"/status", url.Values{"status": {"completed"}})
	expect(t, res, body, 200)
	if !strings.Contains(res.Header.Get("HX-Trigger"), "No change") {
		t.Fatal("repeat completion must be reported as no change")
	}
	res, body = c.post("/steps/"+first+"/accept-level", url.Values{})
	expect(t, res, body, 200)
	res, body = c.post("/steps/"+ids[1][1]+"/submit", url.Values{"content": {"package main\n\nfunc main() { if err != nil { return } }\n// I chose this because it is simple; next I would add tests."}})
	expect(t, res, body, 200, "Heuristic rubric check", "/100")
	res, body = c.get("/progress")
	expect(t, res, body, 200, "Assessment history", "Roadmap versions", "Completed")

	// 5. Agent feature in fallback mode, with tools.
	res, body = c.post("/mentor", url.Values{"message": {"Give me a coding challenge"}})
	expect(t, res, body, 200, "Challenge for", "Fallback", "get_progress")
	res, body = c.post("/mentor", url.Values{"message": {""}})
	expect(t, res, body, 422)

	// A replan requested in chat waits for approval; approving it runs it once.
	res, body = c.post("/mentor", url.Values{"message": {"Please replan my roadmap"}})
	expect(t, res, body, 200, "Needs your approval", "Approve")
	m := regexp.MustCompile(`/mentor/actions/(\d+)/approve`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no approve URL in the reply")
	}
	res, body = c.post("/mentor/actions/"+m[1]+"/approve", url.Values{})
	expect(t, res, body, 200, "Approved")
	res, body = c.post("/mentor/actions/"+m[1]+"/approve", url.Values{})
	expect(t, res, body, 409)

	// Goal change → adaptive replan keeps history.
	res, body = c.post("/goals/activate", url.Values{"template": {"ai-agent-engineer"}})
	expect(t, res, body, 200, "AI Agent Engineer", "Replan roadmap")
	res, body = c.post("/roadmap/build", url.Values{"reason": {"goal changed"}})
	expect(t, res, body, 200, "Version 3", "What changed in this version")
	res, body = c.get("/api/v1/roadmap")
	expect(t, res, body, 200, `"version":3`)

	// Simulated outage toggles the badge and mentor stays functional.
	res, body = c.post("/settings/simulate", url.Values{"on": {"true"}})
	expect(t, res, body, 200, "AI outage simulated")
	res, body = c.post("/mentor", url.Values{"message": {"What should I do next?"}})
	expect(t, res, body, 200, "Fallback", "unavailable")

	// Failure lab: a specific mode, an unknown mode, and switching off.
	res, body = c.post("/settings/simulate", url.Values{"mode": {"rate_limited"}})
	expect(t, res, body, 200, "Rate limited (HTTP 429)")
	res, body = c.post("/mentor", url.Values{"message": {"What should I do next?"}})
	expect(t, res, body, 200, "Fallback", "rate-limiting")
	res, _ = c.post("/settings/simulate", url.Values{"mode": {"drop_tables"}})
	if res.StatusCode != http.StatusUnprocessableEntity && res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown mode: status %d", res.StatusCode)
	}
	res, body = c.post("/settings/simulate", url.Values{"mode": {"none"}})
	if res.StatusCode != 200 || strings.Contains(body, "ai-badge warn") {
		t.Fatalf("mode none should clear the badge: %d", res.StatusCode)
	}
}

func mustGet(c *client, path string) string {
	_, body := c.get(path)
	return body
}

func TestOwnershipAcrossSessions(t *testing.T) {
	srv, _ := newServer(t, llm.Disabled{})
	alice, bob := newClient(t, srv), newClient(t, srv)
	alice.do(http.MethodPost, "/demo", url.Values{}, false)
	bob.do(http.MethodPost, "/demo", url.Values{}, false)
	_, body := alice.post("/roadmap/build", url.Values{})
	aliceStep := stepIDRe.FindStringSubmatch(body)[1]
	aliceGoal := regexp.MustCompile(`/goals/(\d+)/requirements`).FindStringSubmatch(mustGet(alice, "/intel"))[1]

	res, body := bob.post("/steps/"+aliceStep+"/status", url.Values{"status": {"skipped"}})
	expect(t, res, body, 404)
	res, body = bob.post("/steps/"+aliceStep+"/submit", url.Values{"content": {"x"}})
	expect(t, res, body, 404)
	res, body = bob.post("/goals/"+aliceGoal+"/requirements", url.Values{"skill_id": {"13"}, "target_level": {"5"}})
	expect(t, res, body, 404)
	res, body = bob.post("/goals/switch", url.Values{"goal_id": {aliceGoal}})
	expect(t, res, body, 404)
}

func TestTamperedCookieAndCrossOrigin(t *testing.T) {
	srv, _ := newServer(t, llm.Disabled{})
	c := newClient(t, srv)
	u, _ := url.Parse(srv.URL)
	c.c.Jar.SetCookies(u, []*http.Cookie{{Name: "sp_sid", Value: "forged-token"}, {Name: "sp_session", Value: "1.forged"}})
	res, _ := c.get("/skills")
	if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "m=expired") {
		t.Fatalf("forged cookie must not authenticate, got %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/demo", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site POST must be rejected, got %d", res.StatusCode)
	}
}

func TestMentorAPIWithScriptedLLM(t *testing.T) {
	p := &llm.Scripted{Steps: []llm.Step{
		{Response: llm.Response{Model: "scripted", ToolCalls: []llm.ToolCall{{ID: "1", Name: "analyze_skill_gaps", Arguments: json.RawMessage(`{}`)}}}},
		{Response: llm.Response{Content: "You are missing Go Web Services."}},
	}}
	srv, _ := newServer(t, p)
	c := newClient(t, srv)
	c.do(http.MethodPost, "/demo", url.Values{}, false)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/mentor", strings.NewReader(`{"message":"what am I missing?"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := c.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		Mode      string `json:"mode"`
		Content   string `json:"content"`
		ToolCalls []struct {
			Name string `json:"name"`
			OK   bool   `json:"ok"`
		} `json:"tool_calls"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode != 200 || out.Mode != "llm" || len(out.ToolCalls) != 1 || !out.ToolCalls[0].OK {
		t.Fatalf("unexpected: %d %+v", res.StatusCode, out)
	}

	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/v1/mentor", strings.NewReader(`{"msg":1}`))
	res, _ = c.c.Do(req)
	res.Body.Close()
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("malformed JSON must be 422, got %d", res.StatusCode)
	}
}

func TestSkillImportPreviewAndConfirm(t *testing.T) {
	srv, a := newServer(t, llm.Disabled{})
	c := newClient(t, srv)
	c.do(http.MethodPost, "/demo", url.Values{}, false)

	res, body := c.post("/skills/import/preview", url.Values{"text": {"9 years building Go services. Some Kubernetes and Terraform."}})
	expect(t, res, body, 200, "Detected 3 skills", "Golang", "Kubernetes", "Terraform", "9 years building Go services")
	before := mustGet(c, "/api/v1/profile")
	if strings.Contains(before, "Terraform") {
		t.Fatal("preview must not save anything")
	}

	ids := map[string]string{}
	for _, name := range []string{"Golang", "Kubernetes", "Terraform"} {
		sk := a.Graph.Search(name, 1)
		ids[name] = strconv.Itoa(sk[0].ID)
	}
	form := url.Values{"skill_id": {ids["Golang"], ids["Kubernetes"], ids["Terraform"]}}
	form.Set("keep_"+ids["Golang"], "on")
	form.Set("level_"+ids["Golang"], "5")
	form.Set("years_"+ids["Golang"], "9")
	form.Set("keep_"+ids["Terraform"], "on")
	form.Set("level_"+ids["Terraform"], "2")
	res, body = c.post("/skills/import", form)
	expect(t, res, body, 200, "Terraform")
	if !strings.Contains(res.Header.Get("HX-Trigger"), "Imported 2 skills") {
		t.Fatalf("toast missing: %q", res.Header.Get("HX-Trigger"))
	}
	after := mustGet(c, "/api/v1/profile")
	if !strings.Contains(after, "Terraform") || strings.Contains(after, `"Kubernetes"`) {
		t.Fatalf("only the kept rows must be saved: %s", after)
	}

	form.Set("level_"+ids["Terraform"], "9")
	res, _ = c.post("/skills/import", form)
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("an invalid level must reject the whole batch, got %d", res.StatusCode)
	}
}

func TestExportAndShareLinks(t *testing.T) {
	srv, _ := newServer(t, llm.Disabled{})
	c := newClient(t, srv)
	c.do(http.MethodPost, "/demo", url.Values{}, false)
	c.post("/roadmap/build", url.Values{})

	res, body := c.get("/roadmap/export.md")
	expect(t, res, body, 200, "# Learning roadmap:", "## 1. [ ]")
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/markdown") || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("markdown headers: %v", res.Header)
	}
	res, body = c.get("/roadmap/export.ics")
	expect(t, res, body, 200, "BEGIN:VCALENDAR", "BEGIN:VEVENT", "DTSTART;VALUE=DATE:")

	res, body = c.post("/roadmap/share", url.Values{})
	expect(t, res, body, 200, "/share/", "A share link is active")
	link := regexp.MustCompile(`/share/[A-Za-z0-9_-]{43}`).FindString(body)
	if link == "" {
		t.Fatal("no share link shown")
	}

	anon := newClient(t, srv)
	res, body = anon.get(link)
	expect(t, res, body, 200, "A shared learning roadmap", "milestones")
	if strings.Contains(body, "Alex Rivera") || strings.Contains(body, "/settings") || strings.Contains(body, "PHP") {
		t.Fatal("public page must not expose the profile, skills or app navigation")
	}
	if res.Header.Get("X-Robots-Tag") == "" || res.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("share page must not be indexed or leak the token: %v", res.Header)
	}
	res, _ = anon.get("/share/" + strings.Repeat("A", 43))
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown token: %d", res.StatusCode)
	}

	res, body = c.post("/roadmap/share", url.Values{"show_name": {"on"}})
	newLink := regexp.MustCompile(`/share/[A-Za-z0-9_-]{43}`).FindString(body)
	if res.StatusCode != 200 || newLink == link {
		t.Fatal("a new link must replace the old one")
	}
	if res, _ = anon.get(link); res.StatusCode != http.StatusNotFound {
		t.Fatalf("the replaced link must stop working: %d", res.StatusCode)
	}
	_, body = anon.get(newLink)
	if !strings.Contains(body, "Alex Rivera (demo)") {
		t.Fatal("opt-in display name missing")
	}
	c.post("/roadmap/share/revoke", url.Values{})
	if res, _ = anon.get(newLink); res.StatusCode != http.StatusNotFound {
		t.Fatalf("revoked link must stop working: %d", res.StatusCode)
	}
}

func TestMentorStreamSendsProgressThenReply(t *testing.T) {
	p := &llm.Scripted{Steps: []llm.Step{
		{Response: llm.Response{ToolCalls: []llm.ToolCall{{ID: "1", Name: "analyze_skill_gaps", Arguments: json.RawMessage(`{}`)}}}},
		{Err: &llm.Error{Kind: llm.KindRateLimited, Status: 429, Message: "slow down"}},
	}}
	srv, _ := newServer(t, p)
	c := newClient(t, srv)
	c.do(http.MethodPost, "/demo", url.Values{}, false)
	res, body := c.do(http.MethodPost, "/mentor/stream", url.Values{"message": {"What am I missing?"}}, false)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status %d, type %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	order := []string{
		"event: progress\ndata: \"Reading your profile",
		"event: progress\ndata: \"Running tool analyze_skill_gaps",
		"event: progress\ndata: \"The AI provider is rate-limiting requests. Answering with SkillPilot's deterministic fallback",
		"event: done\ndata: ",
	}
	at := 0
	for _, want := range order {
		i := strings.Index(body[at:], want)
		if i < 0 {
			t.Fatalf("missing or out of order %q in:\n%s", want, body)
		}
		at += i + len(want)
	}
	if !strings.Contains(body[at:], "Fallback") {
		t.Fatal("final event must carry the rendered, labelled reply")
	}

	res, body = c.do(http.MethodPost, "/mentor/stream", url.Values{"message": {""}}, false)
	if res.StatusCode != 200 || !strings.Contains(body, "event: error") {
		t.Fatalf("validation errors arrive as an error event: %d %s", res.StatusCode, body)
	}
}

func TestLearningLibraryGuideWithLLMThenFallback(t *testing.T) {
	p := &llm.Scripted{Steps: []llm.Step{{Response: llm.Response{Model: "scripted", Content: `{"overview":"Get fluent in Go.","concepts":["Slices and maps"],` +
		`"plan":["Do the tour [1]"],"pitfalls":["Ignoring errors"],"practice":"Count words.","references":[1]}`}}}}
	srv, _ := newServer(t, p)
	c := newClient(t, srv)
	c.do(http.MethodPost, "/demo", url.Values{}, false)

	res, body := c.get("/library")
	expect(t, res, body, 200, "No roadmap yet")
	c.post("/roadmap/build", url.Values{})
	res, body = c.get("/library")
	expect(t, res, body, 200, "Learning Library", "Your milestones", "A Tour of Go", `target="_blank" rel="noopener noreferrer"`, "Write my study guide")
	step := regexp.MustCompile(`/library/(\d+)/guide`).FindStringSubmatch(body)
	if step == nil {
		t.Fatal("no guide form")
	}

	res, body = c.post("/library/"+step[1]+"/guide", url.Values{})
	expect(t, res, body, 200, "AI · scripted", "Get fluent in Go.", "Do the tour (", "Rewrite guide")
	// Cached: shown on the page without calling the model again (the script is exhausted).
	res, body = c.get("/library?step=" + step[1])
	expect(t, res, body, 200, "Get fluent in Go.", ">guide<")

	// Rewriting with the provider exhausted falls back to the labelled curated guide.
	res, body = c.post("/library/"+step[1]+"/guide", url.Values{"refresh": {"true"}})
	expect(t, res, body, 200, "Curated (no AI)", "assembled by SkillPilot from the curated references")

	res, _ = c.post("/library/999999/guide", url.Values{})
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("a foreign or unknown step must be 404, got %d", res.StatusCode)
	}
}
