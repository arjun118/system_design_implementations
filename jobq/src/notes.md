One distinction: if the status update itself fails—for example, the handler succeeded but Ack failed—don’t treat that as an ordinary handler retry. Log and surface it as an infrastructure/reporting error; the server may eventually redeliver the job, so handlers should be designed for possible duplicate execution.

## on LeaseDuration and HeartbeatInterval for WorkerConfig

1. HeartbeatInterval is better when = LeaseDuration/3

## migrations

ALTER TABLE jobs ADD COLUMN lease_owner TEXT;
ALTER TABLE jobs ADD COLUMN lease_until TIMESTAMPTZ;
ALTER TABLE jobs ADD COLUMN lease_token INT NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN last_error TEXT;

CREATE INDEX idx_jobs_lease_expired ON jobs (lease_until)
WHERE status = 'running';

add the index later

# notes on jitter and backoff

naive exponential backoff

```py
sleep = min(cap, base* 2^attempt)
```

## full jitter

```py
temp = min(cap, base * 2^ attempt)
sleep = random_between(0,temp)
```

> It significantly reduces the peak load on the downstream system. However, because it can pick 0 or a very low number, some jobs will retry almost immediately.

## equal jitter

```py
temp = min(cap, base * 2^attempt)
sleep = (temp / 2) + random_between(0, temp / 2)
```

> Equal jitter strikes a balance by guaranteeing that the job waits at least half of the exponential backoff time, while adding randomness to the remaining half.

> It prevents the immediate, rapid-fire retries that can occasionally happen with Full Jitter, ensuring the downstream service always gets at least a brief cooling-off period, though it clusters the retries slightly more than Full Jitter.

## decorrelated jitter

```py
// Initialization (first failure)
sleep = base

// Subsequent failures
sleep = min(cap, random_between(base, sleep * 3))
```

> This approach creates a highly dispersed distribution of retries over time. It is particularly effective in massive distributed systems where you want to ensure that concurrent failures instantly drift apart in their retry cadences.

## conclusion

Most production-grade schedulers default to Full Jitter because it yields the lowest peak workload on recovering dependencies while maintaining a high overall completion rate.

## benchmark engineering rules

1. **Never fake benchmarks with backdoors**: Never inject direct SQL updates (`UPDATE run_at = now()`) inside benchmark loops to artificially bypass real delays.
2. **Exercise real system end-to-end**: Use the real SDK `Worker` pool with realistic concurrency.
3. **Measure actual throughput**: Pre-submit jobs, run workers through HTTP `/claim`, `/nack`, reschedule, and `/ack`, and measure wall time until all completed.

# locks

```
## explicit locking

### table lvl locks

### page-level locks

### deadlocks
```

## advisory lock (which we need) -- https://www.postgresql.org/docs/current/explicit-locking.html

1. by pg - for creating locks that have application -defined meanings
2. system doesnot enforce their use -it is upto the application to use them correctly

> two ways to acquire a advisory lock

### session level

1. once acquired held unitl explicty released or the sesion ends
2. do not honor transaction semantics - a lock acquired during a tx that is later rolled back will still be held following the rollback, and likewise an unlock is effective even if the calling tx fails later
3. can be acquired multiple time by its owning process
4. for each completed lock req there msust be corresponding unlock request before the lock is actuall y released

### transaction level

1.  behave more like regular lock req
2.  automatically released at the end of the transactin
3.  no explicit unlock op
4.  more convenient

> Both advisory locks and regular locks are stored in a shared memory pool whose size is defined by the configuration variables max_locks_per_transaction and max_connections. Care must be taken not to exhaust this memory or the server will be unable to grant any locks at all. This imposes an upper limit on the number of advisory locks grantable by the server, typically in the tens to hundreds of thousands depending on how the server is configured.

## how to use

1. need applicaiton defined resource - which can be identified either by a single 64 bit key value or 2 32 bit key values

### session level

1. pg_advisory_lock : exclusive, waiting if necessary
2. pg_advisory_lock_shared: shared , waiting if necessary
3. pg_advisory_unlock: release a prev acquired lock, ret true if release is successful,If the lock was not held, false is returned, and in addition, an SQL warning will be reported by the server.
4. pg_try_advisory_lock: exclusive if avbl, either obtain the lock immedaitely and ret true or ret false without waiting if the lock cannot be acq imm

### transaction level

1. pg_advisory_xact_lock: exclusive, waiting if necesary
2. pg_advisory_xact_lock_shared: shared, waiting if necessary
3. pg_try_advisory_xact_lock: exclusive if avbl, either obtain the lock immedaitely and ret true or ret false without waiting if the lock cannot be acq imm

# implement queue level ratelimiting - claim rate limiter

Yes. This is an API admission limiter. It counts claim requests over time. Concurrency limits count active leases; depth limits count pending jobs. Apply the rate limit in the HTTP handler before calling storage.

For a queue limit of 10 requests/second, a token bucket is a practical choice. Set its refill rate to 10 tokens/second and choose a burst capacity. A burst of 10 allows 10 requests at once, then refills at 10/second. If you mean “never more than 10 in any rolling one-second window,” use a sliding-window limiter instead.

In the claim handler, the flow becomes:

