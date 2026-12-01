package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"arjun118.github.io/jobq/internal/scheduler"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (s *Store) CreateJob(ctx context.Context, jobDetails *Job) error {
	if jobDetails.Queue == "" {
		jobDetails.Queue = "default"
	}
	if jobDetails.MaxAttempts <= 0 {
		jobDetails.MaxAttempts = 5
	}
	runAt := jobDetails.RunAt
	if runAt.IsZero() {
		runAt = time.Now()
	}
	policy := s.config.GetQueuePolicy(jobDetails.Queue)
	if policy.MaxDepth < 0 {
		return fmt.Errorf("queue %q has negative max depth", jobDetails.Queue)
	}

	if policy.MaxDepth == 0 {
		err := s.pool.QueryRow(ctx, `
        INSERT INTO jobs (queue, job_type, payload, priority, max_attempts, run_at)
        VALUES ($1, $2, $3, $4, $5, $6)
        RETURNING id
    `, jobDetails.Queue, jobDetails.JobType, jobDetails.Payload,
			jobDetails.Priority, jobDetails.MaxAttempts, runAt,
		).Scan(&jobDetails.ID)
		if err != nil {
			return fmt.Errorf("create job: %w", err)
		}
		s.metrics.JobsSubmittedTotal.WithLabelValues(jobDetails.Queue, jobDetails.JobType).Inc()
		return nil
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("begin job submission: %w", err)
	}
	defer tx.Rollback(context.Background())

	var lockTimeout string
	if err := tx.QueryRow(ctx,
		`SELECT set_config('lock_timeout', $1, true)`, "250ms",
	).Scan(&lockTimeout); err != nil {
		return fmt.Errorf("set submit lock timeout: %w", err)
	}

	lockKey := s.advisoryKey("submit", jobDetails.Queue)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
			return fmt.Errorf("%w for queue %q", ErrQueueLockTimeout, jobDetails.Queue)
		}
		return fmt.Errorf("acquire submit lock for queue %q: %w", jobDetails.Queue, err)
	}

	insertQuery := `
		WITH pending AS MATERIALIZED (
			SELECT COUNT(*) AS depth
			FROM jobs
			WHERE queue = $1 AND status = 'pending'
		),
		inserted AS (
			INSERT INTO jobs (queue, job_type, payload, priority, max_attempts, run_at)
			SELECT $1, $2, $3, $4, $5, $6
			FROM pending
			WHERE pending.depth < $7
			RETURNING id
		)
		SELECT id FROM inserted
	`
	err = tx.QueryRow(ctx, insertQuery,
		jobDetails.Queue, jobDetails.JobType, jobDetails.Payload,
		jobDetails.Priority, jobDetails.MaxAttempts, runAt, policy.MaxDepth,
	).Scan(&jobDetails.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrQueueDepthExceeded
	}
	if err != nil {
		return fmt.Errorf("insert job with depth limit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit job submission: %w", err)
	}
	// inc total jobs submitted - labels: queue and job_type
	s.metrics.JobsSubmittedTotal.WithLabelValues(jobDetails.Queue, jobDetails.JobType).Inc()
	return nil
}

func (s *Store) CancelJob(jobId string) error {
	//not yet implemented
	panic("random")
}

func (s *Store) GetJob(ctx context.Context, jobID uuid.UUID) (*Job, error) {
	query := `
       SELECT id, queue, job_type, payload, status, priority, attempts, max_attempts,
              lease_owner, lease_until, lease_token, last_error,
              run_at, created_at, updated_at
	   FROM jobs
	   WHERE id = $1;
      `
	rows, err := s.pool.Query(ctx, query, jobID)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}

	job, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByName[Job])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrJobNotFound
		}
		return nil, fmt.Errorf("failed to scan job: %w", err)
	}
	return job, nil
}

