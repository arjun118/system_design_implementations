package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	jobq "arjun118.github.io/jobq-go"
	"github.com/rs/zerolog"
)

var queues = []string{"queue1", "queue2", "queue3", "queue4"}
var jobTypes = []string{"job_type1", "job_type2", "job_type3"}

type jobPayload struct {
	Sequence    uint64    `json:"sequence"`
	Queue       string    `json:"queue"`
	JobType     string    `json:"job_type"`
	SubmittedAt time.Time `json:"submitted_at"`
}

func main() {
	baseURL := os.Getenv("JOBQ_URL")
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := zerolog.New(os.Stdout).With().Timestamp().Logger()
	worker := jobq.NewWorker(jobq.NewClient(baseURL), jobq.WorkerConfig{
		WorkerID:      "demo-consumer",
		Queues:        queues,
		Concurrency:   4,
		PollInterval:  500 * time.Millisecond,
		LeaseDuration: 30 * time.Second,
		JobTimeout:    time.Minute,
		Logger:        logger,
	})

	for _, jobType := range jobTypes {
		handlerType := jobType
		worker.Handle(handlerType, func(ctx context.Context, raw json.RawMessage) error {
			var payload jobPayload
			if err := json.Unmarshal(raw, &payload); err != nil {
				return err
			}
			if payload.JobType != handlerType {
				return errors.New("payload job_type does not match registered handler")
			}

			// Simulate work long enough for running jobs and active leases to be visible.
			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				logger.Info().
					Str("queue", payload.Queue).
					Str("job_type", payload.JobType).
					Uint64("sequence", payload.Sequence).
					Msg("processed demo job")
				return nil
			}
		})
	}

	log.Printf("consumer started url=%s queues=%v concurrency=4", baseURL, queues)
	if err := worker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatalf("consumer stopped: %v", err)
	}
	log.Printf("consumer stopped")
}
