package web_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"

	"skillpilot/internal/app"
	"skillpilot/internal/auth"
	"skillpilot/internal/llm"
)

// fakeIDP is a minimal OpenID provider: discovery and JWKS come from oidctest; /token
// checks the client secret, redirect URI and PKCE verifier and returns a signed ID token.
type fakeIDP struct {
	t      *testing.T
	srv    *httptest.Server
	key    *rsa.PrivateKey
	mu     sync.Mutex
	codes  map[string]pendingCode
	claims func(c map[string]any) // optional mutation of ID token claims
}

type pendingCode struct {
	challenge, redirect string
	claims              map[string]any
}

func newFakeIDP(t *testing.T) *fakeIDP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIDP{t: t, key: key, codes: map[string]pendingCode{}}
	disc := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k1", Algorithm: oidc.RS256}}}
	mux := http.NewServeMux()
	mux.Handle("/", disc)
	mux.HandleFunc("/token", f.token)
	f.srv = httptest.NewServer(mux)
	disc.SetIssuer(f.srv.URL)
	t.Cleanup(f.srv.Close)
	return f
}

// authorize plays the Universal Login page: it accepts the authorize URL and returns a code for sub.
func (f *fakeIDP) authorize(authURL, sub, email string, verified bool) (code, state, redirect string) {
	f.t.Helper()
	u, err := url.Parse(authURL)
	if err != nil || !strings.HasPrefix(authURL, f.srv.URL+"/auth") {
		f.t.Fatalf("unexpected authorize URL %q", authURL)
	}
	q := u.Query()
	for _, k := range []string{"state", "nonce", "code_challenge", "redirect_uri", "client_id"} {
		if q.Get(k) == "" {
			f.t.Fatalf("authorize URL missing %s: %s", k, authURL)
		}
	}
	if q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" || !strings.Contains(q.Get("scope"), "openid") {
		f.t.Fatalf("authorize URL must use code flow with PKCE S256 and openid: %s", authURL)
	}
	code = "code-" + sub + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	f.mu.Lock()
	f.codes[code] = pendingCode{challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), claims: map[string]any{
		"iss": f.srv.URL, "aud": q.Get("client_id"), "sub": sub, "nonce": q.Get("nonce"),
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
		"email": email, "email_verified": verified, "name": "Dev " + sub,
	}}
	if strings.HasPrefix(sub, "github|") {
		f.codes[code].claims["picture"] = "https://avatars.githubusercontent.com/u/42?v=4"
	}
	f.mu.Unlock()
	return code, q.Get("state"), q.Get("redirect_uri")
}

func (f *fakeIDP) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
	}
	f.mu.Lock()
	pc, found := f.codes[r.PostFormValue("code")]
	delete(f.codes, r.PostFormValue("code"))
	f.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	switch {
	case id != "test-client" || secret != "test-secret":
		http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
		return
	case !found || r.PostFormValue("grant_type") != "authorization_code" || r.PostFormValue("redirect_uri") != pc.redirect:
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	case base64.RawURLEncoding.EncodeToString(sum[:]) != pc.challenge:
		http.Error(w, `{"error":"invalid_grant","error_description":"PKCE"}`, http.StatusBadRequest)
		return
	}
	if f.claims != nil {
		f.claims(pc.claims)
	}
	raw, _ := json.Marshal(pc.claims)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600,
		"id_token": oidctest.SignIDToken(f.key, "k1", oidc.RS256, string(raw))})
}

func newAuthServer(t *testing.T, extra map[string]string) (*httptest.Server, *app.App, *fakeIDP) {
	idp := newFakeIDP(t)
	env := map[string]string{"AUTH0_DOMAIN": "tenant.example.test", "AUTH0_CLIENT_ID": "test-client",
		"AUTH0_CLIENT_SECRET": "test-secret", "AUTH0_CALLBACK_URL": "{srv}/callback", "AUTH0_LOGOUT_URL": "{srv}/",
		"SESSION_SECRET": "0123456789abcdef0123456789abcdef", "RATE_LIMIT_LOGIN_PER_MINUTE": "1000"}
	for k, v := range extra {
		env[k] = v
	}
	srv, a := newServerWith(t, llm.Disabled{}, env)
	a.OIDC = auth.NewOIDC(auth.OIDCConfig{Issuer: idp.srv.URL, ClientID: "test-client", ClientSecret: "test-secret",
		Scopes: []string{"openid", "profile", "email"}})
	return srv, a, idp
}

