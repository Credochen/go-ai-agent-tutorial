package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go-ai-agent/internal/config"
	"go-ai-agent/internal/gateway"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/llm/openai"
	"go-ai-agent/internal/metrics"
	"go-ai-agent/internal/observability"
	"go-ai-agent/internal/security"
	"go-ai-agent/internal/session"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	provider, err := observability.Setup("s01-gateway", nil)
	if err != nil {
		return err
	}
	defer func() { _ = provider.Shutdown(context.Background()) }()
	var model gateway.Model
	switch cfg.Provider {
	case config.ProviderMock:
		model = mock.DefaultChatModel()
	case config.ProviderOpenAI:
		model, err = openai.NewClient(openai.Config{
			BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model,
			Timeout: cfg.Timeout, MaxRetries: cfg.MaxRetries,
		})
		if err != nil {
			return err
		}
	}

	handler := gateway.NewHandler(model, session.NewMemory(), metrics.NewLogger(logger), 4096).
		WithRequestTimeout(cfg.Timeout).WithStreamTimeout(5 * cfg.Timeout)
	limiter, err := security.NewRateLimiter(20, 20)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              getenv("HTTP_ADDR", ":8080"),
		Handler:           observability.HTTPMiddleware(security.RateLimitMiddleware(limiter, handler)),
		ReadTimeout:       30 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	logger.Info("gateway listening", "addr", server.Addr, "provider", cfg.Provider, "model", cfg.Model)
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
