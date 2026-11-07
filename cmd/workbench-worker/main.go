package main

import (
	"context"
	"errors"
	"log"
	"os"

	"go-ai-agent/internal/observability"
	temporalobs "go-ai-agent/internal/observability/temporal"
	"go-ai-agent/internal/workflow"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
)

func main() {
	if err := run(); err != nil {
		log.Printf("workbench worker stopped: %v", err)
		os.Exit(1)
	}
}

func run() error {
	provider, err := observability.Setup("workbench-worker", nil)
	if err != nil {
		return err
	}
	defer provider.Shutdown(context.Background())
	tracingInterceptor, err := temporalobs.NewTracingInterceptor()
	if err != nil {
		return err
	}
	address := os.Getenv("TEMPORAL_ADDRESS")
	if address == "" {
		return errors.New("TEMPORAL_ADDRESS is required")
	}
	temporalClient, err := client.Dial(client.Options{
		HostPort:     address,
		Interceptors: []interceptor.ClientInterceptor{tracingInterceptor},
	})
	if err != nil {
		return err
	}
	defer temporalClient.Close()
	instance := worker.New(temporalClient, workflow.TaskQueue, worker.Options{Interceptors: []interceptor.WorkerInterceptor{tracingInterceptor}})
	instance.RegisterWorkflow(workflow.ChangeWorkflow)
	instance.RegisterActivity(&workflow.Activities{Simulator: workflow.NewChangeSimulator()})
	log.Printf("worker listening on task queue %s", workflow.TaskQueue)
	return instance.Run(worker.InterruptCh())
}
