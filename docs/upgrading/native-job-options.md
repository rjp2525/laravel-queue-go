# Per-job options for Laravel Go and Laravel Rust jobs

**Breaking:** no. `Register` works as before. Options only apply to jobs registered with `RegisterWith`.

## What changed

`nativequeue.Worker` has `RegisterWith(name, JobOptions{...}, handler)`. A job can now have its
own limits, the ones Laravel Go reads from `JobOptions()` and Laravel Rust from
`#[job(tries = ..., backoff = ..., timeout = ..., retry_for = ...)]`:

- `Tries` and `Backoff` replace the worker's `Tries` and `Backoff` for that job. Leave them unset
  to keep the worker's.
- `Timeout` cancels the handler's `ctx` with `ErrTimeout` as the cause once an attempt runs that
  long. The attempt fails and is retried like any other failure, as in both frameworks. Like
  Laravel Go, the worker waits for the handler to return, so the handler has to watch `ctx`.
- `RetryFor` replaces `Tries` with a window from dispatch. A retry whose backoff would end past
  it fails the job with `ErrRetryFor` wrapping the attempt's error. A job reserved after its
  window fails with `ErrRetryFor` without running.

The worker has no default timeout, so a job without `Timeout` runs as long as it needs. Both
frameworks default to 60 seconds.

## What you need to do

Nothing. To give a job the same limits it has in the app that dispatches it, register it with
them:

```go
w.RegisterWith("app/jobs.ProcessPodcast", nativequeue.JobOptions{
    Tries:   3,
    Backoff: []time.Duration{10 * time.Second, time.Minute},
    Timeout: 2 * time.Minute,
}, handler)
```
