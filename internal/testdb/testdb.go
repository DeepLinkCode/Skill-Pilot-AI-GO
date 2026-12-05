// Package testdb provisions an isolated, fully migrated PostgreSQL database per test.
//
// It connects to TEST_DATABASE_URL (default: the docker-compose database). When the
// server is unreachable, tests are skipped unless REQUIRE_DB=1 is set, in which case they fail.
package testdb

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	skillpilot "skillpilot"
	"skillpilot/internal/database"
)

const defaultURL = "postgres://skillpilot:skillpilot@localhost:5433/skillpilot?sslmode=disable"

var counter atomic.Int64

// URL returns the admin connection string used for tests.
func URL() string {
	if v := os.Getenv("TEST_DATABASE_URL"); v != "" {
		return v
	}
	return defaultURL
}

// New creates a fresh database, applies all migrations and returns a pool to it.
// The database is dropped when the test finishes.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, URL())
	if err != nil {
		if os.Getenv("REQUIRE_DB") == "1" {
			t.Fatalf("test database unavailable: %v", err)
		}
		t.Skipf("skipping: test database unavailable (%v); start it with `docker compose up -d db`", err)
	}
	defer admin.Close(ctx)

	name := fmt.Sprintf("sp_test_%d_%d_%d", os.Getpid(), time.Now().UnixNano()%1e6, counter.Add(1))
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("create test database: %v", err)
	}

	u, err := url.Parse(URL())
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	u.Path = "/" + name
	pool, err := database.Connect(ctx, u.String())
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c, err := pgx.Connect(ctx, URL())
		if err != nil {
			return
		}
		defer c.Close(ctx)
		_, _ = c.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	})

	if _, err := database.Migrate(ctx, pool, skillpilot.Migrations, "migrations"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pool
}
