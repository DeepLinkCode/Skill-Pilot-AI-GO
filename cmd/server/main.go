// Command server runs the SkillPilot AI web application.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	skillpilot "skillpilot"
	"skillpilot/internal/app"
	"skillpilot/internal/bootstrap"
	"skillpilot/internal/config"
	"skillpilot/internal/database"
	"skillpilot/internal/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	// `skillpilot healthcheck` probes the local /healthz endpoint; it is the container
	// HEALTHCHECK, since the distroless image has no shell or curl.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func healthcheck() int {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 3 * time.Second}
	res, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		return 1
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func newLogger(cfg config.Config) *slog.Logger {
	var level slog.Level
	_ = level.UnmarshalText([]byte(cfg.LogLevel))
	opts := &slog.HandlerOptions{Level: level}
	if cfg.Production() {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

func run() error {
	if err := config.LoadDotEnv(".env"); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	logger := newLogger(cfg)
	if cfg.EphemeralSecret {
		logger.Warn("SESSION_SECRET not set; using a random secret (sessions reset on restart)")
	}
	logger.Info("configuration", "version", version, "env", cfg.Env, "base_url", cfg.CanonicalOrigin(), "origins", cfg.AllowedOrigins,
		"auth", cfg.Auth.Mode, "trusted_proxies", len(cfg.TrustedProxies), "secure_cookies", cfg.Session.Secure)
	if cfg.Auth.Mode == config.AuthLocal {
		logger.Warn("no identity provider configured: local demo sign-in is enabled (development only)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	startCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	pool, err := database.Connect(startCtx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	applied, err := database.Migrate(startCtx, pool, skillpilot.Migrations, "migrations")
	if err != nil {
		return err
	}
	if len(applied) > 0 {
		logger.Info("migrations applied", "files", applied)
	}
	graph, err := bootstrap.ReferenceData(startCtx, pool)
	if err != nil {
		return err
	}
	logger.Info("reference data ready", "skills", graph.Len())

	provider := app.ProviderFromConfig(cfg.LLM)
	logger.Info("llm provider", "name", provider.Name(), "enabled", cfg.LLM.Enabled())
	application := app.New(cfg, logger, pool, graph, provider)
	application.UseStoredAI = true

	static, err := fs.Sub(skillpilot.Static, "web/static")
	if err != nil {
		return err
	}
	srv := web.New(application, static)
	go purgeSessions(ctx, application, logger)

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      cfg.LLM.Timeout*4 + 30*time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.HTTPAddr)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		logger.Info("shutting down")
	}
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelShutdown()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		return err
	}
	logger.Info("stopped")
	return nil
}

// purgeSessions removes expired sessions and abandoned logins every hour.
func purgeSessions(ctx context.Context, a *app.App, logger *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if n, err := a.Auth.Purge(pctx); err != nil && ctx.Err() == nil {
			logger.Warn("session purge failed", "err", err)
		} else if n > 0 {
			logger.Info("expired sessions purged", "rows", n)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