func (s *Store) MarkComplete(ctx context.Context, jobID uuid.UUID, leaseToken int) error {
	query := `
	update jobs
		set status='completed',
		lease_until = NULL,
		updated_at = now()
	where id=$1 and status = 'running' and lease_token=$2
	  and lease_until > clock_timestamp()
	RETURNING queue, job_type;
	`
	var queue, jobType string
	args := []any{jobID, leaseToken}
	err := s.pool.QueryRow(ctx, query, args...).Scan(&queue, &jobType)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("failed to mark job complete: %w", err)
		}

		var currentToken int
		var status string
		checkErr := s.pool.QueryRow(
			ctx,
			"SELECT lease_token, status FROM jobs WHERE id = $1",
			jobID,
		).Scan(&currentToken, &status)

		if errors.Is(checkErr, pgx.ErrNoRows) {
			return ErrJobNotFound
		}
		if checkErr != nil {
			return fmt.Errorf("check job after completion missed: %w", checkErr)
		}

		if currentToken != leaseToken || status != "running" {
			return ErrStaleLeaseToken
		}
		return ErrStaleLeaseToken
	}
	s.metrics.JobsCompletedTotal.WithLabelValues(queue, jobType).Inc()
	return nil
}

func (s *Store) MarkFailure(ctx context.Context, jobID uuid.UUID, leaseToken int, errMsg string, permanent bool) error {
	var attempts, maxAttempts int
	checkQuery := `
		SELECT attempts, max_attempts
		FROM jobs
		WHERE id = $1 AND lease_token = $2 AND status = 'running'
		  AND lease_until > clock_timestamp();
	`
	err := s.pool.QueryRow(ctx, checkQuery, jobID, leaseToken).Scan(&attempts, &maxAttempts)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("failed to query job attempts: %w", err)
		}

		var currentToken int
		var status string
		checkErr := s.pool.QueryRow(ctx,
			"SELECT lease_token, status FROM jobs WHERE id = $1", jobID,
		).Scan(&currentToken, &status)
		if errors.Is(checkErr, pgx.ErrNoRows) {
			return ErrJobNotFound
		}
		if checkErr != nil {
			return fmt.Errorf("check job after failure read missed: %w", checkErr)
		}
		return ErrStaleLeaseToken
	}

	markDead := permanent || attempts >= maxAttempts
	if markDead {
		var queue, jobType string
		updateQuery := `
			UPDATE jobs
			SET status = 'dead',
			    last_error = $2,
			    lease_owner = NULL,
			    lease_until = NULL,
			    updated_at = now()
			WHERE id = $1 AND lease_token = $3 AND status = 'running'
			  AND lease_until > clock_timestamp()
			RETURNING queue, job_type;
		`
		err := s.pool.QueryRow(ctx, updateQuery, jobID, errMsg, leaseToken).Scan(&queue, &jobType)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrStaleLeaseToken
		}
		if err != nil {
			return fmt.Errorf("failed to mark job dead: %w", err)
		}
		s.metrics.JobsFailedTotal.WithLabelValues(queue, jobType).Inc()
		s.metrics.JobsDeadLetteredTotal.WithLabelValues(queue, jobType).Inc()
		return nil
	}

	delay := scheduler.ComputeBackoff(attempts, 0, 0, s.config)

	var queue, jobType string
	updateQuery := `
		UPDATE jobs
		SET status = 'pending',
		    run_at = now() + ($2 * INTERVAL '1 second'),
		    last_error = $3,
		    lease_owner = NULL,
		    lease_until = NULL,
		    updated_at = now()
		WHERE id = $1 AND lease_token = $4 AND status = 'running'
		  AND lease_until > clock_timestamp()
		RETURNING queue, job_type;
	`
	err = s.pool.QueryRow(ctx, updateQuery, jobID, delay.Seconds(), errMsg, leaseToken).Scan(&queue, &jobType)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("failed to reschedule failed job: %w", err)
		}
		var currentToken int
		var status string
		checkErr := s.pool.QueryRow(
			ctx,
			"SELECT lease_token, status FROM jobs WHERE id = $1",
			jobID,
		).Scan(&currentToken, &status)

		if errors.Is(checkErr, pgx.ErrNoRows) {
			return ErrJobNotFound
		}
		if checkErr != nil {
			return fmt.Errorf("check job after failure missed: %w", checkErr)
		}

		if currentToken != leaseToken || status != "running" {
			return ErrStaleLeaseToken
		}
		return ErrStaleLeaseToken
	}
	s.metrics.JobsFailedTotal.WithLabelValues(queue, jobType).Inc()
	return nil
}

