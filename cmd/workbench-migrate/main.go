package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	mysqlstore "go-ai-agent/internal/store/mysql"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "migration failed:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("workbench-migrate", flag.ContinueOnError)
	rollback := flags.Bool("rollback", false, "roll back exactly one migration version")
	if err := flags.Parse(args); err != nil {
		return err
	}
	dsn := os.Getenv("MYSQL_DSN")
	if dsn == "" {
		return fmt.Errorf("MYSQL_DSN is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	repository, err := mysqlstore.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer repository.Close()
	if *rollback {
		return mysqlstore.Rollback(ctx, repository.DB())
	}
	return mysqlstore.Migrate(ctx, repository.DB())
}
