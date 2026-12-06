package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"skillpilot/internal/auth"
	"skillpilot/internal/config"
)

const (
	// sessionCookie carries the random server-side session token (never a user ID).
	sessionCookie = "sp_sid"
	// loginCookie binds a pending OIDC login to the browser that started it.
	loginCookie = "sp_login"
	// themeCookie remembers the theme for signed-out pages; signed-in users use their profile setting.
	themeCookie = "sp_theme"
)

type ctxKey int

const (
	userIDKey ctxKey = iota + 1
	tokenKey
	expiredKey
	originKey
	clientIPKey
)

// sessions issues and verifies server-side session cookies.
type sessions struct {
	store *auth.Store
	cfg   config.SessionConfig
}

func (s sessions) sameSite() http.SameSite {
	if s.cfg.SameSite == "strict" {
		return http.SameSiteStrictMode
	}
	return http.SameSiteLaxMode
}

// start creates a session for userID and sets its cookie. Any previous session of this
// browser is revoked first, so a login always rotates the token (no session fixation).
func (s sessions) start(w http.ResponseWriter, r *http.Request, userID int64) error {
	if old := sessionToken(r); old != "" {
		_ = s.store.DeleteSession(r.Context(), old)
	}
	token, sess, err := s.store.CreateSession(r.Context(), userID, s.cfg.IdleTimeout, s.cfg.MaxLifetime)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, Secure: s.cfg.Secure, SameSite: s.sameSite(),
		Expires: sess.ExpiresAt, MaxAge: int(time.Until(sess.ExpiresAt).Seconds()),
	})
	return nil
}

func (s sessions) clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.cfg.Secure, SameSite: s.sameSite()})
}

// end revokes the current session and clears its cookie.
func (s sessions) end(w http.ResponseWriter, r *http.Request) {
	if t := sessionToken(r); t != "" {
		_ = s.store.DeleteSession(r.Context(), t)
	}
	s.clear(w)
}

// load attaches the verified user ID (if any) to the request context. Unknown or expired
// tokens are removed from the browser.
func (s sessions) load(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
			sess, err := s.store.Session(r.Context(), c.Value, s.cfg.IdleTimeout)
			switch {
			case err == nil:
				ctx := context.WithValue(r.Context(), userIDKey, sess.UserID)
				r = r.WithContext(context.WithValue(ctx, tokenKey, c.Value))
			case errors.Is(err, auth.ErrNoSession):
				s.clear(w)
				r = r.WithContext(context.WithValue(r.Context(), expiredKey, true))
			default:
				http.Error(w, "Service temporarily unavailable.", http.StatusServiceUnavailable)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func sessionToken(r *http.Request) string {
	if t, ok := r.Context().Value(tokenKey).(string); ok {
		return t
	}
	return ""
}

// sessionExpired reports whether the browser presented a session that is no longer valid.
func sessionExpired(r *http.Request) bool { v, _ := r.Context().Value(expiredKey).(bool); return v }

func userID(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(userIDKey).(int64)
	return id, ok
}
