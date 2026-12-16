---
title: Limitations
description: What this package doesn't do, why not and what to do about it.
---

Better to read this page now than to discover it in production.

## Not supported

### Other queue drivers

Only Laravel's `redis` queue connection. `database`, `sqs`, `beanstalkd` and `sync` use different mechanics entirely.

### Running PHP

A Go handler receives the job's data, not its behaviour. `handle()`, the service container, facades and Eloquent stay in PHP. This is the point of the package rather than a gap in it, but it does mean each job a Go worker takes on needs its logic written in Go.

## Partly supported

### Queued closures

`dispatch(function () { ... })` serializes PHP code. Go can't run it. A Go handler can read the closure's code and `use` variables and do the same work in Go. Give the closure a `->name()` and register a handler under it. See [queued closures](/docs/handlers/#queued-closures).

### `$maxExceptions`

Read from the payload, not enforced. Laravel counts exceptions in the application cache, which Go has no handle on. Use `$tries`.

### Batches

Give the worker a `batch.Repository` and it updates `job_batches` like Laravel does. `then` / `catch` / `finally` / `progress` callbacks are PHP closures and only run when a Laravel worker processes the job that triggers them. See [batches](/docs/batches/).

### Chains

The worker continues chains from Laravel and from Go. Values that only live on the PHP class, like a default `$tries` or a `backoff()` method, don't reach the next job's payload. `->catch()` callbacks only run when a job fails in a Laravel worker. A chain can't continue on another connection. See [chains](/docs/chains/).

### `ShouldBeUnique`

Laravel takes a lock when it dispatches a unique job and releases it when the job has been processed *by a Laravel worker*. If a Go worker processes the job, that lock is not released and stays until its `uniqueFor` expires. During that time, dispatching the same job again is silently skipped.

If Go handles a unique job, give it a short `uniqueFor`. Or drop `ShouldBeUnique` and deduplicate in the handler.

### `Serializable` objects

A class that implements PHP's old `Serializable` interface writes its own payload, so it has no properties to read. Go gets that payload and decodes it when the class wrote it with `serialize()`. A custom format has to be parsed by hand. See [`Serializable` objects](/docs/php-serialization/#serializable-objects).

### Job middleware defined in PHP

A job's `middleware()` method is PHP code and doesn't run in Go. Recreate what you need with [Go middleware](/docs/middleware/). The Go locks and rate limiters use their own Redis keys, separate from Laravel's.

### Horizon

With [`pkg/horizon`](/docs/horizon/) jobs that Go pushes and runs show up on the Horizon dashboard with their metrics and tags. Go workers don't show up as Horizon processes or supervisors. Horizon's own process still has to run somewhere to trim its lists.

### Queue pausing and `queue:restart`

A Go worker doesn't watch Laravel's restart signal or the pause flags added in Laravel 12. Restart Go workers through your process manager.

## By design

### At-least-once delivery

A job can run more than once. That's true of Laravel's Redis queue itself and not something a client can change. [Make handlers idempotent](/docs/going-to-production/#idempotent-handlers).

### Timeouts are cooperative

Laravel kills a worker process that exceeds `$timeout`. Go can't kill a goroutine, so the handler's `ctx` is cancelled and the handler is expected to stop. A handler that ignores `ctx` won't time out.

### Jobs without a handler are failed

A Go worker that reserves a job it has no handler for sends it to failed job storage. It doesn't put it back for a PHP worker. Keep Go workers on queues meant for them.

## Missing something?

[Open an issue](https://github.com/rjp2525/laravel-queue-go/issues) and say what you're trying to do. Several items on this page are here because nobody has needed them badly enough yet, not because they're impossible.
