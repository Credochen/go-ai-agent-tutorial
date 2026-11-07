package mysql

import (
	"context"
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