func (s *Store) ClaimPendingJob(ctx context.Context, queues []string, workerId string, leaseDuration int) (*Job, error) {
	if len(queues) == 0 {
		return nil, ErrNoJobAvailable
	}
	allAtLimit := len(queues) > 0
	for _, queue := range queues {
		policy := s.config.GetQueuePolicy(queue)
		if policy.MaxConcurrency < 0 {
			return nil, fmt.Errorf("queue %q has negative max concurrency", queue)
		}

		var job *Job
		var err error
		if policy.MaxConcurrency == 0 {
			job, err = s.claimFromUnlimitedQueue(ctx, queue, workerId, leaseDuration)
			if errors.Is(err, pgx.ErrNoRows) {
				allAtLimit = false
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("claim from queue %q: %w", queue, err)
			}
			return job, nil
		}

		job, outcome, err := s.claimFromLimitedQueue(ctx, queue, workerId, leaseDuration, policy.MaxConcurrency)
		if err != nil {
			return nil, fmt.Errorf("claim from queue %q: %w", queue, err)
		}
		switch outcome {
		case "claimed":
			return job, nil
		case "at_limit":
			continue
		case "empty", "lock_busy":
			allAtLimit = false
		default:
			return nil, fmt.Errorf("unexpected claim outcome %q", outcome)
		}
	}
	if allAtLimit {
		return nil, ErrQueueAtLimit
	}
	return nil, ErrNoJobAvailable
}

func (s *Store) claimFromUnlimitedQueue(ctx context.Context, queue, workerID string, leaseDuration int) (*Job, error) {
	query := `
		WITH candidate AS (
			SELECT j.id
			FROM jobs j
			WHERE j.queue = $1
			  AND j.status = 'pending'
			  AND j.run_at <= now()
			  AND j.attempts < j.max_attempts
			ORDER BY j.priority DESC, j.created_at ASC
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		UPDATE jobs j
		SET status = 'running',
		    lease_owner = $2,
		    lease_until = now() + ($3 * INTERVAL '1 second'),
		    attempts = j.attempts + 1,
		    lease_token = j.lease_token + 1,
		    updated_at = now()
		FROM candidate c
		WHERE j.id = c.id
		RETURNING j.id, j.queue, j.job_type, j.payload, j.status,
		          j.priority, j.attempts, j.max_attempts,
		          j.lease_owner, j.lease_until, j.lease_token, j.last_error,
		          j.run_at, j.created_at, j.updated_at
	`
	rows, err := s.pool.Query(ctx, query, queue, workerID, leaseDuration)
	if err != nil {
		return nil, err
	}
	job, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByName[Job])
	if err != nil {
		return nil, err
	}
	return job, nil
}

