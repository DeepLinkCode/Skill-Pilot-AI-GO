// Command server runs the SkillPilot AI web application.
package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	skillpilot "skillpilot"
	"skillpilot/internal/app"
	"skillpilot/internal/bootstrap"
	"skillpilot/internal/config"
	"skillpilot/internal/database"
	"skillpilot/internal/web"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(logger); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	if err := config.LoadDotEnv(".env"); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.EphemeralSecret {
		logger.Warn("SESSION_SECRET not set; using a random secret (sessions reset on restart)")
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

	static, err := fs.Sub(skillpilot.Static, "web/static")
	if err != nil {
		return err
	}
	srv := web.New(application, static, os.Getenv("COOKIE_SECURE") == "true")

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
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()
	return httpServer.Shutdown(shutdownCtx)
}
