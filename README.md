# laravel-queue-go

[![Go Reference](https://pkg.go.dev/badge/github.com/rjp2525/laravel-queue-go/v2.svg)](https://pkg.go.dev/github.com/rjp2525/laravel-queue-go/v2)
[![CI](https://github.com/rjp2525/laravel-queue-go/actions/workflows/ci.yml/badge.svg)](https://github.com/rjp2525/laravel-queue-go/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/rjp2525/laravel-queue-go)](https://goreportcard.com/report/github.com/rjp2525/laravel-queue-go)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Documentation: [laravel-queue-go.reno.sh](https://laravel-queue-go.reno.sh)**

Go package for interop with Laravel's Redis queue system. Consume jobs dispatched by Laravel and dispatch jobs for Laravel workers to pick up. Supports both PHP-serialized and JSON-encoded command payloads.

## Requirements

- Go 1.26+
- Redis 6+

## Installation

This is v2 of the module, so the import path ends in `/v2`. Coming from v1? See the [upgrade guide](https://laravel-queue-go.reno.sh/docs/upgrading/).

```bash
go get github.com/rjp2525/laravel-queue-go/v2
```

## Quick start

### Consuming Laravel jobs

Register a handler for each Laravel job class (FQCN), create a worker and run it:

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os/signal"
    "syscall"

    "github.com/redis/go-redis/v9"
    "github.com/rjp2525/laravel-queue-go/v2/pkg/queue"
)

func main() {
    rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379"})
    defer rdb.Close()

    driver := queue.NewRedisDriver(rdb, queue.RedisDriverConfig{
        Prefix: "laravel-database-",
    })

    mgr := queue.NewManager(driver)

    mgr.Register(`App\Jobs\SendWelcomeEmail`, func(ctx context.Context, job *queue.Job) error {
        email := job.GetString("email")
        fmt.Println("sending welcome email to", email)
        return nil
    })

    ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
    defer cancel()

    worker := mgr.Worker(queue.WorkerOptions{
        Queue:       "default",
        Concurrency: 4,
    })

    if err := worker.Run(ctx); err != nil {
        log.Fatal(err)
    }
}
```

### Dispatching jobs for Laravel

Create a dispatcher and push jobs that Laravel workers will pick up:

```go
d := queue.NewDispatcher(driver, queue.WithDefaultQueue("default"))

// Immediate dispatch.
d.Dispatch(ctx, `App\Jobs\ProcessPayment`, map[string]any{
    "order_id": 42,
    "amount":   99.99,
}, queue.WithMaxTries(3))

// Delayed dispatch.
d.Later(ctx, 30*time.Second, `App\Jobs\SendReminder`, map[string]any{
    "user_id": 7,
})
```

## API overview

### Manager

`Manager` ties together handlers, middleware, events and worker/dispatcher creation.

```go
mgr := queue.NewManager(driver)
mgr.Register(`App\Jobs\MyJob`, myHandler)
mgr.RegisterDefault(fallbackHandler)      // catch-all for unregistered job types
mgr.Use(myMiddleware)                      // global middleware
mgr.On(events.JobFailed, myListener)       // event listeners
mgr.SetFailedProvider(dbProvider)          // failed job storage (accepts failed.Logger or failed.Store)
mgr.SetLogger(logger)
mgr.SetConnection("redis")

worker := mgr.Worker(queue.WorkerOptions{...})
dispatcher := mgr.Dispatcher()
```

### Worker configuration

```go
queue.WorkerOptions{
    Queue:       "default",      // queue to process, or several in priority order: "high,default,low"
    Concurrency: 4,              // parallel goroutines (1 = serial)
    MaxJobs:     1000,           // stop after N jobs (0 = unlimited)
    MaxTime:     3600,           // stop after N seconds (0 = unlimited)
    Timeout:     0,              // timeout for jobs without one, like --timeout (0 = none; Laravel defaults to 60s)
    Sleep:       3*time.Second,  // poll interval when queue is empty
    StopOnEmpty: false,          // exit when queue drains
    MaxTries:    0,              // attempts for jobs without maxTries, like --tries (0 = unlimited; Laravel defaults to 1)
    Backoff:     0,              // retry delay for jobs without backoff, like --backoff
}
```

### Handler registration

Handlers are registered by the Laravel FQCN that appears in the job payload's `commandName`:

```go
mgr.Register(`App\Jobs\SendWelcomeEmail`, func(ctx context.Context, job *queue.Job) error {
    return nil
})
```

The worker resolves handlers by trying `job.CommandName()` first, then `job.DisplayName()` and finally the default handler. A job that matches none of them is failed with `queue.ErrNoHandler`: it is removed from the queue and written to the failed job provider. It is not silently dropped. Only run a Go worker on queues whose jobs it has handlers for. Otherwise register a default handler.

### Job property access

The `Job` type provides typed accessors for deserialized command properties. These work the same whether the command was PHP-serialized or JSON-encoded:

```go
job.GetString("email")         // string
job.GetInt("user_id")          // int64
job.GetFloat("amount")         // float64
job.GetBool("is_active")       // bool
job.GetSlice("tags")           // []any
job.GetMap("metadata")         // map[string]any
job.GetModelID("user")         // *phpserialize.ModelIdentifier (Eloquent model)
```

Metadata:

```go
job.UUID()           // job UUID
job.DisplayName()    // Laravel display name
job.CommandName()    // FQCN
job.Attempts()       // attempt number of this run (1 on the first run, as in Laravel)
job.Queue()          // queue name
job.MaxTries()       // *int
job.Timeout()        // *int (seconds)
job.Tags()           // []string
job.BatchID()        // batch ID if part of a batch
job.ChainedJobs()    // chained job payloads
job.Format()         // queue.FormatPHP or queue.FormatJSON
```

Lifecycle:

```go
job.Delete()               // ACK: remove from reserved set
job.Release(5*time.Second) // NACK: return to queue with delay (the attempt is already counted)
job.HasFailed()            // true if retry limits exceeded
```

### Command format (PHP vs JSON)

By default, the dispatcher PHP-serializes the `data.command` field for Laravel compatibility. For Go-to-Go workers or custom setups, you can use JSON instead:

```go
d := queue.NewDispatcher(driver,
    queue.WithDefaultQueue("default"),
    queue.WithCommandFormat(queue.FormatJSON),
)
```

When consuming, the worker auto-detects the format. No configuration needed.

### Encrypted jobs (`ShouldBeEncrypted`)

Laravel encrypts the command of a `ShouldBeEncrypted` job with your `APP_KEY`. Give the worker the same key and cipher and it decrypts them before your handler runs. Keys in `APP_PREVIOUS_KEYS` are tried too.

```go
cfg := config.FromEnv()
enc, err := queue.NewEncrypter(cfg.AppKey, "AES-256-CBC", cfg.AppPreviousKeys...)

worker := mgr.Worker(queue.WorkerOptions{Queue: "default", Encrypter: enc})
```

The cipher is `config('app.cipher')`. Laravel ships `AES-256-CBC` and also accepts `AES-128-CBC`, `AES-128-GCM` and `AES-256-GCM`. A job no key can decrypt is failed and lands in `failed_jobs`, like it would in Laravel.

To dispatch encrypted jobs, pass the encrypter to a dispatcher. Every command it writes is encrypted:

```go
d := queue.NewDispatcher(driver, queue.WithEncrypter(enc))
```

### Dispatcher

```go
d := queue.NewDispatcher(driver, queue.WithDefaultQueue("emails"))

d.Dispatch(ctx, `App\Jobs\MyJob`, map[string]any{"key": "value"})

d.Later(ctx, 30*time.Second, `App\Jobs\MyJob`, args)

d.DispatchWithOptions(ctx, queue.DispatchOptions{
    Job:           `App\Jobs\MyJob`,
    Queue:         "high",
    Delay:         10 * time.Second,
    MaxTries:      intPtr(5),
    MaxExceptions: intPtr(3),
    FailOnTimeout: true,
    Backoff:       []int{10, 30, 60},
    Timeout:       intPtr(120),
    Tags:          []string{"order", "payment"},
    Args:          map[string]any{"order_id": 42},
    Chain: []queue.ChainedJob{
        {Job: `App\Jobs\SendReceipt`, Args: map[string]any{"order_id": 42}},
        {Job: `App\Jobs\NotifyAdmin`, Args: map[string]any{"order_id": 42}},
    },
})
```

### Payload options

Append these to `Dispatch` or `Later` calls:

```go
queue.WithMaxTries(3)
queue.WithMaxExceptions(2)
queue.WithFailOnTimeout(true)
queue.WithBackoff([]int{10, 30, 60})  // progressive backoff in seconds
queue.WithTimeout(120)                 // job timeout in seconds
queue.WithRetryUntil(timestamp)        // unix timestamp deadline
queue.WithTags("order", "payment")
```

### Middleware

The middleware pipeline wraps job execution. Each middleware calls `next()` to proceed:

```go
import "github.com/rjp2525/laravel-queue-go/v2/pkg/middleware"
```

Job timeouts need no middleware. The worker cancels the handler's `ctx` when the payload's `timeout` (or `WorkerOptions.Timeout`) expires. When the payload has `failOnTimeout` it fails the job instead of retrying it. Handlers must watch `ctx` for the timeout to take effect:

```go
mgr.Register(`App\Jobs\Export`, func(ctx context.Context, job *queue.Job) error {
    req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil) // aborted at the timeout
    // ...
})
```

`middleware.Timeout` is deprecated: it cannot cancel the handler, only stop waiting for it.

`RateLimited` throttles processing to N jobs per decay window:

```go
middleware.RateLimited(redisClient, "emails", 10, time.Minute)
```

`WithoutOverlapping` prevents concurrent execution of jobs with the same key:

```go
middleware.WithoutOverlapping(redisClient, func(job middleware.Job) string {
    return job.CommandName()
}, 60*time.Second)
```

`Unique` ensures only one instance of a job runs within a TTL:

```go
middleware.Unique(redisClient, func(job middleware.Job) string {
    return job.CommandName()
}, 5*time.Minute)
```

`ThrottlesExceptions` backs off after repeated failures:

```go
middleware.ThrottlesExceptions(redisClient, func(job middleware.Job) string {
    return job.CommandName()
}, 5, 10) // 5 exceptions per 10 minutes
```

Apply middleware globally:

```go
mgr.Use(middleware.RateLimited(rdb, "api", 60, time.Minute))
```

### Events

```go
import "github.com/rjp2525/laravel-queue-go/v2/pkg/events"

mgr.On(events.JobProcessing, func(e events.Event) {
    log.Println("processing", e.JobName, "attempt", e.Attempt)
})

mgr.On(events.JobProcessed, func(e events.Event) {
    log.Println("completed", e.JobName, "in", e.Duration)
})

mgr.On(events.JobFailed, func(e events.Event) {
    log.Println("failed", e.JobName, e.Error)
})

mgr.On(events.JobExceptionOccurred, func(e events.Event) {
    log.Println("exception in", e.JobName, e.Error)
})

mgr.On(events.WorkerStopping, func(e events.Event) {
    log.Println("worker shutting down")
})
```

### Failed job providers

Failed jobs can be recorded to a database table matching Laravel's `failed_jobs` migration:

```go
import (
    "database/sql"
    "github.com/rjp2525/laravel-queue-go/v2/pkg/failed"
)

db, _ := sql.Open("mysql", dsn)
provider, err := failed.NewDatabaseProvider(db, "failed_jobs")
if err != nil {
    log.Fatal(err)
}
mgr.SetFailedProvider(provider)
```

The worker only needs the `failed.Logger` interface (just `Log`). `DatabaseProvider` and `NullProvider` both implement the full `failed.Store` interface, which adds `Find`, `All`, `Forget`, `Flush` and `Count`. A `NullProvider` is used by default and discards failures.

### Batch support

Jobs dispatched as part of a Laravel batch include a `batchId` property:

```go
if batchID := job.BatchID(); batchID != "" {
    log.Println("processing batch", batchID)
}
```

`batch.Repository` reads and updates Laravel's `job_batches` table (same layout in Laravel 10-13). MySQL, PostgreSQL, SQLite and SQL Server are detected from the driver:

```go
repo, err := batch.NewRepository(db, "job_batches")

// The worker records every batched job's outcome as Laravel's worker does.
worker := mgr.Worker(queue.WorkerOptions{Queue: "default", Batches: repo})
```

With `Batches` set, a job that succeeds decrements `pending_jobs` and the last one sets `finished_at`. A job that fails for good is added to `failed_jobs` and `failed_job_ids`. The first failure cancels the batch unless it allows failures. `repo.RecordSuccessfulJob` and `repo.RecordFailedJob` do the same bookkeeping if you'd rather call them yourself.

Like Laravel, the worker still runs jobs of a cancelled batch. Check it in the handler if the job should skip, as PHP jobs do with `SkipIfBatchCancelled`:

```go
b, err := repo.Find(ctx, job.BatchID())
if b.Cancelled() {
    return nil // still counts as processed
}
b.AllowsFailures() // Laravel's allowFailures option
```

A batch's `then` / `catch` / `finally` / `progress` callbacks are serialized PHP closures that only a Laravel worker can run. They fire only when the job that triggers them is processed by Laravel. When Go updates a batch at a point where Laravel would have run callbacks, the worker logs a warning that names them.

Chained jobs:

```go
chain := job.ChainedJobs() // []string of serialized commands (PHP serialize() output)
```

The worker continues a chain like Laravel's does. Once a job succeeds it dispatches the next one with the rest of the chain. That works for chains from Laravel and from `DispatchOptions.Chain`, and either worker can pick up any step. Go can't see the PHP class, so values that only live on the class (a default `$tries`, a `backoff()` method or a `#[Tries]` attribute) don't reach the next payload. The next job is encrypted when the job that ran was. Catch callbacks are passed along but only run in Laravel. A chain that continues on another connection fails with `queue.ErrChain`. See [docs/upgrading/php-chain-continuation.md](docs/upgrading/php-chain-continuation.md).

### PHP serialization

The `phpserialize` package handles PHP `serialize()` / `unserialize()` for Laravel job command data:

```go
import "github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"

// Decode a PHP-serialized string.
val, err := phpserialize.Decode(serializedString)
obj := val.(*phpserialize.Object)

// Encode a Go map as a PHP serialized object.
encoded, err := phpserialize.MarshalObject("App\\Jobs\\MyJob", map[string]any{
    "userId": 42,
})

// Access properties.
name := phpserialize.GetString(obj, "name")
```

The decoder handles objects, arrays, strings, integers, floats, booleans, null, PHP 8.1 backed enums (`E:` format) and PHP property visibility (public/protected/private null-byte prefixes). `ModelIdentifier` support is built in for Eloquent model references.

Enum values are decoded into `*phpserialize.Enum` with `ClassName` and `CaseName` fields. `GetString` also works on enum properties and returns the case name.

### Configuration

All settings can be loaded from environment variables. The loader also understands the variables a Laravel `.env` already defines (`REDIS_HOST` + `REDIS_PORT`, `REDIS_PASSWORD=null`, `REDIS_QUEUE`, `REDIS_QUEUE_RETRY_AFTER`), so a Go worker can share that file. Durations accept Go syntax (`90s`) or a bare number of seconds (`90`).

| Variable | Default | Description |
|---|---|---|
| `REDIS_HOST` | `127.0.0.1` | Redis host or `host:port` |
| `REDIS_PORT` | `6379` | Redis port, used when `REDIS_HOST` has none |
| `REDIS_USERNAME` | (empty) | Redis ACL username |
| `REDIS_PASSWORD` | (empty) | Redis password |
| `REDIS_DB` | `0` | Redis database number |
| `REDIS_PREFIX` | derived, see below | Redis key prefix |
| `QUEUE_NAME` | `default` | Default queue name |
| `QUEUE_RETRY_AFTER` | `90s` | Reserved job visibility timeout |
| `QUEUE_BLOCK_FOR` | `5s` | BLPOP notification timeout |
| `QUEUE_CONCURRENCY` | `1` | Worker goroutine count |
| `QUEUE_MAX_JOBS` | `0` | Stop after N jobs (0 = unlimited) |
| `QUEUE_MAX_TIME` | `0` | Stop after N seconds (0 = unlimited) |
| `QUEUE_SLEEP` | `3s` | Empty-queue poll interval |
| `QUEUE_MIGRATION_BATCH_SIZE` | `100` | Expired job migration batch size |
| `QUEUE_FAILED_TABLE` | `failed_jobs` | Failed jobs table name |
| `QUEUE_FAILED_DRIVER` | `database` | Failed job storage driver |
| `DATABASE_URL` | (empty) | Database DSN for failed jobs |
| `LARAVEL_VERSION` | `auto` | Laravel major version sharing the queue (`10`-`13` or `auto`) |
| `APP_NAME` | (empty) | Laravel `APP_NAME`. Used to derive the Redis prefix when `REDIS_PREFIX` is unset |
| `APP_KEY` | (empty) | Laravel `APP_KEY`, for `queue.NewEncrypter` |
| `APP_PREVIOUS_KEYS` | (empty) | Comma separated old keys, tried when decrypting |

```go
import "github.com/rjp2525/laravel-queue-go/v2/pkg/config"

cfg := config.FromEnv()        // invalid values silently keep their defaults
cfg, err := config.Load()      // same, but err names every invalid variable
```

When `REDIS_PREFIX` is not set, the prefix is derived the way Laravel's `config/database.php` does it: `{slug(APP_NAME)}_database_` for Laravel 10 and 11, `{slug(APP_NAME)}-database-` for 12 and 13 (and for `auto`). The prefix is part of the app's own config file, so an app created on Laravel 10 and upgraded since still uses the underscore form. If jobs do not show up, check the real value with `php artisan tinker --execute="echo config('database.redis.options.prefix');"` or `queue.DiscoverQueues`.

### CLI binary (`lqworker`)

A standalone worker binary for quick use without writing Go code:

```bash
go install github.com/rjp2525/laravel-queue-go/v2/cmd/lqworker@latest

lqworker \
  --queue=default \
  --concurrency=4 \
  --redis=127.0.0.1:6379 \
  --prefix=laravel-database- \
  --laravel-version=12 \
  --max-jobs=1000 \
  --max-time=3600
```

All flags can also be set via environment variables. Time flags (`--sleep`, `--retry-after`, `--block-for`, `--shutdown-timeout`) take seconds like `queue:work` (`--sleep=3`) or a Go duration (`--sleep=500ms`).

On the first `SIGTERM` / `SIGINT` the worker stops taking jobs and lets the running ones finish. A second signal cancels them. So does `--shutdown-timeout` running out.

> **Warning:** `lqworker` has no job handlers. Its default handler logs each job and acknowledges it, which removes the job from the queue. Use it to check connectivity or to drain a test queue, not on a queue whose jobs you need. For real work, import the library and register handlers in your own binary.

## Laravel compatibility

| Laravel Version | Status |
|---|---|
| 10.x | Supported |
| 11.x | Supported |
| 12.x | Supported |
| 13.x | Supported |

The Redis key layout (`{prefix}queues:{name}`, `:delayed`, `:reserved`, `:notify`) and the `pop`, `release` and `migrate` Lua scripts are identical in all four versions, so Go and Laravel workers can share a queue on any of them. What differs is the job payload, the default key prefix and the cluster key layout:

| | 10 | 11 | 12 | 13 |
|---|---|---|---|---|
| Default prefix for `APP_NAME=Laravel` | `laravel_database_` | `laravel_database_` | `laravel-database-` | `laravel-database-` |
| `illuminate:log:context` in payload | | when Context is used | when Context is used | when Context is used |
| `createdAt`, `delay`, `data.batchId` in payload | | | yes | yes |
| `countCrashesAsExceptions`, `deleteWhenMissingModels` in payload | | | | yes |
| Keys on Redis Cluster | `queues:name` | `queues:name` | `queues:name` | `queues:{name}` |

### Selecting the version

Set it on the driver. Dispatchers created from the driver write that version's payload. The default prefix and cluster key layout follow it too:

```go
driver := queue.NewRedisDriver(rdb, queue.RedisDriverConfig{
    LaravelVersion: queue.Laravel11, // Laravel10 ... Laravel13, default LaravelAuto
})
```

Or per dispatcher with `queue.ForLaravel(queue.Laravel12)`, from the environment with `LARAVEL_VERSION=12` or on the CLI with `--laravel-version=12`. `queue.ParseLaravelVersion` accepts `"12"`, `"12.x"`, `"v12.3.1"` and `"auto"`.

### Auto-detection

With `LaravelAuto` (the default) a dispatcher looks at a job already on the queue (ready, delayed or reserved) and adopts the version that wrote it. While the queue is empty it writes the latest format and checks again every 30 seconds. Laravel 10-12 accept that format because they ignore payload keys they do not know.

```go
v, _ := driver.DetectLaravelVersion(ctx, "default") // LaravelAuto if the queue is empty
v, ok := queue.DetectLaravelVersion(rawPayload)      // from any payload
v := job.LaravelVersion()                            // inside a handler
queues, _ := queue.DiscoverQueues(ctx, rdb)          // [{Prefix: "laravel_database_", Queue: "default"}, ...]
```

Detection reads payload keys, so it has limits:

- Laravel 11 is only recognised when the job carries a Context. Otherwise it reports 10. Both write the same payload, so nothing changes in practice.
- An app can add its own keys with `Queue::createPayloadUsing`. Early 12.x / 13.x releases may predate the keys that identify them. Pin the version if detection gets it wrong.
- The Redis prefix and the cluster key layout cannot be detected from a queue that has not been found yet. On Redis Cluster with Laravel 13, set `LaravelVersion: queue.Laravel13` (or `HashTagQueues: true`).

## Horizon

`pkg/horizon` writes the records Horizon writes for PHP, so jobs pushed and run by Go show up on the dashboard: recent, pending, completed and failed jobs, throughput and runtime metrics and monitored tags.

```go
driver := horizon.NewDriver(queue.NewRedisDriver(rdb, queue.RedisDriverConfig{}), rdb, horizon.Config{
    Prefix: "laravel_horizon:", // config('horizon.prefix')
})
mgr := queue.NewManager(driver)
driver.Listen(mgr)
```

Keep `php artisan horizon` running somewhere. It trims Horizon's lists and takes the metric snapshots. See the [Horizon docs](https://laravel-queue-go.reno.sh/docs/horizon/) for the config and the limits.

## Laravel Go and Laravel Rust

Laravel Go (`go.laravel.com`) and Laravel Rust (`laravel-rust`) don't use the PHP payload format. They share a JSON format of their own on unprefixed `queues:{name}` keys. `pkg/nativequeue` speaks it, so a Go process can dispatch jobs to those apps and run theirs.

```go
q := nativequeue.New(redisClient, 5*time.Second)

// Dispatch by job name with JSON data and an optional delay.
id, err := q.Dispatch(ctx, "default", "app/jobs.SendEmail", map[string]any{"to": "a@b.c"}, 0)

// Run jobs the apps dispatch.
w := nativequeue.NewWorker(q, nativequeue.WorkerOptions{
    Queues:  []string{"default"},
    Tries:   3,
    Backoff: []time.Duration{10 * time.Second, time.Minute},
    Failed:  func(ctx context.Context, job *nativequeue.Job, err error) { /* ... */ },
    // Optional: keep jobs that fail for good in the app's failed_jobs table for queue:failed and queue:retry.
    FailedJobs: &nativequeue.FailedJobs{DB: db},
})
w.Register("app/jobs.SendEmail", func(ctx context.Context, job *nativequeue.Job) error {
    var data struct{ To string `json:"to"` }
    return json.Unmarshal(job.Data, &data)
})
// Or give a job its own limits, like JobOptions() in Laravel Go or #[job(...)] in Laravel Rust.
w.RegisterWith("app/jobs.ProcessPodcast", nativequeue.JobOptions{Tries: 5, Timeout: 2 * time.Minute}, handler)
err = w.Run(ctx)
```

The worker renews each job's lease while it runs and settles it the way the frameworks do. A release leaves the payload alone, so `context`, `trace`, `chain` and `batch` survive for a Laravel worker to use. The worker continues chains from both frameworks but doesn't update batches. See the [Laravel Go and Rust docs](https://laravel-queue-go.reno.sh/docs/laravel-go-rust/) for job names, the format and the limits.

## Known limitations

- **Closures**: Go can't run a queued closure's PHP code. `job.Closure()` reads its code and `use` variables after checking Laravel's signature, and a closure named with `->name('ship-order')` goes to the handler registered as `ship-order`.
- **Service container**: Laravel's IoC container is not available in Go. Handle dependency resolution in your handler code.
- **Custom serializable objects** (`C:` format): there are no properties, since the class writes its own payload. `obj.Serializable.Data` is that payload and `obj.Serializable.Value` is its decoded value when the class used `serialize()` to write it.
- **Horizon**: Go workers don't show up as Horizon processes or supervisors. The jobs they run do show up when you use `pkg/horizon` (see [Horizon](#horizon)).

## Contributing

Open an issue to discuss significant changes before submitting a pull request.

1. Fork the repository
2. Create a feature branch (`git checkout -b feature/my-change`)
3. Write tests for new functionality
4. Run `make test` to verify
5. Submit a pull request

## License

MIT License. See [LICENSE](LICENSE) for details.
