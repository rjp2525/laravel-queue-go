---
title: Horizon
description: Show jobs pushed and run by Go on the Laravel Horizon dashboard.
---

`pkg/horizon` makes Go workers and dispatchers write the same Redis records Horizon writes for PHP. Jobs run by Go then show up on the dashboard next to PHP ones: recent, pending, completed and failed jobs, throughput and runtime metrics and monitored tags.

## Setup

Wrap the Redis driver and hand the wrapper's listeners to the manager:

```go
import "github.com/rjp2525/laravel-queue-go/v2/pkg/horizon"

rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379"})
driver := horizon.NewDriver(
    queue.NewRedisDriver(rdb, queue.RedisDriverConfig{}),
    rdb,
    horizon.Config{Prefix: "laravel_horizon:"},
)

mgr := queue.NewManager(driver)
driver.Listen(mgr)
```

Everything built from that manager reports to Horizon. Workers record each job as reserved, released, completed or failed. Dispatchers add the keys Horizon adds to a payload (`type`, `tags`, `silenced` and a string `pushedAt`) and record the job as pending, the way Horizon's own queue does when PHP dispatches.

`Listen` also takes a `*queue.Worker` or an `*events.Bus` if you don't use a manager.

## Config

| Field | Default | Laravel equivalent |
|-------|---------|--------------------|
| `Prefix` | `laravel_horizon:` | `config('horizon.prefix')` |
| `Connection` | `redis` | the queue connection name Horizon shows |
| `Trim` | 60 / 60 / 10080 / 10080 minutes | `config('horizon.trim')` pending, completed, failed and monitored |
| `Logger` | `slog.Default()` | |

The prefix is the one thing to get right. Horizon's default is your `APP_NAME` slugged with underscores plus `_horizon:`, so an app called "My Shop" uses `my_shop_horizon:`. If you set `HORIZON_PREFIX`, use that.

The Redis client you pass is the connection named in `config('horizon.use')`, without a key prefix. Horizon replaces the connection's prefix with its own.

## What gets recorded

Each step writes what the matching Horizon listener writes:

| Go | Horizon |
|----|---------|
| Dispatch | `StoreJob` and `StoreMonitoredTags` |
| Reserve | `MarkJobAsReserved` |
| Release (retry or middleware) | `MarkJobAsReleased` |
| Success | `MarkJobAsComplete` and `UpdateJobMetrics` |
| Failure | `MarkJobAsComplete`, `MarkJobAsFailed` and `StoreTagsForFailedJob` |

Runtime is measured from the moment the worker picks the job up until its handler returns. A failed job's exception is the Go error text instead of a PHP stack trace.

If a Horizon write fails, it's logged and the queue operation goes ahead. A job never fails because Horizon's records couldn't be written.

## Limits

- I don't run supervisors or trim Horizon's lists. Keep `php artisan horizon` running somewhere so it trims them and takes metric snapshots. Without it the dashboard still shows the jobs but the lists of recent jobs keep growing.
- Go workers don't appear under Horizon's processes or supervisors.
- Tags are the ones in the payload. Horizon's automatic Eloquent model tags only exist when PHP dispatches.
- Jobs dispatched from Go are never silenced.
- When a delayed or released job becomes due, Horizon resets its `delay` field to 0. Go leaves it, so a released job can show as delayed for a moment until a worker reserves it.
