package main

import (
	"log"
	"os"

	workflow "go-ai-agent/internal/workflow"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
)

func main() {
	temporalClient, err := client.Dial(client.Options{HostPort: getenv("TEMPORAL_ADDRESS", "127.0.0.1:7233")})
	if err != nil {
		log.Fatal(err)
	}
	defer temporalClient.Close()
	instance := worker.New(temporalClient, workflow.TaskQueue, worker.Options{})
	instance.RegisterWorkflow(workflow.ChangeWorkflow)
	instance.RegisterActivity(&workflow.Activities{Simulator: workflow.NewChangeSimulator()})
	log.Printf("worker listening on task queue %s", workflow.TaskQueue)
	log.Fatal(instance.Run(worker.InterruptCh()))
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