// login runs the whole browser flow and returns the callback response.
func login(t *testing.T, c *client, idp *fakeIDP, sub, email string, verified bool, next string) *http.Response {
	t.Helper()
	res, _ := c.do(http.MethodPost, "/login", url.Values{"next": {next}}, false)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /login: %d", res.StatusCode)
	}
	code, state, redirect := idp.authorize(res.Header.Get("Location"), sub, email, verified)
	if redirect != c.srv.URL+"/callback" {
		t.Fatalf("redirect_uri %q must be on the request origin", redirect)
	}
	res, _ = c.get("/callback?" + url.Values{"code": {code}, "state": {state}}.Encode())
	return res
}

func sessionCookieOf(res *http.Response) *http.Cookie {
	for _, ck := range res.Cookies() {
		if ck.Name == "sp_sid" && ck.Value != "" {
			return ck
		}
	}
	return nil
}

func TestAuth0LoginLogoutAndIsolation(t *testing.T) {
	srv, a, idp := newAuthServer(t, nil)
	alice := newClient(t, srv)

	res, body := alice.get("/login")
	expect(t, res, body, 200, "Sign in", "Universal Login")
	if strings.Contains(body, "ai-badge") {
		t.Fatal("the sign-in page must not reveal the AI model")
	}
	if strings.Contains(body, "Open the demo profile") {
		t.Fatal("anonymous demo sign-in must not be offered when Auth0 is configured")
	}
	res, _ = alice.do(http.MethodPost, "/demo", url.Values{}, false)
	if res.StatusCode != http.StatusNotFound && res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("anonymous /demo must be disabled with Auth0, got %d", res.StatusCode)
	}

	// First login creates an independent profile and a hardened session cookie.
	res = login(t, alice, idp, "auth0|alice", "alice@example.com", true, "/roadmap")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/skills") {
		t.Fatalf("new user must land on /skills, got %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	ck := sessionCookieOf(res)
	if ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || strings.Contains(ck.Value, ".") {
		t.Fatalf("session cookie must be an opaque HttpOnly SameSite=Lax token: %+v", ck)
	}
	res, body = alice.get("/")
	expect(t, res, body, 200, "Dev auth0|alice", "alice@example.com")

	// Second login reuses the same profile (stable iss+sub) and honours ?next.
	res = login(t, alice, idp, "auth0|alice", "changed@example.com", true, "/roadmap")
	if res.Header.Get("Location") != "/roadmap" {
		t.Fatalf("returning user must go to next, got %s", res.Header.Get("Location"))
	}
	if newCk := sessionCookieOf(res); newCk == nil || newCk.Value == ck.Value {
		t.Fatal("login must rotate the session token")
	}
	var profiles int
	if err := a.Pool.QueryRow(context.Background(), `SELECT count(*) FROM user_identities`).Scan(&profiles); err != nil || profiles != 1 {
		t.Fatalf("expected one linked identity, got %d (%v)", profiles, err)
	}

	// A second account is isolated from the first.
	bob := newClient(t, srv)
	login(t, bob, idp, "auth0|bob", "bob@example.com", true, "/")
	alice.post("/goals/activate", url.Values{"template": {"go-backend"}})
	_, body = alice.post("/roadmap/build", url.Values{})
	aliceStep := stepIDRe.FindStringSubmatch(body)[1]
	res, body = bob.post("/steps/"+aliceStep+"/status", url.Values{"status": {"skipped"}})
	expect(t, res, body, 404)
	_, body = bob.get("/api/v1/roadmap")
	if !strings.Contains(body, `"version":0`) {
		t.Fatalf("bob must not see alice's roadmap: %s", truncate(body))
	}

	// Logout revokes the server-side session and ends the Auth0 session.
	old := sessionCookieOf(login(t, alice, idp, "auth0|alice", "alice@example.com", true, "/"))
	res, _ = alice.do(http.MethodPost, "/logout", url.Values{}, false)
	loc := res.Header.Get("Location")
	if !strings.HasPrefix(loc, idp.srv.URL+"/v2/logout?") || !strings.Contains(loc, "client_id=test-client") ||
		!strings.Contains(loc, url.QueryEscape(srv.URL+"/?m=signed_out")) {
		t.Fatalf("logout must redirect to Auth0 logout with returnTo: %s", loc)
	}
	replay := newClient(t, srv)
	u, _ := url.Parse(srv.URL)
	replay.c.Jar.SetCookies(u, []*http.Cookie{{Name: "sp_sid", Value: old.Value}})
	res, _ = replay.get("/")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("revoked session token must not authenticate, got %d", res.StatusCode)
	}
	res, body = replay.get("/api/v1/profile")
	expect(t, res, body, 401)
}

