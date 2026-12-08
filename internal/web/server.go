// Package web is the HTTP presentation layer: routing, middleware, handlers and Templ views.
// Domain packages never import it.
package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"skillpilot/internal/app"
	"skillpilot/internal/apperr"
	"skillpilot/internal/config"
	"skillpilot/internal/web/views"
)

// Server holds handler dependencies.
type Server struct {
	*app.App
	static   fs.FS
	sessions sessions
	// loginLimit guards sign-in endpoints per IP; llmLimit guards LLM-backed endpoints per user.
	loginLimit, llmLimit *rateLimiter
}

// New creates a Server. Cookie flags, origins and proxies come from a.Config.
func New(a *app.App, static fs.FS) *Server {
	views.AssetVersion = assetVersion(static)
	return &Server{App: a, static: static,
		sessions:   sessions{store: a.Auth, cfg: a.Config.Session},
		loginLimit: newRateLimiter(a.Config.LoginRatePerMinute, max(1, a.Config.LoginRatePerMinute/2)),
		llmLimit:   newRateLimiter(a.Config.LLMRatePerMinute, max(1, a.Config.LLMRatePerMinute/2)),
	}
}

// Routes builds the HTTP handler tree.
func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(proxyAware{trusted: s.Config.TrustedProxies}.handler)
	r.Use(requestLogger(s.Log))
	r.Use(recoverer(s.Log))
	r.Use(securityHeaders)
	r.Use(enforceOrigin(s.Config))
	r.Use(limitBody)
	r.Use(s.crossOrigin().Handler)
	r.NotFound(s.notFound)
	r.MethodNotAllowed(s.methodNotAllowed)

	r.Handle("/static/*", cacheStatic(http.StripPrefix("/static/", http.FileServerFS(s.static))))
	r.Get("/healthz", s.health)

	// Public, read-only shared roadmaps. No session is loaded: the token alone grants access.
	r.With(timeoutCtx(10*time.Second), noStore, noIndex, s.limit(s.loginLimit)).Get("/share/{token}", s.sharedRoadmap)

	r.Group(func(r chi.Router) {
		r.Use(timeoutCtx(20 * time.Second))
		r.Use(s.sessions.load)
		r.Use(noStore)
		r.Get("/login", s.loginPage)
		r.Post("/theme", s.setTheme)
		r.Post("/logout", s.logout)
		if s.Config.Auth.Mode == config.AuthAuth0 {
			// The callback needs no limit: it only succeeds with a single-use state bound to this browser.
			r.Get(s.Config.Auth.CallbackPath, s.callback)
		}
		r.Group(func(r chi.Router) {
			r.Use(s.limit(s.loginLimit))
			if s.Config.Auth.Mode == config.AuthAuth0 {
				r.Post("/login", s.startLogin)
			} else {
				r.Post("/demo", s.startDemo)
				r.Post("/start", s.startProfile)
			}
		})
	})

	r.Group(func(r chi.Router) {
		r.Use(s.sessions.load)
		r.Use(noStore)
		r.Use(s.requireUser)
		r.Group(func(r chi.Router) {
			r.Use(timeoutCtx(20 * time.Second))
			r.Get("/", s.overview)
			r.Get("/skills", s.skillsPage)
			r.Post("/skills", s.saveSkill)
			r.Post("/skills/{skillID}/delete", s.deleteSkill)
			r.Post("/skills/import/preview", s.importPreview)
			r.Post("/skills/import", s.importSkills)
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
			r.Get("/roadmap/export.md", s.exportMarkdown)
			r.Get("/roadmap/export.ics", s.exportICS)
			r.Post("/roadmap/share", s.createShare)
			r.Post("/roadmap/share/revoke", s.revokeShare)
			r.Post("/steps/{stepID}/status", s.stepStatus)
			r.Post("/steps/{stepID}/move", s.moveStep)
			r.Post("/steps/{stepID}/accept-level", s.acceptLevel)

			r.Get("/progress", s.progressPage)
			r.Get("/library", s.libraryPage)
			r.Get("/mentor", s.mentorPage)
			r.Post("/mentor/clear", s.clearMentor)
			r.Post("/mentor/actions/{actionID}/approve", s.decideAction(true))
			r.Post("/mentor/actions/{actionID}/reject", s.decideAction(false))
			r.Get("/settings", s.settingsPage)
			r.Post("/settings/simulate", s.setFailureMode)
			r.Get("/settings/ai", s.aiSettingsPage)
			r.Post("/settings/ai/providers", s.adminOnly(s.saveAIProvider))
			r.Post("/settings/ai/providers/{providerID}/delete", s.adminOnly(s.deleteAIProvider))
			r.Post("/settings/ai/chain", s.adminOnly(s.saveAIChain))
			r.Post("/settings/demo-reset", s.resetDemo)

			r.Get("/api/v1/profile", s.apiProfile)
			r.Get("/api/v1/gaps", s.apiGaps)
			r.Get("/api/v1/roadmap", s.apiRoadmap)
		})
		// LLM-backed endpoints get a longer budget than ordinary pages.
		r.Group(func(r chi.Router) {
			r.Use(timeoutCtx(s.Config.LLM.Timeout*4 + 10*time.Second))
			r.Use(s.limit(s.llmLimit))
			r.Post("/mentor", s.sendMentor)
			r.Post("/mentor/stream", s.streamMentor)
			r.Post("/api/v1/mentor", s.apiMentor)
			r.Post("/steps/{stepID}/submit", s.submitAssignment)
			r.Post("/library/{stepID}/guide", s.generateGuide)
			r.Post("/settings/ai/providers/{providerID}/models", s.adminOnly(s.aiModels))
			r.Post("/settings/ai/test", s.adminOnly(s.testAIModel))
		})
	})
	return r
}

