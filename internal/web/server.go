// Package web is the HTTP presentation layer: routing, middleware, handlers and Templ views.
// Domain packages never import it.
package web

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"skillpilot/internal/app"
)

// Server holds handler dependencies.
type Server struct {
	*app.App
	static   fs.FS
	sessions sessions
}

// New creates a Server. secure marks the session cookie Secure (use behind HTTPS).
func New(a *app.App, static fs.FS, secure bool) *Server {
	return &Server{App: a, static: static, sessions: sessions{secret: a.Config.SessionSecret, secure: secure}}
}

// Routes builds the HTTP handler tree.
func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(requestLogger(s.Log))
	r.Use(middleware.Recoverer)
	r.Use(securityHeaders)
	r.Use(limitBody)
	r.Use(http.NewCrossOriginProtection().Handler)
	r.Use(s.sessions.load)

	r.Handle("/static/*", http.StripPrefix("/static/", http.FileServerFS(s.static)))
	r.Get("/healthz", s.health)

	r.Group(func(r chi.Router) {
		r.Use(timeoutCtx(20 * time.Second))
		r.Post("/demo", s.startDemo)
		r.Post("/start", s.startProfile)
		r.Post("/logout", s.logout)
	})

	r.Group(func(r chi.Router) {
		r.Use(s.requireUser)
		r.Group(func(r chi.Router) {
			r.Use(timeoutCtx(20 * time.Second))
			r.Get("/", s.overview)
			r.Get("/skills", s.skillsPage)
			r.Post("/skills", s.saveSkill)
			r.Post("/skills/{skillID}/delete", s.deleteSkill)
			r.Post("/profile", s.saveProfile)
			r.Post("/profile/delete", s.deleteProfile)

			r.Get("/intel", s.intelPage)
			r.Post("/goals", s.createGoal)
			r.Post("/goals/activate", s.activateTemplate)
			r.Post("/goals/switch", s.switchGoal)
			r.Post("/goals/{goalID}/requirements", s.setRequirement)
			r.Post("/goals/{goalID}/requirements/{skillID}/delete", s.deleteRequirement)

			r.Get("/roadmap", s.roadmapPage)
			r.Post("/roadmap/build", s.buildRoadmap)
			r.Post("/steps/{stepID}/status", s.stepStatus)
			r.Post("/steps/{stepID}/move", s.moveStep)
			r.Post("/steps/{stepID}/accept-level", s.acceptLevel)

			r.Get("/progress", s.progressPage)
			r.Get("/mentor", s.mentorPage)
			r.Post("/mentor/clear", s.clearMentor)
			r.Get("/settings", s.settingsPage)
			r.Post("/settings/simulate", s.toggleSimulate)

			r.Get("/api/v1/profile", s.apiProfile)
			r.Get("/api/v1/gaps", s.apiGaps)
			r.Get("/api/v1/roadmap", s.apiRoadmap)
		})
		// LLM-backed endpoints get a longer budget than ordinary pages.
		r.Group(func(r chi.Router) {
			r.Use(timeoutCtx(s.Config.LLM.Timeout*4 + 10*time.Second))
			r.Post("/mentor", s.sendMentor)
			r.Post("/api/v1/mentor", s.apiMentor)
			r.Post("/steps/{stepID}/submit", s.submitAssignment)
		})
	})
	return r
}

func (s *Server) requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := userID(r.Context()); ok {
			if _, err := s.Profiles.Get(r.Context(), id); err == nil {
				next.ServeHTTP(w, r)
				return
			}
			s.sessions.clear(w)
		}
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			s.landing(w, r)
			return
		}
		if isJSON(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "no profile; POST /demo or /start first"})
			return
		}
		redirect(w, r, "/")
	})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	status, db, code := "ok", "ok", http.StatusOK
	if err := s.Pool.Ping(ctx); err != nil {
		s.Log.Error("health: database ping failed", "err", err)
		status, db, code = "degraded", "unavailable", http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]string{"status": status, "database": db, "llm": s.Provider.Name()})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