func TestAuth0CallbackRejectsBadRequests(t *testing.T) {
	srv, _, idp := newAuthServer(t, nil)
	cases := []struct {
		name   string
		mutate func(c map[string]any)
		want   string
	}{
		{"wrong nonce", func(c map[string]any) { c["nonce"] = "other" }, "m=failed"},
		{"wrong audience", func(c map[string]any) { c["aud"] = "someone-else" }, "m=failed"},
		{"expired token", func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }, "m=failed"},
		{"wrong issuer", func(c map[string]any) { c["iss"] = "https://evil.example" }, "m=failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idp.claims = tc.mutate
			defer func() { idp.claims = nil }()
			c := newClient(t, srv)
			res := login(t, c, idp, "auth0|mallory", "m@example.com", true, "/")
			if !strings.Contains(res.Header.Get("Location"), tc.want) || sessionCookieOf(res) != nil {
				t.Fatalf("got %s, want %s and no session", res.Header.Get("Location"), tc.want)
			}
		})
	}

	c := newClient(t, srv)
	res, _ := c.get("/callback?code=x&state=unknown")
	if !strings.Contains(res.Header.Get("Location"), "m=state") {
		t.Fatalf("callback without a bound state must fail: %s", res.Header.Get("Location"))
	}

	// Cancelled login (user closes Universal Login): a friendly message, no session.
	res, _ = c.do(http.MethodPost, "/login", url.Values{}, false)
	_, state, _ := idp.authorize(res.Header.Get("Location"), "auth0|x", "", false)
	res, _ = c.get("/callback?" + url.Values{"error": {"access_denied"}, "error_description": {"User cancelled the login"}, "state": {state}}.Encode())
	if !strings.Contains(res.Header.Get("Location"), "m=cancelled") {
		t.Fatalf("cancelled login: %s", res.Header.Get("Location"))
	}
	res, body := c.get("/login?m=cancelled")
	expect(t, res, body, 200, "cancelled")

	// A state is single use: replaying a finished callback fails.
	res, _ = c.do(http.MethodPost, "/login", url.Values{}, false)
	code, state, _ := idp.authorize(res.Header.Get("Location"), "auth0|y", "", false)
	cb := "/callback?" + url.Values{"code": {code}, "state": {state}}.Encode()
	c.get(cb)
	attacker := newClient(t, srv)
	u, _ := url.Parse(srv.URL)
	attacker.c.Jar.SetCookies(u, []*http.Cookie{{Name: "sp_login", Value: state}})
	res, _ = attacker.get(cb)
	if !strings.Contains(res.Header.Get("Location"), "m=state") {
		t.Fatalf("replayed callback must fail: %s", res.Header.Get("Location"))
	}

	// Open redirects are not possible through ?next.
	res = login(t, newClient(t, srv), idp, "auth0|y", "", false, "//evil.example/x")
	if res.Header.Get("Location") != "/" {
		t.Fatalf("external next must be ignored: %s", res.Header.Get("Location"))
	}
}

