---
title: Laravel Go and Rust
description: Dispatch jobs to and run jobs from Laravel Go and Laravel Rust apps with pkg/nativequeue.
---

Laravel Go (`go.laravel.com`) and Laravel Rust (`laravel-rust`) have their own queues. They don't use the PHP format, so `pkg/queue` can't read them. Both frameworks share one Redis format. `pkg/nativequeue` speaks it.

## Dispatching

```go
import "github.com/rjp2525/laravel-queue-go/v2/pkg/nativequeue"

client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379", ContextTimeoutEnabled: true})
q := nativequeue.New(client, 5*time.Second)

id, err := q.Dispatch(ctx, "default", "app/jobs.SendEmail", map[string]any{"to": "a@b.c"}, 0)
```

The last argument is a delay. Pass `0` to run it now. `DispatchBulk` queues many jobs in one round trip:

```go
ids, err := q.DispatchBulk(ctx, "default", []nativequeue.Pending{
    {Name: "app/jobs.SendEmail", Data: map[string]any{"to": "a@b.c"}},
    {Name: "app/jobs.SendEmail", Data: map[string]any{"to": "d@e.f"}},
})
```

### Job names

The name is how the app finds the job type. Laravel Go defaults to the package path and type, like `app/jobs.SendEmail`. Laravel Rust defaults to the module path and type, like `app::jobs::SendEmail`. Both let a job pick its own name (`JobName()` in Go). I'd set one on any job another process dispatches. Renaming a type then can't strand queued jobs.

### Data

`Data` is encoded with `encoding/json` and decoded into the job's struct on the other side. Laravel Go's `encoding/json/v2` matches field names exactly. Rust's serde uses the field name too. Give the job's fields explicit `json` tags (or `#[serde(rename)]`) and send the same keys.

## Running jobs

```go
w := nativequeue.NewWorker(q, nativequeue.WorkerOptions{
    Queues:  []string{"high", "default"},
    Tries:   3,
    Backoff: []time.Duration{10 * time.Second, time.Minute},
    Failed: func(ctx context.Context, job *nativequeue.Job, err error) {
        slog.Error("job failed", "job", job.Name, "id", job.ID, "error", err)
    },
})
w.Register("app/jobs.SendEmail", func(ctx context.Context, job *nativequeue.Job) error {
    var data struct{ To string `json:"to"` }
    if err := json.Unmarshal(job.Data, &data); err != nil {
        return err
    }
    return send(ctx, data.To)
})
err := w.Run(ctx)
```

The worker follows the frameworks' rules:

- `Tries` counts every attempt. Zero means one.
- A failed attempt is released after `Backoff[attempt-1]`. The last entry repeats. No backoff retries at once.
- The last failure deletes the job and calls `Failed`. So does a job with no handler or one that can't be read.
- A job reserved again after its tries ran out (its worker died mid-job) fails without running.
- A panic fails the attempt with a `*queue.PanicError`.
- The lease is 60 seconds and the worker renews it every 15 while the handler runs.

`Run` handles one job at a time until `ctx` is canceled. A job that's running finishes and is settled first. Run more workers for more throughput.

### Per-job options

`Tries` and `Backoff` on the worker are defaults. `RegisterWith` gives a job its own, like Laravel Go's `JobOptions()` or Laravel Rust's `#[job(...)]`:

```go
w.RegisterWith("app/jobs.ProcessPodcast", nativequeue.JobOptions{
    Tries:    3,
    Backoff:  []time.Duration{10 * time.Second, time.Minute},
    Timeout:  2 * time.Minute,
}, handler)
```

- `Tries` and `Backoff` replace the worker's. Leave them unset to keep the worker's.
- `Timeout` cancels the handler's `ctx` with `ErrTimeout` as the cause. The attempt fails and is retried like any other failure. The worker waits for the handler to return, as Laravel Go does, so watch `ctx`. Zero means no limit.
- `RetryFor` is a window from dispatch that replaces `Tries`. A retry whose backoff would end past it fails the job with `ErrRetryFor` wrapping the attempt's error. A job reserved after its window fails without running.

