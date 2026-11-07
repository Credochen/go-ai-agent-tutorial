package migrations

import "embed"

// Files contains reviewed, versioned MySQL migrations for golang-migrate.
//
//go:embed *.sql
var Files embed.FS
