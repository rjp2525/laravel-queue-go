# Laravel's cache, `queue:restart` and `queue:pause`

**Breaking:** no. This is new. Nothing changes unless you give the worker a
cache. `lqworker` is the exception: with `CACHE_STORE=redis` it now exits
after `php artisan queue:restart`.

## What changed

Laravel keeps the queue's control signals in the app's cache. A Go worker
couldn't see them, so `queue:restart` didn't stop it and `queue:pause` didn't
pause it.

- New `pkg/cache` with a small `cache.Store` interface (`Get`, `Put`,
  `Increment`, `Forget` and `ReleaseLock`) and the two stores most apps use:
  - `cache.NewRedisStore(client, locks, prefix)` for `CACHE_STORE=redis`.
    Values live on the `cache` connection (`REDIS_CACHE_DB`, 1 by default) and
    locks on the `default` one. The prefix is the Redis prefix followed by the
    cache prefix. Numbers are stored as they are and everything else
    PHP-serialized, as Laravel does.
  - `cache.NewDatabaseStore(db, prefix, opts...)` for `CACHE_STORE=database`,
    Laravel's default since 11. It uses the `cache` and `cache_locks` tables
    (`cache.WithTables` to change them) and works on MySQL, PostgreSQL, SQLite
    and SQL Server.
- `WorkerOptions.Cache`. With a store the worker:
  - reads `illuminate:queue:restart` when `Run` starts and stops taking jobs
    once the value changes. Running jobs finish and `Run` returns `nil`.
  - doesn't pop a queue while `illuminate:queue:paused:{connection}:{queue}`
    or Laravel 13's `illuminate:queues:paused` is set. It sleeps as if the
    queue were empty, like `queue:work`.
- `config.Config` has `CacheStore` (`CACHE_STORE`, then `CACHE_DRIVER`),
  `CachePrefix` (`CACHE_PREFIX`, derived from `APP_NAME` otherwise) and
  `RedisCacheDB` (`REDIS_CACHE_DB`).
- `LaravelVersion.CachePrefix(appName)` gives Laravel's default cache prefix:
  `{slug}_cache_` on 10 and 11, `{slug}-cache-` from 12.
- `lqworker` reads the cache when `CACHE_STORE=redis`.

## What you need to do

Nothing if you restart Go workers yourself and don't pause queues.

To follow `queue:restart` and `queue:pause`, build the store your app uses
and pass it to the worker:

```go
cfg := config.FromEnv()

var store cache.Store
switch cfg.CacheStore {
case "redis":
    cacheClient := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, DB: cfg.RedisCacheDB})
    store = cache.NewRedisStore(cacheClient, rdb, cfg.RedisPrefix+cfg.CachePrefix)
case "database":
    store, err = cache.NewDatabaseStore(db, cfg.CachePrefix)
}

worker := mgr.Worker(queue.WorkerOptions{Queue: "default", Cache: store})
```

Make sure your process manager starts the worker again when it exits with
status 0, as it would for `queue:work`.

If you run `lqworker` with `CACHE_STORE=redis` and rely on it running until
you stop it, know that `php artisan queue:restart` now stops it too.
