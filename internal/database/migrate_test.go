package database_test

import (
	"context"
	"os"
	"testing"
	"testing/fstest"

	skillpilot "skillpilot"
	"skillpilot/internal/database"
	"skillpilot/internal/testdb"
)

func TestMigrateIsIdempotent(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()

	// testdb.New already applied every migration; a second run must be a no-op.
	applied, err := database.Migrate(ctx, pool, skillpilot.Migrations, "migrations")
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(applied) != 0 {
		t.Fatalf("expected no new migrations, got %v", applied)
	}
}

func TestMigrateRollsBackFailedFile(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	bad := fstest.MapFS{
		"m/900_bad.sql": {Data: []byte("CREATE TABLE half_done (id int); SELECT * FROM does_not_exist;")},
	}
	if _, err := database.Migrate(ctx, pool, bad, "m"); err == nil {
		t.Fatal("expected failure")
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('half_done') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("failed migration must be rolled back atomically")
	}
}

func TestConnectFailsFastOnUnreachableDatabase(t *testing.T) {
	if os.Getenv("SKIP_DB_TESTS") != "" {
		t.Skip()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3e9)
	defer cancel()
	if _, err := database.Connect(ctx, "postgres://x:y@127.0.0.1:1/none?sslmode=disable&connect_timeout=1"); err == nil {
		t.Fatal("expected connection error")
	}
}
