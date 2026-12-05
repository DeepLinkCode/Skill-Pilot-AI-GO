package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type taxonomyFile struct {
	Version       int     `json:"version"`
	About         string  `json:"about"`
	Extensions    []Skill `json:"extensions"`
	Prerequisites []struct {
		Skill    int    `json:"skill"`
		Requires []int  `json:"requires"`
		Note     string `json:"note,omitempty"`
	} `json:"prerequisites"`
}

// Parse decodes the official skills.json and the SkillPilot taxonomy extension
// file and returns a validated Graph. Unknown JSON fields are rejected.
func Parse(official, extension []byte) (*Graph, error) {
	var base []Skill
	if err := decodeStrict(official, &base); err != nil {
		return nil, fmt.Errorf("decode skills.json: %w", err)
	}
	var ext taxonomyFile
	if err := decodeStrict(extension, &ext); err != nil {
		return nil, fmt.Errorf("decode taxonomy extension: %w", err)
	}
	all := make([]Skill, 0, len(base)+len(ext.Extensions))
	for _, s := range base {
		s.Source = SourceOfficial
		all = append(all, s)
	}
	for _, s := range ext.Extensions {
		s.Source = SourceExtension
		all = append(all, s)
	}
	prereqs := map[int][]int{}
	for _, p := range ext.Prerequisites {
		prereqs[p.Skill] = append(prereqs[p.Skill], p.Requires...)
	}
	return NewGraph(all, prereqs)
}

func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("unexpected trailing data")
	}
	return nil
}

// Import writes the validated graph into PostgreSQL in a single transaction.
// It is idempotent: skills are upserted and prerequisite edges are replaced.
func Import(ctx context.Context, pool *pgxpool.Pool, g *Graph) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		for _, s := range g.ordered {
			batch.Queue(`INSERT INTO skills (id, name, source) VALUES ($1, $2, $3)
				ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, source = EXCLUDED.source`,
				s.ID, s.Name, string(s.Source))
		}
		// Parents are set in a second pass so insertion order never violates the FK.
		for _, s := range g.ordered {
			batch.Queue(`UPDATE skills SET parent_id = $2 WHERE id = $1`, s.ID, s.ParentID)
		}
		batch.Queue(`DELETE FROM skill_prerequisites`)
		for _, s := range g.ordered {
			for _, p := range g.prereqs[s.ID] {
				batch.Queue(`INSERT INTO skill_prerequisites (skill_id, prerequisite_id) VALUES ($1, $2)`, s.ID, p)
			}
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return fmt.Errorf("import skills: %w", err)
		}
		return nil
	})
}
