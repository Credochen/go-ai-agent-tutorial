package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/observability"
	temporalobs "go-ai-agent/internal/observability/temporal"
	"go-ai-agent/internal/rag"
	"go-ai-agent/internal/simulators"
	"go-ai-agent/internal/store"
	"go-ai-agent/internal/store/memory"
	mysqlstore "go-ai-agent/internal/store/mysql"
	"go-ai-agent/internal/store/qdrant"
	"go-ai-agent/internal/tools"
	"go-ai-agent/internal/workbench"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
)

func main() {
	if err := run(); err != nil {
		log.Printf("workbench api stopped: %v", err)
		os.Exit(1)
	}
}

func run() error {
	provider, err := observability.Setup("workbench-api", nil)
	if err != nil {
		return err
	}
	defer provider.Shutdown(context.Background())
	handler, cleanup, err := build()
	if err != nil {
		return err
	}
	defer cleanup()
	server := &http.Server{
		Addr: ":" + getenv("PORT", "8080"), Handler: handler,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 5 * time.Minute, IdleTimeout: 60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	log.Printf("workbench api listening on %s", server.Addr)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func build() (http.Handler, func() error, error) {
	memoryStore := memory.New()
	var repository store.Repository = memoryStore
	var chunks workbench.ChunkStore = memoryStore
	cleanup := func() error { return nil }
	if dsn := os.Getenv("MYSQL_DSN"); dsn != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		mysqlRepository, err := mysqlstore.Open(ctx, dsn)
		if err != nil {
			return nil, nil, err
		}
		repository = mysqlRepository
		chunks = memory.New()
		cleanup = mysqlRepository.Close
		if qdrantURL := os.Getenv("QDRANT_URL"); qdrantURL != "" {
			vectorStore, err := qdrant.New(qdrant.Config{BaseURL: qdrantURL, Collection: getenv("QDRANT_COLLECTION", "workbench"), Internal: true})
			if err != nil {
				_ = cleanup()
				return nil, nil, err
			}
			chunks = vectorStore
		}
	}
	var changes workbench.ChangeClient = workbench.NewOfflineChanges()
	var temporalClient client.Client
	if address := os.Getenv("TEMPORAL_ADDRESS"); address != "" {
		tracingInterceptor, err := temporalobs.NewTracingInterceptor()
		if err != nil {
			_ = cleanup()
			return nil, nil, err
		}
		temporalClient, err = client.Dial(client.Options{HostPort: address, Interceptors: []interceptor.ClientInterceptor{tracingInterceptor}})
		if err != nil {
			_ = cleanup()
			return nil, nil, err
		}
		previousCleanup := cleanup
		cleanup = func() error {
			temporalClient.Close()
			return previousCleanup()
		}
		changes = workbench.NewTemporalChanges(temporalClient)
	}
	keys := demoIdentities()
	knowledge := workbench.NewKnowledgeService(chunks, mock.Embedder{}, mock.DefaultChatModel())
	if err := knowledge.Ingest(context.Background(), []rag.Document{{ID: "cpu", Version: "v1", TenantID: "tenant-a", Title: "CPU 手册", Content: "# runbook\nCPU throttling 时先检查热点请求和 CPU 限额。"}}); err != nil {
		_ = cleanup()
		return nil, nil, err
	}
	service, err := workbench.NewService(workbench.ServiceConfig{
		Repository: repository, Knowledge: knowledge, Diagnostics: workbench.NewDiagnosticsService(simulators.OpsDemoModel("cpu")), Changes: changes,
		ResolveActor: func(_ context.Context, tenantID, subject string) (identity.Identity, error) {
			for _, actor := range keys {
				if actor.TenantID == tenantID && actor.Subject == subject {
					return actor, nil
				}
			}
			return identity.Identity{}, identity.ErrUnauthenticated
		},
	})
	if err != nil {
		_ = cleanup()
		return nil, nil, err
	}
	if err := service.Recover(context.Background()); err != nil {
		_ = cleanup()
		return nil, nil, err
	}
	registry := tools.NewRegistry(2*time.Second, 4096, nil)
	for _, tool := range simulators.OpsTools() {
		if err := registry.Register(tool, simulators.PermissionOpsRead); err != nil {
			_ = cleanup()
			return nil, nil, err
		}
	}
	handler, err := workbench.NewHTTPHandler(workbench.HTTPConfig{Service: service, Registry: registry, APIKeys: keys, Async: true})
	if err != nil {
		_ = cleanup()
		return nil, nil, err
	}
	return handler, cleanup, nil
}

func demoIdentities() map[string]identity.Identity {
	return map[string]identity.Identity{
		"local-requester": {Subject: "alice", TenantID: "tenant-a", Permissions: map[string]bool{"knowledge:query": true, "ops:read": true, "change:request": true}},
		"local-approver":  {Subject: "senior-oncall", TenantID: "tenant-a", Permissions: map[string]bool{"change:approve": true}},
	}
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