### Failed jobs

Give the worker the app's database and it writes each job that fails for good to the `failed_jobs` table, like Laravel Go and Laravel Rust do. The app's `queue:failed` lists it and `queue:retry` runs it again:

```go
db, err := sql.Open("pgx", os.Getenv("DATABASE_URL"))
// ...
w := nativequeue.NewWorker(q, nativequeue.WorkerOptions{
    Queues:     []string{"default"},
    FailedJobs: &nativequeue.FailedJobs{DB: db, Connection: "redis"},
})
```

- `Connection` is the app's name for the queue connection the worker reads. `queue:retry` pushes the job back on it. It defaults to `redis`.
- `Table` defaults to `failed_jobs`. The dialect is detected from the driver. Set `Dialect` when the driver is wrapped.
- MySQL, PostgreSQL and SQLite work, the databases the frameworks support.
- A row for the same job ID is replaced, `failed_at` is UTC and the payload is stored as it was in Redis.
- `Failed` is still called after the row is written. If the row can't be written, `Run` returns the error.

### Without the worker

`Reserve`, `Renew`, `Delete` and `Release` are there if you want your own loop:

```go
job, err := q.Reserve(ctx, "default")
if job == nil {
    return err // nothing to do or Redis failed
}
// ... renew at least once a minute while it runs
_, err = job.Delete(ctx)
```

When a payload can't be read, `Reserve` returns the job with the error so you can delete it.

## What's in the format

A job is JSON:

```json
{"version":1,"id":"0192f8a4-6c1e-7d3a-9b2c-1a2b3c4d5e6f","job":"app/jobs.SendEmail","data":{"to":"a@b.c"},"dispatched_at":1765400000}
```

The `id` is a UUIDv7. Laravel Rust rejects anything else. `dispatched_at` is in seconds. The keys have no prefix:

| Key | Type | Holds |
| --- | --- | --- |
| `queues:{name}` | list | available job IDs |
| `queues:{name}:delayed` | sorted set | delayed jobs, scored by due time in unix ms |
| `queues:{name}:reserved` | sorted set | reserved jobs, scored by lease expiry in unix ms |
| `queues:{name}:payloads` | hash | job ID to payload |
| `queues:{name}:attempts` | hash | job ID to attempt count |
| `queues:{name}:notify` | list | a token per available job that blocked workers wait on |

The Lua scripts match the frameworks', so a Go worker from this package, a Laravel Go worker and a Laravel Rust worker can share a queue.

## Limits

- The frameworks also write `context`, `hidden_context`, `trace` and `batch`. This package doesn't read them, but `job.Payload` has them and a release never touches them.
- The worker continues chains from both frameworks, and the next job keeps the `context`, `hidden_context` and `group`. A chain that goes on to a batch fails the job with `ErrChain`, since this package doesn't dispatch batches. The worker doesn't update a batch either.
- Failed jobs are written only when `FailedJobs` is set. A table name with a schema, such as `queue.failed_jobs`, isn't accepted.
- A job's options live in the app that defines it, so this package can't read them. Give the same ones to `RegisterWith`. `MaxErrors`, debouncing and the frameworks' 60 second default timeout aren't supported.
- Laravel Rust drops a job that runs past its timeout right away. A Go handler can't be stopped from outside, so it keeps running until it returns.
- Laravel 13's PHP queue uses the same `queues:{name}` keys. Don't give a PHP queue and a Laravel Go or Rust queue the same name on the same database.
- Laravel Go and Laravel Rust write chains differently. Go nests each link as `{"job": {...}}` and Rust writes it flat. Neither framework can read the other's chains, but this package reads both. It copies the rest of the chain as it found it, so the framework that dispatched the chain can still pick it up.
