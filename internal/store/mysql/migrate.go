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

func Migrate(ctx context.Context, db *sql.DB) error {
	migration, err := newMigration(db)
	if err != nil {
		return err
	}
	defer migration.Close()
	if err := migration.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("mysql: migrate failed: %w", err)
	}
	return db.PingContext(ctx)
}

func Rollback(ctx context.Context, db *sql.DB) error {
	migration, err := newMigration(db)
	if err != nil {
		return err
	}
	defer migration.Close()
	if err := migration.Steps(-1); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("mysql: rollback failed: %w", err)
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
