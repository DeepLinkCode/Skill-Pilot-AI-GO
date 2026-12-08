package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"

	"skillpilot/internal/apperr"
	"skillpilot/internal/auth"
	"skillpilot/internal/config"
	"skillpilot/internal/llm"
	"skillpilot/internal/web/views"
)

func isHTMX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

func isJSON(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/")
}

// render writes a component with the given status.
func (s *Server) render(w http.ResponseWriter, r *http.Request, code int, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := c.Render(r.Context(), w); err != nil {
		s.Log.Error("render failed", "path", r.URL.Path, "err", err)
	}
}

// redirect sends the browser to path; HTMX requests get HX-Location so they swap the page.
func redirect(w http.ResponseWriter, r *http.Request, path string) {
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", path)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// toast attaches a notification message shown by app.js after an HTMX swap.
func toast(w http.ResponseWriter, msg string) {
	w.Header().Set("HX-Trigger", toastHeader(msg, "info"))
}

func toastHeader(msg, level string) string {
	b, _ := json.Marshal(map[string]map[string]string{"toast": {"msg": msg, "level": level}})
	return asciiJSON(b)
}

// asciiJSON escapes non-ASCII runes as \uXXXX: browsers expose header values as
// Latin-1, so raw UTF-8 in HX-Trigger would be garbled.
func asciiJSON(b []byte) string {
	var sb strings.Builder
	for _, r := range string(b) {
		switch {
		case r < 128:
			sb.WriteRune(r)
		case r > 0xFFFF:
			r1, r2 := utf16.EncodeRune(r)
			fmt.Fprintf(&sb, `\u%04x\u%04x`, r1, r2)
		default:
			fmt.Fprintf(&sb, `\u%04x`, r)
		}
	}
	return sb.String()
}

// back redirects non-HTMX form posts to the referring page (same-origin only) with a flash message.
func back(w http.ResponseWriter, r *http.Request, fallback, msg string) {
	target := fallback
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host && ref.Path != "" {
		target = ref.Path
	}
	if msg != "" {
		target += "?flash=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// statusFor maps domain errors to HTTP status codes and safe messages.
func (s *Server) statusFor(r *http.Request, err error) (int, string) {
	var ve *apperr.ValidationError
	switch {
	case errors.As(err, &ve):
		return http.StatusUnprocessableEntity, ve.Error()
	case errors.Is(err, apperr.ErrNotFound):
		return http.StatusNotFound, "Not found."
	case errors.Is(err, apperr.ErrConflict):
		return http.StatusConflict, strings.TrimPrefix(err.Error(), "conflict: ")
	case errors.Is(err, r.Context().Err()) && r.Context().Err() != nil:
		return http.StatusGatewayTimeout, "The request took too long. Please try again."
	}
	s.Log.Error("request failed", "path", r.URL.Path, "err", err)
	return http.StatusInternalServerError, "Something went wrong on our side. Please try again."
}

// fail reports err: JSON for the API, an error toast for HTMX and a flash redirect otherwise.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	code, msg := s.statusFor(r, err)
	switch {
	case isJSON(r):
		writeJSON(w, code, map[string]string{"error": msg})
	case isHTMX(r):
		w.Header().Set("HX-Trigger", toastHeader(msg, "error"))
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(code)
	default:
		if r.Method == http.MethodGet {
			s.errorPage(w, r, code, msg)
			return
		}
		back(w, r, "/", msg)
	}
}

// errorPage renders a branded error page without internal details.
func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, code int, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, code, views.ErrorPage(s.theme(r), code, http.StatusText(code), msg))
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	if isJSON(r) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Not found."})
		return
	}
	s.errorPage(w, r, http.StatusNotFound, "The page you are looking for does not exist.")
}

func (s *Server) methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	if isJSON(r) {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed."})
		return
	}
	s.errorPage(w, r, http.StatusMethodNotAllowed, "That action is not available here.")
}

func pathInt64(r *http.Request, name string) (int64, error) {
	v, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	if err != nil || v <= 0 {
		return 0, apperr.ErrNotFound
	}
	return v, nil
}

func formInt(r *http.Request, name string, def int) (int, error) {
	v := strings.TrimSpace(r.PostFormValue(name))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, apperr.Invalid(name, "must be a whole number")
	}
	return n, nil
}

func formFloat(r *http.Request, name string) (float64, error) {
	v := strings.TrimSpace(r.PostFormValue(name))
	if v == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, apperr.Invalid(name, "must be a number")
	}
	return f, nil
}

func (s *Server) chrome(r *http.Request, title, active string) (views.Chrome, error) {
	uid, _ := userID(r.Context())
	p, err := s.Profiles.Get(r.Context(), uid)
	if err != nil {
		return views.Chrome{}, err
	}
	c := views.Chrome{Title: title, Active: active, User: p, AI: s.aiStatusFor(r.Context(), p.FailureMode),
		Flash: truncate(r.URL.Query().Get("flash"), 200), Theme: p.Theme, Path: r.URL.Path}
	if s.Config.Auth.Mode == config.AuthAuth0 {
		if id, err := s.Auth.IdentityOf(r.Context(), p.ID); err == nil {
			c.Email = id.Email
			c.Avatar = auth.AvatarURL(id)
		}
	}
	return c, nil
}

// aiStatusFor reports the live primary model: the chain saved in Settings, else the env model.
func (s *Server) aiStatusFor(ctx context.Context, failureMode string) views.AIStatus {
	ai := s.aiStatus(failureMode)
	if s.UseStoredAI {
		if chain, err := s.AI.Chain(ctx); err == nil && len(chain) > 0 {
			ai.Configured, ai.Name = true, chain[0].Model
		}
	}
	return ai
}

func (s *Server) aiStatus(failureMode string) views.AIStatus {
	m := llm.FailureMode(failureMode)
	ai := views.AIStatus{Configured: s.Config.LLM.Enabled(), Name: s.Config.LLM.Model}
	if m != llm.FailNone && m.Valid() {
		ai.Simulated, ai.FailureMode, ai.FailureLabel = true, string(m), m.Label()
	}
	return ai
}

func uid(r *http.Request) int64 { id, _ := userID(r.Context()); return id }

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// skillByName resolves a form's skill_name (or skill_id) to an ID in the graph.
func (s *Server) skillByName(r *http.Request) (int, error) {
	if id, err := formInt(r, "skill_id", 0); err == nil && id > 0 {
		if _, ok := s.Graph.Get(id); ok {
			return id, nil
		}
		return 0, apperr.Invalid("skill_id", "unknown skill")
	}
	name := strings.TrimSpace(r.PostFormValue("skill_name"))
	for _, sk := range s.Graph.All() {
		if strings.EqualFold(sk.Name, name) {
			return sk.ID, nil
		}
	}
	if m := s.Graph.Search(name, 1); name != "" && len(m) == 1 {
		return m[0].ID, nil
	}
	return 0, apperr.Invalid("skill_id", "pick a skill from the list")
}