func TestAuth0DemoAccountAndSessionExpiry(t *testing.T) {
	srv, a, idp := newAuthServer(t, map[string]string{"DEMO_ACCOUNTS": "demo@example.com, auth0|demo-by-id"})

	unverified := newClient(t, srv)
	login(t, unverified, idp, "auth0|fake-demo", "demo@example.com", false, "/")
	_, body := unverified.get("/")
	if strings.Contains(body, "Alex Rivera") {
		t.Fatal("an unverified email must not receive the demo profile")
	}

	byID := newClient(t, srv)
	login(t, byID, idp, "auth0|demo-by-id", "", false, "/")
	if _, body := byID.get("/"); !strings.Contains(body, "Alex Rivera") {
		t.Fatal("a demo account listed by Auth0 user ID must receive the demo profile")
	}

	demoUser := newClient(t, srv)
	res := login(t, demoUser, idp, "auth0|demo", "demo@example.com", true, "/")
	if !strings.Contains(res.Header.Get("Location"), "Demo+profile+ready") {
		t.Fatalf("demo account must land on the overview: %s", res.Header.Get("Location"))
	}
	res, body = demoUser.get("/")
	expect(t, res, body, 200, "Alex Rivera", "Demo account")
	_, body = demoUser.get("/api/v1/gaps")
	var g struct {
		CoveragePct int `json:"coverage_pct"`
	}
	_ = json.Unmarshal([]byte(body), &g)
	if g.CoveragePct != 48 {
		t.Fatalf("demo gap analysis changed: coverage %d%%, want 48%%", g.CoveragePct)
	}

	// Reset keeps the old demo profile (history is never deleted) and links a fresh one.
	res, _ = demoUser.do(http.MethodPost, "/settings/demo-reset", url.Values{}, false)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("demo reset: %d", res.StatusCode)
	}
	var demos int
	_ = a.Pool.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE is_demo`).Scan(&demos)
	if demos != 3 {
		t.Fatalf("reset must archive, not delete: %d demo profiles", demos)
	}
	res, body = demoUser.get("/")
	expect(t, res, body, 200, "Alex Rivera")

	// Expired sessions are rejected and the user is told why.
	if _, err := a.Pool.Exec(context.Background(), `UPDATE auth_sessions SET idle_expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	res, _ = demoUser.get("/progress")
	if loc := res.Header.Get("Location"); !strings.Contains(loc, "m=expired") || !strings.Contains(loc, "next=%2Fprogress") {
		t.Fatalf("expired session: %d %s", res.StatusCode, loc)
	}
}

func TestThemePreferencePersists(t *testing.T) {
	srv, _ := newServer(t, llm.Disabled{})
	c := newClient(t, srv)
	res, _ := c.do(http.MethodPost, "/theme", url.Values{"theme": {"dark"}}, false)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymous theme: %d", res.StatusCode)
	}
	_, body := c.get("/login")
	if !strings.Contains(body, `data-theme="dark"`) {
		t.Fatal("signed-out theme must persist via cookie")
	}
	c.do(http.MethodPost, "/demo", url.Values{}, false)
	_, body = c.get("/")
	if !strings.Contains(body, `data-theme="dark"`) {
		t.Fatal("a new profile adopts the theme chosen before sign-in")
	}
	fresh := newClient(t, srv)
	fresh.do(http.MethodPost, "/demo", url.Values{}, false)
	if _, body = fresh.get("/"); !strings.Contains(body, `data-theme="system"`) {
		t.Fatal("new profiles default to the system theme")
	}
	c.do(http.MethodPost, "/theme", url.Values{"theme": {"light"}}, false)
	for _, p := range []string{"/", "/skills", "/intel", "/roadmap", "/mentor", "/progress", "/settings"} {
		res, body = c.get(p)
		expect(t, res, body, 200, `data-theme="light"`, `aria-pressed="true"`)
	}
	res, _ = c.do(http.MethodPost, "/theme", url.Values{"theme": {"neon"}}, false)
	if res.StatusCode == http.StatusOK {
		t.Fatal("unknown theme must be rejected")
	}
}

