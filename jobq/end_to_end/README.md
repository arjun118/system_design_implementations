# End-to-end workloads

The demo producer submits one job per second and the demo consumer runs handlers
for two seconds. Use `stress/` for bounded throughput workloads. Both commands
use the Go SDK and the HTTP API; the stress tool never inserts, claims, or acks
jobs directly in PostgreSQL.

Run from this directory:

```sh
go run ./stress -mode submit -jobs 20000 -producers 32 -queues queue1,queue2,queue3,queue4 -payload-bytes 256
```

This submits a fixed number of jobs and reports accepted jobs per second. It
does not start consumers, so jobs remain pending. Compare runs by changing one
workload setting at a time: producer count, queue count/distribution, or payload
bytes.

For claim/ack throughput, the tool first preloads jobs through `POST /v1/jobs`
and reports that phase separately. Once every preload succeeds, it starts the
timer for concurrent SDK claim and ack loops:

```sh
go run ./stress -mode claim-ack -jobs 20000 -workers 32 -queues queue1,queue2,queue3,queue4 -payload-bytes 256
```

`-workers` is the number of concurrent claim loops, each with a distinct worker
ID. The claim/ack workload has no simulated handler delay, so it mostly measures
the API, database claim path, and ack path. To measure handler capacity and
completed jobs per second, use the regular consumer or add a controlled handler
delay as a separate workload.

Common flags:

- `-url`: server URL (default `http://localhost:8080`)
- `-jobs`: fixed submitted/drained job count
- `-queues`: comma-separated queues; jobs are distributed round-robin
- `-payload-bytes`: exact JSON object payload size; minimum 11 bytes
- `-timeout`: total time budget, including preload in claim/ack mode
- `-poll-interval`: wait after an empty claim in claim/ack mode

The server's `MAX_PAYLOAD_BYTES` must be at least `-payload-bytes`, and
`MAX_JOB_REQUEST_BYTES` must fit the payload plus the JSON request envelope.
The checked-in Compose config currently sets a small payload cap for development;
raise both server settings before testing multi-megabyte payloads. Keep queue
depth policy high enough for the preload size, or the server may correctly
reject submissions due to backpressure.

## Small-scale distributed checks

Start two server processes against the same PostgreSQL database, then split
load between them by running multiple stress processes with the same queue set.
Each stress process gives its worker loops process-unique IDs. Verify that the
sum of successful claim/ack operations matches submitted jobs and that no job
is completed twice.

Then try these failure boundaries on a disposable database:

1. Stop one server process during load; requests through that process should
   fail, while the other process continues using the shared database.
2. Stop a consumer process after claims; leases should expire and the reaper
   should make jobs claimable again.
3. Run several claim/ack processes against the same queues and check that
   claimed plus remaining pending/running/completed counts reconcile.

These checks validate shared-database coordination at small scale. They do not
prove high availability, network partition behavior, or production capacity.
