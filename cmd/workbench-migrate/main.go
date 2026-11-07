package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"

	mysqlstore "go-ai-agent/internal/store/mysql"
	"go-ai-agent/internal/store/qdrant"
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
	if err := mysqlstore.Migrate(ctx, repository.DB()); err != nil {
		return err
	}
	if baseURL := os.Getenv("QDRANT_URL"); baseURL != "" {
		collection := getenv("QDRANT_COLLECTION", "workbench")
		dimension := 64
		if raw := os.Getenv("QDRANT_DIMENSION"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed <= 0 {
				return fmt.Errorf("invalid QDRANT_DIMENSION %q", raw)
			}
			dimension = parsed
		}
		vectors, err := qdrant.New(qdrant.Config{BaseURL: baseURL, Collection: collection, Internal: true})
		if err != nil {
			return err
		}
		if err := vectors.EnsureCollection(ctx, dimension); err != nil {
			return err
		}
	}
	return nil
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
