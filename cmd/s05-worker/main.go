package main

import (
	"context"
	"log"
	"os"

	"go-ai-agent/internal/observability"
	temporalobs "go-ai-agent/internal/observability/temporal"
	workflow "go-ai-agent/internal/workflow"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
)

func main() {
	if err := run(); err != nil {
		log.Printf("worker stopped: %v", err)
		os.Exit(1)
	}
}

func run() error {
	provider, err := observability.Setup("s05-worker", nil)
	if err != nil {
		return err
	}
	defer func() { _ = provider.Shutdown(context.Background()) }()
	tracingInterceptor, err := temporalobs.NewTracingInterceptor()
	if err != nil {
		return err
	}
	temporalClient, err := client.Dial(client.Options{
		HostPort:     getenv("TEMPORAL_ADDRESS", "127.0.0.1:7233"),
		Interceptors: []interceptor.ClientInterceptor{tracingInterceptor},
	})
	if err != nil {
		return err
	}
	defer temporalClient.Close()
	instance := worker.New(temporalClient, workflow.TaskQueue, worker.Options{
		Interceptors: []interceptor.WorkerInterceptor{tracingInterceptor},
	})
	instance.RegisterWorkflow(workflow.ChangeWorkflow)
	instance.RegisterActivity(&workflow.Activities{Simulator: workflow.NewChangeSimulator()})
	log.Printf("worker listening on task queue %s", workflow.TaskQueue)
	return instance.Run(worker.InterruptCh())
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
