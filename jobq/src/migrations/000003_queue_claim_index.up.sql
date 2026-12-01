CREATE INDEX idx_jobs_queue_claimable
    ON jobs (queue, priority DESC, created_at ASC)
    WHERE status = 'pending';
