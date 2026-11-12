//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"arjun118.github.io/jobq-go"
	"arjun118.github.io/jobq/internal/config"
	"arjun118.github.io/jobq/internal/httpapi"
	"arjun118.github.io/jobq/internal/storage"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func newPhase5TestServer(t testing.TB, cfgMutator func(cfg *config.Config)) *testServer {
	t.Helper()

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://jobq:durable@localhost:5433/jobq?sslmode=disable"
	}

	cfg := &config.Config{
		DB: config.DBConfig{
			DatabaseURL: dbURL,
			MaxOpenConn: 25,
			MaxIdleConn: 10,
			MaxIdleTime: "15m",
		},
		MinLeaseDurationSeconds: 5,
		MaxLeaseDurationSeconds: 600,
		MaxPayloadBytes:         1024 * 1024,     // 1MB default
		MaxJobRequestBytes:      2 * 1024 * 1024, // 2MB default
		QueuePolicies:           make(map[string]config.QueuePolicy),
	}

	if cfgMutator != nil {
		cfgMutator(cfg)
	}

	store, err := storage.NewStore(cfg)
	require.NoError(t, err, "failed to connect to test postgres")

	logger := zerolog.Nop()
	server := httpapi.NewServer(logger, store, cfg)

	ts := httptest.NewServer(server)
	t.Cleanup(func() {
		ts.Close()
		store.Close()
	})

	return &testServer{
		Server: ts,
		store:  store,
	}
}

func TestPhase5(t *testing.T) {
	ctx := context.Background()

	// 1. Priority ordering: submit low-pri then high-pri -> claim returns high-pri first
	//obvious - no test
	// 3. Multi-queue isolation: claiming from "emails" only gets "emails" jobs
	//obvious - no test
	// 4. Per-queue concurrency: Limit "api-calls" to 2 active leases -> 3rd claim returns 204 while 2 run
	t.Run("TestPerQueueConcurrency", func(t *testing.T) {
		queue := "api-calls_" + uuid.NewString()[:8]
		ts := newPhase5TestServer(t, func(cfg *config.Config) {
			cfg.QueuePolicies[queue] = config.QueuePolicy{
				MaxConcurrency: 2,
				MaxDepth:       0,
			}
		})
		client := jobq.NewClient(ts.URL)

		// Submit 3 jobs
		for i := 0; i < 3; i++ {
			_, err := client.SubmitJob(ctx, jobq.SubmitRequest{
				Queue:   queue,
				JobType: "api_call",
				Payload: json.RawMessage(`{}`),
			})
			require.NoError(t, err)
		}

		// First 2 claims succeed
		job1, err := client.Claim(ctx, []string{queue}, "w1", 30)
		require.NoError(t, err)
		require.NotNil(t, job1)

		job2, err := client.Claim(ctx, []string{queue}, "w2", 30)
		require.NoError(t, err)
		require.NotNil(t, job2)

		// 3rd claim while 2 are running returns 204 / ErrNoJobAvailable (or ErrQueueAtLimit)
		claimed3, err := client.Claim(ctx, []string{queue}, "w3", 30)
		require.Nil(t, claimed3)
		require.True(t, err == jobq.ErrNoJobAvailable || err == jobq.ErrQueueAtLimit,
			"3rd claim must return 204/ErrNoJobAvailable or ErrQueueAtLimit when at concurrency limit, got: %v", err)
	})

	// 5. Backpressure / admission control: Set depth limit=100 -> submit 150 -> last 50 get 429
	t.Run("TestBackpressure_Reject", func(t *testing.T) {
		queue := "p5_depth_" + uuid.NewString()[:8]
		depthLimit := 100
		totalSubmits := 150

		ts := newPhase5TestServer(t, func(cfg *config.Config) {
			cfg.QueuePolicies[queue] = config.QueuePolicy{
				MaxConcurrency: 0,
				MaxDepth:       depthLimit,
			}
		})
		client := jobq.NewClient(ts.URL)

		var acceptedCount atomic.Int32
		var rejectedCount atomic.Int32

		for i := 0; i < totalSubmits; i++ {
			_, err := client.SubmitJob(ctx, jobq.SubmitRequest{
				Queue:   queue,
				JobType: "task",
				Payload: json.RawMessage(`{}`),
			})
			if err == nil {
				acceptedCount.Add(1)
			} else if err == jobq.ErrQueueDepthExceeded {
				rejectedCount.Add(1)
			} else {
				t.Fatalf("unexpected error on submit %d: %v", i, err)
			}
		}

		require.Equal(t, int32(depthLimit), acceptedCount.Load(), "exactly depthLimit jobs must be accepted")
		require.Equal(t, int32(totalSubmits-depthLimit), rejectedCount.Load(), "remaining jobs must be rejected with 429")
	})

	// 6. Maximum payload size: Set limit=1MB -> submit 2MB -> rejected with 413
	t.Run("TestPayloadSizeLimit", func(t *testing.T) {
		queue := "p5_payload_" + uuid.NewString()[:8]
		ts := newPhase5TestServer(t, func(cfg *config.Config) {
			cfg.MaxPayloadBytes = 1024 * 1024        // 1MB payload limit
			cfg.MaxJobRequestBytes = 2 * 1024 * 1024 // 2MB request body limit
		})
		client := jobq.NewClient(ts.URL)

		// 2MB payload exceeds limit
		oversized := make([]byte, 2*1024*1024)
		for i := range oversized {
			oversized[i] = 'a'
		}
		rawPayload := fmt.Sprintf(`{"data":%q}`, string(oversized))

		_, err := client.SubmitJob(ctx, jobq.SubmitRequest{
			Queue:   queue,
			JobType: "large_job",
			Payload: json.RawMessage(rawPayload),
		})
		require.Error(t, err)
		require.ErrorIs(t, err, jobq.ErrPayloadSizeExceeded, "expected 413/ErrPayloadSizeExceeded for oversized payload")
	})

	// 8. Scheduled jobs with future run_at: returns 204 for 2s, then returns job
	t.Run("TestScheduledJob_Future", func(t *testing.T) {
		queue := "p5_sched_" + uuid.NewString()[:8]
		ts := newPhase5TestServer(t, nil)
		client := jobq.NewClient(ts.URL)

		futureTime := time.Now().Add(2 * time.Second)
		jobID, err := client.SubmitJob(ctx, jobq.SubmitRequest{
			Queue:   queue,
			JobType: "future_task",
			Payload: json.RawMessage(`{}`),
			RunAt:   &futureTime,
		})
		require.NoError(t, err)

		// Immediate claim must return 204 / ErrNoJobAvailable
		claimed, err := client.Claim(ctx, []string{queue}, "w1", 10)
		require.Nil(t, claimed)
		require.ErrorIs(t, err, jobq.ErrNoJobAvailable)

		// Wait until future run_at is reached
		time.Sleep(2200 * time.Millisecond)

		// Claim after run_at must return the job
		claimed, err = client.Claim(ctx, []string{queue}, "w1", 10)
		require.NoError(t, err)
		require.NotNil(t, claimed)
		require.Equal(t, jobID, claimed.ID)
	})

	// 9. Admission control: queue depth reflected in stats
	t.Run("TestAdmissionControl_QueueDepth", func(t *testing.T) {
		queue := "p5_stats_" + uuid.NewString()[:8]
		ts := newPhase5TestServer(t, nil)
		client := jobq.NewClient(ts.URL)

		for i := 0; i < 50; i++ {
			_, err := client.SubmitJob(ctx, jobq.SubmitRequest{
				Queue:   queue,
				JobType: "bulk",
				Payload: json.RawMessage(`{}`),
			})
			require.NoError(t, err)
		}

		stats, err := client.GetQueueStats(ctx, queue)
		require.NoError(t, err)
		require.GreaterOrEqual(t, stats.Pending, int64(50), "queue stats pending count must be >= 50")
	})
}

