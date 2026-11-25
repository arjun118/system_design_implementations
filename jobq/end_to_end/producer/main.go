package main

import (
	"context"
	"encoding/json"
	"log"
	"math/rand"
	"os"
	"os/signal"
	"syscall"
	"time"

	jobq "arjun118.github.io/jobq-go"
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

	client := jobq.NewClient(baseURL)
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	log.Printf("producer started url=%s interval=1s", baseURL)

	var sequence uint64
	for {
		select {
		case <-ctx.Done():
			log.Printf("producer stopped")
			return
		case <-ticker.C:
			sequence++
			queue := queues[rng.Intn(len(queues))]
			jobType := jobTypes[rng.Intn(len(jobTypes))]
			payload, err := json.Marshal(jobPayload{
				Sequence:    sequence,
				Queue:       queue,
				JobType:     jobType,
				SubmittedAt: time.Now().UTC(),
			})
			if err != nil {
				log.Printf("encode job payload: %v", err)
				continue
			}

			id, err := client.SubmitJob(ctx, jobq.SubmitJobRequest{
				Queue:       queue,
				JobType:     jobType,
				Payload:     payload,
				MaxAttempts: 3,
			})
			if err != nil {
				log.Printf("submit failed sequence=%d queue=%s job_type=%s: %v", sequence, queue, jobType, err)
				continue
			}
			log.Printf("submitted id=%s sequence=%d queue=%s job_type=%s", id, sequence, queue, jobType)
		}
	}
}
