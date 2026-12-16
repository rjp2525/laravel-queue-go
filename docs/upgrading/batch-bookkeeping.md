# The worker updates Laravel batches

**Breaking:** no. This is new. Nothing changes unless you opt in.

## What changed

Before, a Go worker that ran a job dispatched with `Bus::batch` left the
`job_batches` row alone. You had to decrement `pending_jobs` in the handler
and record failures from a `JobFailed` listener yourself.

- `WorkerOptions.Batches` takes a `*batch.Repository`. With it set the worker
  records every outcome of a batched job like Laravel's worker does. A job
  that succeeds decrements `pending_jobs` and drops its id from
  `failed_job_ids` (a failed job that was retried). The job that leaves
  nothing pending sets `finished_at`. A job that fails for good increments
  `failed_jobs` and adds its id to `failed_job_ids`. On the batch's first
  failure the batch is cancelled unless it allows failures.
- `Repository.RecordSuccessfulJob` and `Repository.RecordFailedJob` do that
  bookkeeping on their own, with the same transaction and row lock Laravel
  uses. They return the updated batch.
- `Batch.HasCallbacks(kind)` tells you whether the batch has `then`, `catch`,
  `finally`, `progress` or `failure` callbacks.
- If Laravel would have run callbacks at that point the worker logs a
  warning that names them. They are serialized PHP closures and Go can't run
  them.
- If the update fails after the handler succeeded, the attempt counts as
  failed and the job is retried or failed like any other. That's what
  Laravel does when its own update throws. A batch that no longer exists is
  ignored.

The worker doesn't skip jobs of a cancelled batch. Laravel doesn't either.
PHP jobs check `$this->batch()->cancelled()` or use the
`SkipIfBatchCancelled` middleware. Do the same in the handler with
`repo.IsCancelled`. A job that returns early still counts as processed.

## What you need to do

Nothing, unless Go handles batched jobs.

If you update batches by hand, remove that code and pass the repository
instead. Keeping both would count every job twice.

```go
repo, err := batch.NewRepository(db, "job_batches")
if err != nil {
    log.Fatal(err)
}

worker := mgr.Worker(queue.WorkerOptions{Queue: "default", Batches: repo})
```

If your batches have `then`, `catch` or `finally` callbacks, they still only
run when the job that triggers them is processed by Laravel. See the
[batches guide](https://laravel-queue-go.reno.sh/docs/batches/) for ways around that.
