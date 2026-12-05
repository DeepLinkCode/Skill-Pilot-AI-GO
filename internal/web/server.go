// Package web is the HTTP presentation layer: routing, middleware, handlers and Templ views.
// Domain packages never import it.
package web

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Deps are the collaborators a Server needs.
type Deps struct {
	Logger *slog.Logger
	Pool   *pgxpool.Pool
	Static fs.FS
}

// Server holds handler dependencies.
type Server struct {
	log    *slog.Logger
	pool   *pgxpool.Pool
	static fs.FS
}

// New creates a Server.
func New(d Deps) *Server {
	return &Server{log: d.Logger, pool: d.Pool, static: d.Static}
}

// Routes builds the HTTP handler tree.
func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(requestLogger(s.log))
	r.Use(middleware.Recoverer)
	r.Use(securityHeaders)
	r.Use(limitBody)
	r.Use(http.NewCrossOriginProtection().Handler)

	r.Handle("/static/*", http.StripPrefix("/static/", http.FileServerFS(s.static)))
	r.Get("/healthz", s.health)
	return r
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	status, code := "ok", http.StatusOK
	db := "ok"
	if err := s.pool.Ping(ctx); err != nil {
		s.log.Error("health: database ping failed", "err", err)
		status, db, code = "degraded", "unavailable", http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]string{"status": status, "database": db})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
