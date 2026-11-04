package migrations

import "embed"

// FS contains the Goose SQL migrations bundled with the migration command.
//
//go:embed sql/*.sql
var FS embed.FS