decode and validate request
check rate limit for requested queues
if denied: return 429 and Retry-After
otherwise: call ClaimPendingJob

Your claim request can list several queues. Define whether one request consumes a token for each listed queue. That’s the clearest meaning of “per-queue” limiting. Check all those buckets atomically; if any is over limit, reject before calling storage.

For one API server, an in-memory limiter can enforce this before PostgreSQL. For multiple API server replicas, separate in-memory limiters each allow 10 requests/second, so the combined limit becomes higher. To enforce 10/second globally, use a shared limiter such as Redis or an API gateway before PostgreSQL.

Add rate and burst settings to each queue’s policy. A denied request gets 429; no claim or database query runs. Retry-After tells the client when to retry.

# priority aging

    -- After: priority aging (prevents starvation)
    ORDER BY (priority + EXTRACT(EPOCH FROM (NOW() - created_at)) * 0.1) DESC

    // 2. Low-pri eventually runs under continuous high-pri load within 30s  - write a  test for this after implementation

# // // 7. Claim rate limit: Set 10 claims/sec per queue -> rapid claims -> some get 429

implement queue ratelimiting and add tests

## prom notes

- Submitted: increment after CreateJob inserts successfully. - done
- Completed: increment after MarkComplete updates successfully. - done
- Failed: define this as a failed attempt. Increment after MarkFailure successfully retries or dead-letters the job. - done
- Dead-lettered: increment only when MarkFailure moves the job to dead. - done
- Lease reclaims: record after the reaper successfully reclaims jobs. For queue labels, return reclaim counts grouped by queue, or record them inside the store. The reaper doesn’t also need to record the same event. - done
- Queue depth: don’t just increment on submit and decrement on claim. Other transitions change pending depth too: retry, cancel, lease reclaim, and dead-letter retry. Prefer a custom collector that queries counts grouped by queue and status during scrape. - done as custom metric
- Active leases: don’t change this gauge on heartbeat; heartbeat extends a lease but doesn’t add one. Since leases expire with time, query running jobs with unexpired leases during scrape. - done as custom metric

For job duration, define what you mean. If it means execution time per attempt, set a started_at timestamp when claiming, leave it unchanged on heartbeat, and observe now - started_at on ack or nack. updated_at won’t work because heartbeat changes it.

For queue wait, observe on successful claim. Choose whether it means time since submission (created_at) or time since the job became runnable (run_at). The latter excludes intentional scheduling delay.

A metric by queue and job type is useful for successful claims: it shows which workloads workers are processing. Give it a separate name, such as jobq_jobs_claimed_total{queue,job_type}. Keep jobq_claims_total{queue,result} for per-queue claim attempts, including empty results. A multi-queue request may attempt several queues, so define whether that counter counts per queue attempt or per API request.

# diagnosis: profiling, optimization

## profiling

1. a go program can be profiled - and it can be profiled with diff profiles
2. cpu profile
3. live heap memory profile)
4. total memory allocations (in both stack and heap)
5. active goroutines, and stack traces (how do stack traces look in profiliing and how can we profile, what can we idenitfy)
6. what else?

we can also in the process, measure the garbage collector activities (as part of memory profiler)

each profile should be calculated individually so as to not have one profile interfering with antoher profile

after profiling and identifying the hotspots or bottlenecks, we can start optimizing one by one and run our profiles again to verify

tool: go tool pprof

### how

1. code level changes with pprof.StartCPUProfile, pprof.WriteHeapProfile (from runtime package)
2. or direclty using go tool pprof with tags

also clarify on how runtime package comes into picture how does it come int o tandom with using the go tool pprof cli

# Queue claim starvation - happens with the current way we support job claim from mulitple queue

1. if we have say a worker configured to pick from q1,q2,q3,q4 - and q1 has a lot of pending jobs, that worker will always get pending jobs from q1 until the set concurrency limit is hit or all the pending jobs are exhasuted from q1 - which starves the remaining queues which the worker expects to pick jobs from

## how to solve this

initial thoughts:

1. after filtering out the invalid queues in our claim job reuqest (already hit the concurrency limit , have no pending jobs)
2. -- no idea on how to solve this

### ai resp

1. Yes, that’s real starvation in the current claim policy. ClaimPendingJob treats the queue slice as an ordered fallback list: it returns a job from the first queue with work, so a continuously nonempty first queue can starve the rest.

I’d define Queues as an allowlist, not a priority order, and make the server choose fairly:

1. Sort or normalize the requested queues so caller-supplied order doesn’t affect selection.
2. Keep a shared round-robin cursor in the store.
3. On each claim, start checking at the next queue in the rotation. Keep skipping queues that are empty or at their concurrency limit, as the code does now.

That keeps the existing per-queue claim and concurrency checks, adds no database round trip, and gives every eligible queue a turn. I would not select the queue with the fewest pending jobs: that can just starve the busiest queue instead.

A store-local cursor is fair within one server process. If you need a strict fairness guarantee across multiple server replicas, the cursor must be coordinated through Postgres; that adds shared database work and contention. I’d start with store-level round-robin, then test claims across several nonempty queues while one queue keeps receiving new jobs. If queue order should sometimes express priority, make that a separate, explicit policy.
