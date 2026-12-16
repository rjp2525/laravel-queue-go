# Horizon: jobs run by Go show up on the dashboard

**Breaking:** no. The new package is opt-in. One fix changes behaviour for
apps that have Horizon installed and it only turns failures into successes.

## What changed

- The new `pkg/horizon` package writes the Redis records Laravel Horizon
  writes for PHP. Jobs pushed and run by Go now appear on the Horizon
  dashboard: recent, pending, completed and failed jobs, throughput and
  runtime metrics and monitored tags. `horizon.NewDriver` wraps a
  `*queue.RedisDriver` the way Horizon's `RedisQueue` wraps Laravel's, and
  `Driver.Listen` records completions and failures from the worker's events.
- Jobs dispatched through that driver get the keys Horizon adds to a payload
  (`id`, `type`, `tags`, `silenced` and `pushedAt`) and a pending record, the
  same as a job dispatched from PHP with Horizon installed.
- `events.Event` has a new `Payload` field with the job's reserved payload.
- Fix: Go workers failed every job pushed by a Laravel app with Horizon
  installed, as "payload could not be parsed". Horizon writes `pushedAt` as a
  string and Go only read a number. Both are read now.

## What you need to do

Nothing, unless you want Go jobs on the dashboard. Then wrap the driver and
hand it the manager's events:

```go
driver := horizon.NewDriver(
    queue.NewRedisDriver(rdb, queue.RedisDriverConfig{}),
    rdb,
    horizon.Config{Prefix: "laravel_horizon:"}, // config('horizon.prefix')
)
mgr := queue.NewManager(driver)
driver.Listen(mgr)
```

Keep `php artisan horizon` running somewhere so Horizon trims its lists and
takes metric snapshots. Go doesn't do either.

If Horizon jobs used to land in your failed jobs table with a parse error,
retry them with `queue:retry` once you've upgraded.