func (s *Store) claimFromLimitedQueue(ctx context.Context, queue, workerID string, leaseDuration, maxConcurrency int) (*Job, string, error) {
	query := `
		WITH running_count AS MATERIALIZED (
			SELECT COUNT(*) AS active
			FROM jobs j
			WHERE j.queue = $1
			  AND j.status = 'running'
			  AND j.lease_until > statement_timestamp()
		),
		eligible_pending AS MATERIALIZED (
			SELECT EXISTS (
				SELECT 1
				FROM jobs j
				WHERE j.queue = $1
				  AND j.status = 'pending'
				  AND j.run_at <= statement_timestamp()
				  AND j.attempts < j.max_attempts
			) AS has_job
		),
		claimable AS (
			SELECT j.id
			FROM jobs j
			CROSS JOIN running_count r
			WHERE r.active < $2
			  AND j.queue = $1
			  AND j.status = 'pending'
			  AND j.run_at <= statement_timestamp()
			  AND j.attempts < j.max_attempts
			ORDER BY j.priority DESC, j.created_at ASC
			FOR UPDATE OF j SKIP LOCKED
			LIMIT 1
		),
		claimed AS (
			UPDATE jobs j
			SET status = 'running',
			    lease_owner = $3,
			    lease_until = statement_timestamp() + ($4 * INTERVAL '1 second'),
			    attempts = j.attempts + 1,
			    lease_token = j.lease_token + 1,
			    updated_at = statement_timestamp()
			FROM claimable c
			WHERE j.id = c.id
			RETURNING j.id, j.queue, j.job_type, j.payload, j.status,
			          j.priority, j.attempts, j.max_attempts,
			          j.lease_owner, j.lease_until, j.lease_token, j.last_error,
			          j.run_at, j.created_at, j.updated_at
		)
		SELECT
			CASE
				WHEN r.active >= $2 AND e.has_job THEN 'at_limit'
				WHEN c.id IS NOT NULL THEN 'claimed'
				ELSE 'empty'
			END AS outcome,
			c.id, c.queue, c.job_type, c.payload, c.status,
			c.priority, c.attempts, c.max_attempts,
			c.lease_owner, c.lease_until, c.lease_token, c.last_error,
			c.run_at, c.created_at, c.updated_at
		FROM running_count r
		CROSS JOIN eligible_pending e
		LEFT JOIN claimed c ON true
	`
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, "", fmt.Errorf("begin limited queue claim: %w", err)
	}
	defer tx.Rollback(context.Background())
	// try for lock first
	lockKey := s.advisoryKey("claim", queue)
	var acquired bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, lockKey).Scan(&acquired); err != nil {
		return nil, "", fmt.Errorf("try claim lock for queue %q: %w", queue, err)
	}
	if !acquired {
		return nil, "lock_busy", nil
	}
	// here count the concurrency thing in the same transaction
	rows, err := tx.Query(ctx, query, queue, maxConcurrency, workerID, leaseDuration)
	if err != nil {
		return nil, "", fmt.Errorf("claim from limited queue %q: %w", queue, err)
	}
	result, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByName[ClaimResult])
	if err != nil {
		return nil, "", fmt.Errorf("read claim result for queue %q: %w", queue, err)
	}
	if result.Outcome != "claimed" {
		return nil, result.Outcome, nil
	}
	job, err := result.ToJob()
	if err != nil {
		return nil, "", fmt.Errorf("invalid claim result: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, "", fmt.Errorf("commit claim from queue %q: %w", queue, err)
	}
	return job, result.Outcome, nil
}

// func (s *Store) MarkDead(ctx context.Context, jobID uuid.UUID) error {
// 	query := `
// 	update jobs
// 	set status='dead'
// 	where id=$1;
// 	`
// 	args := []any{jobID}
// 	result, err := s.pool.Exec(ctx, query, args...)
// 	if err != nil {
// 		return fmt.Errorf("failed to mark job dead, %w", err)
// 	}
// 	if result.RowsAffected() == 0 {
// 		return fmt.Errorf("statue mismatch, no job found to mark dead, %w", err)
// 	}
// 	return nil
// }

