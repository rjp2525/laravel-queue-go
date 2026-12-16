---
title: Batches
description: Keep Laravel's job_batches table up to date from a Go worker and what to expect when Go handles jobs that belong to a batch.
---

Laravel batches (`Bus::batch([...])`) track their progress in the `job_batches` table. This package reads and updates that table and the worker can keep it up to date for you. It doesn't run a batch's callbacks. This page covers both and where the edges are.

## Is this job part of a batch?

```go
if id := job.BatchID(); id != "" {
    // dispatched through Bus::batch
}
```

## The repository

```go
import "github.com/rjp2525/laravel-queue-go/v2/pkg/batch"

repo, err := batch.NewRepository(db, "job_batches")
```

It speaks MySQL, PostgreSQL, SQLite and SQL Server, detected from your driver (pass `batch.WithDialect(...)` for wrapped drivers).

```go
b, err := repo.Find(ctx, id)

b.Name
b.TotalJobs
b.PendingJobs
b.FailedJobs
b.Progress()        // 0 to 100
b.Cancelled()
b.Finished()
b.AllowsFailures()  // the batch was created with ->allowFailures()
```

## Let the worker keep the counters

Give the worker the repository and it records each batched job's outcome the way Laravel's worker does:

```go
worker := mgr.Worker(queue.WorkerOptions{Queue: "imports", Batches: repo})
```

- A job that succeeds decrements `pending_jobs` and drops its id from `failed_job_ids`. That matters when a failed job is retried and then succeeds.
- When nothing is left pending the batch gets its `finished_at`.
- A job that fails for good increments `failed_jobs` and adds its id to `failed_job_ids`. It stays counted in `pending_jobs`, as in Laravel.
- The first failure cancels the batch unless it was created with `->allowFailures()`.

I checked this by running the same batches through `php artisan queue:work` and through a Go worker and diffing the rows. They came out the same.

If the update fails after your handler succeeded, the attempt counts as failed and the job is retried or failed as usual. Laravel does the same when its own update throws. A batch that has been deleted is ignored.

The same bookkeeping is available outside the worker as `repo.RecordSuccessfulJob(ctx, batchID, jobUUID)` and `repo.RecordFailedJob(ctx, batchID, jobUUID)`. Use those or the worker option, not both. Doing both counts every job twice.

## Jobs of a cancelled batch

The worker still runs them. Laravel does too. A PHP job checks `$this->batch()->cancelled()` itself or uses the `SkipIfBatchCancelled` middleware. Do the same in Go:

```go
mgr.Register(`App\Jobs\ImportRow`, func(ctx context.Context, job *queue.Job) error {
    if id := job.BatchID(); id != "" {
        cancelled, err := repo.IsCancelled(ctx, id)
        if err != nil {
            return err
        }
        if cancelled {
            return nil
        }
    }
    return importRow(ctx, job)
})
```

A job that returns early still counts as processed, so the batch can finish.

## Callbacks

> [!WARNING]
> A batch's `then`, `catch`, `finally` and `progress` callbacks are serialized PHP closures. Only a Laravel worker can run them. It runs them when *it* processes the job that triggers them. If that job is handled by Go, the row is updated but the callbacks don't fire. The worker logs a warning naming the ones it skipped.

I looked for a way to hand them to PHP. Dispatching the stored closure as a queued closure doesn't work. Laravel can't build the `Batch` argument the callback expects, so that job fails. The limit stands and it shapes how to use batches with Go. Two approaches that work well:

- **Let PHP own the ending.** Add a small final PHP job to the batch and do the follow-up work there. Checking `Bus::findBatch($id)->finished()` from a scheduled command works too.
- **Don't batch across languages.** Keep the batch all-PHP and have one of its jobs dispatch the Go work separately.

## Creating and managing batches from Go

For batches that Go owns end to end:

```go
b, err := repo.Create(ctx, batch.CreateOptions{
    Name:          "nightly-import",
    TotalJobs:     500,
    AllowFailures: true,
})

err = repo.Cancel(ctx, b.ID)
pruned, err := repo.Prune(ctx, 72*time.Hour) // delete batches finished over 3 days ago
```

Batches created here appear in Laravel (`Bus::findBatch`, Horizon's batch list) with their name and counts. They have no PHP callbacks.
