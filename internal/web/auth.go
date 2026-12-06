package web

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"skillpilot/internal/apperr"
	"skillpilot/internal/auth"
	"skillpilot/internal/config"
	"skillpilot/internal/demo"
	"skillpilot/internal/profile"
	"skillpilot/internal/web/views"
)

// loginMessages are the only texts shown on the sign-in page; query values are keys, never free text.
var loginMessages = map[string]views.Notice{
	"expired":    {Level: "info", Text: "Your session expired. Please sign in again."},
	"signed_out": {Level: "info", Text: "You have been signed out."},
	"cancelled":  {Level: "info", Text: "Sign-in was cancelled. You can try again whenever you are ready."},
	"denied":     {Level: "error", Text: "Your account is not allowed to sign in to SkillPilot AI."},
	"state":      {Level: "error", Text: "That sign-in link has expired or was already used. Please start again."},
	"failed":     {Level: "error", Text: "We could not complete sign-in. Please try again."},
	"provider":   {Level: "error", Text: "The sign-in service is unreachable right now. Please try again in a moment."},
	"deleted":    {Level: "info", Text: "Your SkillPilot data was deleted."},
}

func (s *Server) theme(r *http.Request) string {
	if c, err := r.Cookie(themeCookie); err == nil && profile.ValidTheme(c.Value) {
		return c.Value
	}
	return profile.ThemeSystem
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := userID(r.Context()); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	d := views.LoginData{
		Theme:    s.theme(r),
		Local:    s.Config.Auth.Mode == config.AuthLocal,
		Next:     auth.SafeReturnTo(r.URL.Query().Get("next")),
		AI:       s.aiStatus(false),
		Notice:   loginMessages[r.URL.Query().Get("m")],
		Provider: "Auth0",
	}
	code := http.StatusOK
	if d.Notice.Level == "error" {
		code = http.StatusBadRequest
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, code, views.Login(d))
}

func loginRedirect(w http.ResponseWriter, r *http.Request, msg string) {
	target := "/login"
	if msg != "" {
		target += "?m=" + url.QueryEscape(msg)
	}
	redirect(w, r, target)
}

