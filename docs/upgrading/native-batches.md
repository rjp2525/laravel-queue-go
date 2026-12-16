# Laravel Go and Laravel Rust batches

**Breaking:** yes, a little. `ErrBatchInChain` is gone, and a worker without `Batches` now fails a batch's jobs instead of running them and leaving the batch pending for good.

## What changed

`nativequeue.Worker` now runs batches the way Laravel Go and Laravel Rust do. Give it the app's database with `WorkerOptions.Batches`:

```go
batches, err := nativequeue.NewBatches(db, "", "", dialect.Auto)
w := nativequeue.NewWorker(q, nativequeue.WorkerOptions{Queues: []string{"default"}, Batches: batches})
w.RegisterCallback("app/jobs.ImportFinished", func(ctx context.Context, call *nativequeue.Call) error {
    // call.Method is "then", "catch" or "finally"
    return nil
})
```

Both frameworks keep batches in the same `job_batches` and `job_batch_jobs` tables, so one `Batches` works for either. Empty table names mean those defaults.

- A chain that goes on to a batch now stores the batch and dispatches its jobs. The rest of the chain is kept in the batch's options as the framework that wrote it keeps it. Laravel Go puts it in `next` and Laravel Rust in `continuation`.
- When the worker runs a batch's job it records it as succeeded, failed or skipped. It skips the job when the batch was cancelled. A failure cancels the batch unless it allows failures, and skips the rest of the job's chain.
- The job that finishes a batch calls its `then`, `catch` and `finally` callbacks and continues the chain after it. The frameworks store callbacks as data, not closures, so you register a `Callback` by the callback's name. Like the frameworks, the worker calls it in place and logs its error to `WorkerOptions.Logger` without retrying.
- A chain's `catch` callbacks now run when one of its jobs fails for good.

The frameworks' workers and this one can share a batch. Any of them can run any of its jobs, finish it and continue the chain after it.

## What you need to do

- If your worker runs jobs from batches, pass `Batches` and register the callbacks your batches and chains use.
- Replace `errors.Is(err, nativequeue.ErrBatchInChain)` with `errors.Is(err, nativequeue.ErrNoBatches)`.
