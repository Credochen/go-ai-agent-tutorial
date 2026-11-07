package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migratemysql "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"go-ai-agent/migrations"
)

// Migrate leaves the caller-owned DB open. MySQL DDL is non-transactional;
// a partial failure can mark migrate dirty and requires reviewed manual repair, never automatic Force.
func Migrate(ctx context.Context, db *sql.DB) error {
	migration, err := newMigration(db)
	if err != nil {
		return err
	}
	return runMigration(ctx, db, migration, true)
}

func Rollback(ctx context.Context, db *sql.DB) error {
	migration, err := newMigration(db)
	if err != nil {
		return err
	}
	return runMigration(ctx, db, migration, false)
}

type migrationRunner interface {
	Up() error
	Steps(int) error
}

func runMigration(ctx context.Context, db *sql.DB, migration migrationRunner, up bool) error {
	var err error
	if up {
		err = migration.Up()
	} else {
		err = migration.Steps(-1)
	}
	if err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("mysql: migration failed: %w", err)
	}
	return db.PingContext(ctx)
}

func newMigration(db *sql.DB) (*migrate.Migrate, error) {
	source, err := iofs.New(migrations.Files, ".")
	if err != nil {
		return nil, fmt.Errorf("mysql: migration source: %w", err)
	}
	database, err := migratemysql.WithInstance(db, &migratemysql.Config{})
	if err != nil {
		return nil, fmt.Errorf("mysql: migration driver: %w", err)
	}
	migration, err := migrate.NewWithInstance("iofs", source, "mysql", database)
	if err != nil {
		return nil, fmt.Errorf("mysql: migration setup: %w", err)
	}
	migration.LockTimeout = migrationLockTimeout
	return migration, nil
}

const migrationLockTimeout = 30 * time.Second
