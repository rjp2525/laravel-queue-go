# Unique job locks are released

**Breaking:** no. It only applies to workers given a cache through
`WorkerOptions.Cache`. Without one nothing changes.

Stacked on `laravel-cache-restart-pause`, which adds the cache.

## What changed

When Laravel dispatches a `ShouldBeUnique` job it takes a lock
(`laravel_unique_job:{class}:{uniqueId}`) and only a Laravel worker released
it. After a Go worker ran the job the lock stayed until `uniqueFor` ran out,
and dispatching the job again was silently skipped until then.

Since Laravel 11, `PendingDispatch` writes the lock's key into the job's
hidden context (`laravel_unique_job_key`) and Laravel 13 adds the lock owner
(`laravel_unique_job_lock_owner`). A worker with a cache now reads them and
does what `CallQueuedHandler` does:

- A `ShouldBeUnique` job's lock is released after the handler succeeds and
  when the job fails for good. It's kept while the job is retried or released
  by middleware.
- New `WorkerOptions.UniqueUntilProcessing` lists the classes that implement
  `ShouldBeUniqueUntilProcessing`. Their lock is released just before the
  handler runs, once the middleware lets the job through. A retry without a
  recorded owner leaves the lock alone, as Laravel 13 does.
- With an owner the release only removes that owner's lock (`Lock::release`).
  Without one (Laravel 11 and 12) it removes the lock whoever holds it
  (`Lock::forceRelease`).

## What you need to do

Nothing for `ShouldBeUnique` jobs. Give the worker your app's cache and their
locks are released.

List your `ShouldBeUniqueUntilProcessing` classes, or their locks are kept
until the job is done like a plain `ShouldBeUnique` lock:

```go
worker := mgr.Worker(queue.WorkerOptions{
    Queue:                 "default",
    Cache:                 store,
    UniqueUntilProcessing: []string{`App\Jobs\RebuildSearchIndex`},
})
```

Not covered: jobs dispatched by Laravel 10 (no key in the payload) and jobs whose `uniqueVia()` uses a store other than the one the
worker has. Those locks still last until `uniqueFor` runs out.
