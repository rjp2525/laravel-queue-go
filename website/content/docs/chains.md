---
title: Job chains
description: Dispatch a sequence of jobs that run one after another and what to know when Go handles part of a chain.
---

A chain is a list of jobs that run in order. Each one starts only after the previous one succeeded. If one fails, the rest never run.

## Dispatching a chain from Go

```go
d.DispatchWithOptions(ctx, queue.DispatchOptions{
    Job:  `App\Jobs\ProcessPodcast`,
    Args: map[string]any{"podcastId": 7},
    Chain: []queue.ChainedJob{
        {Job: `App\Jobs\OptimizePodcast`, Args: map[string]any{"podcastId": 7}},
        {Job: `App\Jobs\ReleasePodcast`, Args: map[string]any{"podcastId": 7}},
    },
})
```

This is the equivalent of:

```php
Bus::chain([
    new ProcessPodcast(7),
    new OptimizePodcast(7),
    new ReleasePodcast(7),
])->dispatch();
```

Laravel's workers run it like any other chain: when `ProcessPodcast` succeeds, the worker dispatches `OptimizePodcast` and so on down the list. The job classes need the `Queueable` trait, which every generated job has.

## When a Go worker handles a chained job

The Go worker continues a chain the way Laravel's worker does. Once a job succeeds it dispatches the next one with the rest of the chain. Either worker can run any step. A chain from `Bus::chain()` can start in Go and finish in PHP, or the other way round.

The next job goes on its own queue when it has one and on the chain's queue when it doesn't. A `->delay()` on it is kept. Nothing is dispatched when the handler returns an error.

You can still see what's waiting:

```go
for _, next := range job.ChainedJobs() {
    // each entry is a PHP-serialized command
    decoded, err := phpserialize.Decode(next)
    if err != nil {
        return err
    }
    log.Printf("chained: %s", decoded.(*phpserialize.Object).ClassName)
}
```

Go can't see the PHP class, so a few things differ from Laravel:

- **Values on the class.** The next job's `maxTries`, `backoff` and `timeout` come from the serialized job. Laravel leaves out properties that keep their default, so `public $tries = 4;` doesn't make it. Neither do methods like `backoff()` or attributes like `#[Tries(4)]`. Laravel's worker falls back to its `--tries` and `--backoff` for those. Values set on the instance, like `$job->tries = 4`, are kept.
- **Encryption.** With `WorkerOptions.Encrypter` set the next job is encrypted when the job that ran was encrypted or the next one has `$shouldBeEncrypted = true`. Laravel decrypts any job it gets, so this is safe.
- **Connections.** The worker only pushes to its own driver. A chain whose next job names another connection fails with `queue.ErrChain`. The worker's connection is `redis` unless you call `Manager.SetConnection`.

> [!NOTE]
> Chain callbacks (`->catch(...)`) are PHP closures. The Go worker passes them along so a Laravel worker can run them when a later job fails. They don't run when a job fails in Go.
