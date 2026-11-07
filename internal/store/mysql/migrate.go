package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migratedatabase "github.com/golang-migrate/migrate/v4/database"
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
	migration, err := migrate.NewWithInstance("iofs", source, "mysql", &statementSplittingDriver{Driver: database})
	if err != nil {
		return nil, fmt.Errorf("mysql: migration setup: %w", err)
	}
	migration.LockTimeout = migrationLockTimeout
	return migration, nil
}

// statementSplittingDriver splits each migration file into single statements
// and executes them one by one. The upstream mysql driver otherwise submits
// the whole file as one statement, which MySQL rejects with a syntax error
// unless the connection enables multiStatements; runtime connections should
// keep multi-statement disabled.
type statementSplittingDriver struct {
	migratedatabase.Driver
}

func (d *statementSplittingDriver) Run(migration io.Reader) error {
	content, err := io.ReadAll(migration)
	if err != nil {
		return err
	}
	for _, statement := range splitSQLStatements(string(content)) {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if err := d.Driver.Run(strings.NewReader(statement)); err != nil {
			return err
		}
	}
	return nil
}

// splitSQLStatements splits a script on top-level semicolons while honoring
// single-quoted strings, backtick identifiers, and SQL comments.
func splitSQLStatements(script string) []string {
	statements := make([]string, 0)
	var current strings.Builder
	inSingle := false
	inBacktick := false
	inLineComment := false
	inBlockComment := false
	for index := 0; index < len(script); index++ {
		ch := script[index]
		next := byte(0)
		if index+1 < len(script) {
			next = script[index+1]
		}
		switch {
		case inLineComment:
			current.WriteByte(ch)
			if ch == '\n' {
				inLineComment = false
			}
		case inBlockComment:
			current.WriteByte(ch)
			if ch == '*' && next == '/' {
				current.WriteByte(next)
				index++
				inBlockComment = false
			}
		case inSingle:
			current.WriteByte(ch)
			if ch == '\'' {
				if next == '\'' {
					current.WriteByte(next)
					index++
				} else {
					inSingle = false
				}
			}
		case inBacktick:
			current.WriteByte(ch)
			if ch == '`' {
				inBacktick = false
			}
		case ch == '\'' && next == '\'':
			current.WriteByte(ch)
			current.WriteByte(next)
			index++
			inSingle = false
		case ch == '\'':
			current.WriteByte(ch)
			inSingle = true
		case ch == '`':
			current.WriteByte(ch)
			inBacktick = true
		case ch == '-' && next == '-':
			current.WriteByte(ch)
			current.WriteByte(next)
			index++
			inLineComment = true
		case ch == '/' && next == '*':
			current.WriteByte(ch)
			current.WriteByte(next)
			index++
			inBlockComment = true
		case ch == ';':
			current.WriteByte(ch)
			statements = append(statements, current.String())
			current.Reset()
		default:
			current.WriteByte(ch)
		}
	}
	if remainder := current.String(); strings.TrimSpace(remainder) != "" {
		statements = append(statements, remainder)
	}
	return statements
}

const migrationLockTimeout = 30 * time.Second
