package mysql

import (
	"context"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

type fakeMigration struct{ closed bool }

func (fakeMigration) Up() error       { return nil }
func (fakeMigration) Steps(int) error { return nil }
func (f *fakeMigration) Close() (error, error) {
	f.closed = true
	return nil, nil
}

func TestRunMigrationDoesNotCloseCallerDB(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migration := &fakeMigration{}
	mock.ExpectPing()
	if err := runMigration(context.Background(), db, migration, true); err != nil {
		t.Fatal(err)
	}
	if migration.closed {
		t.Fatal("migration closed the caller-owned database")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSplitSQLStatements(t *testing.T) {
	script := `CREATE TABLE a (id INT); -- comment; with semicolon
CREATE TABLE b (note VARCHAR(8) DEFAULT 'a;b');
/* block; comment */
CREATE INDEX idx ON a (id);`
	statements := splitSQLStatements(script)
	if len(statements) != 3 {
		t.Fatalf("statements = %d: %q", len(statements), statements)
	}
	if !strings.HasPrefix(statements[0], "CREATE TABLE a") || !strings.HasSuffix(statements[0], ";") {
		t.Fatalf("first statement = %q", statements[0])
	}
	if !strings.Contains(statements[1], "'a;b'") {
		t.Fatalf("string semicolon was split: %q", statements[1])
	}
	if !strings.Contains(statements[2], "/* block; comment */") || !strings.Contains(statements[2], "CREATE INDEX") {
		t.Fatalf("block comment statement = %q", statements[2])
	}
}

func TestSplitSQLStatementsKeepsBacktickIdentifiers(t *testing.T) {
	script := "CREATE TABLE `we;ird` (id INT);\nINSERT INTO t VALUES (1);"
	statements := splitSQLStatements(script)
	if len(statements) != 2 {
		t.Fatalf("statements = %d: %q", len(statements), statements)
	}
	if !strings.Contains(statements[0], "`we;ird`") {
		t.Fatalf("backtick semicolon was split: %q", statements[0])
	}
}
