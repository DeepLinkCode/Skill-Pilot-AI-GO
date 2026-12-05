// Package skillpilot exposes the files embedded into the SkillPilot binary:
// the official skill taxonomy, curated seed data, SQL migrations and static assets.
package skillpilot

import "embed"

// SkillsJSON is the official starter taxonomy, embedded unchanged.
//
//go:embed skills.json
var SkillsJSON []byte

// Migrations holds ordered SQL migration files.
//
//go:embed migrations/*.sql
var Migrations embed.FS

// Seeds holds curated application seed data (taxonomy extensions, demo goals).
//
//go:embed seeds/*.json
var Seeds embed.FS

// Static holds CSS, JavaScript and other browser assets.
//
//go:embed web/static
var Static embed.FS