// startLogin begins Authorization Code + PKCE: it stores state, nonce and verifier server-side,
// binds the state to this browser with a short-lived cookie and redirects to Universal Login.
func (s *Server) startLogin(w http.ResponseWriter, r *http.Request) {
	redirectURI := publicOrigin(s.Config, r) + s.Config.Auth.CallbackPath
	extra := url.Values{}
	if r.PostFormValue("screen_hint") == "signup" {
		extra.Set("screen_hint", "signup")
	}
	target, flow, err := s.OIDC.AuthCodeURL(r.Context(), redirectURI, r.PostFormValue("next"), extra)
	if err != nil {
		s.Log.Error("auth: cannot start login", "err", err)
		loginRedirect(w, r, "provider")
		return
	}
	if err := s.Auth.SaveFlow(r.Context(), flow, auth.FlowTTL); err != nil {
		s.fail(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Value: flow.State, Path: "/", HttpOnly: true,
		Secure: s.Config.Session.Secure, SameSite: http.SameSiteLaxMode, MaxAge: int(auth.FlowTTL.Seconds())})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// callback finishes the login. Every failure ends on the sign-in page with a generic message;
// details go to the server log only (never tokens or codes).
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.Config.Session.Secure, SameSite: http.SameSiteLaxMode})

	state := q.Get("state")
	c, err := r.Cookie(loginCookie)
	if state == "" || err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		s.Log.Warn("auth: callback state missing or not bound to this browser")
		loginRedirect(w, r, "state")
		return
	}
	flow, err := s.Auth.TakeFlow(r.Context(), state)
	if err != nil {
		s.Log.Warn("auth: unknown or expired login flow", "err", errors.Is(err, apperr.ErrNotFound))
		loginRedirect(w, r, "state")
		return
	}
	if e := q.Get("error"); e != "" {
		s.Log.Info("auth: provider returned error", "error", truncate(e, 60))
		switch e {
		case "access_denied":
			// Auth0 uses access_denied both for "user cancelled" and for rules/actions that reject the user.
			if strings.Contains(strings.ToLower(q.Get("error_description")), "cancel") || q.Get("error_description") == "" {
				loginRedirect(w, r, "cancelled")
			} else {
				loginRedirect(w, r, "denied")
			}
		case "login_required", "consent_required", "interaction_required":
			loginRedirect(w, r, "cancelled")
		default:
			loginRedirect(w, r, "failed")
		}
		return
	}
	code := q.Get("code")
	if code == "" || len(code) > 2048 {
		loginRedirect(w, r, "failed")
		return
	}
	if flow.RedirectURI != publicOrigin(s.Config, r)+s.Config.Auth.CallbackPath {
		s.Log.Warn("auth: callback origin differs from login origin")
		loginRedirect(w, r, "state")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	id, err := s.OIDC.Exchange(ctx, flow, code)
	if err != nil {
		s.Log.Warn("auth: code exchange or token verification failed", "invalid_token", errors.Is(err, auth.ErrInvalidToken), "err", err)
		loginRedirect(w, r, "failed")
		return
	}
	userID, created, err := s.userForIdentity(ctx, id)
	if err != nil {
		s.Log.Error("auth: cannot map identity to profile", "err", err)
		loginRedirect(w, r, "failed")
		return
	}
	if err := s.sessions.start(w, r, userID); err != nil {
		s.Log.Error("auth: cannot create session", "err", err)
		loginRedirect(w, r, "failed")
		return
	}
	if created {
		s.adoptTheme(r, userID)
	}
	s.Log.Info("auth: signed in", "user", userID, "new_profile", created)
	target := flow.ReturnTo
	if created {
		target = "/skills?flash=" + url.QueryEscape("Welcome to SkillPilot AI. Start by adding your skills.")
		if p, err := s.Profiles.Get(ctx, userID); err == nil && p.IsDemo {
			target = "/?flash=" + url.QueryEscape("Demo profile ready")
		}
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// userForIdentity returns the profile linked to id, creating an independent one on first sign-in.
// Configured demo accounts (verified email in DEMO_ACCOUNT_EMAILS) get the synthetic demo profile.
func (s *Server) userForIdentity(ctx context.Context, id auth.Identity) (int64, bool, error) {
	if uid, err := s.Auth.UserFor(ctx, id); err == nil {
		return uid, false, nil
	} else if !errors.Is(err, apperr.ErrNotFound) {
		return 0, false, err
	}
	var p profile.Profile
	var err error
	if s.isDemoIdentity(id) {
		p, err = demo.Create(ctx, s.Profiles, s.Goals)
	} else {
		p, err = s.Profiles.Create(ctx, profile.Input{DisplayName: displayName(id)}, false)
	}
	if err != nil {
		return 0, false, err
	}
	owner, linked, err := s.Auth.Link(ctx, p.ID, id)
	if err != nil || !linked {
		// Lost a race with a parallel first login, or failed: drop the empty profile we just made.
		_ = s.Profiles.Delete(ctx, p.ID)
		return owner, false, err
	}
	return p.ID, true, nil
}

// isDemoIdentity matches DEMO_ACCOUNTS entries: a verified email address, or an exact
// Auth0 user ID such as "auth0|65f..." (useful when the demo user's email is not verified).
func (s *Server) isDemoIdentity(id auth.Identity) bool {
	for _, e := range s.Config.DemoEmails {
		if strings.Contains(e, "|") {
			if e == strings.ToLower(id.Subject) {
				return true
			}
		} else if id.EmailVerified && id.Email != "" && e == id.Email {
			return true
		}
	}
	return false
}

func displayName(id auth.Identity) string {
	name := id.Name
	if name == "" || strings.Contains(name, "@") {
		name, _, _ = strings.Cut(cmpOr(id.Email, "Developer"), "@")
	}
	if r := []rune(strings.TrimSpace(name)); len(r) > 80 {
		name = string(r[:80])
	}
	if strings.TrimSpace(name) == "" {
		name = "Developer"
	}
	return name
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// logout revokes the local session, then ends the Auth0 session too.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.sessions.end(w, r)
	s.redirectAfterSignOut(w, r, "signed_out")
}

func (s *Server) redirectAfterSignOut(w http.ResponseWriter, r *http.Request, msg string) {
	if s.Config.Auth.Mode != config.AuthAuth0 {
		loginRedirect(w, r, msg)
		return
	}
	returnTo := publicOrigin(s.Config, r) + "/"
	if u, err := url.Parse(s.Config.Auth.LogoutURL); err == nil && s.Config.Auth.LogoutURL != "" {
		// Keep the configured path but return to the origin the user is on (localhost or public domain).
		returnTo = publicOrigin(s.Config, r) + cmpOr(u.EscapedPath(), "/")
	}
	if strings.Contains(returnTo, "?") {
		returnTo += "&m=" + msg
	} else {
		returnTo += "?m=" + msg
	}
	redirect(w, r, s.OIDC.LogoutURL(returnTo))
}

// Local (development-only) sign-in: one-click demo and anonymous profiles, as before D13.

func (s *Server) startDemo(w http.ResponseWriter, r *http.Request) {
	p, err := demo.Create(r.Context(), s.Profiles, s.Goals)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.adoptTheme(r, p.ID)
	if err := s.sessions.start(w, r, p.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, "/?flash=Demo+profile+ready")
}

func (s *Server) startProfile(w http.ResponseWriter, r *http.Request) {
	p, err := s.Profiles.Create(r.Context(), profile.Input{DisplayName: r.PostFormValue("display_name")}, false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.adoptTheme(r, p.ID)
	if err := s.sessions.start(w, r, p.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, "/skills?flash=Profile+created.+Add+your+skills")
}

// resetDemo gives a demo account a fresh synthetic profile. The previous demo profile and its
// history are kept in the database (detached from the identity), never deleted.
func (s *Server) resetDemo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cur, err := s.Profiles.Get(ctx, uid(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !cur.IsDemo {
		s.fail(w, r, apperr.Invalid("demo", "only demo accounts can be reset"))
		return
	}
	p, err := demo.Create(ctx, s.Profiles, s.Goals)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.Config.Auth.Mode == config.AuthAuth0 {
		if err := s.Auth.Relink(ctx, cur.ID, p.ID); err != nil {
			_ = s.Profiles.Delete(ctx, p.ID)
			s.fail(w, r, err)
			return
		}
	}
	if err := s.sessions.start(w, r, p.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, "/?flash=Demo+profile+reset")
}

// adoptTheme gives a brand-new profile the theme chosen on the sign-in page, if any.
func (s *Server) adoptTheme(r *http.Request, userID int64) {
	if t := s.theme(r); t != profile.ThemeSystem {
		if err := s.Profiles.SetTheme(r.Context(), userID, t); err != nil {
			s.Log.Warn("cannot store initial theme", "err", err)
		}
	}
}

// setTheme stores the theme on the profile (signed in) and in a cookie (for signed-out pages).
func (s *Server) setTheme(w http.ResponseWriter, r *http.Request) {
	t := r.PostFormValue("theme")
	if !profile.ValidTheme(t) {
		s.fail(w, r, apperr.Invalid("theme", "choose light, dark or system"))
		return
	}
	if id, ok := userID(r.Context()); ok {
		if err := s.Profiles.SetTheme(r.Context(), id, t); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: themeCookie, Value: t, Path: "/", MaxAge: 365 * 24 * 3600,
		HttpOnly: true, Secure: s.Config.Session.Secure, SameSite: http.SameSiteLaxMode})
	back(w, r, "/", "")
}
