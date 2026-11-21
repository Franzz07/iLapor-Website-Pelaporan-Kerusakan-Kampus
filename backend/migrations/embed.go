package migrations

import "embed"

// Files embeds all versioned SQL migration files (*.up.sql and *.down.sql).
//
//go:embed *.sql
var Files embed.FS