func TestDeleteRequiresConfirmation(t *testing.T) {
	srv, _ := newServer(t, llm.Disabled{})
	c := newClient(t, srv)
	c.do(http.MethodPost, "/demo", url.Values{}, false)
	res, _ := c.do(http.MethodPost, "/profile/delete", url.Values{}, false)
	if res.StatusCode != http.StatusSeeOther || strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("delete without confirmation must not delete: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, body := c.get("/")
	expect(t, res, body, 200, "Alex Rivera")
	res, _ = c.do(http.MethodPost, "/profile/delete", url.Values{"confirm": {"DELETE"}}, false)
	if !strings.HasPrefix(res.Header.Get("Location"), "/login?m=deleted") {
		t.Fatalf("delete: %s", res.Header.Get("Location"))
	}
	res, _ = c.get("/")
	if res.StatusCode != http.StatusSeeOther {
		t.Fatal("deleted profile must be signed out")
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	srv, _, _ := newAuthServer(t, map[string]string{"RATE_LIMIT_LOGIN_PER_MINUTE": "2"})
	c := newClient(t, srv)
	var last *http.Response
	for i := 0; i < 3; i++ {
		last, _ = c.do(http.MethodPost, "/login", url.Values{}, false)
	}
	if last.StatusCode != http.StatusTooManyRequests || last.Header.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d", last.StatusCode)
	}
}

func TestAvatarFromProviderThenGravatarThenInitials(t *testing.T) {
	srv, _, idp := newAuthServer(t, nil)

	gh := newClient(t, srv)
	login(t, gh, idp, "github|42", "octo@example.com", true, "/")
	res, body := gh.get("/")
	expect(t, res, body, 200, `src="https://avatars.githubusercontent.com/u/42?v=4"`, `data-avatar`, ">DG")
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "img-src 'self' data: https://*.googleusercontent.com https://avatars.githubusercontent.com https://gravatar.com") {
		t.Fatalf("CSP must allow exactly the avatar hosts: %s", csp)
	}

	pw := newClient(t, srv)
	login(t, pw, idp, "auth0|alex", "alex@deepender.testinator.email", true, "/")
	_, body = pw.get("/")
	if !strings.Contains(body, "https://gravatar.com/avatar/8b47e8511a0f03d19530c8946a93b4054928d8dc7756c33fba6556d2c623c6f7?s=80&amp;d=404") {
		t.Fatal("verified email without a provider photo must use Gravatar")
	}

	un := newClient(t, srv)
	login(t, un, idp, "auth0|unverified", "x@example.com", false, "/")
	_, body = un.get("/")
	if strings.Contains(body, "data-avatar") {
		t.Fatal("no photo and no verified email must show initials only")
	}
}

func TestAIProviderSettingsAdminOnlyAndApplied(t *testing.T) {
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test-key-1234" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"model-a"},{"id":"model-b"}]}`)
			return
		}
		io.WriteString(w, `{"model":"model-a","choices":[{"message":{"content":"Hello from the configured provider."}}]}`)
	}))
	defer llmSrv.Close()
	srv, a, idp := newAuthServer(t, map[string]string{"ADMIN_ACCOUNTS": "boss@example.com"})
	a.UseStoredAI = true

	user := newClient(t, srv)
	login(t, user, idp, "auth0|user", "user@example.com", true, "/")
	res, body := user.get("/settings/ai")
	expect(t, res, body, 200, "Only administrators can change providers")
	if strings.Contains(body, `name="api_key"`) {
		t.Fatal("non-admins must not see the provider form")
	}
	res, _ = user.post("/settings/ai/providers", url.Values{"name": {"X"}, "api": {"openai"}, "base_url": {llmSrv.URL + "/v1"}})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("non-admin change must be refused, got %d", res.StatusCode)
	}

	admin := newClient(t, srv)
	login(t, admin, idp, "auth0|boss", "boss@example.com", true, "/")
	res, body = admin.post("/settings/ai/providers", url.Values{"name": {"Gateway"}, "api": {"openai"}, "base_url": {llmSrv.URL + "/v1"}, "api_key": {"sk-test-key-1234"}})
	expect(t, res, body, 200, "Gateway", "••••1234", "encrypted at rest")
	if strings.Contains(body, "sk-test-key-1234") {
		t.Fatal("the API key must never be echoed back")
	}
	pid := regexp.MustCompile(`/settings/ai/providers/(\d+)/models`).FindStringSubmatch(body)[1]
	res, body = admin.post("/settings/ai/providers/"+pid+"/models", url.Values{})
	expect(t, res, body, 200, `<option value="model-a">`, "2 models available")

	res, body = admin.post("/settings/ai/test", url.Values{"provider_id": {pid}, "model": {"model-a"}})
	expect(t, res, body, 200, "Hello from the configured provider.")
	res, body = admin.post("/settings/ai/chain", url.Values{"provider_0": {pid}, "model_0": {"model-a"}})
	expect(t, res, body, 200, `value="model-a"`)

	res, body = user.post("/mentor", url.Values{"message": {"hello"}})
	expect(t, res, body, 200, "Hello from the configured provider.")
}