// requireUser lets only requests with a valid session through. Everyone else gets 401 (API),
// or is sent to the sign-in page with the original path preserved (pages).
func (s *Server) requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expired := sessionExpired(r)
		if id, ok := userID(r.Context()); ok {
			_, err := s.Profiles.Get(r.Context(), id)
			if err == nil {
				next.ServeHTTP(w, r)
				return
			}
			if !errors.Is(err, apperr.ErrNotFound) {
				s.fail(w, r, err)
				return
			}
			s.sessions.end(w, r)
			expired = true
		}
		if isJSON(r) {
			w.Header().Set("WWW-Authenticate", `Session realm="SkillPilot AI"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return
		}
		target := "/login"
		q := url.Values{}
		if r.Method == http.MethodGet && r.URL.Path != "/" {
			q.Set("next", r.URL.RequestURI())
		}
		if expired {
			q.Set("m", "expired")
		}
		if len(q) > 0 {
			target += "?" + q.Encode()
		}
		redirect(w, r, target)
	})
}

// assetVersion hashes the static files so their URLs change whenever their content does.
func assetVersion(static fs.FS) string {
	h := sha256.New()
	_ = fs.WalkDir(static, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, err := fs.ReadFile(static, p); err == nil {
				h.Write([]byte(p))
				h.Write(b)
			}
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// crossOrigin rejects cross-site state-changing requests (CSRF). Every allowed origin is trusted
// so the same instance works on localhost and behind the HTTPS proxy.
func (s *Server) crossOrigin() *http.CrossOriginProtection {
	c := http.NewCrossOriginProtection()
	for _, o := range s.Config.AllowedOrigins {
		_ = c.AddTrustedOrigin(o)
	}
	return c
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	status, db, code := "ok", "ok", http.StatusOK
	if err := s.Pool.Ping(ctx); err != nil {
		s.Log.Error("health: database ping failed", "err", err)
		status, db, code = "degraded", "unavailable", http.StatusServiceUnavailable
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, code, map[string]string{"status": status, "database": db})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