func (s *Store) ReapExpiredLeases(ctx context.Context) (int64, error) {
	query := `
	WITH reclaimed AS (
		UPDATE jobs
		SET status= CASE
			WHEN attempts>= max_attempts THEN 'dead'
			ELSE 'pending'
			END,
			lease_owner = NULL,
			lease_until = NULL,
			updated_at = now()
		WHERE status = 'running'
		AND lease_until < now()
		RETURNING queue, status, job_type;
	)
	SELECT queue, COUNT(*) as reclaimed_count
	FROM reclaimed
	GROUP BY queue, status;
	`
	rows, err := s.pool.Query(ctx, query)
	if err != nil {
		return 0, fmt.Errorf("failed to reap expired leases, %w", err)
	}
	// queue and reclaimed jobs count
	type reapGroup struct {
		queue   string
		status  string
		jobType string
	}
	reaped := make(map[reapGroup]int64)
	for rows.Next() {
		var group reapGroup
		var count int64
		if err := rows.Scan(&group.queue, &group.status, &count); err != nil {
			return 0, fmt.Errorf("scan reclaimed lease count: %w", err)
		}
		reaped[group] += count
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("read reclaimed lease counts: %w", err)
	}
	var total int64
	for group, count := range reaped {
		switch group.status {
		case "pending":
			s.metrics.LeaseReclaimsTotal.
				WithLabelValues(group.queue).
				Add(float64(count))
			total += count
		case "dead":
			s.metrics.JobsFailedTotal.
				WithLabelValues(group.queue, group.jobType).
				Add(float64(count))
			s.metrics.JobsDeadLetteredTotal.
				WithLabelValues(group.queue, group.jobType).
				Add(float64(count))
		}
	}
	return total, nil
}

func (s *Store) ExtendLease(ctx context.Context, jobId uuid.UUID, leaseToken int, leaseDurationSeconds int, workerId string) error {
	query := `
	update jobs
	set lease_until = clock_timestamp() + ($3 * INTERVAL '1 second'),
		updated_at= now()
	where id = $1 and status = 'running' and lease_token = $2 and lease_owner = $4
	  and lease_until > clock_timestamp();
	`
	args := []any{jobId, leaseToken, leaseDurationSeconds, workerId}
	rows, err := s.pool.Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to extend lease, %w", err)
	}
	if rows.RowsAffected() == 0 {
		var currentToken int
		var status string
		err := s.pool.QueryRow(ctx, "SELECT lease_token, status FROM jobs WHERE id = $1", jobId).
			Scan(&currentToken, &status)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrJobNotFound
			}
			return err
		}
		return ErrStaleLeaseToken
	}
	return nil
}
func (s *Store) GetDeadLetteredJobs(ctx context.Context, queueName string) ([]*Job, error) {
	query := `
           SELECT
               id,
               queue,
               job_type,
               payload,
               status,
               priority,
               attempts,
               max_attempts,
               lease_owner,
               lease_until,
               lease_token,
               last_error,
               run_at,
               created_at,
               updated_at
           FROM jobs
           WHERE queue = $1 AND status = 'dead'
           ORDER BY updated_at DESC
           LIMIT 100;
       `
	rows, err := s.pool.Query(ctx, query, queueName)
	if err != nil {
		return nil, fmt.Errorf("failed to query dead-lettered jobs: %w", err)
	}

	jobs, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[Job])
	if err != nil {
		return nil, fmt.Errorf("failed to scan dead-lettered jobs: %w", err)
	}

	return jobs, nil
}

func (s *Store) ResetDeadJob(ctx context.Context, id uuid.UUID) error {
	query := `
          UPDATE jobs
          SET status = 'pending',
              attempts = 0,
              lease_owner = NULL,
              lease_until = NULL,
              lease_token = 0,
              run_at = now(),
              updated_at = now()
          WHERE id = $1 AND status = 'dead';
      `
	result, err := s.pool.Exec(ctx, query, id)
	if err != nil {
		return fmt.Errorf("failed to reset dead job: %w", err)
	}
	if result.RowsAffected() == 0 {
		var status string
		err := s.pool.QueryRow(ctx, "SELECT status FROM jobs WHERE id = $1", id).Scan(&status)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrJobNotFound
			}
			return fmt.Errorf("failed to check job status: %w", err)
		}
		return ErrJobNotDead
	}

	return nil
}
