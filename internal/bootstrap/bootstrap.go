// Package bootstrap loads and imports reference data (taxonomy, goal templates) at startup.
package bootstrap

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	skillpilot "skillpilot"
	"skillpilot/internal/goals"
	"skillpilot/internal/skills"
)

// Graph parses the embedded taxonomy into a validated graph.
func Graph() (*skills.Graph, error) {
	ext, err := skillpilot.Seeds.ReadFile("seeds/taxonomy.json")
	if err != nil {
		return nil, err
	}
	return skills.Parse(skillpilot.SkillsJSON, ext)
}

// ReferenceData validates the embedded seeds, imports the taxonomy and goal
// templates, and returns the skill graph.
func ReferenceData(ctx context.Context, pool *pgxpool.Pool) (*skills.Graph, error) {
	g, err := Graph()
	if err != nil {
		return nil, err
	}
	if err := skills.Import(ctx, pool, g); err != nil {
		return nil, err
	}
	data, err := skillpilot.Seeds.ReadFile("seeds/goals.json")
	if err != nil {
		return nil, err
	}
	if err := goals.NewStore(pool, g).SeedTemplates(ctx, data); err != nil {
		return nil, fmt.Errorf("seed goal templates: %w", err)
	}
	return g, nil
}
