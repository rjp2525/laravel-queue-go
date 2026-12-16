# Failed jobs for Laravel Go and Laravel Rust apps

**Breaking:** no. Nothing changes unless you set `WorkerOptions.FailedJobs`.

## What changed

`nativequeue.WorkerOptions` has a `FailedJobs` field. When it's set, the worker writes each job
that fails for good to the app's `failed_jobs` table, the way Laravel Go and Laravel Rust do:

- It deletes any earlier row for the job's ID and inserts `job_id`, `connection`, `queue`, the
  payload as stored, `error` and `failed_at` in UTC.
- On SQLite, `failed_at` is text in Laravel Go's layout, which Laravel Rust reads too.
- A job whose ID isn't a UUID, such as one whose payload can't be read, gets a new UUIDv7.

The app's `queue:failed` then lists the job and `queue:retry` pushes it back on its queue.

`Failed` is still called after the row is written. If the row can't be written, `Run` returns
the error, as it does for a Redis error. The job has already been deleted from Redis by then,
like in the frameworks.

## What you need to do

Nothing, unless you want the app's tooling to see failures. Then open the app's database with
any `database/sql` driver and pass it in:

```go
w := nativequeue.NewWorker(q, nativequeue.WorkerOptions{
    Queues:     []string{"default"},
    FailedJobs: &nativequeue.FailedJobs{DB: db},
})
```

`Table` defaults to `failed_jobs` and `Connection` to `redis`. Set `Connection` to the name the
app gives the queue connection the worker reads. Otherwise `queue:retry` can't find it. Set `Dialect`
when the driver is wrapped and can't be detected.