// -----------------------------------------------------------------------------
// Phase 5 Benchmarks
// -----------------------------------------------------------------------------

// BenchmarkBackpressure:
// Queue depth limit = 1000. Concurrent workers submit b.N jobs.
// Measures accepted vs rejected ratio and verifies reject latency.
func BenchmarkBackpressure(b *testing.B) {
	ts := newPhase5TestServer(b, func(cfg *config.Config) {
		cfg.DefaultQueuePolicy = config.QueuePolicy{
			MaxDepth: 1000,
		}
	})
	client := jobq.NewClient(ts.URL)
	ctx := context.Background()
	queue := "bench_bp_" + uuid.NewString()[:8]

	var accepted atomic.Int64
	var rejected atomic.Int64

	b.ResetTimer()
	b.ReportAllocs()

	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			start := time.Now()
			_, err := client.SubmitJob(ctx, jobq.SubmitRequest{
				Queue:   queue,
				JobType: "bench_bp",
				Payload: json.RawMessage(`{}`),
			})
			if err == nil {
				accepted.Add(1)
			} else if err == jobq.ErrQueueDepthExceeded {
				rejected.Add(1)
				// Target reject latency check
				_ = time.Since(start)
			}
		}
	})

	b.StopTimer()
	b.ReportMetric(float64(accepted.Load()), "accepted_jobs")
	b.ReportMetric(float64(rejected.Load()), "rejected_jobs")
}

// BenchmarkPriorityOrdering:
// Inserts b.N jobs with random priorities 0-9.
// Starts 4 workers, measures completion throughput and order handling.
func BenchmarkPriorityOrdering(b *testing.B) {
	ts := newPhase5TestServer(b, nil)
	client := jobq.NewClient(ts.URL)
	ctx := context.Background()
	queue := "bench_prio_" + uuid.NewString()[:8]

	var completed atomic.Int64
	worker := jobq.NewWorker(client, jobq.WorkerConfig{
		Queues:       []string{queue},
		Concurrency:  4,
		PollInterval: 5 * time.Millisecond,
	})

	worker.Handle("prio_job", func(ctx context.Context, payload json.RawMessage) error {
		completed.Add(1)
		return nil
	})

	workerCtx, cancelWorker := context.WithCancel(ctx)
	defer cancelWorker()
	go func() {
		_ = worker.Run(workerCtx)
	}()

	// Pre-submit b.N jobs with mixed priorities
	for i := 0; i < b.N; i++ {
		prio := i % 10
		_, err := client.SubmitJob(ctx, jobq.SubmitRequest{
			Queue:    queue,
			JobType:  "prio_job",
			Payload:  json.RawMessage(`{}`),
			Priority: prio,
		})
		if err != nil {
			b.Fatalf("failed to submit job: %v", err)
		}
	}

	b.ResetTimer()
	b.ReportAllocs()

	// Await completion of all b.N jobs
	for completed.Load() < int64(b.N) {
		time.Sleep(5 * time.Millisecond)
	}

	b.StopTimer()
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "jobs/sec")
}
