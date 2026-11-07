package migrations

import "embed"

// Files contains reviewed, versioned MySQL migrations for golang-migrate.
// MySQL DDL auto-commits: a mid-file failure can leave earlier statements applied and
// schema_migrations dirty. Recovery requires inspecting/restoring the schema and a
// reviewed explicit Force to the verified version; this project never auto-forces.
//
//go:embed *.sql
var Files embed.FS
