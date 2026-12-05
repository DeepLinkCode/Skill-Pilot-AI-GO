package skills_test

import (
	"context"
	"testing"

	skillpilot "skillpilot"
	"skillpilot/internal/skills"
	"skillpilot/internal/testdb"
)

func TestImportIsIdempotentAndPreservesSource(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	ext, _ := skillpilot.Seeds.ReadFile("seeds/taxonomy.json")
	g, err := skills.Parse(skillpilot.SkillsJSON, ext)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := skills.Import(ctx, pool, g); err != nil {
			t.Fatalf("import: %v", err)
		}
	}
	var official, extension, edges int
	err = pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE source = 'official'),
		count(*) FILTER (WHERE source = 'extension'),
		(SELECT count(*) FROM skill_prerequisites)
		FROM skills`).Scan(&official, &extension, &edges)
	if err != nil {
		t.Fatal(err)
	}
	if official != 100 || extension == 0 || edges == 0 {
		t.Fatalf("official=%d extension=%d edges=%d", official, extension, edges)
	}
	var parent int
	if err := pool.QueryRow(ctx, `SELECT parent_id FROM skills WHERE id = 14`).Scan(&parent); err != nil || parent != 92 {
		t.Fatalf("PostgreSQL parent: %d %v", parent, err)
	}
}
