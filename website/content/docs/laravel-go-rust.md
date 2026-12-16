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

### Batches

Laravel Go and Laravel Rust keep batches in the app's database, in the `job_batches` and `job_batch_jobs` tables they both create. Pass that database and the worker runs batches like the frameworks do:

```go
batches, err := nativequeue.NewBatches(db, "", "", dialect.Auto) // empty names mean the default tables
w := nativequeue.NewWorker(q, nativequeue.WorkerOptions{Queues: []string{"default"}, Batches: batches})
w.RegisterCallback("app/jobs.ImportFinished", func(ctx context.Context, call *nativequeue.Call) error {
    slog.Info("batch callback", "method", call.Method, "batch", call.Batch.ID, "error", call.Err)
    return nil
})
```

- A chain that goes on to a batch stores the batch and dispatches its jobs. The rest of the chain waits in the batch's options until the batch finishes.
- A batch's job is recorded as succeeded, failed or skipped. It's skipped without running when its batch was cancelled. A failure cancels the batch unless it allows failures.
- The job that finishes a batch calls its `then`, `catch` and `finally` callbacks, then continues the chain after it.
- A chain's `catch` callbacks run when one of its jobs fails for good. `call.Batch` is nil for those.

The frameworks store a callback as its name and data, so register a `Callback` under that name: the `JobName` in Laravel Go or the `#[callback(name = "..")]` in Laravel Rust. Like the frameworks, the worker calls callbacks in place and doesn't retry them. It logs their errors to `WorkerOptions.Logger`.

The two frameworks keep the rest of a chain in different places in a batch's options. Laravel Go uses `next` and Laravel Rust uses `continuation`. The worker writes the one that matches the chain's shape, so a framework worker can finish a batch the Go worker started and the other way round.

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

- The frameworks also write `context`, `hidden_context` and `trace`. This package doesn't read them, but `job.Payload` has them and a release never touches them.
- The worker continues chains and batches from both frameworks, and the next job keeps the `context`, `hidden_context` and `group`. A batch's job and a chain that goes on to a batch need `Batches`. Without it they fail with `ErrNoBatches`.
- A handler can't add jobs to its chain or batch or cancel its batch, and there's no way to retry a batch's failed jobs from Go. Do those from the app.
- Failed jobs aren't written to the app's `failed_jobs` table. Use `Failed`.
- `Tries` and `Backoff` are per worker, not per job. A job's own `JobOptions` aren't read. There's no per-job timeout either.
- Laravel 13's PHP queue uses the same `queues:{name}` keys. Don't give a PHP queue and a Laravel Go or Rust queue the same name on the same database.
- Laravel Go and Laravel Rust write chains differently. Go nests each link as `{"job": {...}}` and Rust writes it flat. Neither framework can read the other's chains, but this package reads both. It copies the rest of the chain as it found it, so the framework that dispatched the chain can still pick it up.
