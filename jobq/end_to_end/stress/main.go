// Command stress runs bounded load against the public jobq API through its Go SDK.
// It deliberately does not read or mutate jobs directly in PostgreSQL.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	jobq "arjun118.github.io/jobq-go"
)

func main() {
	mode := flag.String("mode", "submit", "workload: submit or claim-ack")
	url := flag.String("url", "http://localhost:8080", "jobq server URL")
	total := flag.Int("jobs", 10000, "number of jobs to submit or preload and drain")
	producers := flag.Int("producers", 16, "concurrent submitters")
	workers := flag.Int("workers", 16, "concurrent claim/ack loops")
	queueArg := flag.String("queues", "new_queue1,new_queue2,new_queue3,new_queue4", "comma-separated queues")
	payloadBytes := flag.Int("payload-bytes", 256, "JSON object payload size in bytes (minimum 11)")
	timeout := flag.Duration("timeout", 10*time.Minute, "overall workload timeout")
	pollInterval := flag.Duration("poll-interval", 20*time.Millisecond, "delay after an empty claim")
	flag.Parse()

	queues := splitList(*queueArg)
	if *total <= 0 || *payloadBytes < 11 || len(queues) == 0 || *timeout <= 0 {
		log.Fatal("jobs and timeout must be positive; JSON object payload must be at least 11 bytes; provide at least one queue")
	}
	if *producers <= 0 || *workers <= 0 || *pollInterval < 0 {
		log.Fatal("producers and workers must be positive; poll interval cannot be negative")
	}

	client := jobq.NewClient(*url)
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	switch *mode {
	case "submit":
		runSubmit(ctx, client, *total, *producers, queues, *payloadBytes)
	case "claim-ack":
		runClaimAck(ctx, client, *total, *workers, queues, *payloadBytes, *pollInterval)
	default:
		log.Fatalf("unknown mode %q; use submit or claim-ack", *mode)
	}
}

func runSubmit(ctx context.Context, client *jobq.Client, total, producers int, queues []string, payloadBytes int) {
	var next, accepted, failed, samples atomic.Int64
	start := time.Now()
	var wg sync.WaitGroup
	wg.Add(producers)
	for p := 0; p < producers; p++ {
		go func() {
			defer wg.Done()
			for {
				n := int(next.Add(1) - 1)
				if n >= total || ctx.Err() != nil {
					return
				}
				if err := submitOne(ctx, client, n, queues, payloadBytes); err != nil {
					failed.Add(1)
					logSampleError(&samples, n, err)
					continue
				}
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	printSummary("submit", elapsed, accepted.Load(), failed.Load())
	if err := ctx.Err(); err != nil {
		log.Printf("workload ended early: %v", err)
	}
}

func runClaimAck(ctx context.Context, client *jobq.Client, total, workers int, queues []string, payloadBytes int, pollInterval time.Duration) {
	// Preload through POST /v1/jobs; exclude this time from claim/ack throughput.
	log.Printf("preloading %d jobs over %d queues", total, len(queues))
	preloadStart := time.Now()
	var next, accepted, failed, samples atomic.Int64
	var preloadWG sync.WaitGroup
	preloadWG.Add(workers)
	for p := 0; p < workers; p++ {
		go func() {
			defer preloadWG.Done()
			for {
				n := int(next.Add(1) - 1)
				if n >= total || ctx.Err() != nil {
					return
				}
				if err := submitOne(ctx, client, n, queues, payloadBytes); err != nil {
					failed.Add(1)
					logSampleError(&samples, n, err)
				} else {
					accepted.Add(1)
				}
			}
		}()
	}
	preloadWG.Wait()
	preloadElapsed := time.Since(preloadStart)
	printSummary("preload", preloadElapsed, accepted.Load(), failed.Load())
	if ctx.Err() != nil || failed.Load() != 0 || accepted.Load() != int64(total) {
		log.Printf("claim/ack run skipped: preload must accept all %d jobs", total)
		return
	}

	var claimed, acked, errorsCount atomic.Int64
	start := time.Now()
	host, _ := os.Hostname()
	processID := fmt.Sprintf("%s-%d", host, time.Now().UnixNano())
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		workerID := fmt.Sprintf("stress-%s-%d", processID, w)
		go func() {
			defer wg.Done()
			for acked.Load() < int64(total) && ctx.Err() == nil {
				job, err := client.Claim(ctx, queues, workerID, 60)
				if err != nil {
					if errors.Is(err, jobq.ErrNoJobAvailable) || errors.Is(err, jobq.ErrQueueAtLimit) {
						if !sleepContext(ctx, pollInterval) {
							return
						}
						continue
					}
					errorsCount.Add(1)
					return
				}
				claimed.Add(1)
				if err := client.Ack(ctx, job.ID, job.LeaseToken); err != nil {
					errorsCount.Add(1)
					continue
				}
				acked.Add(1)
			}
		}()
	}
	wg.Wait()
	printSummary("claim+ack", time.Since(start), acked.Load(), errorsCount.Load())
	log.Printf("claim/ack details: claimed=%d acked=%d workers=%d queues=%v", claimed.Load(), acked.Load(), workers, queues)
	if ctx.Err() != nil {
		log.Printf("workload ended early: %v", ctx.Err())
	}
}

func submitOne(ctx context.Context, client *jobq.Client, sequence int, queues []string, payloadBytes int) error {
	queue := queues[sequence%len(queues)]
	jobType := fmt.Sprintf("job_type%d", sequence%3+1)
	payload := makePayload(payloadBytes)
	_, err := client.SubmitJob(ctx, jobq.SubmitJobRequest{
		Queue: queue, JobType: jobType, Payload: payload, MaxAttempts: 1,
	})
	return err
}

// A JSON object of exactly n bytes makes payload size a repeatable workload knob.
func makePayload(n int) []byte {
	return []byte(`{"data":"` + strings.Repeat("x", n-11) + `"}`)
}

func logSampleError(samples *atomic.Int64, sequence int, err error) {
	if samples.Add(1) <= 5 {
		log.Printf("submit failed sequence=%d: %v", sequence, err)
	}
}

func splitList(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if q := strings.TrimSpace(part); q != "" {
			out = append(out, q)
		}
	}
	return out
}

func sleepContext(ctx context.Context, delay time.Duration) bool {
	if delay == 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func printSummary(name string, elapsed time.Duration, successes, failures int64) {
	seconds := elapsed.Seconds()
	if seconds == 0 {
		seconds = 1e-9
	}
	log.Printf("%s: duration=%s success=%d errors=%d success_per_sec=%.1f", name, elapsed.Round(time.Millisecond), successes, failures, float64(successes)/seconds)
}
